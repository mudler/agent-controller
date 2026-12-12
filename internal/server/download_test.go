package server

import (
	"bytes"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/mudler/agent-controller/api/v1alpha1"
	"github.com/mudler/agent-controller/internal/files"
	"github.com/mudler/agent-controller/internal/testenv"
)

const filesURL = "http://files.example.test"

// withFiles creates a run with the files a.log and page.html and one skipped
// file, and sets the base address of the download links.
func (ts *testServer) withFiles(name string) *v1alpha1.AgentRun {
	ts.t.Helper()
	ts.store.FilesURL = filesURL
	run := ts.uploadRun(name, "up-token", v1alpha1.PhaseRunning)
	for file, body := range map[string]string{"a.log": "hello world", "page.html": "<script>alert(1)</script>"} {
		ts.mustDo(http.MethodPut, "/upload/runs/"+name+"/files/"+file, "up-token", body, 201)
	}
	ts.mustDo(http.MethodPut, "/upload/runs/"+name+"/skipped", "up-token",
		`{"skipped":[{"name":"big.bin","reason":"larger than 64 MiB"}]}`, 200)
	return run
}

// links returns the path and query of the download link of each file.
func (ts *testServer) links(name string) map[string]string {
	ts.t.Helper()
	view := decodeInto[RunView](ts.t, ts.mustDo(http.MethodGet, "/v1/runs/"+name, "reader-token", nil, 200))
	out := map[string]string{}
	for _, f := range view.Files {
		path, ok := strings.CutPrefix(f.URL, ts.store.FilesURL)
		if !ok {
			ts.t.Fatalf("url = %q", f.URL)
		}
		out[f.Name] = path
	}
	return out
}

