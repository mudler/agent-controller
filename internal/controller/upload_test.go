package controller

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mudler/agent-controller/api/v1alpha1"
	"github.com/mudler/agent-controller/internal/testenv"
)

const testUploadURL = "http://controller:8080"

// uploadFixtures returns a namespace with a profile that runs in parallel.
func uploadFixtures(t *testing.T, c client.Client) string {
	t.Helper()
	ns := newNamespace(t, c)
	newFixtures(ns).create(t, c)
	prof := newTestProfile(ns, "up")
	prof.Spec.MaxParallel = 2
	prof.Spec.Memory = v1alpha1.MemoryDisabled
	mustCreate(t, c, prof)
	return ns
}

func uploadConfig(ns string) Config {
	cfg := testConfig(ns)
	cfg.UploadURL = testUploadURL
	return cfg
}

// launcherEnv returns the environment of the launcher container of a Job.
func launcherEnv(t *testing.T, c client.Client, ns, name string) map[string]string {
	t.Helper()
	job := &batchv1.Job{}
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, job); err != nil {
		t.Fatalf("getting job %s: %v", name, err)
	}
	out := map[string]string{}
	for _, ct := range job.Spec.Template.Spec.Containers {
		if ct.Name != LauncherContainer {
			continue
		}
		for _, e := range ct.Env {
			out[e.Name] = e.Value
		}
	}
	return out
}

// createJob creates the launcher Job that an earlier admission left behind.
// An empty token gives a Job without upload settings.
func createJob(t *testing.T, c client.Client, owner *v1alpha1.AgentRun, token string) {
	t.Helper()
	tmpl, err := LoadJobTemplate(filepath.Join("testdata", "job-template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	job := BuildJob(tmpl, Config{}, owner, &RunSpec{Budget: RunSpecBudget{SessionSeconds: 60}})
	job.Name = owner.Name
	if token != "" {
		ct := &job.Spec.Template.Spec.Containers[0]
		ct.Env = append(ct.Env,
			corev1.EnvVar{Name: EnvUploadURL, Value: testUploadURL},
			corev1.EnvVar{Name: EnvUploadToken, Value: token})
	}
	mustCreate(t, c, job)
}

func TestUploadTokenHash(t *testing.T) {
	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := UploadTokenHash("abc"); got != want {
		t.Errorf("UploadTokenHash(abc) = %s, want %s", got, want)
	}
}

func TestRunGetsUploadToken(t *testing.T) {
	c := testenv.Client(t)
	ns := uploadFixtures(t, c)
	mustCreate(t, c, newRun(ns, "up-1", "up", nil), newRun(ns, "up-2", "up", nil))
	startQueue(t, ns, uploadConfig(ns))

	tokens := map[string]bool{}
	for _, name := range []string{"up-1", "up-2"} {
		run := waitPhase(t, c, ns, name, v1alpha1.PhaseStarting)
		env := launcherEnv(t, c, ns, name)
		if env[EnvUploadURL] != testUploadURL {
			t.Errorf("%s = %q, want %q", EnvUploadURL, env[EnvUploadURL], testUploadURL)
		}
		token := env[EnvUploadToken]
		if len(token) < 43 {
			t.Fatalf("token has %d characters, want at least 43", len(token))
		}
		tokens[token] = true
		if run.Annotations[AnnotationUploadTokenHash] != UploadTokenHash(token) {
			t.Errorf("%s: annotation = %q, want the token hash", name, run.Annotations[AnnotationUploadTokenHash])
		}
		cm := &corev1.ConfigMap{}
		if err := c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: ConfigMapName(name)}, cm); err != nil {
			t.Fatal(err)
		}
		for what, obj := range map[string]any{"run": run, "ConfigMap": cm} {
			data, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), token) {
				t.Errorf("%s: the %s holds the token", name, what)
			}
		}
	}
	if len(tokens) != 2 {
		t.Errorf("two runs have %d different tokens, want 2", len(tokens))
	}
}

func TestNoUploadURLNoToken(t *testing.T) {
	c := testenv.Client(t)
	ns := uploadFixtures(t, c)
	mustCreate(t, c, newRun(ns, "up-1", "up", nil))
	startQueue(t, ns, testConfig(ns))

	run := waitPhase(t, c, ns, "up-1", v1alpha1.PhaseStarting)
	env := launcherEnv(t, c, ns, "up-1")
	for _, name := range []string{EnvUploadURL, EnvUploadToken} {
		if _, ok := env[name]; ok {
			t.Errorf("launcher has %s without --upload-url", name)
		}
	}
	if _, ok := run.Annotations[AnnotationUploadTokenHash]; ok {
		t.Error("run has a token hash without --upload-url")
	}
}

