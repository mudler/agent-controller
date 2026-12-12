package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mudler/agent-controller/internal/files"
)

type runFilesText struct {
	Run     string          `json:"run"`
	Files   []files.Info    `json:"files"`
	Skipped []files.Skipped `json:"skipped"`
}

// runFiles calls get_run_files and splits the result into its JSON text, the
// attachments and the error flag. With an error, raw is the error body.
func (ts *testServer) runFiles(sess *mcp.ClientSession, run string, names ...string) (out runFilesText, blobs []*mcp.ResourceContents, raw string, isErr bool) {
	ts.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "get_run_files", Arguments: map[string]any{"run": run, "names": names}})
	if err != nil {
		ts.t.Fatalf("calling get_run_files: %v", err)
	}
	for i, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			if i != 0 {
				ts.t.Errorf("text content at %d", i)
			}
			raw = c.Text
		case *mcp.EmbeddedResource:
			blobs = append(blobs, c.Resource)
		default:
			ts.t.Errorf("content %T", c)
		}
	}
	if !res.IsError {
		out = decodeInto[runFilesText](ts.t, raw)
	}
	return out, blobs, raw, res.IsError
}

func TestMCPGetRunFiles(t *testing.T) {
	ts := newTestServer(t)
	ts.withFiles("attached")
	sess := ts.mcpSession("reader-token")

	out, blobs, raw, isErr := ts.runFiles(sess, "attached", "a.log")
	if isErr {
		t.Fatalf("get_run_files = %s", raw)
	}
	want := files.Info{Name: "a.log", Size: 11, Type: "text/plain; charset=utf-8"}
	if out.Run != "attached" || !slices.Equal(out.Files, []files.Info{want}) || !strings.Contains(raw, `"skipped":[]`) {
		t.Errorf("text = %s", raw)
	}
	if len(blobs) != 1 {
		t.Fatalf("attachments = %d", len(blobs))
	}
	if b := blobs[0]; b.URI != "agent-run://attached/a.log" || b.MIMEType != want.Type || string(b.Blob) != "hello world" {
		t.Errorf("attachment = %q %q %q", b.URI, b.MIMEType, b.Blob)
	}
}

func TestMCPGetRunFilesSkips(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	var err error
	if ts.store.Files, err = files.Open(dir, 1<<30, time.Hour); err != nil {
		t.Fatal(err)
	}
	run := ts.withFiles("partial")
	sess := ts.mcpSession("reader-token")

	missing := files.Skipped{Name: "nope.txt", Reason: "no such file"}
	out, blobs, raw, isErr := ts.runFiles(sess, "partial", "a.log", "nope.txt")
	if isErr || len(blobs) != 1 || !slices.Equal(out.Skipped, []files.Skipped{missing}) {
		t.Errorf("get_run_files = %v, %d attachments, %s", isErr, len(blobs), raw)
	}

	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, string(run.UID)), old, old); err != nil {
		t.Fatal(err)
	}
	out, blobs, raw, isErr = ts.runFiles(sess, "partial", "a.log", "nope.txt")
	wantSkipped := []files.Skipped{{Name: "a.log", Reason: "no such file"}, missing}
	if isErr || len(blobs) != 0 || !slices.Equal(out.Skipped, wantSkipped) || !strings.Contains(raw, `"files":[]`) {
		t.Errorf("expired run = %v, %d attachments, %s", isErr, len(blobs), raw)
	}
}

