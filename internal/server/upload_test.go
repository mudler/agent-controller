package server

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mudler/agent-controller/api/v1alpha1"
	"github.com/mudler/agent-controller/internal/controller"
	"github.com/mudler/agent-controller/internal/files"
)

// uploadRun creates a run in phase whose upload token is token. An empty
// token leaves the run without the annotation.
func (ts *testServer) uploadRun(name, token string, phase v1alpha1.Phase) *v1alpha1.AgentRun {
	ts.t.Helper()
	run := &v1alpha1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ts.ns},
		Spec:       v1alpha1.AgentRunSpec{Profile: "p", Trigger: v1alpha1.TriggerManual, RequestedBy: "owner"},
	}
	if token != "" {
		run.Annotations = map[string]string{controller.AnnotationUploadTokenHash: controller.UploadTokenHash(token)}
	}
	if err := ts.c.Create(context.Background(), run); err != nil {
		ts.t.Fatal(err)
	}
	if phase != "" {
		run.Status.Phase = phase
		if err := ts.c.Status().Update(context.Background(), run); err != nil {
			ts.t.Fatal(err)
		}
	}
	return run
}

// stored returns what the store holds for a run.
func (ts *testServer) stored(run *v1alpha1.AgentRun) ([]files.Info, []files.Skipped) {
	ts.t.Helper()
	list, skipped, err := ts.store.Files.List(string(run.UID))
	if err != nil {
		ts.t.Fatal(err)
	}
	return list, skipped
}

// rawPut writes a PUT by hand, so that the length header and the body need
// not agree. With hangUp it closes the sending side after the body, and else
// it leaves the request open. It returns the status of the answer.
func (ts *testServer) rawPut(path, token, header, body string, hangUp bool) int {
	ts.t.Helper()
	conn, err := net.Dial("tcp", ts.srv.Listener.Addr().String())
	if err != nil {
		ts.t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		ts.t.Fatal(err)
	}
	req := "PUT " + path + " HTTP/1.1\r\nHost: test\r\n"
	if token != "" {
		req += "Authorization: Bearer " + token + "\r\n"
	}
	if header != "" {
		req += header + "\r\n"
	}
	if _, err := io.WriteString(conn, req+"\r\n"+body); err != nil {
		ts.t.Fatal(err)
	}
	if hangUp {
		if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
			ts.t.Fatal(err)
		}
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		ts.t.Fatalf("PUT %s: no answer: %v", path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		ts.t.Fatal(err)
	}
	ts.record(string(data))
	return resp.StatusCode
}

func contentLength(n int64) string { return "Content-Length: " + strconv.FormatInt(n, 10) }

func TestUpload(t *testing.T) {
	ts := newTestServer(t)
	run := ts.uploadRun("up", "up-token", v1alpha1.PhaseRunning)

	out := ts.mustDo(http.MethodPut, "/upload/runs/up/files/a.log", "up-token", "abc", 201)
	got := decodeInto[files.Info](t, out)
	want := files.Info{Name: "a.log", Size: 3, Type: "text/plain; charset=utf-8"}
	if got != want {
		t.Errorf("info = %+v, want %+v", got, want)
	}
	// An empty file is a file too.
	ts.mustDo(http.MethodPut, "/upload/runs/up/files/empty.txt", "up-token", "", 201)
	ts.mustDo(http.MethodPut, "/upload/runs/up/skipped", "up-token",
		`{"skipped":[{"name":"big.bin","reason":"larger than 64 MiB"}]}`, 200)

	list, skipped := ts.stored(run)
	if len(list) != 2 || list[0] != want {
		t.Errorf("stored = %+v", list)
	}
	if len(skipped) != 1 || skipped[0] != (files.Skipped{Name: "big.bin", Reason: "larger than 64 MiB"}) {
		t.Errorf("skipped = %+v", skipped)
	}
	f, _, err := ts.store.Files.File(string(run.UID), "a.log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil || string(data) != "abc" {
		t.Errorf("content = %q, %v", data, err)
	}
}

// A run waiting for its first status can already upload: its Job exists.
func TestUploadBeforeFirstPhase(t *testing.T) {
	ts := newTestServer(t)
	ts.uploadRun("new", "up-token", "")
	ts.mustDo(http.MethodPut, "/upload/runs/new/files/a.log", "up-token", "abc", 201)
}

