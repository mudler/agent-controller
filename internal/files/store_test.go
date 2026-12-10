package files

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

const runID = "0b6f2c1e-8a4d-4f0e-9c1a-2d3e4f5a6b7c"

func open(t *testing.T, dir string, maxTotal int64) *Store {
	t.Helper()
	s, err := Open(dir, maxTotal, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func put(s *Store, run, name, body string) (Info, error) {
	return s.Put(run, name, int64(len(body)), strings.NewReader(body))
}

func mustPut(t *testing.T, s *Store, run, name, body string) {
	t.Helper()
	if _, err := put(s, run, name, body); err != nil {
		t.Fatalf("Put %s: %v", name, err)
	}
}

func list(t *testing.T, s *Store, run string) ([]Info, []Skipped) {
	t.Helper()
	files, skipped, err := s.List(run)
	if err != nil {
		t.Fatal(err)
	}
	return files, skipped
}

func names(files []Info) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Name)
	}
	return out
}

func assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	left, err := os.ReadDir(filepath.Join(dir, ".tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("%d partial files left", len(left))
	}
}

// refused is a reader for uploads that must be refused before any read.
type refused struct{ t *testing.T }

func (r refused) Read([]byte) (int, error) {
	r.t.Error("body was read for an upload that must be refused")
	return 0, io.EOF
}

// stalled signals its first Read and then blocks until released, where it fails.
type stalled struct {
	started chan<- struct{}
	release <-chan struct{}
	once    sync.Once
}

func (r *stalled) Read([]byte) (int, error) {
	r.once.Do(func() { r.started <- struct{}{} })
	<-r.release
	return 0, io.ErrUnexpectedEOF
}

// stall starts an upload that holds its reservation until the returned function runs.
func stall(t *testing.T, s *Store, run, name string, size int64) (finish func() error) {
	t.Helper()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := s.Put(run, name, size, &stalled{started: started, release: release})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("Put %s ended before it read the body: %v", name, err)
	}
	return func() error {
		close(release)
		return <-done
	}
}

func TestPutAndList(t *testing.T) {
	s := open(t, t.TempDir(), 1<<20)
	info, err := put(s, runID, "a.log", "abc")
	if err != nil {
		t.Fatal(err)
	}
	want := Info{Name: "a.log", Size: 3, Type: "text/plain; charset=utf-8"}
	if info != want {
		t.Fatalf("Put = %+v, want %+v", info, want)
	}
	mustPut(t, s, runID, "B.txt", "")
	files, skipped := list(t, s, runID)
	if got := names(files); !slices.Equal(got, []string{"B.txt", "a.log"}) || files[1] != want {
		t.Fatalf("List = %+v", files)
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped = %+v", skipped)
	}

	f, got, err := s.File(runID, "a.log")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(f)
	if err != nil || string(body) != "abc" || got != want {
		t.Fatalf("File = %q, %+v, %v", body, got, err)
	}

	for _, c := range [][2]string{{runID, "none"}, {"unknown", "a.log"}, {runID, "../f/a.log"}, {"..", "a.log"}} {
		if _, _, err := s.File(c[0], c[1]); !errors.Is(err, ErrNotFound) {
			t.Errorf("File(%q, %q) = %v, want ErrNotFound", c[0], c[1], err)
		}
	}
	for _, run := range []string{"unknown", "..", ""} {
		if files, skipped := list(t, s, run); len(files) != 0 || len(skipped) != 0 {
			t.Errorf("List(%q) = %+v, %+v", run, files, skipped)
		}
	}
}

func TestValidName(t *testing.T) {
	for _, name := range []string{"a", "A9._-", "shot.png", strings.Repeat("a", 128)} {
		if !ValidName(name) {
			t.Errorf("ValidName(%q) = false", name)
		}
	}
	for _, name := range []string{"", ".", "..", ".hidden", "-a", "_a", "a/b", `a\b`, "/a", "a b", "a\n", "a\x00", "é", strings.Repeat("a", 129)} {
		if ValidName(name) {
			t.Errorf("ValidName(%q) = true", name)
		}
	}
}

