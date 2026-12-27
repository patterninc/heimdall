package sparkeks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/kubeflow/spark-operator/v2/api/v1beta2"
	sparkClientSet "github.com/kubeflow/spark-operator/v2/pkg/client/clientset/versioned"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/pkg/result"
)

const (
	jobCheckInterval          = 5 * time.Second
	jobTimeout                = 5 * time.Hour
	statusReportInterval      = 30 * time.Second
	defaultNamespace          = "default"
	applicationPrefix         = "spark-sql-job"
	sparkApplicationIDOutput  = "spark_application_id"
	awsRegionEnvVar           = "AWS_REGION"
	s3Prefix                  = "s3://"
	s3aPrefix                 = "s3a://"
	stdoutLogSuffix           = "stdout.log"
	stderrLogSuffix           = "stderr.log"
	defaultSparkAppAPIVersion = "sparkoperator.k8s.io/v1beta2"
	defaultSparkAppKind       = "SparkApplication"

	defaultApplicationType = v1beta2.SparkApplicationTypePython

	queriesPath = "queries"
	resultsPath = "results"
	logsPath    = "logs"

	queryFileName     = "query.sql"
	avroFileExtension = "avro"

	// Spark configuration related constants
	sparkEventLogDirProperty              = "spark.eventLog.dir"
	sparkAppNameProperty                  = "spark.app.name"
	sparkKubernetesSubmitInDriverProperty = "spark.kubernetes.submitInDriver"
	sparkDriverCoresKey                   = "spark.driver.cores"
	sparkDriverMemoryKey                  = "spark.driver.memory"
	sparkExecutorInstancesKey             = "spark.executor.instances"
	sparkExecutorCoresKey                 = "spark.executor.cores"
	sparkExecutorMemoryKey                = "spark.executor.memory"
	sparkAppLabelSelectorFormat           = "sparkoperator.k8s.io/app-name"
	sparkSqlExtensions                    = "spark.sql.extensions"

	unknownErrorMsg             = "Unknown error"
	sparkJobSubmissionFailedMsg = "spark job submission failed"
	sparkAppUnknownStateMsg     = "spark app entered unknown state"

	// driverPodNotFoundMsg is the errorMessage the Spark operator records when it
	// cannot find the driver pod, which may have been garbage-collected already.
	driverPodNotFoundMsg = "driver pod not found"
	// sparkDriverContainerName is the container name Spark gives the driver.
	sparkDriverContainerName = "spark-kubernetes-driver"
	sparkRoleLabel           = "spark-role"
	sparkRoleDriver          = "driver"
	// driverPodRecheckAttempts bounds how often the CR/pods are re-read before giving up.
	driverPodRecheckAttempts = 3
)

var (
	rxS3          = regexp.MustCompile(`^s3://([^/]+)/(.*)$`)
	runtimeStates = []v1beta2.ApplicationStateType{
		v1beta2.ApplicationStateCompleted,
		v1beta2.ApplicationStateFailed,
		v1beta2.ApplicationStateFailedSubmission,
		v1beta2.ApplicationStateUnknown,
	}
)

var (
	ErrJobCanceled          = fmt.Errorf("job was canceled before completion")
	ErrJobSubmission        = fmt.Errorf("failed to submit Spark application to Kubernetes cluster")
	ErrKubeConfig           = fmt.Errorf("failed to configure Kubernetes client: ensure EKS cluster access is properly configured")
	ErrApplicationSpec      = fmt.Errorf("failed to load or parse SparkApplication template")
	ErrSparkApplicationFile = fmt.Errorf("failed to read SparkApplication application template file: check file path and permissions")
	ErrMissingEntryPoint    = fmt.Errorf("entry_point is required for .jar wrapper_uri: set parameters.entry_point to the fully-qualified main class")
)

type commandContext struct {
	JobsURI       string            `yaml:"jobs_uri,omitempty" json:"jobs_uri,omitempty"`
	WrapperURI    string            `yaml:"wrapper_uri,omitempty" json:"wrapper_uri,omitempty"`
	Image         string            `yaml:"image,omitempty" json:"image,omitempty"`
	EventLogURI   string            `yaml:"event_log_uri,omitempty" json:"event_log_uri,omitempty"`
	Properties    map[string]string `yaml:"properties,omitempty" json:"properties,omitempty"`
	KubeNamespace string            `yaml:"kube_namespace,omitempty" json:"kube_namespace,omitempty"`
}

type jobParameters struct {
	Properties      map[string]string `yaml:"properties,omitempty" json:"properties,omitempty"`
	EntryPoint      string            `yaml:"entry_point,omitempty" json:"entry_point,omitempty"`
	ApplicationType string            `yaml:"application_type,omitempty" json:"application_type,omitempty"`
	ScriptURI       string            `yaml:"script_uri,omitempty" json:"script_uri,omitempty"`
}

type jobContext struct {
	Query        string         `yaml:"query,omitempty" json:"query,omitempty"`
	Arguments    []string       `yaml:"arguments,omitempty" json:"arguments,omitempty"`
	Parameters   *jobParameters `yaml:"parameters,omitempty" json:"parameters,omitempty"`
	ReturnResult bool           `yaml:"return_result,omitempty" json:"return_result,omitempty"`
}

type clusterContext struct {
	RoleARN                    *string           `yaml:"role_arn,omitempty" json:"role_arn,omitempty"`
	Properties                 map[string]string `yaml:"properties,omitempty" json:"properties,omitempty"`
	Image                      *string           `yaml:"image,omitempty" json:"image,omitempty"`
	Region                     *string           `yaml:"region,omitempty" json:"region,omitempty"`
	KubernetesClusterName      *string           `yaml:"cluster_name,omitempty" json:"cluster_name,omitempty"`
	SparkApplicationFile       string            `yaml:"spark_application_file,omitempty" json:"spark_application_file,omitempty"`
	RequiredSparkSQLExtensions string            `yaml:"required_spark_sql_extensions,omitempty" json:"required_spark_sql_extensions,omitempty"`
}

