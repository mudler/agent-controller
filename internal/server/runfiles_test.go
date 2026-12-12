package server

import (
	"bytes"
	"context"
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
	if _, blobs, raw, isErr := ts.runFiles(sess, "limited", eleven[:10]...); isErr || len(blobs) != 10 {
		t.Errorf("10 names = %v, %d attachments, %s", isErr, len(blobs), raw)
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

func TestByteSize(t *testing.T) {
	for n, want := range map[int64]string{
		64 << 20: "64 MiB", 1 << 30: "1 GiB", 1536 << 20: "1536 MiB", 4 << 10: "4 KiB", 1000000: "1000000 bytes",
	} {
		if got := byteSize(n); got != want {
			t.Errorf("byteSize(%d) = %q, want %q", n, got, want)
		}
	}
}
