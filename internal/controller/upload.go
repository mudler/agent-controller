package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

// Each launcher gets its own token to upload the files of its run. The run
// keeps only the hash; the token itself is in the launcher Job and nowhere
// else.
const (
	// AnnotationUploadTokenHash holds UploadTokenHash of the run's token.
	AnnotationUploadTokenHash = "agents.mudler.dev/upload-token-sha256"
	// EnvUploadURL and EnvUploadToken are set on the launcher container.
	EnvUploadURL   = "AGENT_UPLOAD_URL"
	EnvUploadToken = "AGENT_UPLOAD_TOKEN"
)

// uploadTokenBytes is the amount of random data in an upload token.
const uploadTokenBytes = 32

// UploadTokenHash returns the hex SHA-256 of an upload token.
func UploadTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newUploadToken() string {
	b := make([]byte, uploadTokenBytes)
	// Read fills b and never returns an error.
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// uploadToken returns the token of the run's launcher. A launcher Job that
// already exists keeps its token, because its Pod may be using it. The token
// is empty when that Job has none or belongs to another object. fresh
// reports a new token for a Job that is still to be created.
func (r *QueueReconciler) uploadToken(ctx context.Context, run *v1alpha1.AgentRun) (token string, fresh bool, err error) {
	job := &batchv1.Job{}
	err = r.Reader.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: jobName(run)}, job)
	switch {
	case apierrors.IsNotFound(err):
		return newUploadToken(), true, nil
	case err != nil:
		return "", false, fmt.Errorf("getting launcher job: %w", err)
	case !metav1.IsControlledBy(job, run):
		return "", false, nil
	}
	pod := &job.Spec.Template.Spec
	if i := launcherIndex(pod); i >= 0 {
		for _, e := range pod.Containers[i].Env {
			if e.Name == EnvUploadToken {
				return e.Value, false, nil
			}
		}
	}
	return "", false, nil
}

// setUploadTokenHash makes the annotation match the token and reports a
// change. An empty token removes the annotation.
func setUploadTokenHash(run *v1alpha1.AgentRun, token string) bool {
	old, had := run.Annotations[AnnotationUploadTokenHash]
	if token == "" {
		delete(run.Annotations, AnnotationUploadTokenHash)
		return had
	}
	hash := UploadTokenHash(token)
	if had && old == hash {
		return false
	}
	if run.Annotations == nil {
		run.Annotations = map[string]string{}
	}
	run.Annotations[AnnotationUploadTokenHash] = hash
	return true
}

// setUploadEnv gives the launcher container the upload address and token.
func setUploadEnv(job *batchv1.Job, uploadURL, token string) {
	pod := &job.Spec.Template.Spec
	if i := launcherIndex(pod); i >= 0 {
		c := &pod.Containers[i]
		c.Env = setEnv(c.Env, corev1.EnvVar{Name: EnvUploadURL, Value: uploadURL})
		c.Env = setEnv(c.Env, corev1.EnvVar{Name: EnvUploadToken, Value: token})
	}
}

// checkUploadURL accepts an http or https address of a host, without a path.
// The error never repeats the value, which could hold a password.
func checkUploadURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("--upload-url must be an http or https URL with a host and no path")
	}
	return nil
}
