package heimdall

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/babourine/x/pkg/set"
	"github.com/babourine/x/pkg/telemetry"

	"github.com/patterninc/heimdall/internal/pkg/aws"
	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

const (
	resultFile      = `result`
	resultFilename  = resultFile + `.json`
	formatUserAgent = `heimdall/%s`
	separator       = `/`
	jobFileFormat   = `%s/%s/%s`
	s3Prefix        = `s3://`
	limitParam      = `limit`
	maxResultLimit  = 1000
)

var (
	ErrCommandClusterPairNotFound = fmt.Errorf(`%w: command-cluster pair is not found`, ErrBadRequest)
	ErrJobCancelFailed            = fmt.Errorf(`job is already in a final state`)
	ErrFileNotFound               = fmt.Errorf(`unknown file`)
	ErrCallerNotAllowed           = fmt.Errorf(`caller is not allowed to run this command`)
	ErrNotJobOwner                = fmt.Errorf(`only the job's owner or an admin can cancel it`)
	ErrResultNotReady             = fmt.Errorf(`result is not available until the job has succeeded`)
	ErrJobNotResumable            = fmt.Errorf(`awol: job is stale, marking failed`)
	ErrInvalidResultLimit         = fmt.Errorf(`%w: limit must be a whole number from 1 to %d`, ErrBadRequest, maxResultLimit)
	ErrLimitOnlyForResult         = fmt.Errorf(`%w: limit applies only to a job's result`, ErrBadRequest)
)

// job durations, in the telemetry package's unit (microseconds)
const (
	telemetrySecond = 1e6
	telemetryMinute = 60 * telemetrySecond
	telemetryHour   = 60 * telemetryMinute
)

// jobDurationBuckets spans a sync job that ends in milliseconds to an async one that runs for hours.
var jobDurationBuckets = []float64{
	// under a second
	0.1 * telemetrySecond, 0.25 * telemetrySecond, 0.5 * telemetrySecond,
	// every second up to 10s
	1 * telemetrySecond, 2 * telemetrySecond, 3 * telemetrySecond, 4 * telemetrySecond, 5 * telemetrySecond,
	6 * telemetrySecond, 7 * telemetrySecond, 8 * telemetrySecond, 9 * telemetrySecond, 10 * telemetrySecond,
	// every 10s up to a minute
	20 * telemetrySecond, 30 * telemetrySecond, 40 * telemetrySecond, 50 * telemetrySecond,
	// every minute up to 10m
	1 * telemetryMinute, 2 * telemetryMinute, 3 * telemetryMinute, 4 * telemetryMinute, 5 * telemetryMinute,
	6 * telemetryMinute, 7 * telemetryMinute, 8 * telemetryMinute, 9 * telemetryMinute, 10 * telemetryMinute,
	// every 10m up to an hour
	20 * telemetryMinute, 30 * telemetryMinute, 40 * telemetryMinute, 50 * telemetryMinute,
	// hours
	1 * telemetryHour, 2 * telemetryHour, 3 * telemetryHour,
}

var (
	telemetryHeimdallRunJob = telemetryPackage.Method(`heimdallRunJob`,
		telemetry.WithName(`job`),
		telemetry.WithLabels([]string{`command`, `cluster`}),
		telemetry.WithBuckets(jobDurationBuckets))
	telemetryRenderJobAttributes = telemetryPackage.Method(`renderJobAttributes`)
	telemetryHeimdallGetJobFile  = telemetryPackage.Method(`heimdallGetJobFile`)
)

type attributeTemplateData struct {
	Job     *job.Job
	Outputs map[string]string
	Command map[string]any
	Cluster map[string]any
}