// executionContext holds the final resolved configuration and clients for a job execution.
type executionContext struct {
	runtime        *plugin.Runtime
	job            *job.Job
	cluster        *cluster.Cluster
	commandContext *commandContext
	jobContext     *jobContext
	clusterContext *clusterContext

	sparkClient *sparkClientSet.Clientset
	kubeClient  *kubernetes.Clientset

	awsConfig aws.Config

	appName      string
	queryURI     string
	resultURI    string
	s3aQueryURI  string
	s3aResultURI string
	logURI       string
	sparkApp     *v1beta2.SparkApplication
	submittedApp *v1beta2.SparkApplication
}

// Plugin registers this plugin as command.sparkeks.
var Plugin = plugin.CommandPlugin(`sparkeks`, newCommandContext)

// newCommandContext returns the plugin with its defaults; heimdall applies the command's `context:` on top.
func newCommandContext() *commandContext {
	return &commandContext{
		KubeNamespace: defaultNamespace,
	}
}

// Execute implements the plugin.Handler interface for Spark EKS job submission and execution.
func (s *commandContext) Execute(ctx context.Context, r *plugin.Runtime, j *job.Job, c *cluster.Cluster) error {

	// 1. Build execution context, create URIs, and upload query
	execCtx, err := buildExecutionContextAndURI(ctx, r, j, c, s)
	if err != nil {
		return fmt.Errorf("failed to build execution context: %w", err)
	}

	// 2. Submit the Spark Application to the cluster
	if err := execCtx.submitSparkApp(ctx); err != nil {
		return err
	}

	// 3. Monitor the job until completion and collect logs
	monitorErr := execCtx.monitorJobAndCollectLogs(ctx)

	// 4. Cleanup any resources that are still pending
	if err := execCtx.cleanupSparkApp(ctx); err != nil {
		// Log cleanup error but don't override the main monitoring error
		execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Warning: failed to cleanup application %s: %v\n", execCtx.submittedApp.Name, err))
	}

	// If monitoring failed, return that error after attempting cleanup
	if monitorErr != nil {
		return fmt.Errorf("failed to monitor Spark job: %w", monitorErr)
	}

	// 5. Get and store results if required
	if err := execCtx.getAndStoreResults(ctx); err != nil {
		return err
	}

	return nil
}

// Resume implements the plugin.Resumer interface. Execute attaches to the job's SparkApplication if it still exists;
// if it is gone, Execute submits a new one and the Spark job runs again.
func (s *commandContext) Resume(ctx context.Context, r *plugin.Runtime, j *job.Job, c *cluster.Cluster) error {
	return s.Execute(ctx, r, j, c)
}

// HealthCheck implements the plugin.HealthChecker interface
func (s *commandContext) HealthCheck(ctx context.Context, c *cluster.Cluster) error {
	clusterCtx := &clusterContext{}
	if c.Context != nil {
		if err := c.Context.Unmarshal(clusterCtx); err != nil {
			return err
		}
	}

	if clusterCtx.KubernetesClusterName == nil {
		return nil
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}

	eksOptions := []func(*eks.Options){}
	if clusterCtx.RoleARN != nil {
		stsSvc := sts.NewFromConfig(awsCfg)
		out, err := stsSvc.AssumeRole(ctx, &sts.AssumeRoleInput{
			RoleArn:         clusterCtx.RoleARN,
			RoleSessionName: aws.String("heimdall-health"),
		})
		if err != nil {
			return err
		}
		eksOptions = append(eksOptions, func(o *eks.Options) {
			o.Credentials = credentials.NewStaticCredentialsProvider(
				*out.Credentials.AccessKeyId,
				*out.Credentials.SecretAccessKey,
				*out.Credentials.SessionToken,
			)
		})
	}

	if clusterCtx.Region != nil {
		eksOptions = append(eksOptions, func(o *eks.Options) {
			o.Region = *clusterCtx.Region
		})
	}

	eksClient := eks.NewFromConfig(awsCfg, eksOptions...)
	out, err := eksClient.DescribeCluster(ctx, &eks.DescribeClusterInput{
		Name: clusterCtx.KubernetesClusterName,
	})
	if err != nil {
		return err
	}

	if out.Cluster == nil || string(out.Cluster.Status) != "ACTIVE" {
		status := "<nil>"
		if out.Cluster != nil {
			status = string(out.Cluster.Status)
		}
		return fmt.Errorf("EKS cluster %q is not active: %s", *clusterCtx.KubernetesClusterName, status)
	}

	return nil
}

func (s *commandContext) Cleanup(ctx context.Context, jobID string, c *cluster.Cluster) error {

	// get app name and namespace from job id and command context
	appName := fmt.Sprintf("%s-%s", applicationPrefix, jobID)
	namespace := s.KubeNamespace
	if namespace == "" {
		namespace = defaultNamespace
	}

	// Parse cluster context (region/role arn, etc).
	clusterContext := &clusterContext{}
	if c != nil && c.Context != nil {
		if err := c.Context.Unmarshal(clusterContext); err != nil {
			return fmt.Errorf("failed to unmarshal cluster context: %w", err)
		}
	}

	// build execution context
	execCtx := &executionContext{
		job:            &job.Job{},
		cluster:        c,
		commandContext: s,
		clusterContext: clusterContext,
		appName:        appName,
	}
	execCtx.job.ID = jobID

	// create spark clients
	if err := createSparkClients(ctx, execCtx); err != nil {
		return err
	}

	// delete spark application
	if err := deleteSparkApplication(ctx, execCtx.sparkClient, namespace, appName); err != nil {
		return fmt.Errorf("failed to cleanup SparkApplication %s/%s: %w", namespace, appName, err)
	}

	return nil
}

