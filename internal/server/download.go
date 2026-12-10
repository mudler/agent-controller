package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mudler/agent-controller/api/v1alpha1"
	"github.com/mudler/agent-controller/internal/files"
)

// A download link needs no login, so that an agent can fetch it with any HTTP
// client. It names one file of one run, ends after linkTTL and is signed with
// a key that lives as long as the server process. The files come from a
// sandbox: they are only ever sent as a download of unknown type, so that none
// of them runs as a page on the address of the web UI.

// linkTTL is how long a download link works.
const linkTTL = 15 * time.Minute

// RunFile is a file that a run returned. The link is set only when the server
// knows the address to build it on.
type RunFile struct {
	files.Info
	URL          string       `json:"url,omitempty"`
	URLExpiresAt *metav1.Time `json:"urlExpiresAt,omitempty"`
}

// unreadableFiles stands in a run for files that the server cannot list, so
// that they do not look like no files.
var unreadableFiles = files.Skipped{Reason: "the server cannot read the files of this run"}

// linkSigner signs download links. It remembers the runs it signed links for:
// a request is checked against that memory, so that a caller without a valid
// link learns nothing about runs and causes no API request.
type linkSigner struct {
	mu   sync.Mutex
	key  []byte
	runs map[string]linkedRun // by run name
}

type linkedRun struct {
	uid types.UID
	// until is when the last link of the run ends.
	until time.Time
}

func (l *linkSigner) mac(uid types.UID, name, exp string) string {
	h := hmac.New(sha256.New, l.key)
	_, _ = io.WriteString(h, string(uid)+"\n"+name+"\n"+exp)
	return hex.EncodeToString(h.Sum(nil))
}

// remember keeps the run until its links end, and drops the runs that have
// no link left. It makes the key on first use.
func (l *linkSigner) remember(run string, uid types.UID, now, until time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.key == nil {
		l.key = make([]byte, 32)
		_, _ = rand.Read(l.key) // never fails
		l.runs = map[string]linkedRun{}
	}
	for name, r := range l.runs {
		if !now.Before(r.until) {
			delete(l.runs, name)
		}
	}
	l.runs[run] = linkedRun{uid: uid, until: until}
}

// check returns the UID of the run when sig is the signature of this file and
// expiry.
func (l *linkSigner) check(run, name, exp, sig string) (types.UID, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.runs[run]
	if !ok || !hmac.Equal([]byte(l.mac(r.uid, name, exp)), []byte(sig)) {
		return "", false
	}
	return r.uid, true
}

// attachFiles adds the files of run to its view. The list is read each time:
// an upload that began before the run ended can finish after it.
func (s *Store) attachFiles(v *RunView, run *v1alpha1.AgentRun) {
	if s.Files == nil {
		return
	}
	list, skipped, err := s.Files.List(string(run.UID))
	if err != nil {
		log.Printf("listing the files of run %q: %v", run.Name, err)
		v.FilesSkipped = []files.Skipped{unreadableFiles}
		return
	}
	v.FilesSkipped = skipped
	if len(list) == 0 {
		return
	}
	now := s.clock()
	expires := now.Add(linkTTL).Truncate(time.Second)
	exp := strconv.FormatInt(expires.Unix(), 10)
	base := strings.TrimSuffix(s.FilesURL, "/")
	if base != "" {
		s.links.remember(run.Name, run.UID, now, expires)
	}
	for _, info := range list {
		f := RunFile{Info: info}
		if base != "" {
			f.URL = fmt.Sprintf("%s/dl/%s/%s?exp=%s&sig=%s", base,
				url.PathEscape(run.Name), url.PathEscape(info.Name), exp, s.links.mac(run.UID, info.Name, exp))
			f.URLExpiresAt = &metav1.Time{Time: expires}
		}
		v.Files = append(v.Files, f)
	}
}

// mountDownload serves the links, outside the API authentication.
func mountDownload(mux *http.ServeMux, s *Store) {
	mux.HandleFunc("GET /dl/{run}/{name}", s.download)
}

func (s *Store) download(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Referrer-Policy", "no-referrer")
	notFound := newAPIError(http.StatusNotFound, "path", "no such file")
	if s.Files == nil {
		WriteError(w, notFound)
		return
	}

	run, name, q := r.PathValue("run"), r.PathValue("name"), r.URL.Query()
	exp := q.Get("exp")
	uid, signed := s.links.check(run, name, exp, q.Get("sig"))
	until, err := strconv.ParseInt(exp, 10, 64)
	if !signed || err != nil || !s.clock().Before(time.Unix(until, 0)) {
		WriteError(w, newAPIError(http.StatusForbidden, "link", "is not valid or has expired"))
		return
	}

	// The link ends with its run.
	cur := &v1alpha1.AgentRun{}
	if err := s.C.Get(r.Context(), s.key(run), cur); err != nil {
		WriteError(w, fmt.Errorf("getting run: %w", err))
		return
	}
	if cur.UID != uid {
		WriteError(w, notFound)
		return
	}
	f, info, err := s.Files.File(string(uid), name)
	if errors.Is(err, files.ErrNotFound) {
		WriteError(w, notFound)
		return
	}
	if err != nil {
		log.Printf("opening file %q of run %q: %v", name, run, err)
		WriteError(w, err)
		return
	}
	defer func() { _ = f.Close() }()

	// Set before ServeContent, which would else guess the type.
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Name}))
	http.ServeContent(w, r, "", time.Time{}, f)
}