// submitJobRequest holds what a client may set on a new job. Everything else on job.Job (id,
// status, timestamps, result, attributes) belongs to the server, so a body that sets it has no
// effect. User is the caller, which applyQuery writes over whatever the body says.
type submitJobRequest struct {
	Name            string                   `json:"name"`
	Version         string                   `json:"version"`
	Description     string                   `json:"description"`
	User            string                   `json:"user"`
	Tags            *set.Set[string]         `json:"tags"`
	Context         *heimdallContext.Context `json:"context"`
	CommandCriteria *set.Set[string]         `json:"command_criteria"`
	ClusterCriteria *set.Set[string]         `json:"cluster_criteria"`
	StoreResultSync bool                     `json:"store_result_sync"`
}

func (r *submitJobRequest) job() *job.Job {
	return &job.Job{
		Object: object.Object{
			Name:        r.Name,
			Version:     r.Version,
			Description: r.Description,
			User:        r.User,
			Tags:        r.Tags,
			Context:     r.Context,
		},
		CommandCriteria: r.CommandCriteria,
		ClusterCriteria: r.ClusterCriteria,
		StoreResultSync: r.StoreResultSync,
	}
}

func (h *Heimdall) submitJob(ctx context.Context, req *submitJobRequest) (any, error) {

	j := req.job()

	// routing criteria are mandatory: an empty set would match any command or cluster
	if err := j.ValidateRouting(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadRequest, err)
	}

	// set / add job properties
	if err := j.Init(); err != nil {
		return nil, err
	}

	// let's determine command that we'll be running and on what compute...
	command, cluster, err := h.resolveJob(ctx, j)
	if err != nil {
		return j, err
	}

	// enforce per-command caller allowlist
	if !command.IsCallerAllowed(j.User) {
		return j, ErrCallerNotAllowed
	}

	// let's set the mode in which we'll execute our job
	// ...and if our job is an async job, we just log it and return
	if j.IsSync = command.IsSync; !j.IsSync {
		if err := h.Store.Jobs.Insert(ctx, j, command.ID, cluster.ID); errors.Is(err, plugin.ErrNotFound) {
			// the pair is no longer active: our copy of the statuses was out of date when we chose it
			return j, ErrCommandClusterPairNotFound
		} else if err != nil {
			return nil, err
		}
		return j, nil
	}

	// let's run the job
	err = h.runJob(ctx, j, command, cluster, false)

	// record it before answering, so the id we return can be looked up straight away, and a record
	// that can't be written is an error rather than a job with no history; the record outlives the
	// request, so a client that hangs up mustn't cancel it
	if insertErr := h.Store.Jobs.Insert(context.WithoutCancel(ctx), j, command.ID, cluster.ID); insertErr != nil {
		return j, errors.Join(err, fmt.Errorf("record sync job: %w", insertErr))
	}

	return j, err

}