// get requests a link without any credential.
func fetch(t *testing.T, srv *httptest.Server, method, path string, header ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func TestGetRunListsFiles(t *testing.T) {
	ts := newTestServer(t)
	run := ts.withFiles("listed")

	check := func(where, out string) {
		t.Helper()
		view := decodeInto[RunView](t, out)
		if len(view.Files) != 2 {
			t.Fatalf("%s: files = %+v", where, view.Files)
		}
		f := view.Files[0]
		if f.Info != (files.Info{Name: "a.log", Size: 11, Type: "text/plain; charset=utf-8"}) {
			t.Errorf("%s: file = %+v", where, f.Info)
		}
		if !strings.HasPrefix(f.URL, filesURL+"/dl/listed/a.log?exp=") || strings.Contains(f.URL, "up-token") {
			t.Errorf("%s: url = %q", where, f.URL)
		}
		if f.URLExpiresAt == nil || time.Until(f.URLExpiresAt.Time) > linkTTL || time.Until(f.URLExpiresAt.Time) < linkTTL-time.Minute {
			t.Errorf("%s: urlExpiresAt = %v", where, f.URLExpiresAt)
		}
		if len(view.FilesSkipped) != 1 || view.FilesSkipped[0].Name != "big.bin" {
			t.Errorf("%s: filesSkipped = %+v", where, view.FilesSkipped)
		}
		// The address of the file has the fields of the brief, flat.
		if !strings.Contains(out, `{"name":"a.log","size":11,"type":"text/plain; charset=utf-8","url":"`) {
			t.Errorf("%s: %s", where, out)
		}
	}
	check("REST", ts.mustDo(http.MethodGet, "/v1/runs/listed", "reader-token", nil, 200))
	reader := ts.mcpSession("reader-token")
	raw := ts.mustCall(reader, "get_run", map[string]any{"name": "listed"})
	check("get_run", raw)
	// An agent copies a link from the text as it is, without decoding JSON.
	if !strings.Contains(raw, "&sig=") || strings.Contains(raw, `\u0026`) {
		t.Errorf("the link in the tool text is escaped: %s", raw)
	}

	for where, out := range map[string]string{
		"REST list": ts.mustDo(http.MethodGet, "/v1/runs", "reader-token", nil, 200),
		"list_runs": ts.mustCall(reader, "list_runs", map[string]any{}),
	} {
		if !strings.Contains(out, "listed") || strings.Contains(out, `"files`) || strings.Contains(out, "/dl/") {
			t.Errorf("%s = %s", where, out)
		}
	}

	// An upload that began before the run ended can finish after it, so the
	// list of a finished run is read again each time.
	run.Status.Phase = v1alpha1.PhaseSucceeded
	if err := ts.c.Status().Update(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	check("wait_run", ts.mustCall(reader, "wait_run", map[string]any{"run": "listed", "timeoutSeconds": 5}))
	if _, err := ts.store.Files.Put(string(run.UID), "late.txt", 1, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if got := ts.links("listed"); len(got) != 3 {
		t.Errorf("files after the end = %v", got)
	}
}

func TestDownload(t *testing.T) {
	ts := newTestServer(t)
	ts.withFiles("dl")
	links := ts.links("dl")

	for name, want := range map[string]string{"a.log": "hello world", "page.html": "<script>alert(1)</script>"} {
		resp, body := fetch(t, ts.srv, http.MethodGet, links[name])
		if resp.StatusCode != 200 || body != want {
			t.Fatalf("%s = %d %q", name, resp.StatusCode, body)
		}
		for h, v := range map[string]string{
			"Content-Type":            "application/octet-stream",
			"Content-Disposition":     "attachment; filename=" + name,
			"X-Content-Type-Options":  "nosniff",
			"Content-Security-Policy": "sandbox",
			"Cache-Control":           "no-store",
			"Referrer-Policy":         "no-referrer",
		} {
			if got := resp.Header.Get(h); got != v {
				t.Errorf("%s: %s = %q, want %q", name, h, got, v)
			}
		}
	}

	resp, body := fetch(t, ts.srv, http.MethodGet, links["a.log"], "Range", "bytes=6-")
	if resp.StatusCode != 206 || body != "world" || resp.Header.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("range = %d %q %q", resp.StatusCode, body, resp.Header.Get("Content-Type"))
	}
	if resp, body := fetch(t, ts.srv, http.MethodHead, links["a.log"]); resp.StatusCode != 200 || body != "" || resp.ContentLength != 11 {
		t.Errorf("HEAD = %d %d %q", resp.StatusCode, resp.ContentLength, body)
	}
}

// edit returns the link with one query value replaced. An empty value removes it.
func edit(t *testing.T, link, key, value string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Del(key); value != "" {
		q.Set(key, value)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func TestDownloadRefusals(t *testing.T) {
	ts := newTestServer(t)
	run := ts.withFiles("ref")
	ts.withFiles("other")
	links, other := ts.links("ref"), ts.links("other")
	link := links["a.log"]
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	exp, sig := u.Query().Get("exp"), u.Query().Get("sig")
	n, err := strconv.ParseInt(exp, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	flipped := "0" + sig[1:]
	if flipped == sig {
		flipped = "1" + sig[1:]
	}

	var answer string
	for name, path := range map[string]string{
		"changed name":              strings.Replace(link, "/a.log?", "/page.html?", 1),
		"changed run":               strings.Replace(link, "/ref/", "/other/", 1),
		"unknown run":               strings.Replace(link, "/ref/", "/nowhere/", 1),
		"impossible name":           strings.Replace(link, "/a.log?", "/..%2Fskipped.json?", 1),
		"changed exp":               edit(t, link, "exp", strconv.FormatInt(n+1, 10)),
		"exp not a number":          edit(t, link, "exp", "soon"),
		"no exp":                    edit(t, link, "exp", ""),
		"changed sig":               edit(t, link, "sig", flipped),
		"short sig":                 edit(t, link, "sig", sig[:10]),
		"no sig":                    edit(t, link, "sig", ""),
		"no query":                  "/dl/ref/a.log",
		"unknown run, no signature": "/dl/nowhere/a.log",
		"sig of another run":        edit(t, link, "sig", mustQuery(t, other["a.log"], "sig")),
	} {
		resp, body := fetch(t, ts.srv, http.MethodGet, path, "Authorization", "Bearer owner-token")
		if resp.StatusCode != 403 {
			t.Errorf("%s = %d, want 403: %s", name, resp.StatusCode, body)
		}
		if answer == "" {
			answer = body
		} else if body != answer {
			t.Errorf("%s: answer %s differs from %s", name, body, answer)
		}
	}
	// A link is good for reading only.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if resp, _ := fetch(t, ts.srv, method, link); resp.StatusCode < 400 {
			t.Errorf("%s = %d", method, resp.StatusCode)
		}
	}

	ts.store.now = func() time.Time { return time.Now().Add(linkTTL + time.Minute) }
	if resp, body := fetch(t, ts.srv, http.MethodGet, link); resp.StatusCode != 403 || body != answer {
		t.Errorf("expired = %d %s", resp.StatusCode, body)
	}
	ts.store.now = nil

	if err := ts.c.Delete(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if resp, body := fetch(t, ts.srv, http.MethodGet, link); resp.StatusCode != 404 {
		t.Errorf("deleted run = %d %s", resp.StatusCode, body)
	}
	// A new run of the same name is not the run of the link.
	ts.uploadRun("ref", "up-token", v1alpha1.PhaseRunning)
	if resp, body := fetch(t, ts.srv, http.MethodGet, link); resp.StatusCode != 404 {
		t.Errorf("replaced run = %d %s", resp.StatusCode, body)
	}

	ts.store.Files = nil
	if resp, body := fetch(t, ts.srv, http.MethodGet, other["a.log"]); resp.StatusCode != 404 {
		t.Errorf("no file store = %d %s", resp.StatusCode, body)
	}
}

func mustQuery(t *testing.T, link, key string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get(key)
}

func TestRestart(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	var err error
	if ts.store.Files, err = files.Open(dir, 1<<20, time.Hour); err != nil {
		t.Fatal(err)
	}
	ts.withFiles("again")
	old := ts.links("again")["a.log"]

	reopened, err := files.Open(dir, 1<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// A new process has a new Store with the same objects and directory.
	store := &Store{C: ts.c, Namespace: ts.ns, Files: reopened, FilesURL: filesURL}
	srv := httptest.NewServer(NewHandler(store, testTokens(), ts.logs))
	t.Cleanup(srv.Close)
	ts.srv, ts.store = srv, store

	if resp, body := fetch(t, srv, http.MethodGet, old); resp.StatusCode != 403 {
		t.Errorf("old link = %d %s", resp.StatusCode, body)
	}
	fresh := ts.links("again")["a.log"]
	if resp, body := fetch(t, srv, http.MethodGet, fresh); resp.StatusCode != 200 || body != "hello world" {
		t.Errorf("new link = %d %s", resp.StatusCode, body)
	}
}

func TestNoFilesURL(t *testing.T) {
	ts := newTestServer(t)
	ts.withFiles("nourl")
	ts.store.FilesURL = ""
	out := ts.mustDo(http.MethodGet, "/v1/runs/nourl", "reader-token", nil, 200)
	view := decodeInto[RunView](t, out)
	if len(view.Files) != 2 || strings.Contains(out, `"url`) || strings.Contains(out, "/dl/") {
		t.Errorf("run = %s", out)
	}
}

func TestReaderScope(t *testing.T) {
	ts := newTestServer(t)
	ts.withFiles("scope")
	for _, token := range []string{"none-token", "writer-token"} {
		out := ts.mustDo(http.MethodGet, "/v1/runs/scope", token, nil, 403)
		if strings.Contains(out, "/dl/") {
			t.Errorf("%s: %s", token, out)
		}
		if out, isErr := ts.call(ts.mcpSession(token), "get_run", map[string]any{"name": "scope"}); !isErr || strings.Contains(out, "/dl/") {
			t.Errorf("%s get_run = %s", token, out)
		}
	}
	if len(ts.links("scope")) != 2 {
		t.Error("reader-token got no links")
	}
}

// A list that cannot be read does not hide the run, and is not shown as a run
// without files.
func TestGetRunUnreadableFiles(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	var err error
	if ts.store.Files, err = files.Open(dir, 1<<20, time.Hour); err != nil {
		t.Fatal(err)
	}
	run := ts.withFiles("broken")
	if err := os.WriteFile(filepath.Join(dir, string(run.UID), "skipped.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)
	view := decodeInto[RunView](t, ts.mustDo(http.MethodGet, "/v1/runs/broken", "reader-token", nil, 200))
	if view.Name != "broken" || len(view.Files) != 0 || len(view.FilesSkipped) != 1 || view.FilesSkipped[0] != unreadableFiles {
		t.Errorf("view = %+v", view)
	}
	if !strings.Contains(logs.String(), "broken") {
		t.Errorf("log = %q", logs.String())
	}
}

// Only the view that is returned needs the files. Each listing of an
// unreadable list is logged, which counts the listings.
func TestFilesAreListedOnlyForTheAnswer(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	var err error
	if ts.store.Files, err = files.Open(dir, 1<<20, time.Hour); err != nil {
		t.Fatal(err)
	}
	run := ts.withFiles("polled")
	run.Status.Phase = v1alpha1.PhaseRunning
	run.Status.PodName = "launcher-pod"
	if err := ts.c.Status().Update(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, string(run.UID), "skipped.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader := ts.mcpSession("reader-token")
	logs := captureLog(t)

	ts.mustDo(http.MethodGet, "/v1/runs/polled/logs", "reader-token", nil, 200)
	ts.mustCall(reader, "get_run_logs", map[string]any{"run": "polled"})
	if logs.Len() != 0 {
		t.Errorf("reading the log listed the files: %q", logs.String())
	}

	// The wait polls more than once before it times out.
	out := ts.mustCall(reader, "wait_run", map[string]any{"run": "polled", "timeoutSeconds": 2})
	if view := decodeInto[RunView](t, out); len(view.FilesSkipped) != 1 {
		t.Errorf("wait_run = %s", out)
	}
	if n := strings.Count(logs.String(), "listing the files"); n != 1 {
		t.Errorf("wait_run listed the files %d times", n)
	}
}

// captureLog collects the log of the server for one test. Read it only after
// the request that wrote it has been answered.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return &buf
}

func TestUploadDiskErrorIsLogged(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	var err error
	if ts.store.Files, err = files.Open(dir, 8, time.Hour); err != nil {
		t.Fatal(err)
	}
	ts.uploadRun("disk", "up-token", v1alpha1.PhaseRunning)
	logs := captureLog(t)

	ts.mustDo(http.MethodPut, "/upload/runs/disk/files/big.log", "up-token", "123456789", 507)
	if !strings.Contains(logs.String(), `"disk"`) || !strings.Contains(logs.String(), files.ErrFull.Error()) {
		t.Errorf("full store: log = %q", logs.String())
	}
	// A refusal that the launcher caused is no news for the operator.
	logs.Reset()
	ts.mustDo(http.MethodPut, "/upload/runs/disk/files/.hidden", "up-token", "x", 422)
	if logs.Len() != 0 {
		t.Errorf("bad name: log = %q", logs.String())
	}

	if err := os.RemoveAll(filepath.Join(dir, ".tmp")); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{"files/a.log": "abc", "skipped": `{"skipped":[]}`} {
		logs.Reset()
		out := ts.mustDo(http.MethodPut, "/upload/runs/disk/"+path, "up-token", body, 500)
		if strings.Contains(out, dir) {
			t.Errorf("the answer names the directory: %s", out)
		}
		if !strings.Contains(logs.String(), `"disk"`) || !strings.Contains(logs.String(), "no such file") {
			t.Errorf("%s: log = %q", path, logs.String())
		}
		if strings.Contains(logs.String(), "up-token") {
			t.Errorf("the log holds the token: %q", logs.String())
		}
	}
}

func TestParseFilesFlags(t *testing.T) {
	parse := func(args ...string) (ServerConfig, error) {
		return ParseServerFlags(append([]string{"--harness-versions=nib=v0.14.2"}, args...))
	}
	cfg, err := parse()
	if err != nil || cfg.FilesDir != "" || cfg.FilesMaxTotal != 8<<30 || cfg.FilesAttachMax != 64<<20 || cfg.FilesTTL != 168*time.Hour {
		t.Errorf("defaults = %+v, %v", cfg, err)
	}
	cfg, err = parse("--public-url=https://agents.example.com")
	if err != nil || cfg.FilesURL != "https://agents.example.com" {
		t.Errorf("files url follows public url: %q, %v", cfg.FilesURL, err)
	}
	cfg, err = parse("--public-url=https://agents.example.com", "--files-url=http://files.example.com:8080",
		"--files-dir=/data", "--files-max-total=1Gi", "--files-attach-max=16Mi", "--files-ttl=2h")
	if err != nil || cfg.FilesURL != "http://files.example.com:8080" || cfg.FilesDir != "/data" ||
		cfg.FilesMaxTotal != 1<<30 || cfg.FilesAttachMax != 16<<20 || cfg.FilesTTL != 2*time.Hour {
		t.Errorf("cfg = %+v, %v", cfg, err)
	}
	for _, bad := range []string{
		"--files-url=ftp://x", "--files-url=https://x?a=1", "--files-url=/dl",
		"--files-max-total=lots", "--files-max-total=0", "--files-max-total=-1Gi",
		"--files-attach-max=lots", "--files-attach-max=0", "--files-attach-max=-1Mi",
		"--files-ttl=0s", "--files-ttl=-1h", "--files-ttl=soon",
	} {
		_, err := parse(bad)
		if err == nil {
			t.Errorf("%s accepted", bad)
		} else if strings.HasPrefix(bad, "--files-url") && !strings.Contains(err.Error(), "--files-url") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestOpenFiles(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if store, err := openFiles(ctx, ServerConfig{}); store != nil || err != nil {
		t.Errorf("no directory = %v, %v", store, err)
	}
	dir := filepath.Join(t.TempDir(), "files")
	old := filepath.Join(dir, "0000-old")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	store, err := openFiles(ctx, ServerConfig{FilesDir: dir, FilesMaxTotal: 4, FilesTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	// The first sweep is at start.
	waitGone(t, old)
	if _, err := store.Put("0000-new", "a.log", 5, strings.NewReader("12345")); err == nil {
		t.Error("the total limit is not set")
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openFiles(ctx, ServerConfig{FilesDir: file, FilesMaxTotal: 1, FilesTTL: time.Hour}); err == nil {
		t.Error("a file as directory is accepted")
	}
}

func TestSweepEvery(t *testing.T) {
	dir := t.TempDir()
	store, err := files.Open(dir, 1<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		sweepEvery(ctx, store, 10*time.Millisecond)
	}()
	// It expires after the first sweep, or is removed by it.
	old := filepath.Join(dir, "0000-old")
	time.Sleep(30 * time.Millisecond)
	if err := os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	waitGone(t, old)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the sweeper did not stop")
	}
}

// The upload route answers 404 until RunServer opens the file store.
func TestRunServerKeepsFiles(t *testing.T) {
	ts := newTestServer(t)
	ts.uploadRun("served", "up-token", v1alpha1.PhaseRunning)

	cfg := testenv.Config(t)
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	api := clientcmdapi.NewConfig()
	api.Clusters["test"] = &clientcmdapi.Cluster{Server: cfg.Host, CertificateAuthorityData: cfg.CAData}
	api.AuthInfos["test"] = &clientcmdapi.AuthInfo{ClientCertificateData: cfg.CertData, ClientKeyData: cfg.KeyData}
	api.Contexts["test"] = &clientcmdapi.Context{Cluster: "test", AuthInfo: "test"}
	api.CurrentContext = "test"
	if err := clientcmd.WriteToFile(*api, kubeconfig); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", kubeconfig)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RunServer(ctx, []string{
			"--harness-versions=nib=v0.14.2", "--namespace=" + ts.ns, "--listen=" + addr, "--files-dir=" + dir,
		})
	}()

	var status int
	for deadline := time.Now().Add(10 * time.Second); status == 0; time.Sleep(20 * time.Millisecond) {
		req, err := http.NewRequest(http.MethodPut, "http://"+addr+"/upload/runs/served/files/a.log", strings.NewReader("abc"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer up-token")
		if resp, err := http.DefaultClient.Do(req); err == nil {
			status = resp.StatusCode
			_ = resp.Body.Close()
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	if status != 201 {
		t.Errorf("upload = %d, want 201", status)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("RunServer = %v", err)
	}
}

func waitGone(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was not removed", path)
		}
	}
}