func TestUploadUnauthorized(t *testing.T) {
	ts := newTestServer(t)
	runs := []*v1alpha1.AgentRun{
		ts.uploadRun("run-a", "token-a", v1alpha1.PhaseRunning),
		ts.uploadRun("run-b", "token-b", v1alpha1.PhaseRunning),
		ts.uploadRun("no-hash", "", v1alpha1.PhaseRunning),
		ts.uploadRun("empty-hash", "", v1alpha1.PhaseRunning),
		// The phase of a run is not told to a caller without its token.
		ts.uploadRun("done", "token-done", v1alpha1.PhaseSucceeded),
	}
	empty := runs[3]
	empty.Annotations = map[string]string{controller.AnnotationUploadTokenHash: ""}
	if err := ts.c.Update(context.Background(), empty); err != nil {
		t.Fatal(err)
	}

	var answer string
	for _, tc := range []struct{ name, run, token string }{
		{"no token", "run-a", ""},
		{"wrong token", "run-a", "nope"},
		{"owner token", "run-a", "owner-token"},
		{"agent token", "run-a", "agent-token"},
		{"token of another run", "run-b", "token-a"},
		{"the hash as token", "run-a", controller.UploadTokenHash("token-a")},
		{"unknown run", "nowhere", "token-a"},
		{"impossible run name", "Not%2Fa%2Frun", "token-a"},
		{"run without a hash", "no-hash", "token-a"},
		{"run with an empty hash", "empty-hash", "token-a"},
		{"run with an empty hash, no token", "empty-hash", ""},
		{"final run", "done", "token-a"},
	} {
		for path, body := range map[string]string{
			"/files/a.log": "abc",
			"/skipped":     `{"skipped":[{"name":"x","reason":"y"}]}`,
		} {
			status, out := ts.do(http.MethodPut, "/upload/runs/"+tc.run+path, tc.token, body)
			if status != 401 {
				t.Errorf("%s %s = %d, want 401: %s", tc.name, path, status, out)
			}
			if answer == "" {
				answer = out
			} else if out != answer {
				t.Errorf("%s %s: answer %s differs from %s", tc.name, path, out, answer)
			}
		}
	}
	for _, run := range runs {
		if list, skipped := ts.stored(run); len(list)+len(skipped) != 0 {
			t.Errorf("%s holds %+v %+v", run.Name, list, skipped)
		}
	}
}