func deleteSparkApplication(ctx context.Context, sparkClient *sparkClientSet.Clientset, namespace, name string) error {
	sparkApps := sparkClient.SparkoperatorV1beta2().SparkApplications(namespace)
	_, err := sparkApps.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}

	if err := sparkApps.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}

	return nil
}

// buildExecutionContextAndURI prepares the context, merges configurations, and uploads the query.
func buildExecutionContextAndURI(ctx context.Context, r *plugin.Runtime, j *job.Job, c *cluster.Cluster, s *commandContext) (*executionContext, error) {
	execCtx := &executionContext{
		runtime:        r,
		job:            j,
		cluster:        c,
		commandContext: s,
	}

	// Parse job context
	jobContext := &jobContext{}
	if j.Context != nil {
		if err := j.Context.Unmarshal(jobContext); err != nil {
			return nil, fmt.Errorf("failed to unmarshal job context: %w", err)
		}
	}
	execCtx.jobContext = jobContext

	// Parse cluster context
	clusterContext := &clusterContext{}
	if c.Context != nil {
		if err := c.Context.Unmarshal(clusterContext); err != nil {
			return nil, fmt.Errorf("failed to unmarshal cluster context: %w", err)
		}
	}
	execCtx.clusterContext = clusterContext

	// Initialize and merge properties from command -> job
	if execCtx.jobContext.Parameters == nil {
		execCtx.jobContext.Parameters = &jobParameters{
			Properties: make(map[string]string),
		}
	}
	if execCtx.jobContext.Parameters.Properties == nil {
		execCtx.jobContext.Parameters.Properties = make(map[string]string)
	}
	for k, v := range s.Properties {
		if _, found := execCtx.jobContext.Parameters.Properties[k]; !found {
			execCtx.jobContext.Parameters.Properties[k] = v
		}
	}
	if execCtx.clusterContext.Properties == nil {
		execCtx.clusterContext.Properties = make(map[string]string)
	}

	// Load AWS config once and store in execCtx
	awsConfig, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w", err)
	}
	execCtx.awsConfig = awsConfig

	// Set URIs and App Name
	execCtx.appName = fmt.Sprintf("%s-%s", applicationPrefix, j.ID)
	execCtx.resultURI = fmt.Sprintf("%s/%s/%s", s.JobsURI, j.ID, resultsPath)
	execCtx.s3aResultURI = updateS3ToS3aURI(execCtx.resultURI)
	execCtx.logURI = fmt.Sprintf("%s/%s/%s", s.JobsURI, j.ID, logsPath)

	if assignQueryURI(execCtx, s.JobsURI, j.ID) {
		if err := uploadFileToS3(ctx, execCtx.awsConfig, execCtx.queryURI, execCtx.jobContext.Query); err != nil {
			return nil, fmt.Errorf("failed to upload query to S3: %w", err)
		}
	}

	// create empty log s3 directory to avoid spark event log dir errors
	if err := uploadFileToS3(ctx, execCtx.awsConfig, fmt.Sprintf("%s/.keepdir", execCtx.logURI), ""); err != nil {
		return nil, fmt.Errorf("failed to create log directory in S3: %w", err)
	}

	return execCtx, nil
}

// assignQueryURI sets queryURI from parameters.script_uri, or the uploaded query.sql path.
// Returns true when the caller should upload query.sql.
func assignQueryURI(execCtx *executionContext, jobsURI, jobID string) bool {
	if execCtx.jobContext != nil && execCtx.jobContext.Parameters != nil {
		if script := strings.TrimSpace(execCtx.jobContext.Parameters.ScriptURI); script != "" {
			execCtx.queryURI = script
			execCtx.s3aQueryURI = updateS3ToS3aURI(script)
			return false
		}
	}
	execCtx.queryURI = fmt.Sprintf("%s/%s/%s/%s", jobsURI, jobID, queriesPath, queryFileName)
	execCtx.s3aQueryURI = updateS3ToS3aURI(execCtx.queryURI)
	return true
}

// submitSparkApp creates clients, generates the spec, and submits it to Kubernetes.
func (e *executionContext) submitSparkApp(ctx context.Context) error {
	// Create Kubernetes and Spark Operator clients
	if err := createSparkClients(ctx, e); err != nil {
		return fmt.Errorf("failed to create Spark Operator client: %w", err)
	}

	// Generate Spark application spec from template and context
	if err := generateSparkApp(e); err != nil {
		return fmt.Errorf("failed to generate Spark application: %w", err)
	}

	// Record the payload for debugging
	sparkAppJSON, err := json.MarshalIndent(e.sparkApp, ``, `  `)
	if err != nil {
		return err
	}
	e.runtime.Stdout.WriteString(string(sparkAppJSON) + "\n\n")

	// Log Spark submit parameters if available
	if sparkSubmitParams := getSparkSubmitParameters(e.jobContext); sparkSubmitParams != nil {
		e.runtime.Stdout.WriteString(fmt.Sprintf("Spark Submit Parameters: %s\n", *sparkSubmitParams))
	}

	// Attach to the application an earlier agent submitted for this job, or submit it
	sparkApps := e.sparkClient.SparkoperatorV1beta2().SparkApplications(e.sparkApp.Namespace)
	submittedApp, err := sparkApps.Get(ctx, e.sparkApp.Name, metav1.GetOptions{})
	if err == nil {
		e.submittedApp = submittedApp
		e.runtime.Stdout.WriteString(fmt.Sprintf("Attached to existing Spark application: %s/%s\n", submittedApp.Namespace, submittedApp.Name))
		return nil
	}
	if apierrors.IsNotFound(err) {
		submittedApp, err = sparkApps.Create(ctx, e.sparkApp, metav1.CreateOptions{})
	}
	if err != nil {
		e.runtime.Stderr.WriteString(fmt.Sprintf("Failed to submit Spark application: %v\n", err))
		return ErrJobSubmission
	}
	e.submittedApp = submittedApp

	e.runtime.Stdout.WriteString(fmt.Sprintf("Successfully submitted Spark application: %s/%s\n", submittedApp.Namespace, submittedApp.Name))
	return nil
}

