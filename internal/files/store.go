// Package files keeps the files that worker runs return, on local disk and
// within fixed limits. Names and contents come from a sandbox and are not
// trusted.
//
// On disk, <dir>/<run>/f/<name> is a complete file, <dir>/<run>/skipped.json
// lists what the run did not return, and <dir>/.tmp holds uploads in progress.
// One process owns the directory at a time.
package files

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Limits of one file and of one run. The limit of all runs together is given to Open.
const (
	MaxFileBytes int64 = 64 << 20
	MaxRunFiles        = 40
	MaxRunBytes  int64 = 256 << 20
)

const (
	maxSkipped      = 100
	maxSkippedName  = 128
	maxSkippedCause = 200

	tmpDir      = ".tmp"
	filesDir    = "f"
	skippedFile = "skipped.json"
)

// Info describes a stored file.
type Info struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Type string `json:"type"`
}

// Skipped is a file that a run did not return.
type Skipped struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Errors of the store.
var (
	ErrName     = errors.New("invalid run or file name")
	ErrTooLarge = errors.New("file is too large")
	ErrRunFull  = errors.New("run has no room for more files")
	ErrFull     = errors.New("file store is full")
	ErrShort    = errors.New("body does not match the declared size")
	ErrExists   = errors.New("file already exists")
	ErrNotFound = errors.New("file not found")
)

var (
	namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	runPattern  = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
)

// types is fixed: the MIME database of the host must not decide how a file
// from a sandbox is served.
var types = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
	".mp4":  "video/mp4",
	".webm": "video/webm",
	".html": "text/html; charset=utf-8",
	".log":  "text/plain; charset=utf-8",
	".txt":  "text/plain; charset=utf-8",
	".md":   "text/plain; charset=utf-8",
}

// ValidName reports whether name can be the name of a stored file.
func ValidName(name string) bool { return namePattern.MatchString(name) }

func info(name string, size int64) Info {
	t, ok := types[strings.ToLower(filepath.Ext(name))]
	if !ok {
		t = "application/octet-stream"
	}
	return Info{Name: name, Size: size, Type: t}
}

// Store is safe for concurrent use.
type Store struct {
	dir      string
	maxTotal int64
	ttl      time.Duration
	now      func() time.Time

	mu    sync.Mutex
	runs  map[string]*runFiles
	total int64 // bytes of stored files and of uploads in progress
}

// runFiles maps file names to sizes.
type runFiles struct {
	stored  map[string]int64
	pending map[string]int64 // reserved by uploads in progress
}

func (r *runFiles) count() int { return len(r.stored) + len(r.pending) }

func (r *runFiles) bytes() (n int64) {
	for _, size := range r.stored {
		n += size
	}
	for _, size := range r.pending {
		n += size
	}
	return n
}

// Open reads the store in dir, which it creates if necessary, and removes the
// partial files of a previous process. maxTotal limits the bytes of all runs.
// A run expires ttl after the last change of its directory: its first file or
// its last SetSkipped.
func Open(dir string, maxTotal int64, ttl time.Duration) (*Store, error) {
	s := &Store{dir: dir, maxTotal: maxTotal, ttl: ttl, now: time.Now, runs: map[string]*runFiles{}}
	tmp := filepath.Join(dir, tmpDir)
	if err := os.RemoveAll(tmp); err != nil {
		return nil, fmt.Errorf("remove partial files: %w", err)
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, fmt.Errorf("create the file store: %w", err)
	}
	runs, err := s.runDirs()
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		entries, err := os.ReadDir(filepath.Join(dir, run, filesDir))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read run %s: %w", run, err)
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !ValidName(e.Name()) {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				return nil, fmt.Errorf("read run %s: %w", run, err)
			}
			s.run(run).stored[e.Name()] = fi.Size()
			s.total += fi.Size()
		}
	}
	return s, nil
}