func TestUploadRefusals(t *testing.T) {
	ts := newTestServer(t)

	for _, phase := range []v1alpha1.Phase{
		v1alpha1.PhaseSucceeded, v1alpha1.PhaseFailed, v1alpha1.PhaseCancelled,
		v1alpha1.PhaseTimedOut, v1alpha1.PhaseRejected,
	} {
		name := "final-" + strings.ToLower(string(phase))
		run := ts.uploadRun(name, "up-token", phase)
		ts.mustDo(http.MethodPut, "/upload/runs/"+name+"/files/a.log", "up-token", "abc", 409)
		ts.mustDo(http.MethodPut, "/upload/runs/"+name+"/skipped", "up-token", `{"skipped":[]}`, 409)
		if list, skipped := ts.stored(run); len(list)+len(skipped) != 0 {
			t.Errorf("%s holds %+v %+v", name, list, skipped)
		}
	}

	run := ts.uploadRun("up", "up-token", v1alpha1.PhaseRunning)
	const base = "/upload/runs/up/files/"
	unchanged := func(name string, want int) {
		t.Helper()
		if list, skipped := ts.stored(run); len(list) != want || len(skipped) != 0 {
			t.Errorf("%s: stored %d files and %+v, want %d files", name, len(list), skipped, want)
		}
	}

	for name, header := range map[string]string{"no length": "", "chunked": "Transfer-Encoding: chunked"} {
		body := ""
		if header != "" {
			body = "3\r\nabc\r\n0\r\n\r\n"
		}
		if got := ts.rawPut(base+"a.log", "up-token", header, body, false); got != 411 {
			t.Errorf("%s = %d, want 411", name, got)
		}
		unchanged(name, 0)
	}

	// Refused on the declared size, before any of the body is read.
	if got := ts.rawPut(base+"big", "up-token", contentLength(files.MaxFileBytes+1), "", false); got != 413 {
		t.Errorf("too large = %d, want 413", got)
	}
	unchanged("too large", 0)

	if got := ts.rawPut(base+"a.log", "up-token", contentLength(10), "abc", true); got != 422 {
		t.Errorf("short body = %d, want 422", got)
	}
	unchanged("short body", 0)

	for _, name := range []string{".hidden", "a%2Fb", "..%2Fx", "a%20b", strings.Repeat("n", 129)} {
		ts.mustDo(http.MethodPut, base+name, "up-token", "abc", 422)
		unchanged(name, 0)
	}

	for _, body := range []string{
		"", "{", "[]", "{}", `{"skipped":null}`, `{"skipped":"x"}`, `{"skipped":[],"more":1}`,
		`{"skipped":[]}{"skipped":[]}`, `{"skipped":[]} x`,
	} {
		status, out := ts.do(http.MethodPut, "/upload/runs/up/skipped", "up-token", body)
		if status != 422 {
			t.Errorf("skipped %q = %d, want 422: %s", body, status, out)
		}
		unchanged(body, 0)
	}
	large := `{"skipped":[{"name":"` + strings.Repeat("a", maxBodyBytes) + `","reason":""}]}`
	ts.mustDo(http.MethodPut, "/upload/runs/up/skipped", "up-token", large, 413)
	unchanged("large list", 0)

	ts.mustDo(http.MethodPut, base+"a.log", "up-token", "abc", 201)
	ts.mustDo(http.MethodPut, base+"a.log", "up-token", "xyz", 409)
	unchanged("same name", 1)

	for i := 1; i < files.MaxRunFiles; i++ {
		ts.mustDo(http.MethodPut, base+"f"+strconv.Itoa(i), "up-token", "", 201)
	}
	ts.mustDo(http.MethodPut, base+"one-more", "up-token", "", 413)
	unchanged("full run", files.MaxRunFiles)

	small, err := files.Open(t.TempDir(), 2, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ts.store.Files = small
	ts.mustDo(http.MethodPut, base+"a.log", "up-token", "abc", 507)
	unchanged("full store", 0)
}

func TestUploadWithoutStore(t *testing.T) {
	ts := newTestServer(t)
	ts.uploadRun("up", "up-token", v1alpha1.PhaseRunning)
	ts.store.Files = nil
	ts.mustDo(http.MethodPut, "/upload/runs/up/files/a.log", "up-token", "abc", 404)
	ts.mustDo(http.MethodPut, "/upload/runs/up/skipped", "up-token", `{"skipped":[]}`, 404)
}

// A body that stops arriving ends the request, so its reserved room is freed
// and the connection does not stay open.
func TestUploadStalled(t *testing.T) {
	ts := newTestServer(t)
	ts.store.uploadTimeout = time.Second
	run := ts.uploadRun("up", "up-token", v1alpha1.PhaseRunning)

	if got := ts.rawPut("/upload/runs/up/files/a.log", "up-token", contentLength(10), "abc", false); got != 422 {
		t.Errorf("stalled file = %d, want 422", got)
	}
	if got := ts.rawPut("/upload/runs/up/skipped", "up-token", contentLength(100), `{"skipped":[`, false); got != 422 {
		t.Errorf("stalled list = %d, want 422", got)
	}
	// A refusal does not wait for the rest of the body for ever either.
	if got := ts.rawPut("/upload/runs/up/files/a.log", "nope", contentLength(10), "abc", false); got != 401 {
		t.Errorf("stalled without a token = %d, want 401", got)
	}
	if list, skipped := ts.stored(run); len(list)+len(skipped) != 0 {
		t.Errorf("stored %+v %+v", list, skipped)
	}
	ts.mustDo(http.MethodPut, "/upload/runs/up/files/a.log", "up-token", "abcdefghij", 201)
}

func TestUploadTokenIsNoAPIToken(t *testing.T) {
	ts := newTestServer(t)
	ts.uploadRun("up", "up-token", v1alpha1.PhaseRunning)
	ts.mustDo(http.MethodGet, "/v1/runs", "up-token", nil, 401)
	ts.mustDo(http.MethodGet, "/v1/runs/up", "up-token", nil, 401)
	ts.mustDo(http.MethodPost, "/mcp", "up-token", `{}`, 401)
	ts.mustDo(http.MethodPost, "/ui/session", "up-token", nil, 401)
}