// runJob runs the job's plugin, or reattaches to its remote work when resume is set.
func (h *Heimdall) runJob(ctx context.Context, j *job.Job, command *command.Command, cluster *cluster.Cluster, resume bool) error {

	r := telemetryHeimdallRunJob.With(command.Name, cluster.Name)
	defer r.Latency(time.Now())

	// let's set environment
	runtime := &plugin.Runtime{
		WorkingDirectory: h.JobsDirectory + separator + j.ID,
		ArchiveDirectory: h.ArchiveDirectory + separator + j.ID,
		ResultDirectory:  h.ResultDirectory + separator + j.ID,
		Version:          h.Build.Version,
		UserAgent:        fmt.Sprintf(formatUserAgent, h.Build.Version),
	}

	// we're done with runtime...
	defer runtime.Close()

	if err := runtime.Set(); err != nil {
		r.Error("runtime")
		return failJob(j, err)
	}

	// set keepalive logic that will maintain the last timestamp the runJob function was active
	// we set a channel that we close when runJob completes
	// closing the channel will notify keepalive function that updates the timestamp in the db to complete
	keepaliveActive := make(chan struct{})
	defer close(keepaliveActive)

	// ...and now we just start keepalive function for this job
	go h.jobKeepalive(keepaliveActive, j.SystemID, h.agentName)

	// Create channels for coordination between plugin execution and cancellation monitoring
	jobDone := make(chan error, 1)
	cancelMonitorDone := make(chan struct{})

	// Create cancelable context for the job
	pluginCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Start plugin execution in goroutine
	go func() {
		defer close(cancelMonitorDone) // signal monitoring to stop
		handler := h.commandHandlers[command.ID]

		var err error
		if resume {
			if rs, ok := handler.(plugin.Resumer); ok {
				err = rs.Resume(pluginCtx, runtime, j, cluster)
			} else {
				err = ErrJobNotResumable
			}
			// a failed resume can leave remote work running (say ECS task 0 is up but task 1 is gone);
			// stop it here, because the janitor did not run Cleanup when it released this job
			if err != nil {
				if cleanupErr := handler.Cleanup(ctx, j.ID, cluster); cleanupErr != nil {
					runtime.Stderr.WriteString(fmt.Sprintf("cleanup after failed resume: %v\n", cleanupErr))
				}
			}
		} else if rs, ok := handler.(plugin.ResultStreamer); ok {
			err = h.writeResultToDestination(pluginCtx, runtime, func(w io.Writer) error {
				return rs.StreamResult(pluginCtx, w, runtime, j, cluster)
			})
		} else {
			err = handler.Execute(pluginCtx, runtime, j, cluster)
		}
		jobDone <- err
	}()

	// Start cancellation monitoring for async jobs
	if !j.IsSync {
		go func() {
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()

			for {
				select {
				// plugin finished, stop monitoring
				case <-cancelMonitorDone:
					return
				case <-ticker.C:
					// If job is in canceling state, trigger context cancellation
					result, err := h.getJobStatus(ctx, &jobRequest{ID: j.ID})
					if err == nil {
						if job, ok := result.(*job.Job); ok && job.Status == jobStatus.Canceling {
							cancel()
							return
						}
					}
				}
			}
		}()
	}

	// Wait for job execution to complete
	jobErr := <-jobDone

	// Check if context was canceled and mark status appropriately
	if pluginCtx.Err() != nil {
		if j.IsSync {
			j.Status = jobStatus.Canceled // no need to send to janitor
		} else {
			j.Status = jobStatus.Canceling // janitor will update to canceled when resources are cleaned up
		}
		// canceled by the caller or through the API: the job ended as asked, nothing failed
		r.Success("canceled")

		return nil
	}

	renderJobAttributes(j, command, cluster)

	// Handle plugin execution result (only if not canceled)
	if jobErr != nil {
		j.Status = jobStatus.Failed
		j.Error = jobErr.Error()
		r.Error("plugin")
		return jobErr
	}

	if j.StoreResultSync || !j.IsSync {
		h.storeResults(runtime, j)
	} else {
		go h.storeResults(runtime, j)
	}

	j.Status = jobStatus.Succeeded

	r.Success()

	return nil

}

func renderJobAttributes(j *job.Job, command *command.Command, cluster *cluster.Cluster) {

	defer telemetryRenderJobAttributes.Latency(time.Now())

	if len(cluster.Attributes) == 0 {
		telemetryRenderJobAttributes.Success()

		return
	}

	data := attributeTemplateData{Job: j, Outputs: j.Outputs()}
	if data.Outputs == nil {
		data.Outputs = map[string]string{}
	}
	if command.Context != nil {
		data.Command = map[string]any(*command.Context)
	}
	if cluster.Context != nil {
		data.Cluster = map[string]any(*cluster.Context)
	}

	failed := false
	for label, attr := range cluster.Attributes {

		parsed, err := template.New(`attribute`).Parse(attr.Value)
		if err != nil {
			telemetryRenderJobAttributes.Error("parse")
			failed = true
			continue
		}

		var value strings.Builder
		if err := parsed.Option(`missingkey=error`).Execute(&value, data); err != nil {
			if structuralErr := parsed.Option(`missingkey=zero`).Execute(io.Discard, data); structuralErr != nil {
				telemetryRenderJobAttributes.Error("render")
				failed = true
			}
			continue
		}

		if j.JobAttributes == nil {
			j.JobAttributes = make(map[string]job.Attribute)
		}
		j.JobAttributes[label] = job.Attribute{Kind: attr.Kind, Value: value.String()}
	}

	if !failed {
		telemetryRenderJobAttributes.Success()
	}

}