func TestMCPGetRunFilesLimits(t *testing.T) {
	ts := newTestServer(t)
	run := ts.withFiles("limited")
	sess := ts.mcpSession("reader-token")

	eleven := strings.Split(strings.Repeat("a.log,", 10)+"a.log", ",")
	for what, names := range map[string][]string{"no names": {}, "11 names": eleven} {
		_, blobs, raw, isErr := ts.runFiles(sess, "limited", names...)
		if !isErr || len(blobs) != 0 || !strings.Contains(raw, `"field":"names"`) {
			t.Errorf("%s = %v %s", what, isErr, raw)
		}
	}
	// A repeated name is attached once.
	if out, blobs, raw, isErr := ts.runFiles(sess, "limited", eleven[:10]...); isErr || len(blobs) != 1 || len(out.Files) != 1 {
		t.Errorf("10 times a name = %v, %d attachments, %s", isErr, len(blobs), raw)
	}

	put := func(name string, size int) {
		t.Helper()
		if _, err := ts.store.Files.Put(string(run.UID), name, int64(size), bytes.NewReader(make([]byte, size))); err != nil {
			t.Fatal(err)
		}
	}
	// With no setting the limit of one call is 64 MiB.
	put("first.bin", 40<<20)
	put("second.bin", 40<<20)
	out, blobs, raw, isErr := ts.runFiles(sess, "limited", "first.bin", "second.bin")
	wantSkipped := []files.Skipped{{Name: "second.bin", Reason: "over the 64 MiB limit of one call"}}
	if isErr || len(blobs) != 1 || !slices.Equal(out.Skipped, wantSkipped) {
		t.Fatalf("default limit = %v, %d attachments, %s", isErr, len(blobs), raw)
	}

	// 2 MiB and 1 MiB fill one call exactly. The next byte does not fit,
	// and a file after a skipped one is still tried.
	ts.store.FilesAttachMax = 3 << 20
	put("big.bin", 2<<20)
	put("rest.bin", 1<<20)
	put("other.bin", 2<<20)
	put("one.bin", 1)
	over := "over the 3 MiB limit of one call"
	out, blobs, raw, isErr = ts.runFiles(sess, "limited", "big.bin", "other.bin", "rest.bin", "one.bin")
	wantSkipped = []files.Skipped{{Name: "other.bin", Reason: over}, {Name: "one.bin", Reason: over}}
	if isErr || len(blobs) != 2 || !slices.Equal(out.Skipped, wantSkipped) {
		t.Fatalf("over the limit = %v, %d attachments, %s", isErr, len(blobs), raw)
	}
	if len(blobs[0].Blob) != 2<<20 || len(blobs[1].Blob) != 1<<20 {
		t.Errorf("sizes = %d, %d", len(blobs[0].Blob), len(blobs[1].Blob))
	}
}

func TestMCPGetRunFilesNames(t *testing.T) {
	ts := newTestServer(t)
	ts.withFiles("named")
	sess := ts.mcpSession("reader-token")

	// big.bin is what the launcher of withFiles listed as skipped.
	out, blobs, raw, isErr := ts.runFiles(sess, "named", "../x", "a/b", "../a.log", "big.bin", "../x")
	want := []files.Skipped{
		{Name: "../x", Reason: "no such file"},
		{Name: "a/b", Reason: "no such file"},
		{Name: "../a.log", Reason: "no such file"},
		{Name: "big.bin", Reason: "larger than 64 MiB"},
	}
	if isErr || len(blobs) != 0 || !slices.Equal(out.Skipped, want) {
		t.Errorf("get_run_files = %v, %d attachments, %s", isErr, len(blobs), raw)
	}
}

func TestMCPGetRunFilesUnreadable(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	var err error
	if ts.store.Files, err = files.Open(dir, 1<<30, time.Hour); err != nil {
		t.Fatal(err)
	}
	run := ts.withFiles("broken")
	// A directory in place of the file opens but does not read.
	path := filepath.Join(dir, string(run.UID), "f", "a.log")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	out, blobs, raw, isErr := ts.runFiles(ts.mcpSession("reader-token"), "broken", "a.log", "page.html")
	want := []files.Skipped{{Name: "a.log", Reason: "the server cannot read the file"}}
	if isErr || len(blobs) != 1 || !slices.Equal(out.Skipped, want) {
		t.Errorf("get_run_files = %v, %d attachments, %s", isErr, len(blobs), raw)
	}
}

// stall calls get_run_files on a connection of its own and reads nothing, so
// that the server cannot finish a large answer.
func (ts *testServer) stall(body string) net.Conn {
	ts.t.Helper()
	conn, err := net.Dial("tcp", ts.srv.Listener.Addr().String())
	if err != nil {
		ts.t.Fatal(err)
	}
	ts.t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		ts.t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "POST /mcp HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer reader-token\r\n"+
		"Content-Type: application/json\r\nAccept: application/json, text/event-stream\r\n"+
		"Content-Length: %d\r\n\r\n%s", ts.srv.Listener.Addr(), len(body), body); err != nil {
		ts.t.Fatal(err)
	}
	return conn
}