// cleanupSparkApp removes the SparkApplication from the cluster if it still exists.
func (e *executionContext) cleanupSparkApp(ctx context.Context) error {
	if e.submittedApp == nil {
		return nil
	}

	return deleteSparkApplication(ctx, e.sparkClient, e.submittedApp.Namespace, e.submittedApp.Name)
}

// getAndStoreResults fetches the job output from S3 and stores it.
func (e *executionContext) getAndStoreResults(ctx context.Context) error {
	if !e.jobContext.ReturnResult {
		return nil
	}

	returnResultFileURI, err := getS3FileURI(ctx, e.awsConfig, e.resultURI, avroFileExtension)
	if err != nil {
		e.runtime.Stdout.WriteString(fmt.Sprintf("failed to find .avro file in results directory %s: %s", e.resultURI, err))
		return fmt.Errorf("failed to find .avro file in results directory %s: %w", e.resultURI, err)
	}

	if e.job.Result, err = result.FromAvro(returnResultFileURI); err != nil {
		return fmt.Errorf("failed to fetch results from S3: %w", err)
	}

	return nil
}

// uploadFileToS3 uploads content to S3.
func uploadFileToS3(ctx context.Context, awsConfig aws.Config, fileURI, content string) error {
	s3Parts := rxS3.FindAllStringSubmatch(fileURI, -1)
	if len(s3Parts) == 0 || len(s3Parts[0]) < 3 {
		return fmt.Errorf("unexpected S3 URI format: %s", fileURI)
	}
	bucket, key := s3Parts[0][1], s3Parts[0][2]

	svc := s3.NewFromConfig(awsConfig, func(o *s3.Options) {
		o.UsePathStyle = true
	})

	_, err := transfermanager.New(svc).UploadObject(ctx, &transfermanager.UploadObjectInput{
		Bucket: &bucket,
		Key:    &key,
		Body:   strings.NewReader(content),
	})

	return err
}

// updateS3ToS3aURI replaces s3:// with s3a:// for Hadoop FS compliance.
func updateS3ToS3aURI(uri string) string {
	return strings.ReplaceAll(uri, s3Prefix, s3aPrefix)
}

// getS3FileURI finds a file in an S3 directory that matches the given extension.
func getS3FileURI(ctx context.Context, awsConfig aws.Config, directoryURI, matchingExtension string) (string, error) {
	s3Parts := rxS3.FindAllStringSubmatch(directoryURI, -1)
	if len(s3Parts) == 0 || len(s3Parts[0]) < 3 {
		return "", fmt.Errorf("invalid S3 URI format: %s", directoryURI)
	}
	bucket, prefix := s3Parts[0][1], s3Parts[0][2]

	svc := s3.NewFromConfig(awsConfig, func(o *s3.Options) {
		o.UsePathStyle = true
	})

	result, err := svc.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(prefix),
	})
	if err != nil {
		return "", fmt.Errorf("failed to list S3 objects: %w", err)
	}

	for _, obj := range result.Contents {
		if strings.Contains(*obj.Key, matchingExtension) {
			return fmt.Sprintf("s3://%s/%s", bucket, *obj.Key), nil
		}
	}

	return "", fmt.Errorf("no file found with extension '%s' in directory: %s", matchingExtension, directoryURI)
}

// printState logs the current job status.
func printState(writer io.Writer, state v1beta2.ApplicationStateType) {
	fmt.Fprintf(writer, "%v - job is still running. latest status: %v\n", time.Now(), state)
}

// getSparkSubmitParameters returns Spark submit parameters as a string.
func getSparkSubmitParameters(context *jobContext) *string {
	if context.Parameters == nil || len(context.Parameters.Properties) == 0 {
		return nil
	}
	conf := make([]string, 0, len(context.Parameters.Properties))
	for k, v := range context.Parameters.Properties {
		conf = append(conf, fmt.Sprintf("--conf %s=%s", k, v))
	}
	result := strings.Join(conf, ` `)
	return &result
}

// getSparkApplicationPods returns the list of pods associated with a Spark application.
func getSparkApplicationPods(ctx context.Context, kubeClient *kubernetes.Clientset, appName, namespace string) ([]corev1.Pod, error) {
	labelSelector := fmt.Sprintf("%s=%s", sparkAppLabelSelectorFormat, appName)
	podList, err := kubeClient.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		return nil, fmt.Errorf("failed to list pods for Spark application %s: %w", appName, err)
	}
	return podList.Items, nil
}

// isPodInValidPhase returns true if the pod is in a running, succeeded, or failed phase.
func isPodInValidPhase(pod corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodRunning ||
		pod.Status.Phase == corev1.PodSucceeded ||
		pod.Status.Phase == corev1.PodFailed
}

// writeDriverLogsToStderr writes the complete driver log content to stderr if it's from a driver pod
func writeDriverLogsToStderr(execCtx *executionContext, pod corev1.Pod, logContent string) {
	// Check if this is a driver pod by looking for "driver" in the pod name
	if !strings.Contains(pod.Name, "driver") {
		return
	}

	logContent = strings.TrimSpace(logContent)
	if logContent == "" {
		return
	}

	execCtx.runtime.Stderr.WriteString(fmt.Sprintf("\n=== Driver stdout logs from pod %s ===\n", pod.Name))
	execCtx.runtime.Stderr.WriteString(logContent)
	execCtx.runtime.Stderr.WriteString("\n=== End of driver logs ===\n\n")
}