// runDirs lists the run directories. Other entries in dir are left alone.
func (s *Store) runDirs() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("read the file store: %w", err)
	}
	var runs []string
	for _, e := range entries {
		if e.IsDir() && runPattern.MatchString(e.Name()) {
			runs = append(runs, e.Name())
		}
	}
	return runs, nil
}

// run returns the entry of a run, and adds it if necessary. s.mu must be held.
func (s *Store) run(run string) *runFiles {
	r := s.runs[run]
	if r == nil {
		r = &runFiles{stored: map[string]int64{}, pending: map[string]int64{}}
		s.runs[run] = r
	}
	return r
}

// expired reports whether the run has a directory and whether it is older than
// the ttl.
func (s *Store) expired(run string) (exists, expired bool, err error) {
	fi, err := os.Lstat(filepath.Join(s.dir, run))
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, s.now().Sub(fi.ModTime()) > s.ttl, nil
}

// remove deletes a run that has no upload in progress. s.mu must be held.
func (s *Store) remove(run string) error {
	if err := os.RemoveAll(filepath.Join(s.dir, run)); err != nil {
		return fmt.Errorf("remove run %s: %w", run, err)
	}
	if r := s.runs[run]; r != nil {
		s.total -= r.bytes()
		delete(s.runs, run)
	}
	return nil
}

// restartExpired removes an expired run before a write to it, which would
// otherwise be accepted and never listed. s.mu must be held.
func (s *Store) restartExpired(run string) error {
	if r := s.runs[run]; r != nil && len(r.pending) > 0 {
		return nil
	}
	_, expired, err := s.expired(run)
	if err != nil || !expired {
		return err
	}
	return s.remove(run)
}

// Put stores the size bytes of r as the file name of run. The file is listed
// only when all its bytes are stored. A body that fails, ends early or is
// longer than size gives ErrShort and stores nothing.
func (s *Store) Put(run, name string, size int64, r io.Reader) (Info, error) {
	if !runPattern.MatchString(run) || !ValidName(name) {
		return Info{}, ErrName
	}
	if size < 0 {
		return Info{}, ErrShort
	}
	if size > MaxFileBytes {
		return Info{}, ErrTooLarge
	}
	if err := s.reserve(run, name, size); err != nil {
		return Info{}, err
	}
	stored := false
	// Deferred, so that a panic in r also frees the space.
	defer func() {
		if !stored {
			s.release(run, name)
		}
	}()

	tmp, err := s.receive(size, r)
	if err != nil {
		return Info{}, err
	}
	if err := s.commit(run, name, tmp); err != nil {
		_ = os.Remove(tmp)
		return Info{}, err
	}
	stored = true
	return info(name, size), nil
}

// reserve takes the room for a file before its body is read, so that uploads
// at the same time cannot pass a limit together.
func (s *Store) reserve(run, name string, size int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.restartExpired(run); err != nil {
		return err
	}
	var count int
	var used int64
	if r := s.runs[run]; r != nil {
		_, stored := r.stored[name]
		_, pending := r.pending[name]
		if stored || pending {
			return ErrExists
		}
		count, used = r.count(), r.bytes()
	}
	if count >= MaxRunFiles || size > MaxRunBytes-used {
		return ErrRunFull
	}
	if size > s.maxTotal-s.total {
		return ErrFull
	}
	s.run(run).pending[name] = size
	s.total += size
	return nil
}

func (s *Store) release(run, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[run]
	s.total -= r.pending[name]
	delete(r.pending, name)
	if r.count() == 0 {
		delete(s.runs, run)
	}
}