func TestPutRefusals(t *testing.T) {
	t.Run("name", func(t *testing.T) {
		root := t.TempDir()
		s := open(t, filepath.Join(root, "store"), 1<<20)
		for _, name := range []string{"../x", ".hidden", "a/b", "", ".."} {
			if _, err := s.Put(runID, name, 1, refused{t}); !errors.Is(err, ErrName) {
				t.Errorf("Put name %q = %v, want ErrName", name, err)
			}
		}
		for _, run := range []string{"", "..", ".tmp", "a/b", "../a", "A", strings.Repeat("a", 65)} {
			if _, err := s.Put(run, "x", 1, refused{t}); !errors.Is(err, ErrName) {
				t.Errorf("Put run %q = %v, want ErrName", run, err)
			}
			if err := s.SetSkipped(run, []Skipped{{Name: "x"}}); !errors.Is(err, ErrName) {
				t.Errorf("SetSkipped run %q = %v, want ErrName", run, err)
			}
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
			t.Fatalf("outside the store: %v, %v", entries, err)
		}
	})

	t.Run("size", func(t *testing.T) {
		s := open(t, t.TempDir(), 1<<40)
		if _, err := s.Put(runID, "big", MaxFileBytes+1, refused{t}); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("Put = %v, want ErrTooLarge", err)
		}
		if _, err := s.Put(runID, "unknown", -1, refused{t}); !errors.Is(err, ErrShort) {
			t.Fatalf("Put of unknown size = %v, want ErrShort", err)
		}
	})

	t.Run("run file count", func(t *testing.T) {
		s := open(t, t.TempDir(), 1<<20)
		for i := range MaxRunFiles {
			mustPut(t, s, runID, fmt.Sprintf("f%d", i), "x")
		}
		if _, err := s.Put(runID, "one-more", 1, refused{t}); !errors.Is(err, ErrRunFull) {
			t.Fatalf("Put = %v, want ErrRunFull", err)
		}
		mustPut(t, s, "other-run", "f0", "x")
	})

	t.Run("run bytes", func(t *testing.T) {
		dir := t.TempDir()
		s := open(t, dir, 1<<40)
		var finish []func() error
		for i := range 4 {
			finish = append(finish, stall(t, s, runID, fmt.Sprintf("f%d", i), MaxFileBytes))
		}
		if _, err := s.Put(runID, "f4", MaxFileBytes, refused{t}); !errors.Is(err, ErrRunFull) {
			t.Errorf("fifth Put = %v, want ErrRunFull", err)
		}
		if _, err := s.Put(runID, "f0", 1, refused{t}); !errors.Is(err, ErrExists) {
			t.Errorf("Put of a name in flight = %v, want ErrExists", err)
		}
		if files, _ := list(t, s, runID); len(files) != 0 {
			t.Errorf("files in flight are listed: %+v", files)
		}
		for _, f := range finish {
			if err := f(); !errors.Is(err, ErrShort) {
				t.Errorf("dropped upload = %v, want ErrShort", err)
			}
		}
		assertNoTemp(t, dir)
		mustPut(t, s, runID, "f0", "x")
	})

	t.Run("total", func(t *testing.T) {
		s := open(t, t.TempDir(), 10)
		mustPut(t, s, runID, "a", "123456")
		if _, err := s.Put("other-run", "b", 11, refused{t}); !errors.Is(err, ErrFull) {
			t.Fatalf("Put of 11 = %v, want ErrFull", err)
		}
		if _, err := s.Put("other-run", "b", 5, refused{t}); !errors.Is(err, ErrFull) {
			t.Fatalf("Put of 5 = %v, want ErrFull", err)
		}
		if files, _ := list(t, s, runID); !slices.Equal(names(files), []string{"a"}) {
			t.Fatalf("List = %+v", files)
		}
		mustPut(t, s, "other-run", "b", "1234")
	})

	t.Run("exists", func(t *testing.T) {
		s := open(t, t.TempDir(), 1<<20)
		mustPut(t, s, runID, "a", "first")
		if _, err := s.Put(runID, "a", 1, refused{t}); !errors.Is(err, ErrExists) {
			t.Fatalf("Put = %v, want ErrExists", err)
		}
		f, _, err := s.File(runID, "a")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if body, _ := io.ReadAll(f); string(body) != "first" {
			t.Fatalf("body = %q", body)
		}
	})
}

func TestConcurrentPutsHoldTheLimits(t *testing.T) {
	// maxTotal 50 with 1-byte files: the run limit binds in one run, the total across runs.
	s := open(t, t.TempDir(), 50)
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			run := "run-a"
			if i%2 == 1 {
				run = "run-b"
			}
			_, err := put(s, run, fmt.Sprintf("f%d", i), "x")
			if err != nil && !errors.Is(err, ErrFull) && !errors.Is(err, ErrRunFull) {
				t.Errorf("Put: %v", err)
			}
		})
	}
	wg.Wait()
	a, _ := list(t, s, "run-a")
	b, _ := list(t, s, "run-b")
	if len(a) > MaxRunFiles || len(b) > MaxRunFiles || len(a)+len(b) != 50 {
		t.Fatalf("stored %d + %d files", len(a), len(b))
	}
}

