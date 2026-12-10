package server

import (
	"cmp"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/mudler/agent-controller/api/v1alpha1"
	"github.com/mudler/agent-controller/internal/controller"
	"github.com/mudler/agent-controller/internal/files"
)

// The upload routes take the files of a run from its launcher. They are
// outside the API authentication: the only credential they accept is the
// upload token of that one run, which is good for nothing else. Everything
// the launcher sends comes from a sandbox and is not trusted.

// defaultUploadTimeout bounds the time to receive one upload. The store
// reserves room for a file before it reads the body, so a body that stops
// arriving must not hold that room.
const defaultUploadTimeout = 2 * time.Minute

func mountUpload(mux *http.ServeMux, s *Store) {
	mux.Handle("PUT /upload/runs/{run}/files/{name}", s.uploadHandler(s.uploadFile))
	mux.Handle("PUT /upload/runs/{run}/skipped", s.uploadHandler(s.uploadSkipped))
}

// uploadHandler sets the read deadline and authenticates the run before next
// sees the request.
func (s *Store) uploadHandler(next func(http.ResponseWriter, *http.Request, *v1alpha1.AgentRun)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Files == nil {
			WriteError(w, newAPIError(http.StatusNotFound, "path", "no such route"))
			return
		}
		// Set first: after a refusal the HTTP server still reads some of
		// the body.
		timeout := s.uploadTimeout
		if timeout == 0 {
			timeout = defaultUploadTimeout
		}
		if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(timeout)); err != nil {
			WriteError(w, fmt.Errorf("setting the read deadline: %w", err))
			return
		}
		run, err := s.uploadingRun(r)
		if err != nil {
			if apiErr, ok := err.(*APIError); ok && apiErr.Status == http.StatusUnauthorized {
				w.Header().Set("WWW-Authenticate", `Bearer realm="agent-controller"`)
			}
			WriteError(w, err)
			return
		}
		next(w, r, run)
	})
}

// uploadingRun returns the run of the path when the request holds its upload
// token and the run has not ended. An unknown run and a wrong token get the
// same answer.
func (s *Store) uploadingRun(r *http.Request) (*v1alpha1.AgentRun, error) {
	unauthorized := newAPIError(http.StatusUnauthorized, "authorization", ErrUnauthorized.Error())
	token, name := BearerToken(r), r.PathValue("run")
	if token == "" || len(validation.IsDNS1123Subdomain(name)) > 0 {
		return nil, unauthorized
	}
	run := &v1alpha1.AgentRun{}
	if err := s.C.Get(r.Context(), s.key(name), run); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, unauthorized
		}
		return nil, fmt.Errorf("getting run: %w", err)
	}
	want := run.Annotations[controller.AnnotationUploadTokenHash]
	if want == "" || subtle.ConstantTimeCompare([]byte(controller.UploadTokenHash(token)), []byte(want)) != 1 {
		return nil, unauthorized
	}
	if run.Status.Phase.Final() {
		return nil, newAPIError(http.StatusConflict, "run", "the run has ended")
	}
	return run, nil
}

func (s *Store) uploadFile(w http.ResponseWriter, r *http.Request, run *v1alpha1.AgentRun) {
	// The header is checked too: a request with no length and no chunks has
	// a ContentLength of 0.
	if r.ContentLength < 0 || r.Header.Get("Content-Length") == "" {
		WriteError(w, newAPIError(http.StatusLengthRequired, "Content-Length", "is required"))
		return
	}
	body := http.MaxBytesReader(w, r.Body, files.MaxFileBytes)
	info, err := s.Files.Put(string(run.UID), r.PathValue("name"), r.ContentLength, body)
	if err != nil {
		logStoreError(run.Name, err)
		WriteError(w, uploadError(err))
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

func (s *Store) uploadSkipped(w http.ResponseWriter, r *http.Request, run *v1alpha1.AgentRun) {
	var body struct {
		Skipped []files.Skipped `json:"skipped"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	err := dec.Decode(&body)
	if err == nil {
		// Nothing may follow the object.
		if _, end := dec.Token(); !errors.Is(end, io.EOF) {
			err = cmp.Or(end, errors.New("data after the object"))
		}
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		WriteError(w, newAPIError(http.StatusRequestEntityTooLarge, "body", "is too large"))
		return
	case err != nil || body.Skipped == nil:
		WriteError(w, newAPIError(http.StatusUnprocessableEntity, "body", `must be {"skipped":[{"name":"","reason":""}]}`))
		return
	}
	if err := s.Files.SetSkipped(string(run.UID), body.Skipped); err != nil {
		logStoreError(run.Name, err)
		WriteError(w, uploadError(err))
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}

// logStoreError tells the operator of a store that is full or fails. The
// other refusals are the launcher's, and it gets them in the answer.
func logStoreError(run string, err error) {
	var apiErr *APIError
	if errors.As(uploadError(err), &apiErr) && !errors.Is(err, files.ErrFull) {
		return
	}
	log.Printf("storing the files of run %q: %v", run, err)
}

// uploadError gives a refusal of the store its status. The reason is the
// text of the store error alone, without the cause it wraps. Other errors
// stay internal.
func uploadError(err error) error {
	for _, m := range []struct {
		err    error
		status int
		field  string
	}{
		{files.ErrExists, http.StatusConflict, "name"},
		{files.ErrTooLarge, http.StatusRequestEntityTooLarge, "body"},
		{files.ErrRunFull, http.StatusRequestEntityTooLarge, "run"},
		{files.ErrName, http.StatusUnprocessableEntity, "name"},
		{files.ErrShort, http.StatusUnprocessableEntity, "body"},
		{files.ErrFull, http.StatusInsufficientStorage, ""},
	} {
		if errors.Is(err, m.err) {
			return newAPIError(m.status, m.field, m.err.Error())
		}
	}
	return err
}