// receive writes exactly size bytes of r to a new partial file.
func (s *Store) receive(size int64, r io.Reader) (path string, err error) {
	f, err := os.CreateTemp(filepath.Join(s.dir, tmpDir), "put-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(f.Name())
			path = ""
		}
	}()

	body := &bodyReader{r: r}
	if _, err := io.CopyN(f, body, size); err != nil {
		if errors.Is(err, io.EOF) || body.err != nil {
			return "", fmt.Errorf("%w: %w", ErrShort, err)
		}
		return "", err
	}
	// The body must end here.
	var extra [1]byte
	switch _, err := io.ReadFull(body, extra[:]); {
	case err == nil:
		return "", ErrShort
	case !errors.Is(err, io.EOF) || body.err != nil:
		return "", fmt.Errorf("%w: %w", ErrShort, err)
	}
	return f.Name(), f.Sync()
}

// bodyReader records a failure of the body, to tell it from a failure of the disk.
type bodyReader struct {
	r   io.Reader
	err error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}

// commit moves a complete partial file into its run.
func (s *Store) commit(run, name, tmp string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(s.dir, run, filesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	r := s.runs[run]
	r.stored[name] = r.pending[name]
	delete(r.pending, name)
	return nil
}

// SetSkipped replaces the list of files that the run did not return. It keeps
// the first 100 entries and cuts long names and reasons.
func (s *Store) SetSkipped(run string, skipped []Skipped) error {
	if !runPattern.MatchString(run) {
		return ErrName
	}
	n := min(len(skipped), maxSkipped)
	kept := make([]Skipped, 0, n)
	for _, k := range skipped[:n] {
		kept = append(kept, Skipped{Name: cut(k.Name, maxSkippedName), Reason: cut(k.Reason, maxSkippedCause)})
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.restartExpired(run); err != nil {
		return err
	}
	dir := filepath.Join(s.dir, run)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Join(s.dir, tmpDir), "skipped-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // fails after the rename
	_, err = f.Write(data)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, skippedFile))
}

// cut returns at most n bytes of s as valid UTF-8.
func cut(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	if len(s) <= n {
		return s
	}
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// List returns the files of a run, sorted by name, and what it skipped. Both
// are empty for an unknown or expired run.
func (s *Store) List(run string) ([]Info, []Skipped, error) {
	if !runPattern.MatchString(run) {
		return nil, nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exists, expired, err := s.expired(run)
	if err != nil || !exists || expired {
		return nil, nil, err
	}

	var files []Info
	if r := s.runs[run]; r != nil {
		for name, size := range r.stored {
			files = append(files, info(name, size))
		}
		slices.SortFunc(files, func(a, b Info) int { return strings.Compare(a.Name, b.Name) })
	}

	var skipped []Skipped
	data, err := os.ReadFile(filepath.Join(s.dir, run, skippedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return files, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(data, &skipped); err != nil {
		return nil, nil, fmt.Errorf("read the skipped list of run %s: %w", run, err)
	}
	return files, skipped, nil
}

// File opens a stored file. The caller closes it.
func (s *Store) File(run, name string) (*os.File, Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Only names that Put accepted are in the index, so no other path is opened.
	r := s.runs[run]
	if r == nil {
		return nil, Info{}, ErrNotFound
	}
	size, ok := r.stored[name]
	if !ok {
		return nil, Info{}, ErrNotFound
	}
	exists, expired, err := s.expired(run)
	if err != nil {
		return nil, Info{}, err
	}
	if !exists || expired {
		return nil, Info{}, ErrNotFound
	}
	f, err := os.Open(filepath.Join(s.dir, run, filesDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Info{}, ErrNotFound
	}
	if err != nil {
		return nil, Info{}, err
	}
	return f, info(name, size), nil
}

// Sweep removes expired runs and returns how many it removed. A run with an
// upload in progress stays until the next call.
func (s *Store) Sweep() (removed int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runs, err := s.runDirs()
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, run := range runs {
		if r := s.runs[run]; r != nil && len(r.pending) > 0 {
			continue
		}
		_, expired, err := s.expired(run)
		if err == nil && expired {
			if err = s.remove(run); err == nil {
				removed++
			}
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return removed, errors.Join(errs...)
}