func TestRetryKeepsJobToken(t *testing.T) {
	c := testenv.Client(t)
	ns := uploadFixtures(t, c)
	run := newRun(ns, "up-1", "up", nil)
	mustCreate(t, c, run)
	createJob(t, c, run, "token-of-the-job")
	startQueue(t, ns, uploadConfig(ns))

	got := waitPhase(t, c, ns, "up-1", v1alpha1.PhaseStarting)
	if got.Annotations[AnnotationUploadTokenHash] != UploadTokenHash("token-of-the-job") {
		t.Errorf("annotation = %q, want the hash of the Job token", got.Annotations[AnnotationUploadTokenHash])
	}
}

// An earlier attempt may leave a hash without a Job: the new Job gets a new
// token and the hash follows it, also when the finalizer is already there.
func TestRetryReplacesHashWithoutJob(t *testing.T) {
	c := testenv.Client(t)
	ns := uploadFixtures(t, c)
	run := newRun(ns, "up-1", "up", nil)
	run.Finalizers = []string{FinalizerCleanup}
	run.Annotations = map[string]string{AnnotationUploadTokenHash: UploadTokenHash("lost")}
	mustCreate(t, c, run)
	startQueue(t, ns, uploadConfig(ns))

	got := waitPhase(t, c, ns, "up-1", v1alpha1.PhaseStarting)
	token := launcherEnv(t, c, ns, "up-1")[EnvUploadToken]
	if token == "" || got.Annotations[AnnotationUploadTokenHash] != UploadTokenHash(token) {
		t.Errorf("annotation = %q, want the hash of the new token", got.Annotations[AnnotationUploadTokenHash])
	}
}

// A Job that cannot upload for this run leaves the run without a hash: one
// made before uploads were on, or one that another run owns.
func TestNoTokenFromAnExistingJob(t *testing.T) {
	tests := map[string]struct {
		token string
		owner func(run *v1alpha1.AgentRun) *v1alpha1.AgentRun
	}{
		"job without a token": {"", func(run *v1alpha1.AgentRun) *v1alpha1.AgentRun { return run }},
		"job of another run": {"token-of-another-run", func(run *v1alpha1.AgentRun) *v1alpha1.AgentRun {
			old := run.DeepCopy()
			old.UID = "00000000-0000-0000-0000-000000000001"
			return old
		}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := testenv.Client(t)
			ns := uploadFixtures(t, c)
			run := newRun(ns, "up-1", "up", nil)
			run.ObjectMeta = metav1.ObjectMeta{Name: "up-1", Namespace: ns,
				Annotations: map[string]string{AnnotationUploadTokenHash: UploadTokenHash("lost")}}
			mustCreate(t, c, run)
			createJob(t, c, tt.owner(run), tt.token)
			startQueue(t, ns, uploadConfig(ns))

			got := waitPhase(t, c, ns, "up-1", v1alpha1.PhaseStarting)
			if hash, ok := got.Annotations[AnnotationUploadTokenHash]; ok {
				t.Errorf("annotation = %q, want none", hash)
			}
		})
	}
}

// noJobs reads like its Reader but finds no Job.
type noJobs struct{ client.Reader }

func (r noJobs) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*batchv1.Job); ok {
		return apierrors.NewNotFound(batchv1.Resource("jobs"), key.Name)
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// A Job that appears after a new token was made does not hold that token, so
// the pass fails and the next one reads the Job.
func TestJobThatAppearsFailsThePass(t *testing.T) {
	c := testenv.Client(t)
	ctx := context.Background()
	ns := uploadFixtures(t, c)
	run := newRun(ns, "up-1", "up", nil)
	mustCreate(t, c, run)
	createJob(t, c, run, "token-of-the-job")
	tmpl, err := LoadJobTemplate(filepath.Join("testdata", "job-template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	r := &QueueReconciler{Client: c, Reader: noJobs{c}, Cfg: uploadConfig(ns), JobTemplate: tmpl}

	if err := r.admit(ctx, getRun(t, c, ns, "up-1")); !apierrors.IsAlreadyExists(err) {
		t.Fatalf("admit() = %v, want an already exists error", err)
	}
	if phase := getRun(t, c, ns, "up-1").Status.Phase; phase == v1alpha1.PhaseStarting {
		t.Error("run is Starting with a hash that does not match its Job")
	}
	r.Reader = c
	if err := r.admit(ctx, getRun(t, c, ns, "up-1")); err != nil {
		t.Fatal(err)
	}
	if got := getRun(t, c, ns, "up-1").Annotations[AnnotationUploadTokenHash]; got != UploadTokenHash("token-of-the-job") {
		t.Errorf("annotation = %q, want the hash of the Job token", got)
	}
}