func (h *Heimdall) storeResults(runtime *plugin.Runtime, j *job.Job) error {
	// do we have result to be written?
	if j.Result == nil {
		return nil
	}

	return h.writeResultToDestination(context.Background(), runtime, func(w io.Writer) error {
		return json.NewEncoder(w).Encode(j.Result)
	})
}

func (h *Heimdall) writeResultToDestination(ctx context.Context, runtime *plugin.Runtime, write func(io.Writer) error) error {

	// write result
	writeFileFunc := writeFileStreamed
	if strings.HasPrefix(runtime.ResultDirectory, s3Prefix) {
		writeFileFunc = func(name string, write func(io.Writer) error) error {
			return aws.StreamToS3(ctx, name, write)
		}
	}

	return writeFileFunc(runtime.ResultDirectory+separator+resultFilename, write)
}

func writeFileStreamed(name string, write func(io.Writer) error) error {

	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}

	writeErr := write(f)
	closeErr := f.Close()

	if writeErr != nil {
		return writeErr
	}
	return closeErr

}

// cancelJob cancels a job for its owner or an admin. The owner check runs before the cancel: a
// job's owner never changes, so there's no race between the two.
func (h *Heimdall) cancelJob(ctx context.Context, req *jobRequest) (any, error) {

	current, err := h.Store.Jobs.GetStatus(ctx, req.ID)
	if err != nil {
		return nil, unknownJob(err)
	}

	caller := getCaller(ctx)
	if !h.ownerOrAdmin(current.User, caller) {
		return nil, ErrNotJobOwner
	}

	canceled, err := h.Store.Jobs.Cancel(ctx, req.ID, caller.User)
	if err != nil {
		return nil, err
	}

	if !canceled {
		// nothing left to cancel: the job has finished
		return nil, ErrJobCancelFailed
	}

	return &job.Job{
		Status: jobStatus.Canceling,
	}, nil

}

// ownerOrAdmin reports whether caller may act on a job owned by owner: its owner, or an admin.
func (h *Heimdall) ownerOrAdmin(owner string, caller plugin.Caller) bool {
	return owner == caller.User || h.Admins.has(caller)
}