func TestShortOrLongBody(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, 10)
	cases := map[string]struct {
		size int64
		body io.Reader
	}{
		"short":   {10, strings.NewReader("abcd")},
		"long":    {3, strings.NewReader("abcd")},
		"dropped": {10, io.MultiReader(strings.NewReader("abcd"), failing{})},
		// All the declared bytes arrive, but the body does not end cleanly.
		"unended": {4, io.MultiReader(strings.NewReader("abcd"), failing{})},
	}
	for name, c := range cases {
		if _, err := s.Put(runID, "a", c.size, c.body); !errors.Is(err, ErrShort) {
			t.Errorf("%s: Put = %v, want ErrShort", name, err)
		}
		if files, _ := list(t, s, runID); len(files) != 0 {
			t.Errorf("%s: List = %+v", name, files)
		}
		assertNoTemp(t, dir)
	}
	mustPut(t, s, runID, "a", "0123456789")
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestSetSkipped(t *testing.T) {
	s := open(t, t.TempDir(), 1<<20)
	in := []Skipped{{Name: strings.Repeat("é", 100), Reason: strings.Repeat("r", 300)}, {Name: "../x\xff", Reason: "bad name"}}
	for range 200 {
		in = append(in, Skipped{Name: "n", Reason: "r"})
	}
	if err := s.SetSkipped(runID, in); err != nil {
		t.Fatal(err)
	}
	_, got := list(t, s, runID)
	if len(got) != 100 {
		t.Fatalf("%d entries", len(got))
	}
	if len(got[0].Name) != 128 || !utf8.ValidString(got[0].Name) || len(got[0].Reason) != 200 {
		t.Fatalf("not cut: %d, %d", len(got[0].Name), len(got[0].Reason))
	}
	if got[1] != (Skipped{Name: "../x�", Reason: "bad name"}) {
		t.Fatalf("got[1] = %+v", got[1])
	}
	if len(in[0].Reason) != 300 {
		t.Fatal("SetSkipped changed the caller's slice")
	}
}

func TestSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, 10)
	mustPut(t, s, runID, "a.log", "123456")
	skipped := []Skipped{{Name: "b", Reason: "too large"}}
	if err := s.SetSkipped(runID, skipped); err != nil {
		t.Fatal(err)
	}
	wantFiles, _ := list(t, s, runID)

	s = open(t, dir, 10)
	files, got := list(t, s, runID)
	if !slices.Equal(files, wantFiles) || !slices.Equal(got, skipped) {
		t.Fatalf("List = %+v, %+v", files, got)
	}
	if _, err := s.Put(runID, "c", 5, refused{t}); !errors.Is(err, ErrFull) {
		t.Fatalf("Put = %v, want ErrFull", err)
	}
	mustPut(t, s, runID, "c", "1234")
}

func TestSweep(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, 10)
	mustPut(t, s, runID, "a", "1234567890")
	if err := s.SetSkipped(runID, []Skipped{{Name: "b"}}); err != nil {
		t.Fatal(err)
	}
	// Not a run: a volume root can hold it, and Sweep must leave it.
	other := filepath.Join(dir, "lost+found")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Sweep(); n != 0 || err != nil {
		t.Fatalf("early Sweep = %d, %v", n, err)
	}

	s.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if files, skipped := list(t, s, runID); len(files) != 0 || len(skipped) != 0 {
		t.Fatalf("expired List = %+v, %+v", files, skipped)
	}
	if _, _, err := s.File(runID, "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired File = %v", err)
	}
	if n, err := s.Sweep(); n != 1 || err != nil {
		t.Fatalf("Sweep = %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, runID)); !os.IsNotExist(err) {
		t.Fatalf("run dir: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
	s.now = time.Now
	mustPut(t, s, "other-run", "a", "1234567890")

	leftover := filepath.Join(dir, ".tmp", "put-123")
	if err := os.WriteFile(leftover, bytes.Repeat([]byte("x"), 8), 0o600); err != nil {
		t.Fatal(err)
	}
	open(t, dir, 10)
	assertNoTemp(t, dir)
}

func TestSweepKeepsARunWithAnUpload(t *testing.T) {
	s := open(t, t.TempDir(), 1<<20)
	mustPut(t, s, runID, "a", "x")
	finish := stall(t, s, runID, "b", 1)
	s.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if n, err := s.Sweep(); n != 0 || err != nil {
		t.Errorf("Sweep = %d, %v", n, err)
	}
	_ = finish()
	if n, err := s.Sweep(); n != 1 || err != nil {
		t.Errorf("Sweep = %d, %v", n, err)
	}
}

// A write to an expired run that Sweep has not removed yet starts the run again:
// otherwise the new file is accepted but never listed.
func TestPutIntoExpiredRun(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, 10)
	mustPut(t, s, runID, "a", "1234567890")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, runID), old, old); err != nil {
		t.Fatal(err)
	}
	mustPut(t, s, runID, "b", "1234567890")
	if files, _ := list(t, s, runID); !slices.Equal(names(files), []string{"b"}) {
		t.Fatalf("List = %+v", files)
	}
}

func TestTypes(t *testing.T) {
	s := open(t, t.TempDir(), 1<<20)
	for name, want := range map[string]string{
		"a.png": "image/png", "a.jpg": "image/jpeg", "a.webp": "image/webp", "a.gif": "image/gif",
		"a.mp4": "video/mp4", "a.webm": "video/webm", "a.html": "text/html; charset=utf-8",
		"a.log": "text/plain; charset=utf-8", "a.txt": "text/plain; charset=utf-8", "a.md": "text/plain; charset=utf-8",
		"A.PNG": "image/png", "a.svg": "application/octet-stream", "a.js": "application/octet-stream",
		"png": "application/octet-stream",
	} {
		info, err := put(s, runID, name, "x")
		if err != nil || info.Type != want {
			t.Errorf("%s: type %q, %v, want %q", name, info.Type, err, want)
		}
	}
}