// getAndUploadPodContainerLogs fetches logs from a specific container in a pod and uploads them to S3.
func getAndUploadPodContainerLogs(ctx context.Context, execCtx *executionContext, pod corev1.Pod, container corev1.Container, previous bool, logType string, writeToStderr bool) {
	logOptions := &corev1.PodLogOptions{Container: container.Name, Previous: previous}
	req := execCtx.kubeClient.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, logOptions)
	logs, err := req.Stream(ctx)
	if err != nil {
		return
	}
	defer logs.Close()

	shouldWriteToStderr := writeToStderr && !previous && logType == stdoutLogSuffix

	if shouldWriteToStderr {
		var buf bytes.Buffer
		if _, err := io.Copy(&buf, logs); err != nil {
			return
		}

		logURI := fmt.Sprintf("%s/%s-%s", execCtx.logURI, pod.Name, logType)
		logContent := buf.String()
		if logContent != "" {
			writeDriverLogsToStderr(execCtx, pod, logContent)
			if err := uploadFileToS3(ctx, execCtx.awsConfig, logURI, logContent); err != nil {
				execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Pod %s, container %s: %s upload error: %v\n", pod.Name, container.Name, logType, err))
			}
		}
	}
}

// getSparkApplicationPodLogs fetches logs from pods and uploads them to S3.
func getSparkApplicationPodLogs(ctx context.Context, execCtx *executionContext, pods []corev1.Pod, writeToStderr bool) error {
	for _, pod := range pods {
		if !isPodInValidPhase(pod) {
			continue
		}
		for _, container := range pod.Spec.Containers {
			// Get current logs and upload
			getAndUploadPodContainerLogs(ctx, execCtx, pod, container, false, stdoutLogSuffix, writeToStderr)
			// Get logs from previous (failed) runs and upload
			getAndUploadPodContainerLogs(ctx, execCtx, pod, container, true, stderrLogSuffix, false)
		}
	}
	return nil
}

// createSparkClients creates Kubernetes and Spark clients for the EKS cluster.
func createSparkClients(ctx context.Context, execCtx *executionContext) error {
	kubeconfigPath, err := updateKubeConfig(ctx, execCtx)
	if err != nil {
		return fmt.Errorf("failed to update kubeconfig: %w", err)
	}
	defer os.Remove(kubeconfigPath) // Clean up the temporary kubeconfig file

	// Build configuration from the newly created kubeconfig file.
	clientConfig, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return fmt.Errorf("failed to build config from kubeconfig file: %w", err)
	}

	// Create Spark Operator client
	sparkClient, err := sparkClientSet.NewForConfig(clientConfig)
	if err != nil {
		if execCtx.runtime != nil && execCtx.runtime.Stderr != nil {
			execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Failed to create Spark Operator client: %v\n", err))
		}
		return ErrKubeConfig
	}
	execCtx.sparkClient = sparkClient

	// Create Kubernetes client
	kubeClient, err := kubernetes.NewForConfig(clientConfig)
	if err != nil {
		if execCtx.runtime != nil && execCtx.runtime.Stderr != nil {
			execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Failed to create Kubernetes client: %v\n", err))
		}
		return ErrKubeConfig
	}
	execCtx.kubeClient = kubeClient

	if execCtx.runtime != nil && execCtx.runtime.Stdout != nil {
		clusterName := ""
		if execCtx.clusterContext.KubernetesClusterName != nil {
			clusterName = *execCtx.clusterContext.KubernetesClusterName
		}
		execCtx.runtime.Stdout.WriteString(fmt.Sprintf("Successfully created Spark Operator and Kubernetes clients for cluster: %s\n", clusterName))
	}
	return nil
}

func updateKubeConfig(ctx context.Context, execCtx *executionContext) (string, error) {
	region := os.Getenv(awsRegionEnvVar)
	if execCtx.clusterContext.Region != nil {
		region = *execCtx.clusterContext.Region
	}
	roleArn := ""
	if execCtx.clusterContext.RoleARN != nil {
		roleArn = *execCtx.clusterContext.RoleARN
	}

	// Create a temporary file for the kubeconfig
	baseDir := ""
	if execCtx.runtime != nil {
		baseDir = execCtx.runtime.WorkingDirectory
	}
	tmpfile, err := os.CreateTemp(baseDir, "kubeconfig-")
	if err != nil {
		return "", fmt.Errorf("failed to create temp file for kubeconfig: %w", err)
	}
	kubeconfigPath := tmpfile.Name()
	tmpfile.Close() // Close the file so `aws` can write to it

	clusterName := ""
	if execCtx.clusterContext.KubernetesClusterName != nil {
		clusterName = *execCtx.clusterContext.KubernetesClusterName
	}

	args := []string{
		"eks", "update-kubeconfig",
		"--region", region,
		"--name", clusterName,
		"--kubeconfig", kubeconfigPath,
	}
	if roleArn != "" {
		// Include role-arn so the kubeconfig will exec get-token with that role later
		args = append(args, "--role-arn", roleArn)
	}

	cmd := exec.CommandContext(ctx, "aws", args...)
	// If a role ARN is provided, assume it first and run the command with those temp creds.
	// This is required because update-kubeconfig uses current creds for DescribeCluster.
	if roleArn != "" {
		awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
		if err != nil {
			os.Remove(kubeconfigPath)
			return "", fmt.Errorf("load AWS config for STS assume-role: %w", err)
		}
		stsClient := sts.NewFromConfig(awsCfg)
		in := &sts.AssumeRoleInput{
			RoleArn:         aws.String(roleArn),
			RoleSessionName: aws.String(execCtx.job.ID),
		}
		out, err := stsClient.AssumeRole(ctx, in)
		if err != nil {
			os.Remove(kubeconfigPath)
			return "", fmt.Errorf("sts:AssumeRole for %s failed: %w", roleArn, err)
		}

		env := os.Environ()
		env = append(env,
			fmt.Sprintf("AWS_ACCESS_KEY_ID=%s", aws.ToString(out.Credentials.AccessKeyId)),
			fmt.Sprintf("AWS_SECRET_ACCESS_KEY=%s", aws.ToString(out.Credentials.SecretAccessKey)),
			fmt.Sprintf("AWS_SESSION_TOKEN=%s", aws.ToString(out.Credentials.SessionToken)),
		)
		cmd.Env = env
	}
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined

	if err := cmd.Run(); err != nil {
		os.Remove(kubeconfigPath)
		return "", fmt.Errorf("failed to update kubeconfig (aws eks update-kubeconfig): %w; output: %s", err, combined.String())
	}
	return kubeconfigPath, nil
}