func (h *Heimdall) getJobFile(w http.ResponseWriter, r *http.Request) {

	defer telemetryHeimdallGetJobFile.Latency(time.Now())

	jobID := r.PathValue(`id`)
	filename := r.PathValue(`file`)

	// do we have requested file in the allow list?
	allowFiles := set.New([]string{`stdout`, `stderr`, resultFile})

	if !allowFiles.Has(filename) {
		writeAPIError(w, fmt.Errorf("%w: %s", ErrFileNotFound, filename), nil)
		return
	}

	limit, err := parseResultLimit(r.URL.Query(), filename)
	if err != nil {
		writeAPIError(w, err, nil)
		return
	}

	// let's validate jobID we got
	jobStatusResult, err := h.getJobStatus(r.Context(), &jobRequest{ID: jobID})
	if err != nil {
		writeAPIError(w, err, nil)
		return
	}

	j, ok := jobStatusResult.(*job.Job)
	if !ok {
		writeAPIError(w, ErrUnknownJobID, nil)
		return
	}

	if filename == resultFile {
		// the job's owner or a listed admin: without an admins section everyone counts as one, and
		// a result isn't everyone's to read
		caller := getCaller(r.Context())
		if j.User != caller.User && (h.Admins == nil || !h.Admins.has(caller)) {
			writeAPIError(w, ErrCallerNotAllowed, nil)
			return
		}
		// if failed, we don't have a result file to return
		if j.Status != jobStatus.Succeeded {
			writeAPIError(w, ErrResultNotReady, nil)
			return
		}
	}

	// set context of the requested file
	contentType := contentTypePlain
	sourceDirectory := h.ArchiveDirectory

	if filename == resultFile {
		filename = resultFilename
		contentType = contentTypeJSON
		sourceDirectory = h.ResultDirectory
	}

	filenamePath := fmt.Sprintf(jobFileFormat, sourceDirectory, jobID, filename)

	if limit > 0 {
		h.writeResultPreview(w, r, filenamePath, limit)
		return
	}

	if strings.HasPrefix(filenamePath, s3Prefix) {
		body, contentLength, err := aws.ReadFromS3(r.Context(), filenamePath)
		if err != nil {
			telemetryHeimdallGetJobFile.Error("read_s3")
			writeAPIError(w, err, nil)
			return
		}
		if body == nil {
			writeAPIError(w, fmt.Errorf("%w: %s", ErrFileNotFound, filename), nil)
			return
		}
		defer body.Close()

		w.Header().Add(contentTypeKey, contentType)
		if contentLength > 0 {
			w.Header().Add(`Content-Length`, strconv.FormatInt(contentLength, 10))
		}
		w.WriteHeader(http.StatusOK)
		// status is already written, so a copy error can't change the response -- just record it.
		if _, err := io.Copy(w, body); err != nil {
			telemetryHeimdallGetJobFile.Error("stream_s3_body")

			return
		}
		telemetryHeimdallGetJobFile.Success()

		return
	}

	// get file's content
	data, err := os.ReadFile(filenamePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = fmt.Errorf("%w: %s", ErrFileNotFound, filename)
		} else {
			telemetryHeimdallGetJobFile.Error("read_file")
		}
		writeAPIError(w, err, nil)
		return
	}

	// return to the user...
	w.Header().Add(contentTypeKey, contentType)
	w.WriteHeader(http.StatusOK)
	w.Write(data)

	telemetryHeimdallGetJobFile.Success()

}

// parseResultLimit reads the optional limit query parameter: 0 when absent, else a whole number
// from 1 to maxResultLimit. Only the result has rows to limit.
func parseResultLimit(q url.Values, file string) (int, error) {

	if !q.Has(limitParam) {
		return 0, nil
	}
	if file != resultFile {
		return 0, ErrLimitOnlyForResult
	}

	limit, err := strconv.Atoi(q.Get(limitParam))
	if err != nil || limit < 1 || limit > maxResultLimit {
		return 0, ErrInvalidResultLimit
	}

	return limit, nil

}

// writeResultPreview answers with the first limit rows of the result file at path, local or on
// S3. It is getJobFile's tail for ?limit, so it records getJobFile's outcome. The file is read
// to the limit before anything is written, so a malformed file is a clean 500.
func (h *Heimdall) writeResultPreview(w http.ResponseWriter, r *http.Request, path string, limit int) {

	var body io.ReadCloser
	if strings.HasPrefix(path, s3Prefix) {
		b, _, err := aws.ReadFromS3(r.Context(), path)
		if err != nil {
			telemetryHeimdallGetJobFile.Error("read_s3")
			writeAPIError(w, err, nil)
			return
		}
		if b == nil {
			writeAPIError(w, fmt.Errorf("%w: %s", ErrFileNotFound, resultFilename), nil)
			return
		}
		body = b
	} else {
		f, err := os.Open(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				err = fmt.Errorf("%w: %s", ErrFileNotFound, resultFilename)
			} else {
				telemetryHeimdallGetJobFile.Error("read_file")
			}
			writeAPIError(w, err, nil)
			return
		}
		body = f
	}
	defer body.Close()

	preview, err := readResultPreview(body, limit)
	if err != nil {
		telemetryHeimdallGetJobFile.Error("parse_result")
		writeAPIError(w, err, nil)
		return
	}

	// raw values go out as stored: no HTML escaping
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(preview); err != nil {
		telemetryHeimdallGetJobFile.Error("encode_preview")
		writeAPIError(w, err, nil)
		return
	}

	w.Header().Add(contentTypeKey, contentTypeJSON)
	w.WriteHeader(http.StatusOK)
	w.Write(out.Bytes())

	telemetryHeimdallGetJobFile.Success()

}
