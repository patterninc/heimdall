package heimdall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"time"
)

const (
	contentTypeKey   = `Content-Type`
	contentTypeJSON  = `application/json`
	contentTypePlain = `text/plain`
	idKey            = `id`
	errorKey         = `error`
	jsonUserKey      = `user`
)

var (
	ErrNoCaller        = fmt.Errorf(`cannot identify caller -- access denied`)
	ErrUnknownEndpoint = fmt.Errorf(`unknown endpoint`)
	// ErrMethodNotAllowed: the path exists, but not for this method (405, with Allow)
	ErrMethodNotAllowed = fmt.Errorf(`method not allowed`)
	// ErrBadRequest marks a client mistake (malformed body, bad query, invalid cursor): 400, not 500
	ErrBadRequest = fmt.Errorf(`bad request`)
)

var (
	telemetryPayloadHandler = telemetryPackage.Method(`payloadHandler`)
	telemetryWriteAPIError  = telemetryPackage.Method(`writeAPIError`)
)

type hasID interface {
	GetID() string
}

func writeAPIError(w http.ResponseWriter, err error, obj any) {

	defer telemetryWriteAPIError.Latency(time.Now())

	response := map[string]string{
		errorKey: err.Error(),
	}

	if objectWithID, ok := obj.(hasID); ok {
		response[idKey] = objectWithID.GetID()
	}

	responseJSON, _ := json.Marshal(response)

	status := statusForError(err)
	w.Header().Add(contentTypeKey, contentTypeJSON)
	w.WriteHeader(status)
	w.Write(responseJSON)

	// tagged with the status, so every API error response is counted by kind, whoever wrote it
	telemetryWriteAPIError.Success(strconv.Itoa(status))

}

func statusForError(err error) int {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, ErrCallerNotAllowed), errors.Is(err, ErrNotJobOwner), errors.Is(err, ErrAdminOnly):
		return http.StatusForbidden
	case errors.Is(err, ErrNoCaller):
		return http.StatusUnauthorized
	case errors.Is(err, ErrBadRequest):
		return http.StatusBadRequest
	case errors.Is(err, ErrResultNotReady), errors.Is(err, ErrUnknownEndpoint),
		errors.Is(err, ErrUnknownJobID), errors.Is(err, ErrUnknownCommandID), errors.Is(err, ErrUnknownClusterID),
		errors.Is(err, ErrFileNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrMethodNotAllowed):
		return http.StatusMethodNotAllowed
	case errors.Is(err, ErrJobCancelFailed), errors.Is(err, ErrCatalogEntryDeleted):
		return http.StatusConflict
	case errors.As(err, &tooLarge):
		return http.StatusRequestEntityTooLarge
	default:
		return http.StatusInternalServerError
	}
}

// limitRequestBody caps request bodies at server.max_request_bytes. Reading past the cap fails
// with *http.MaxBytesError, which statusForError maps to 413. A zero or negative setting falls
// back to the default, so a partial server block in the config can't switch the cap off.
func (h *Heimdall) limitRequestBody(next http.Handler) http.Handler {
	limit := h.Server.MaxRequestBytes
	if limit <= 0 {
		limit = defaultMaxRequestBytes
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

func payloadHandler[T any](fn func(context.Context, *T) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {

		defer telemetryPayloadHandler.Latency(time.Now())

		// let's read the request payload
		defer r.Body.Close()

		data, err := io.ReadAll(r.Body)
		if err != nil {
			telemetryPayloadHandler.Error("read_all")
			writeAPIError(w, err, nil)
			return
		}

		// let's unmarshal the payload
		var payload T
		if len(data) > 2 {
			if err := json.Unmarshal(data, &payload); err != nil {
				telemetryPayloadHandler.Error("unmarshal")
				writeAPIError(w, fmt.Errorf("%w: %w", ErrBadRequest, err), nil)
				return
			}
		}

		// URL params and query override the JSON Payload
		if err := applyQuery(&payload, r); err != nil {
			telemetryPayloadHandler.Error("apply_query")
			writeAPIError(w, err, nil)
			return
		}

		// execute request
		result, err := fn(r.Context(), &payload)
		if err != nil {
			// marked with the status, so client mistakes (4xx) and our failures (5xx) stay apart
			telemetryPayloadHandler.Error(strconv.Itoa(statusForError(err)))
			writeAPIError(w, err, result)
			return
		}

		w.Header().Add(contentTypeKey, contentTypeJSON)
		w.WriteHeader(http.StatusOK)
		if err := json.NewEncoder(w).Encode(result); err != nil {
			// the 200 header is out, so the response can't become an error: record it and stop
			telemetryPayloadHandler.Error("encode")
			return
		}

		// API request success count
		telemetryPayloadHandler.Success()

	}

}

func applyQuery[T any](obj *T, r *http.Request) error {

	// build a fresh map, lowest precedence first, so the path always names the object: the query
	// (GET only: filters and paging; writes take their fields from the body), then the path vars
	vars := map[string]string{}
	if r.Method == http.MethodGet {
		for k, values := range r.URL.Query() {
			for _, v := range values {
				vars[k] = v
			}
		}
	}
	maps.Copy(vars, pathValues(r))

	// inject caller's username
	// we want this to be the last assignment to overwrite anything user passes
	username := getUsername(r)
	if username == `` && r.Method != http.MethodGet {
		return ErrNoCaller
	}
	vars[jsonUserKey] = username

	// now we'll marshal the map to json...
	data, err := json.Marshal(vars)
	if err != nil {
		return err
	}

	// and now we'll unmarshal the json we got into the struct we have; a query value of the wrong
	// type is the client's mistake
	if err := json.Unmarshal(data, obj); err != nil {
		return fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	return nil

}