// imageForJob prefers a command-pinned image over the cluster default.
func imageForJob(cmd *commandContext, cluster *clusterContext) *string {
	if cmd != nil && cmd.Image != "" {
		return &cmd.Image
	}
	if cluster != nil {
		return cluster.Image
	}
	return nil
}

// applySparkOperatorConfig consolidates all Spark Operator configuration updates and overrides.
func applySparkOperatorConfig(execCtx *executionContext) error {
	sparkApp := execCtx.sparkApp
	jobContext := execCtx.jobContext
	clusterContext := execCtx.clusterContext

	// Set application name and namespace
	sparkApp.ObjectMeta.Name = execCtx.appName
	sparkApp.ObjectMeta.Namespace = execCtx.commandContext.KubeNamespace

	// Set main application file and arguments
	if execCtx.commandContext.WrapperURI != "" {
		s3aWrapperURI := updateS3ToS3aURI(execCtx.commandContext.WrapperURI)
		sparkApp.Spec.MainApplicationFile = &s3aWrapperURI
		// Type / MainClass / Arguments are set by the entrypoint strategy.
		if err := newEntrypointStrategy(execCtx).apply(&sparkApp.Spec); err != nil {
			return err
		}
	}

	if sparkApp.Spec.SparkConf == nil {
		sparkApp.Spec.SparkConf = make(map[string]string)
	}

	// Add default spark properties
	sparkApp.Spec.SparkConf[sparkAppNameProperty] = execCtx.appName

	// Set spark event log directory for spark history server
	if execCtx.commandContext.EventLogURI != "" {
		eventLogURI := updateS3ToS3aURI(execCtx.commandContext.EventLogURI)
		sparkApp.Spec.SparkConf[sparkEventLogDirProperty] = eventLogURI
	}

	if sparkSubmitParams := getSparkSubmitParameters(jobContext); sparkSubmitParams != nil {
		if _, exists := sparkApp.Spec.SparkConf[sparkKubernetesSubmitInDriverProperty]; !exists {
			sparkApp.Spec.SparkConf[sparkKubernetesSubmitInDriverProperty] = "false"
		}
	}

	if img := imageForJob(execCtx.commandContext, clusterContext); img != nil {
		sparkApp.Spec.Image = img
	}

	if clusterContext.Region != nil {
		if sparkApp.Spec.Driver.EnvVars == nil {
			sparkApp.Spec.Driver.EnvVars = make(map[string]string)
		}
		sparkApp.Spec.Driver.EnvVars[awsRegionEnvVar] = *clusterContext.Region
	}

	// Driver and Executor resources are handled by deleting from job properties after use
	// to avoid them being added to sparkConf directly.
	if driverCores := jobContext.Parameters.Properties[sparkDriverCoresKey]; driverCores != "" {
		if cores, err := strconv.ParseInt(driverCores, 10, 32); err == nil {
			cores32 := int32(cores)
			sparkApp.Spec.Driver.Cores = &cores32
		}
		delete(jobContext.Parameters.Properties, sparkDriverCoresKey)
	}
	if driverMemory := jobContext.Parameters.Properties[sparkDriverMemoryKey]; driverMemory != "" {
		sparkApp.Spec.Driver.Memory = &driverMemory
		delete(jobContext.Parameters.Properties, sparkDriverMemoryKey)
	}
	if executorInstances := jobContext.Parameters.Properties[sparkExecutorInstancesKey]; executorInstances != "" {
		if instances, err := strconv.ParseInt(executorInstances, 10, 32); err == nil {
			instances32 := int32(instances)
			sparkApp.Spec.Executor.Instances = &instances32
		}
		delete(jobContext.Parameters.Properties, sparkExecutorInstancesKey)
	}
	if executorCores := jobContext.Parameters.Properties[sparkExecutorCoresKey]; executorCores != "" {
		if cores, err := strconv.ParseInt(executorCores, 10, 32); err == nil {
			cores32 := int32(cores)
			sparkApp.Spec.Executor.Cores = &cores32
		}
		delete(jobContext.Parameters.Properties, sparkExecutorCoresKey)
	}
	if executorMemory := jobContext.Parameters.Properties[sparkExecutorMemoryKey]; executorMemory != "" {
		sparkApp.Spec.Executor.Memory = &executorMemory
		delete(jobContext.Parameters.Properties, sparkExecutorMemoryKey)
	}

	for k, v := range clusterContext.Properties {
		sparkApp.Spec.SparkConf[k] = v
	}
	for k, v := range jobContext.Parameters.Properties {
		sparkApp.Spec.SparkConf[k] = v
	}

	// Required Spark SQL extensions must win over job/cluster properties, so this
	// merge runs last: a caller can otherwise submit spark.sql.extensions="" and
	// disable all the extensions.
	if clusterContext.RequiredSparkSQLExtensions != "" {
		existingExtensions := sparkApp.Spec.SparkConf[sparkSqlExtensions]
		if existingExtensions == "" {
			sparkApp.Spec.SparkConf[sparkSqlExtensions] = clusterContext.RequiredSparkSQLExtensions
		} else {
			extensionSet := make(map[string]bool)

			for _, ext := range strings.Split(existingExtensions, ",") {
				ext = strings.TrimSpace(ext)
				if ext != "" {
					extensionSet[ext] = true
				}
			}

			for _, ext := range strings.Split(clusterContext.RequiredSparkSQLExtensions, ",") {
				ext = strings.TrimSpace(ext)
				if ext != "" {
					extensionSet[ext] = true
				}
			}

			var extensions []string
			for ext := range extensionSet {
				extensions = append(extensions, ext)
			}
			sparkApp.Spec.SparkConf[sparkSqlExtensions] = strings.Join(extensions, ",")
		}
	}

	if sparkApp.Spec.Type == "" {
		sparkApp.Spec.Type = defaultApplicationType
	}

	return nil
}

