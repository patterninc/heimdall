package ecs

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
	smithy "github.com/aws/smithy-go"
	"github.com/babourine/x/pkg/telemetry"

	heimdallAws "github.com/patterninc/heimdall/internal/pkg/aws"
	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/duration"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/pkg/errors"
)

// ECS command context structure
type commandContext struct {
	TaskDefinitionTemplate string                    `yaml:"task_definition_template,omitempty" json:"task_definition_template,omitempty"`
	TaskCount              int                       `yaml:"task_count,omitempty" json:"task_count,omitempty"`
	TaskFamily             *string                   `yaml:"task_family,omitempty" json:"task_family,omitempty"`
	TaskRevision           *int                      `yaml:"task_revision,omitempty" json:"task_revision,omitempty"`
	UseLatestRevision      bool                      `yaml:"use_latest_revision,omitempty" json:"use_latest_revision,omitempty"`
	CPU                    int                       `yaml:"cpu,omitempty" json:"cpu,omitempty"`
	Memory                 int                       `yaml:"memory,omitempty" json:"memory,omitempty"`
	ContainerOverrides     []types.ContainerOverride `yaml:"container_overrides,omitempty" json:"container_overrides,omitempty"`
	PollingInterval        duration.Duration         `yaml:"polling_interval,omitempty" json:"polling_interval,omitempty"`
	Timeout                duration.Duration         `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	MaxFailCount           int                       `yaml:"max_fail_count,omitempty" json:"max_fail_count,omitempty"` // max failures before giving up
	Tags                   map[string]string         `yaml:"tags,omitempty" json:"tags,omitempty"`
}

// ECS cluster context structure
type clusterContext struct {
	MaxCPU           int               `yaml:"max_cpu,omitempty" json:"max_cpu,omitempty"`
	MaxMemory        int               `yaml:"max_memory,omitempty" json:"max_memory,omitempty"`
	MaxTaskCount     int               `yaml:"max_task_count,omitempty" json:"max_task_count,omitempty"`
	ExecutionRoleARN string            `yaml:"execution_role_arn,omitempty" json:"execution_role_arn,omitempty"`
	TaskRoleARN      string            `yaml:"task_role_arn,omitempty" json:"task_role_arn,omitempty"`
	ClusterName      string            `yaml:"cluster_name,omitempty" json:"cluster_name,omitempty"`
	LaunchType       string            `yaml:"launch_type,omitempty" json:"launch_type,omitempty"`
	VPCConfig        vpcConfig         `yaml:"vpc_config,omitempty" json:"vpc_config,omitempty"`
	Tags             map[string]string `yaml:"tags,omitempty" json:"tags,omitempty"`
}

// VPC configuration structure
type vpcConfig struct {
	Subnets        []string `yaml:"subnets,omitempty" json:"subnets,omitempty"`
	SecurityGroups []string `yaml:"security_groups,omitempty" json:"security_groups,omitempty"`
	AssignPublicIp bool     `yaml:"assign_public_ip,omitempty" json:"assign_public_ip,omitempty"`
}

// Task definition wrapper with pre-computed essential containers map
type taskDefinitionWrapper struct {
	TaskDefinition      *types.TaskDefinition
	EssentialContainers map[string]bool
	LogGroups           []containerLogInfo
}

// containerLogInfo holds log configuration for a container
type containerLogInfo struct {
	containerName string
	logDriver     types.LogDriver
	options       map[string]string
}

// Task position tracker structure
type taskTracker struct {
	Name          string
	ActiveARN     string
	TaskNum       int // Original task number (0, 1, 2, etc.)
	Retries       int
	FailedARNs    []string // History of ARNs for this position
	Completed     bool
	FailureReason string
}

type FailureReason string

// executionContext holds the final resolved configuration for job execution.
type executionContext struct {
	TaskCount             int                       `json:"task_count"`
	TaskFamily            *string                   `json:"task_family,omitempty"`
	TaskRevision          *int                      `json:"task_revision,omitempty"`
	UseLatestRevision     bool                      `json:"use_latest_revision,omitempty"`
	CPU                   int                       `json:"cpu"`
	Memory                int                       `json:"memory"`
	TaskDefinitionWrapper *taskDefinitionWrapper    `json:"task_definition_wrapper"`
	ContainerOverrides    []types.ContainerOverride `json:"container_overrides"`
	ClusterConfig         *clusterContext           `json:"cluster_config"`

	PollingInterval duration.Duration `json:"polling_interval"`
	Timeout         duration.Duration `json:"timeout"`
	MaxFailCount    int               `json:"max_fail_count"`
	Tags            map[string]string `json:"tags,omitempty"`

	runtime       *plugin.Runtime
	ecsClient     *ecs.Client
	logsClient    *cloudwatchlogs.Client
	taskDefARN    *string
	tasks         map[string]*taskTracker
	failureReason FailureReason
	failureError  error
}

const (
	defaultPollingInterval                  = duration.Duration(30 * time.Second)
	defaultTaskTimeout                      = duration.Duration(1 * time.Hour)
	defaultMaxFailCount                     = 1
	defaultTaskCount                        = 1
	defaultThrottleMaxRetries               = 5
	throttleBackoffBase                     = time.Second
	throttleBackoffMax                      = 2 * time.Minute
	startedByPrefix                         = "heimdall-job-"
	errMaxFailCount                         = "task %s failed %d times (max: %d), giving up"
	errPollingTimeout                       = "polling timed out for arns %v after %v"
	errJobTerminated                        = "job marked as stale or canceled"
	errNoTaskToResume                       = "no task started by %s to resume"
	Timeout                   FailureReason = "timeout"
	Error                     FailureReason = "error"
	maxLogChunkSize                         = 200                // Process 200 log entries at a time
	maxLogMemoryBytes                       = 1024 * 1024 * 1024 // 1GB safety limit
)

var (
	errMissingTemplate                    = fmt.Errorf("task definition template is required")
	errNoTasksAvailable                   = fmt.Errorf("no tasks available to retrieve logs")
	telemetryPackage                      = telemetry.NewPackage(`object/command/ecs`)
	telemetryCommandContextCleanup        = telemetryPackage.Method(`commandContextCleanup`)
	telemetryExecutionContextWaitForTasks = telemetryPackage.Method(`executionContextWaitForTasks`)
)

type awsClients struct {
	ecs  *ecs.Client
	logs *cloudwatchlogs.Client
}

var sharedClients = sync.OnceValues(func() (*awsClients, error) {
	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		return nil, err
	}
	return &awsClients{ecs: ecs.NewFromConfig(cfg), logs: cloudwatchlogs.NewFromConfig(cfg)}, nil
})

// Plugin registers this plugin as command.ecs.
var Plugin = plugin.CommandPlugin(`ecs`, newCommandContext)

// newCommandContext returns the plugin with its defaults; heimdall applies the command's `context:` on top.
func newCommandContext() *commandContext {
	return &commandContext{
		PollingInterval: defaultPollingInterval,
		Timeout:         defaultTaskTimeout,
		MaxFailCount:    defaultMaxFailCount,
		TaskCount:       defaultTaskCount,
	}
}

// Execute implements the plugin.Handler interface and contains the main ECS plugin logic
func (e *commandContext) Execute(ctx context.Context, r *plugin.Runtime, job *job.Job, cluster *cluster.Cluster) error {

	// Build execution context with resolved configuration and loaded template
	execCtx, err := buildExecutionContext(ctx, e, job, cluster, r)
	if err != nil {
		return err
	}

	// select or register task definition
	if err := execCtx.prepareTaskDefinition(ctx); err != nil {
		return err
	}

	// Start tasks
	if err := execCtx.startTasks(ctx, job.ID); err != nil {
		return err
	}

	return execCtx.waitForTasks(ctx)

}

// Resume implements the plugin.Resumer interface by reattaching to the tasks an earlier agent started
func (e *commandContext) Resume(ctx context.Context, r *plugin.Runtime, job *job.Job, cluster *cluster.Cluster) error {

	execCtx, err := buildExecutionContext(ctx, e, job, cluster, r)
	if err != nil {
		return err
	}

	if err := execCtx.attachTasks(ctx, job.ID); err != nil {
		return err
	}

	return execCtx.waitForTasks(ctx)

}

// waitForTasks polls the tracked tasks until they finish, then pulls their logs
func (execCtx *executionContext) waitForTasks(ctx context.Context) error {

	defer telemetryExecutionContextWaitForTasks.Latency(time.Now())

	// Poll for completion
	if err := execCtx.pollForCompletion(ctx); err != nil {
		telemetryExecutionContextWaitForTasks.Error("poll")
		return err
	}

	// Try to retrieve logs, but don't fail the job if it fails
	if err := execCtx.retrieveLogs(ctx); err != nil {
		execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Failed to retrieve logs: %v\n", err))
	}

	// Return error based on failure reason
	if execCtx.failureError != nil {
		telemetryExecutionContextWaitForTasks.Error(string(execCtx.failureReason)) // timeout or error
		return execCtx.failureError
	}

	telemetryExecutionContextWaitForTasks.Success()

	return nil

}

// select or register task definition
func (execCtx *executionContext) prepareTaskDefinition(ctx context.Context) error {

	// Optionally override task family from config
	if execCtx.TaskFamily != nil {
		execCtx.TaskDefinitionWrapper.TaskDefinition.Family = aws.String(strings.TrimSpace(*execCtx.TaskFamily))
	}

	family := aws.ToString(execCtx.TaskDefinitionWrapper.TaskDefinition.Family)

	// If configured to reuse an existing task definition, do that first.
	if execCtx.UseLatestRevision {
		taskDefListOutput, err := execCtx.ecsClient.ListTaskDefinitions(ctx, &ecs.ListTaskDefinitionsInput{
			FamilyPrefix: aws.String(family),
			Status:       types.TaskDefinitionStatusActive,
			Sort:         types.SortOrderDesc,
			MaxResults:   aws.Int32(1),
		})

		if err != nil {
			return err
		}

		if len(taskDefListOutput.TaskDefinitionArns) > 0 {
			return execCtx.adoptTaskDefinition(ctx, taskDefListOutput.TaskDefinitionArns[0])
		}
	}

	if execCtx.TaskRevision != nil {
		return execCtx.adoptTaskDefinition(ctx, fmt.Sprintf("%s:%d", family, *execCtx.TaskRevision))
	}

	// if you are here, you need to register a new task definition
	registerInput := &ecs.RegisterTaskDefinitionInput{
		Family:                  aws.String(aws.ToString(execCtx.TaskDefinitionWrapper.TaskDefinition.Family)),
		RequiresCompatibilities: []types.Compatibility{types.CompatibilityFargate},
		NetworkMode:             types.NetworkModeAwsvpc,
		Cpu:                     aws.String(fmt.Sprintf("%d", execCtx.CPU)),
		Memory:                  aws.String(fmt.Sprintf("%d", execCtx.Memory)),
		ExecutionRoleArn:        aws.String(execCtx.ClusterConfig.ExecutionRoleARN),
		TaskRoleArn:             aws.String(execCtx.ClusterConfig.TaskRoleARN),
		ContainerDefinitions:    execCtx.TaskDefinitionWrapper.TaskDefinition.ContainerDefinitions,
	}

	registerOutput, err := execCtx.ecsClient.RegisterTaskDefinition(ctx, registerInput)
	if err != nil {
		return err
	}

	execCtx.taskDefARN = registerOutput.TaskDefinition.TaskDefinitionArn

	return nil

}

func (execCtx *executionContext) adoptTaskDefinition(ctx context.Context, taskDefinitionArn string) error {

	taskDefOutput, err := execCtx.ecsClient.DescribeTaskDefinition(ctx, &ecs.DescribeTaskDefinitionInput{
		TaskDefinition: aws.String(taskDefinitionArn),
	})
	if err != nil || taskDefOutput.TaskDefinition == nil {
		return fmt.Errorf("failed to describe task definition: %w", err)
	}

	execCtx.taskDefARN = taskDefOutput.TaskDefinition.TaskDefinitionArn
	execCtx.TaskDefinitionWrapper = newTaskDefinitionWrapper(taskDefOutput.TaskDefinition)

	return nil

}

func newTaskDefinitionWrapper(taskDef *types.TaskDefinition) *taskDefinitionWrapper {

	// Pre-compute essential containers map
	essentialContainers := make(map[string]bool)
	for _, containerDef := range taskDef.ContainerDefinitions {
		if containerDef.Essential != nil && *containerDef.Essential {
			essentialContainers[aws.ToString(containerDef.Name)] = true
		}
	}

	// Pre-compute containers with log configurations
	var logGroups []containerLogInfo
	for _, containerDef := range taskDef.ContainerDefinitions {
		if containerDef.LogConfiguration != nil {
			logGroups = append(logGroups, containerLogInfo{
				containerName: aws.ToString(containerDef.Name),
				logDriver:     containerDef.LogConfiguration.LogDriver,
				options:       containerDef.LogConfiguration.Options,
			})
		}
	}

	return &taskDefinitionWrapper{
		TaskDefinition:      taskDef,
		EssentialContainers: essentialContainers,
		LogGroups:           logGroups,
	}

}

// startTasks launches all tasks and returns a map of task trackers
func (execCtx *executionContext) startTasks(ctx context.Context, jobID string) error {

	for i := 0; i < execCtx.TaskCount; i++ {
		taskARN, err := runTask(ctx, execCtx, fmt.Sprintf("%s%s-%d", startedByPrefix, jobID, i), i, 0)
		if err != nil {
			return err
		}
		taskName := fmt.Sprintf("%s%s-%d", startedByPrefix, jobID, i)
		execCtx.runtime.Stdout.WriteString(fmt.Sprintf("ecs: started task name=%s arn=%s\n", taskName, taskARN))
		execCtx.tasks[taskName] = &taskTracker{
			Name:      taskName,
			ActiveARN: taskARN,
			TaskNum:   i,
		}
	}

	return nil

}

// attachTasks tracks the newest task of each task number and adopts its task definition for restarts
func (execCtx *executionContext) attachTasks(ctx context.Context, jobID string) error {

	cluster := aws.String(execCtx.ClusterConfig.ClusterName)

	for i := 0; i < execCtx.TaskCount; i++ {
		taskName := fmt.Sprintf("%s%s-%d", startedByPrefix, jobID, i)

		var task *types.Task
		started := 0
		for _, desiredStatus := range []types.DesiredStatus{types.DesiredStatusRunning, types.DesiredStatusStopped} {
			newest, count, err := execCtx.tasksStartedBy(ctx, &ecs.ListTasksInput{Cluster: cluster, StartedBy: aws.String(taskName), DesiredStatus: desiredStatus})
			if err != nil {
				return err
			}
			if task == nil {
				task = newest
			}
			started += count
		}
		if task == nil {
			return fmt.Errorf(errNoTaskToResume, taskName)
		}

		if execCtx.taskDefARN == nil {
			if err := execCtx.adoptTaskDefinition(ctx, aws.ToString(task.TaskDefinitionArn)); err != nil {
				return err
			}
		}

		taskARN := aws.ToString(task.TaskArn)
		execCtx.runtime.Stdout.WriteString(fmt.Sprintf("ecs: resumed task name=%s arn=%s status=%s\n", taskName, taskARN, aws.ToString(task.LastStatus)))
		execCtx.tasks[taskName] = &taskTracker{
			Name:      taskName,
			ActiveARN: taskARN,
			TaskNum:   i,
			// every task before the newest one failed and was restarted; counting them keeps max_fail_count
			// across agents and makes the next restart use a client token the earlier agent hasn't used
			Retries: started - 1,
		}
	}

	return nil

}

// tasksStartedBy lists every task matching input and returns the most recently created one and how many there are
func (execCtx *executionContext) tasksStartedBy(ctx context.Context, input *ecs.ListTasksInput) (*types.Task, int, error) {

	var newest *types.Task
	count := 0
	for {
		var listOutput *ecs.ListTasksOutput
		if err := retryWithBackoff(ctx, defaultThrottleMaxRetries, func() error {
			var listErr error
			listOutput, listErr = execCtx.ecsClient.ListTasks(ctx, input)
			return listErr
		}); err != nil {
			return nil, 0, err
		}

		if len(listOutput.TaskArns) > 0 {
			var describeOutput *ecs.DescribeTasksOutput
			if err := retryWithBackoff(ctx, defaultThrottleMaxRetries, func() error {
				var descErr error
				describeOutput, descErr = execCtx.ecsClient.DescribeTasks(ctx, &ecs.DescribeTasksInput{
					Cluster: input.Cluster,
					Tasks:   listOutput.TaskArns,
				})
				return descErr
			}); err != nil {
				return nil, 0, err
			}

			for i := range describeOutput.Tasks {
				task := &describeOutput.Tasks[i]
				if newest == nil || aws.ToTime(task.CreatedAt).After(aws.ToTime(newest.CreatedAt)) {
					newest = task
				}
			}
			count += len(describeOutput.Tasks)
		}

		if listOutput.NextToken == nil {
			return newest, count, nil
		}
		input.NextToken = listOutput.NextToken
	}

}

// monitor tasks until completion, faliure, or timeout
func (execCtx *executionContext) pollForCompletion(ctx context.Context) error {

	startTime := time.Now()
	stopTime := startTime.Add(time.Duration(execCtx.Timeout))

	// Poll until all tasks are complete or timeout
	for {
		// Describe the uncompleted tasks we're tracking
		var activeARNs []string
		for _, tracker := range execCtx.tasks {
			if !tracker.Completed {
				activeARNs = append(activeARNs, tracker.ActiveARN)
			}
		}

		// If no active tasks, we're done
		if len(activeARNs) == 0 {
			break
		}

		describeInput := &ecs.DescribeTasksInput{
			Cluster: aws.String(execCtx.ClusterConfig.ClusterName),
			Tasks:   activeARNs,
		}

		var describeOutput *ecs.DescribeTasksOutput
		if err := retryWithBackoff(ctx, defaultThrottleMaxRetries, func() error {
			var descErr error
			describeOutput, descErr = execCtx.ecsClient.DescribeTasks(ctx, describeInput)
			return descErr
		}); err != nil {
			return err
		}

		done := describedTaskCountMatches(len(activeARNs), len(describeOutput.Tasks))

		for _, task := range describeOutput.Tasks {

			// If the task is not stopped, it's not complete
			if aws.ToString(task.LastStatus) != "STOPPED" {
				done = false
				continue
			}

			// If task has stopped, grab its tracker to start updating
			tracker, exists := execCtx.tasks[aws.ToString(task.StartedBy)]
			if !exists {
				return fmt.Errorf("could not find tracker for StartedBy tag %s", aws.ToString(task.StartedBy))
			}

			// Check for task failures based on exit code
			if isTaskSuccessful(task, execCtx) {
				tracker.Completed = true
				continue
			}

			// Tracker failed; increment retries and add to failed ARNs
			tracker.Retries++
			tracker.FailedARNs = append(tracker.FailedARNs, aws.ToString(task.TaskArn))

			// Exit if we've failed too many times
			if tracker.Retries >= execCtx.MaxFailCount {
				execCtx.failureReason = Error
				execCtx.failureError = fmt.Errorf(errMaxFailCount, tracker.ActiveARN, tracker.Retries, execCtx.MaxFailCount)

				// Stop all other running tasks
				reason := fmt.Sprintf(errMaxFailCount, tracker.ActiveARN, tracker.Retries, execCtx.MaxFailCount)
				if err := stopAllTasks(ctx, execCtx, reason); err != nil {
					return err
				}

				// We are done; exit polling inner-loop
				done = true
				break
			}

			newTaskARN, err := runTask(ctx, execCtx, tracker.Name, tracker.TaskNum, tracker.Retries)
			if err != nil {
				return err
			}

			// Assign the new task ARN to the tracker
			tracker.ActiveARN = newTaskARN
			execCtx.runtime.Stdout.WriteString(fmt.Sprintf("ecs: restarted task name=%s arn=%s retry=%d\n", tracker.Name, newTaskARN, tracker.Retries))

			// Task failed but will be restarted, so mark as not complete
			done = false
			continue
		}

		// If we are done polling, break out of the loop
		if done {
			break
		}

		// Check if we've timed out
		if time.Now().After(stopTime) {
			// Collect ARNs of tasks that did not complete
			var incompleteARNs []string
			for _, tracker := range execCtx.tasks {
				if !tracker.Completed {
					incompleteARNs = append(incompleteARNs, tracker.ActiveARN)
				}
			}

			// Set failure reason and error for timeout case
			execCtx.failureReason = Timeout
			execCtx.failureError = fmt.Errorf(errPollingTimeout, incompleteARNs, execCtx.Timeout)

			// Stop all remaining tasks
			reason := fmt.Sprintf(errPollingTimeout, incompleteARNs, execCtx.Timeout)
			if err := stopAllTasks(ctx, execCtx, reason); err != nil {
				return err
			}

			// We're done; exit polling loop
			break
		}

		// sleep for polling interval
		time.Sleep(time.Duration(execCtx.PollingInterval))
	}

	// Polling complete - either success or failure, continue to retrieve logs and store results
	return nil

}

func buildExecutionContext(ctx context.Context, commandCtx *commandContext, j *job.Job, c *cluster.Cluster, runtime *plugin.Runtime) (*executionContext, error) {

	execCtx := &executionContext{
		tasks:   make(map[string]*taskTracker),
		runtime: runtime,
	}

	// Create a context from commandCtx and unmarshal onto execCtx (defaults)
	commandContext := heimdallContext.New(commandCtx)
	if err := commandContext.Unmarshal(execCtx); err != nil {
		return nil, err
	}

	// Overlay job context (overrides command values)
	// Note: json.Unmarshal merges map fields, so command tags are preserved and job tags overlay them
	if j.Context != nil {
		if err := j.Context.Unmarshal(execCtx); err != nil {
			return nil, err
		}
	}

	// Add cluster config (no overlapping values)
	clusterContext := &clusterContext{}
	if c.Context != nil {
		if err := c.Context.Unmarshal(clusterContext); err != nil {
			return nil, err
		}
	}
	execCtx.ClusterConfig = clusterContext

	// Merge cluster tags as the base, with command+job tags (already merged by json.Unmarshal) taking precedence
	execCtx.Tags = mergeMaps(clusterContext.Tags, execCtx.Tags)
	execCtx.Tags["job_id"] = j.ID

	// Load task definition template
	taskDefWrapper, err := loadTaskDefinitionTemplate(commandCtx.TaskDefinitionTemplate)
	if err != nil {
		return nil, err
	}
	execCtx.TaskDefinitionWrapper = taskDefWrapper // Store the wrapper for polling

	// Build container overrides for all containers
	if err := buildContainerOverrides(execCtx); err != nil {
		return nil, err
	}

	// Validate the resolved configuration
	if err := validateExecutionContext(execCtx); err != nil {
		return nil, err
	}

	clients, err := sharedClients()
	if err != nil {
		return nil, err
	}
	execCtx.ecsClient = clients.ecs
	execCtx.logsClient = clients.logs

	return execCtx, nil

}

// validateExecutionContext validates the final resolved configuration
func validateExecutionContext(ctx *executionContext) error {

	if ctx.TaskCount <= 0 || ctx.TaskCount > ctx.ClusterConfig.MaxTaskCount {
		return fmt.Errorf("task count (%d) needs to be greater than 0 and less than cluster max task count (%d)", ctx.TaskCount, ctx.ClusterConfig.MaxTaskCount)
	}

	if ctx.CPU <= 0 || ctx.CPU > ctx.ClusterConfig.MaxCPU {
		return fmt.Errorf("cpu (%d) needs to be greater than 0 and less than or equal to cluster max cpu (%d)", ctx.CPU, ctx.ClusterConfig.MaxCPU)
	}

	if ctx.Memory <= 0 || ctx.Memory > ctx.ClusterConfig.MaxMemory {
		return fmt.Errorf("memory (%d) needs to be greater than 0 and less than or equal to cluster max memory (%d)", ctx.Memory, ctx.ClusterConfig.MaxMemory)
	}

	// Task definition selection business logic.
	if ctx.UseLatestRevision && ctx.TaskRevision != nil {
		return fmt.Errorf("use_latest_revision and task_revision cannot both be set")
	}

	return nil

}

// buildContainerOverrides processes container overrides and builds the final overrides for all containers
func buildContainerOverrides(execCtx *executionContext) error {

	// Create a map of container names
	existingContainers := make(map[string]bool)
	for _, container := range execCtx.TaskDefinitionWrapper.TaskDefinition.ContainerDefinitions {
		existingContainers[aws.ToString(container.Name)] = true
	}

	// Create a map of execution context overrides
	containerOverridesMap := make(map[string]types.ContainerOverride)
	for _, containerOverride := range execCtx.ContainerOverrides {
		// Validate that the container name exists
		if !existingContainers[aws.ToString(containerOverride.Name)] {
			return fmt.Errorf("container override '%s' not found in task definition template", aws.ToString(containerOverride.Name))
		}
		containerOverridesMap[aws.ToString(containerOverride.Name)] = containerOverride
	}

	// Build container overrides for all containers in the task definition
	var containerOverrides []types.ContainerOverride
	for _, container := range execCtx.TaskDefinitionWrapper.TaskDefinition.ContainerDefinitions {
		containerName := aws.ToString(container.Name)

		// Use existing override if it exists, otherwise create a blank one
		if override, exists := containerOverridesMap[containerName]; exists {
			containerOverrides = append(containerOverrides, override)
		} else {
			containerOverrides = append(containerOverrides, types.ContainerOverride{
				Name: aws.String(containerName),
			})
		}
	}

	execCtx.ContainerOverrides = containerOverrides

	return nil

}

// stopAllTasks stops all non-completed tasks with the given reason
func stopAllTasks(ctx context.Context, execCtx *executionContext, reason string) error {
	// AWS ECS has a 1024 character limit on the reason field
	if len(reason) > 1024 {
		reason = reason[:1021] + "..."
	}

	for _, t := range execCtx.tasks {
		if t.Completed {
			continue
		}
		stopInput := &ecs.StopTaskInput{
			Cluster: aws.String(execCtx.ClusterConfig.ClusterName),
			Task:    aws.String(t.ActiveARN),
			Reason:  aws.String(reason),
		}

		_, err := execCtx.ecsClient.StopTask(ctx, stopInput)
		if err != nil {
			return err
		}

		t.FailureReason = reason
	}

	return nil

}

func loadTaskDefinitionTemplate(templatePath string) (*taskDefinitionWrapper, error) {

	if templatePath == `` {
		return nil, errMissingTemplate
	}

	data, err := os.ReadFile(templatePath)
	if err != nil {
		return nil, err
	}

	var taskDef types.TaskDefinition
	if err := json.Unmarshal(data, &taskDef); err != nil {
		return nil, err
	}

	return newTaskDefinitionWrapper(&taskDef), nil

}

// runTask runs a single task and returns the task ARN
func runTask(ctx context.Context, execCtx *executionContext, startedBy string, taskNum, attempt int) (string, error) {

	// Create a copy of the overrides and add TASK_NAME and TASK_NUM env variables
	finalOverrides := append([]types.ContainerOverride{}, execCtx.ContainerOverrides...)

	for i := range finalOverrides {
		finalOverrides[i].Environment = append(finalOverrides[i].Environment,
			types.KeyValuePair{
				Name:  aws.String("TASK_NAME"),
				Value: aws.String(startedBy),
			},
			types.KeyValuePair{
				Name:  aws.String("TASK_NUM"),
				Value: aws.String(fmt.Sprintf("%d", taskNum)),
			},
		)
	}

	// build run task input
	runTaskInput := &ecs.RunTaskInput{
		Cluster:        aws.String(execCtx.ClusterConfig.ClusterName),
		TaskDefinition: execCtx.taskDefARN,
		LaunchType:     types.LaunchType(execCtx.ClusterConfig.LaunchType),
		Count:          aws.Int32(1),
		StartedBy:      aws.String(startedBy),
		Overrides: &types.TaskOverride{
			ContainerOverrides: finalOverrides,
		},
		NetworkConfiguration: &types.NetworkConfiguration{
			AwsvpcConfiguration: &types.AwsVpcConfiguration{
				Subnets:        execCtx.ClusterConfig.VPCConfig.Subnets,
				SecurityGroups: execCtx.ClusterConfig.VPCConfig.SecurityGroups,
				AssignPublicIp: assignPublicIp(execCtx.ClusterConfig.VPCConfig.AssignPublicIp),
			},
		},
		Tags: toECSTags(execCtx.Tags),
		// one token per task and attempt, so a retried RunTask call returns the task it already started
		ClientToken: aws.String(fmt.Sprintf("%s-%d", startedBy, attempt)),
	}

	var runTaskOutput *ecs.RunTaskOutput
	err := retryWithBackoff(ctx, defaultThrottleMaxRetries, func() error {
		var runErr error
		runTaskOutput, runErr = execCtx.ecsClient.RunTask(ctx, runTaskInput)
		return runErr
	})
	if err != nil {
		return ``, err
	}

	taskARN := aws.ToString(runTaskOutput.Tasks[0].TaskArn)

	return taskARN, nil

}

// describedTaskCountMatches reports whether DescribeTasks returned every active ARN.
// A short response omits a task that can still be PENDING or PROVISIONING.
func describedTaskCountMatches(active, described int) bool {
	return described == active
}

// tasks are successful if all essential containers exit with a zero exit code
func isTaskSuccessful(task types.Task, execCtx *executionContext) bool {
	// Check all containers in the running task
	for _, container := range task.Containers {
		containerName := aws.ToString(container.Name)

		if execCtx.TaskDefinitionWrapper.EssentialContainers[containerName] {
			if container.ExitCode == nil || *container.ExitCode != 0 {
				return false
			}
		}
	}

	return true

}

// We pull logs from cloudwatch for all containers in a single task that represents the job outcome
func (execCtx *executionContext) retrieveLogs(ctx context.Context) error {

	var selectedTask *taskTracker
	var writer *os.File

	// Select appropriate task based on execution context failure reason
	switch execCtx.failureReason {
	case Timeout:
		// Select first incomplete task for timeout scenarios
		for _, tracker := range execCtx.tasks {
			if !tracker.Completed {
				selectedTask = tracker
				break
			}
		}
		writer = execCtx.runtime.Stderr

	case Error:
		// Select task that hit max retries (3 retries)
		for _, tracker := range execCtx.tasks {
			if tracker.Retries >= execCtx.MaxFailCount {
				selectedTask = tracker
				break
			}
		}
		writer = execCtx.runtime.Stderr

	default:
		// No failure reason - select any completed task for success case
		for _, tracker := range execCtx.tasks {
			if tracker.Completed {
				selectedTask = tracker
				break
			}
		}
		writer = execCtx.runtime.Stdout
	}

	if selectedTask == nil {
		return errNoTasksAvailable
	}

	// Extract task ID from ARN
	arnParts := strings.Split(selectedTask.ActiveARN, "/")
	if len(arnParts) < 2 {
		return nil
	}
	taskID := arnParts[len(arnParts)-1]

	// Process each container log configuration
	for _, logInfo := range execCtx.TaskDefinitionWrapper.LogGroups {
		// Case statement for different log drivers
		switch logInfo.logDriver {
		case types.LogDriverAwslogs:
			logGroup := logInfo.options["awslogs-group"]
			logStream := fmt.Sprintf("%s/%s/%s", logInfo.options["awslogs-stream-prefix"], logInfo.containerName, taskID)
			if err := heimdallAws.PullLogs(ctx, execCtx.logsClient, writer, logGroup, logStream, maxLogChunkSize, maxLogMemoryBytes); err != nil {
				return err
			}
		default:
			// Unsupported log driver - do nothing
			execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Unsupported log driver for log retrieval: %s\n", logInfo.logDriver))
		}
	}

	return nil

}
func (e *commandContext) Cleanup(ctx context.Context, jobID string, c *cluster.Cluster) error {

	defer telemetryCommandContextCleanup.Latency(time.Now())

	// Resolve cluster context to get cluster name
	clusterContext := &clusterContext{}
	if err := c.Context.Unmarshal(clusterContext); err != nil {
		telemetryCommandContextCleanup.Error("unmarshal_cluster_context")
		return err
	}

	clients, err := sharedClients()
	if err != nil {
		telemetryCommandContextCleanup.Error("load_aws_config")
		return err
	}

	if err := stopJobTasks(ctx, clients.ecs, clusterContext.ClusterName, jobID, clusterContext.MaxTaskCount); err != nil {
		return err
	}

	telemetryCommandContextCleanup.Success()

	return nil

}

// stopJobTasks stops every task the job started. It tries every task even when one fails, then
// returns all the failures, so the janitor retries the cleanup instead of ending a job whose tasks
// may still run. StopTask is safe to call on a task that is already stopping or stopped.
func stopJobTasks(ctx context.Context, client *ecs.Client, clusterName, jobID string, maxTaskCount int) error {

	taskARNs := make([]string, 0)
	for taskNum := 0; taskNum < maxTaskCount; taskNum++ {
		listTasksOutput, err := client.ListTasks(ctx, &ecs.ListTasksInput{
			Cluster:   aws.String(clusterName),
			StartedBy: aws.String(fmt.Sprintf("%s%s-%d", startedByPrefix, jobID, taskNum)),
		})
		if err != nil {
			telemetryCommandContextCleanup.Error("list_tasks")
			return err
		}
		taskARNs = append(taskARNs, listTasksOutput.TaskArns...)

		time.Sleep(100 * time.Millisecond) // prevent API throttling
	}

	if len(taskARNs) == 0 {
		return nil
	}

	var failed []error
	for _, taskARN := range taskARNs {
		if _, err := client.StopTask(ctx, &ecs.StopTaskInput{
			Cluster: aws.String(clusterName),
			Task:    aws.String(taskARN),
			Reason:  aws.String(errJobTerminated),
		}); err != nil {
			err = errors.Wrapf(err, "failed to stop task %s", taskARN)
			telemetryCommandContextCleanup.Error("stop_task")
			failed = append(failed, err)
		}

		time.Sleep(100 * time.Millisecond) // prevent API throttling
	}

	return stderrors.Join(failed...)

}

// retryWithBackoff retries op on throttling errors using exponential backoff with jitter.
func retryWithBackoff(ctx context.Context, maxRetries int, op func() error) error {
	var err error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		err = op()
		if err == nil {
			return nil
		}
		if !isThrottlingError(err) || attempt == maxRetries {
			return err
		}
		delay := min(time.Duration(math.Pow(2, float64(attempt)))*throttleBackoffBase, throttleBackoffMax)
		delay += time.Duration(rand.Int63n(int64(throttleBackoffBase)))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return err
}

// assignPublicIp converts a bool to the ECS AssignPublicIp enum value.
func assignPublicIp(enabled bool) types.AssignPublicIp {
	if enabled {
		return types.AssignPublicIpEnabled
	}
	return types.AssignPublicIpDisabled
}

// mergeMaps merges multiple string maps into one. Later maps take precedence.
func mergeMaps(maps ...map[string]string) map[string]string {
	merged := make(map[string]string)
	for _, m := range maps {
		for k, v := range m {
			merged[k] = v
		}
	}
	return merged
}

// toECSTags converts a map of string key-value pairs to ECS task tags.
func toECSTags(tags map[string]string) []types.Tag {
	result := make([]types.Tag, 0, len(tags))
	for k, v := range tags {
		result = append(result, types.Tag{Key: aws.String(k), Value: aws.String(v)})
	}
	return result
}

// isThrottlingError reports whether err is an AWS throttling error.
func isThrottlingError(err error) bool {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "ThrottlingException", "RequestThrottledException", "Throttling", "RequestLimitExceeded":
			return true
		}
	}
	return false
}

// HealthCheck implements the plugin.HealthChecker interface
func (e *commandContext) HealthCheck(ctx context.Context, c *cluster.Cluster) error {
	clusterCtx := &clusterContext{}
	if c.Context != nil {
		if err := c.Context.Unmarshal(clusterCtx); err != nil {
			return err
		}
	}

	clients, err := sharedClients()
	if err != nil {
		return err
	}

	out, err := clients.ecs.DescribeClusters(ctx, &ecs.DescribeClustersInput{
		Clusters: []string{clusterCtx.ClusterName},
	})
	if err != nil {
		return err
	}

	clusterName := clusterCtx.ClusterName
	if clusterName == "" {
		clusterName = "default"
	}

	if len(out.Clusters) == 0 {
		return fmt.Errorf("ECS cluster %q not found", clusterName)
	}

	if out.Clusters[0].Status == nil || *out.Clusters[0].Status != "ACTIVE" {
		status := "<nil>"
		if out.Clusters[0].Status != nil {
			status = *out.Clusters[0].Status
		}
		return fmt.Errorf("ECS cluster %q is not active: %s", clusterName, status)
	}

	return nil
}