func filesCall(id int, run, name string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"get_run_files","arguments":{"run":%q,"names":[%q]}}}`, id, run, name)
}

// largeRun is a run with a file that is larger than the buffers of a
// connection.
func (ts *testServer) largeRun(name string) {
	ts.t.Helper()
	run := ts.withFiles(name)
	const size = 32 << 20
	if _, err := ts.store.Files.Put(string(run.UID), "big.mp4", size, bytes.NewReader(make([]byte, size))); err != nil {
		ts.t.Fatal(err)
	}
}

func TestMCPGetRunFilesOneAtATime(t *testing.T) {
	ts := newTestServer(t)
	ts.store.attachWait, ts.store.attachTimeout = 200*time.Millisecond, 5*time.Minute
	ts.largeRun("queued")
	sess := ts.mcpSession("reader-token")

	// Once the answer starts to arrive the tool has returned, but the
	// server still writes, so the slot is taken.
	conn := ts.stall(filesCall(1, "queued", "big.mp4"))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.ReadFull(resp.Body, make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	_, blobs, raw, isErr := ts.runFiles(sess, "queued", "a.log")
	if !isErr || len(blobs) != 0 || !strings.Contains(raw, "busy") {
		t.Errorf("second call = %v %s", isErr, raw)
	}
	// A caller without the scope is refused without waiting.
	if _, _, raw, _ := ts.runFiles(ts.mcpSession("none-token"), "queued", "a.log"); !strings.Contains(raw, "missing runs:read") {
		t.Errorf("no scope = %s", raw)
	}

	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
	ts.store.attachWait = 0
	if _, _, raw, isErr := ts.runFiles(sess, "queued", "a.log"); isErr {
		t.Errorf("after the answer was read = %s", raw)
	}
}

// The deadline starts when the tool returns, so on a slow machine it can end
// while the answer is still encoded, before the first byte is sent, and on a
// fast one in the middle of the answer. The test holds for both.
func TestMCPGetRunFilesWriteDeadline(t *testing.T) {
	ts := newTestServer(t)
	ts.store.attachWait, ts.store.attachTimeout = 25*time.Second, 2*time.Second
	taken := make(chan struct{}, 2) // one for each call
	ts.store.attachTaken = func() { taken <- struct{}{} }
	ts.largeRun("stalled")
	sess := ts.mcpSession("reader-token")

	conn := ts.stall(filesCall(1, "stalled", "big.mp4"))
	select {
	case <-taken:
	case <-time.After(10 * time.Second):
		t.Fatal("the stalled call did not get the slot")
	}

	// Nothing reads the stalled answer, so only the deadline can end it and
	// give the slot to this call.
	if _, _, raw, isErr := ts.runFiles(sess, "stalled", "a.log"); isErr {
		t.Fatalf("call after a stalled reader = %s", raw)
	}

	// The server closed the connection before the end of the answer.
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the stalled answer was not cut off: %v", err)
	}
}

// A request of an old protocol version can hold several calls. Only one of
// them gets files, and the others do not wait for it.
func TestMCPGetRunFilesBatch(t *testing.T) {
	ts := newTestServer(t)
	ts.withFiles("batch")
	body := "[" + filesCall(1, "batch", "a.log") + "," + filesCall(2, "batch", "a.log") + "]"
	req, err := http.NewRequest(http.MethodPost, ts.srv.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer reader-token")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); strings.Count(got, `"blob"`) != 1 || strings.Count(got, "busy with another") != 1 {
		t.Errorf("batch = %s", got)
	}
}

func TestByteSize(t *testing.T) {
	for n, want := range map[int64]string{
		64 << 20: "64 MiB", 1 << 30: "1 GiB", 1536 << 20: "1536 MiB", 4 << 10: "4 KiB", 1000000: "1000000 bytes",
	} {
		if got := byteSize(n); got != want {
			t.Errorf("byteSize(%d) = %q, want %q", n, got, want)
		}
	}
}