// generateSparkApp generates the Spark application from the template.
func generateSparkApp(execCtx *executionContext) error {
	// Load and parse template
	sparkApp, err := loadTemplate(execCtx)
	if err != nil {
		return err
	}
	execCtx.sparkApp = sparkApp

	// Apply all configurations and overrides from contexts
	if err := applySparkOperatorConfig(execCtx); err != nil {
		return err
	}

	return nil
}

// loadTemplate loads and parses the YAML template file.
func loadTemplate(execCtx *executionContext) (*v1beta2.SparkApplication, error) {
	sparkApplicationFile := execCtx.clusterContext.SparkApplicationFile
	if sparkApplicationFile == "" {
		sparkApp := &v1beta2.SparkApplication{
			Spec: v1beta2.SparkApplicationSpec{
				Driver:   v1beta2.DriverSpec{},
				Executor: v1beta2.ExecutorSpec{},
			},
		}
		sparkApp.APIVersion = defaultSparkAppAPIVersion
		sparkApp.Kind = defaultSparkAppKind
		return sparkApp, nil
	}

	execCtx.runtime.Stdout.WriteString(fmt.Sprintf("Loading template file: %s\n", sparkApplicationFile))
	yamlContent, err := os.ReadFile(sparkApplicationFile)
	if err != nil {
		execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Failed to read template file '%s': %v\n", sparkApplicationFile, err))
		return nil, ErrSparkApplicationFile
	}

	var sparkApp v1beta2.SparkApplication
	if err := yaml.Unmarshal(yamlContent, &sparkApp); err != nil {
		execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Failed to parse YAML template file '%s': %v\n", sparkApplicationFile, err))
		return nil, ErrApplicationSpec
	}

	if sparkApp.APIVersion == "" {
		sparkApp.APIVersion = defaultSparkAppAPIVersion
	}
	if sparkApp.Kind == "" {
		sparkApp.Kind = defaultSparkAppKind
	}

	return &sparkApp, nil
}

// monitorJobAndCollectLogs monitors the Spark job until completion and collects logs.
func (e *executionContext) monitorJobAndCollectLogs(ctx context.Context) error {
	appName, namespace := e.submittedApp.Name, e.submittedApp.Namespace
	e.runtime.Stdout.WriteString(fmt.Sprintf("Monitoring Spark application: %s\n", appName))

	monitorCtx, cancel := context.WithTimeout(ctx, jobTimeout)
	defer cancel()
	lastReport := time.Now()
	var finalSparkApp *v1beta2.SparkApplication

	for {
		if monitorCtx.Err() != nil {
			if finalSparkApp != nil {
				collectSparkApplicationLogs(ctx, e, finalSparkApp, true)
			}
			if monitorCtx.Err() == context.DeadlineExceeded {
				return fmt.Errorf("spark job timed out after %v", jobTimeout)
			}
			return monitorCtx.Err()
		}

		time.Sleep(jobCheckInterval)

		sparkApp, err := e.sparkClient.SparkoperatorV1beta2().SparkApplications(namespace).Get(monitorCtx, appName, metav1.GetOptions{})
		if err != nil {
			e.runtime.Stderr.WriteString(fmt.Sprintf("Spark application %s/%s not found or deleted externally: %v\n", namespace, appName, err))
			if finalSparkApp != nil {
				collectSparkApplicationLogs(ctx, e, finalSparkApp, true)
			}
			return fmt.Errorf("spark application %s/%s not found: %w", namespace, appName, err)
		}

		finalSparkApp = sparkApp

		if id := sparkApp.Status.SparkApplicationID; id != "" {
			e.job.SetOutput(sparkApplicationIDOutput, id)
		}
		state := sparkApp.Status.AppState.State

		if time.Since(lastReport) >= statusReportInterval || isTerminalState(state) {
			printState(e.runtime.Stdout, state)
			lastReport = time.Now()
		}

		if state == v1beta2.ApplicationStateRunning {
			collectSparkApplicationLogs(ctx, e, sparkApp, false)
			continue
		}

		switch state {
		case v1beta2.ApplicationStateCompleted:
			collectSparkApplicationLogs(ctx, e, sparkApp, false)
			e.runtime.Stdout.WriteString("Spark job completed successfully\n")
			return nil
		case v1beta2.ApplicationStateFailed:
			if isDriverPodNotFound(sparkApp) {
				if ok, why := e.resolveDriverPodNotFound(monitorCtx, sparkApp); ok {
					e.runtime.Stdout.WriteString(fmt.Sprintf("Spark operator reported %q, but the job succeeded: %s\n", driverPodNotFoundMsg, why))
					return nil
				}
				collectSparkApplicationLogs(ctx, e, sparkApp, true)
				e.runtime.Stderr.WriteString(fmt.Sprintf("Spark job outcome unknown: %s\n", driverPodNotFoundMsg))
				return fmt.Errorf("%s", driverPodNotFoundOutcomeUnknown)
			}
			collectSparkApplicationLogs(ctx, e, sparkApp, true)
			errorMessage := sparkApp.Status.AppState.ErrorMessage
			if errorMessage == "" {
				errorMessage = unknownErrorMsg
			}
			e.runtime.Stderr.WriteString(fmt.Sprintf("Spark job failed: %s\n", errorMessage))
			return fmt.Errorf("spark job failed: %s", errorMessage)
		case v1beta2.ApplicationStateFailedSubmission, v1beta2.ApplicationStateUnknown:
			collectSparkApplicationLogs(ctx, e, finalSparkApp, true)
			msg := sparkJobSubmissionFailedMsg
			if state == v1beta2.ApplicationStateUnknown {
				msg = sparkAppUnknownStateMsg
			}
			errorMessage := sparkApp.Status.AppState.ErrorMessage
			if errorMessage == "" {
				errorMessage = unknownErrorMsg
			}
			e.runtime.Stderr.WriteString(fmt.Sprintf("%s: %s\n", msg, errorMessage))
			return fmt.Errorf("%s: %s", msg, errorMessage)
		}
	}
}

