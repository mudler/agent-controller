package controller

import (
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

func finished(t batchv1.JobConditionType, reason string) *batchv1.Job {
	return &batchv1.Job{Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{
		{Type: t, Status: corev1.ConditionTrue, Reason: reason}}}}
}

func TestFinalReason(t *testing.T) {
	code := func(n int32) *int32 { return &n }
	ok := finished(batchv1.JobComplete, "")
	failed := finished(batchv1.JobFailed, batchv1.JobReasonBackoffLimitExceeded)
	deadline := finished(batchv1.JobFailed, batchv1.JobReasonDeadlineExceeded)
	started := []v1alpha1.Step{{Name: StepHarnessStarted}}
	for name, c := range map[string]struct {
		job   *batchv1.Job
		term  *Termination
		steps []v1alpha1.Step
		want  string
	}{
		"running":   {job: &batchv1.Job{}},
		"succeeded": {job: ok, term: &Termination{HarnessExit: code(0)}},
		"a success ignores a stray code": {job: ok,
			term: &Termination{HarnessExit: code(0), Reason: v1alpha1.ReasonCloneFailed}},
		"session budget":  {job: failed, term: &Termination{HarnessExit: code(124)}, want: v1alpha1.ReasonOutOfTime},
		"job deadline":    {job: deadline, steps: started, want: v1alpha1.ReasonOutOfTime},
		"never scheduled": {job: deadline, want: v1alpha1.ReasonNoCapacity},
		"no outcome":      {job: failed, want: v1alpha1.ReasonNoResult},
		"launcher code": {job: failed, term: &Termination{Error: "RuntimeError: x", Reason: v1alpha1.ReasonCloneFailed},
			want: v1alpha1.ReasonCloneFailed},
		"older launcher check": {job: failed, term: &Termination{Error: "CheckError: egress.hosts"},
			want: v1alpha1.ReasonRunCheckFailed},
		"harness failure": {job: failed, term: &Termination{HarnessExit: code(1), Error: "RuntimeError: Harness exited with a failure"},
			want: v1alpha1.ReasonHarnessFailed},
		"cleanup failure after a good session": {job: failed,
			term: &Termination{HarnessExit: code(0), Error: "RuntimeError: Cleanup incomplete"}, want: v1alpha1.ReasonLauncherFailed},
		"launcher failure": {job: failed, term: &Termination{Error: "ValueError:"}, want: v1alpha1.ReasonLauncherFailed},
	} {
		if got := FinalReason(c.job, c.term, c.steps); got != c.want {
			t.Errorf("%s: reason %q, want %q", name, got, c.want)
		}
	}
}

func TestParseTerminationAcceptsOnlyKnownReasons(t *testing.T) {
	pod := func(msg string) *corev1.Pod {
		return &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name:  LauncherContainer,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: msg}},
		}}}}
	}
	for msg, want := range map[string]string{
		`{"harnessExit":null,"error":"x","reason":"GitHubAuthFailed"}`: v1alpha1.ReasonGitHubAuthFailed,
		`{"harnessExit":1,"error":"x","reason":"NotApproved"}`:         "",
		`{"harnessExit":1,"error":"x","reason":"<b>anything</b>"}`:     "",
		`{"harnessExit":1,"error":"x"}`:                                "",
	} {
		term, ok := ParseTermination(pod(msg))
		if !ok || term.Reason != want {
			t.Errorf("%s: %+v, want reason %q", msg, term, want)
		}
	}
}