// collectSparkApplicationLogs collects logs from Spark application pods.
func collectSparkApplicationLogs(ctx context.Context, execCtx *executionContext, sparkApp *v1beta2.SparkApplication, writeToStderr bool) {
	if sparkApp == nil {
		return
	}
	pods, err := getSparkApplicationPods(ctx, execCtx.kubeClient, sparkApp.Name, sparkApp.Namespace)
	if err != nil {
		execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Warning: failed to get Spark application pods: %v\n", err))
		return
	}

	if err := getSparkApplicationPodLogs(ctx, execCtx, pods, writeToStderr); err != nil {
		execCtx.runtime.Stderr.WriteString(fmt.Sprintf("Warning: failed to collect pod logs: %v\n", err))
	}
}

// isTerminalState checks if the given state is a terminal state.
func isTerminalState(state v1beta2.ApplicationStateType) bool {
	for _, terminalState := range runtimeStates {
		if state == terminalState {
			return true
		}
	}
	return false
}

// driverPodNotFoundOutcomeUnknown is returned when the operator lost the driver pod and no
// positive evidence of success exists. It stays a failure, but tells callers it is unverified.
const driverPodNotFoundOutcomeUnknown = "spark job failed (outcome unknown): spark operator reported \"" + driverPodNotFoundMsg +
	"\"; this is often a race where the finished driver pod was garbage-collected before the operator recorded COMPLETED, " +
	"so the job may have succeeded; check the job output before retrying"

// isDriverPodNotFound reports whether the application failed only because the operator could not find the driver pod.
func isDriverPodNotFound(app *v1beta2.SparkApplication) bool {
	return app != nil &&
		(app.Status.AppState.State == v1beta2.ApplicationStateFailed || app.Status.AppState.State == v1beta2.ApplicationStateFailing) &&
		strings.Contains(strings.ToLower(app.Status.AppState.ErrorMessage), driverPodNotFoundMsg)
}

// driverSucceeded reports positive evidence that the driver exited 0: the driver container
// terminated with exit code 0. Pod phase Succeeded alone is not used; it needs that exit code.
func driverSucceeded(pod corev1.Pod) bool {
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name == sparkDriverContainerName && cs.State.Terminated != nil {
			return cs.State.Terminated.ExitCode == 0
		}
	}
	return false
}

// isDriverPod matches the driver by recorded pod name, else by the spark-role label.
func isDriverPod(pod corev1.Pod, driverPodName string) bool {
	if driverPodName != "" && pod.Name == driverPodName {
		return true
	}
	return pod.Labels[sparkRoleLabel] == sparkRoleDriver
}

// driverOutcomeEvidence decides from a freshly re-read CR and the pods still present whether
// there is positive evidence of success. Anything else (including a driver that exited non-zero)
// returns false. It is pure so it can be tested without a cluster.
func driverOutcomeEvidence(app *v1beta2.SparkApplication, pods []corev1.Pod) (bool, string) {
	if app != nil && app.Status.AppState.State == v1beta2.ApplicationStateCompleted {
		return true, "operator recorded COMPLETED on re-read"
	}
	driverPodName := ""
	if app != nil {
		driverPodName = app.Status.DriverInfo.PodName
	}
	for _, pod := range pods {
		if isDriverPod(pod, driverPodName) && driverSucceeded(pod) {
			return true, fmt.Sprintf("driver pod %s container terminated with exit code 0", pod.Name)
		}
	}
	return false, ""
}

// resolveDriverPodNotFound re-reads the CR and driver pods a bounded number of times,
// since the operator may still record COMPLETED. It returns true only on positive evidence.
// Scope note: the Spark event log / history server is not consulted; see PR description.
func (e *executionContext) resolveDriverPodNotFound(ctx context.Context, app *v1beta2.SparkApplication) (bool, string) {
	for attempt := 0; attempt < driverPodRecheckAttempts; attempt++ {
		current := app
		if attempt > 0 {
			time.Sleep(jobCheckInterval)
			fresh, err := e.sparkClient.SparkoperatorV1beta2().SparkApplications(app.Namespace).Get(ctx, app.Name, metav1.GetOptions{})
			if err != nil {
				return false, ""
			}
			current = fresh
		}
		pods, err := getSparkApplicationPods(ctx, e.kubeClient, app.Name, app.Namespace)
		if err != nil {
			pods = nil
		}
		if ok, why := driverOutcomeEvidence(current, pods); ok {
			return true, why
		}
		if ctx.Err() != nil {
			return false, ""
		}
	}
	return false, ""
}
