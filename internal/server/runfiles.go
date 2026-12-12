package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mudler/agent-controller/internal/files"
)

// An MCP caller gets the files of a run as attachments of a tool result, for
// a client that cannot use a download link. They are held in memory and sent
// in one answer, several times their size while it is encoded. So one call is
// limited, only one runs at a time, and its answer has a write deadline. The
// files come from a sandbox and are not trusted.

const (
	// maxAttachFiles is how many files one call can name.
	maxAttachFiles = 10
	// defaultAttachMax limits the bytes of one call, see Store.FilesAttachMax.
	defaultAttachMax int64 = 64 << 20
	// defaultAttachWait is how long a call waits for the one before it.
	defaultAttachWait = 30 * time.Second
	// defaultAttachTimeout is how long the caller has to read the answer.
	defaultAttachTimeout = 2 * time.Minute
)

var errAttachBusy = newAPIError(http.StatusTooManyRequests, "server",
	"busy with another get_run_files call, try again later")

// attachSlot is held from the start of a get_run_files call until the HTTP
// response with its files is written, which is after the tool has returned.
// So the slot is taken in the tool and freed by the handler around the MCP
// server, and the two meet in an attachHold in the request context.
type attachSlot struct {
	s    *Store
	busy chan struct{}
}

type attachHold struct {
	w http.ResponseWriter
	// held is guarded: one request of an old protocol version can hold a
	// batch of calls, which run at the same time.
	mu   sync.Mutex
	held bool
}

type attachHoldKey struct{}

func newAttachSlot(s *Store) *attachSlot {
	return &attachSlot{s: s, busy: make(chan struct{}, 1)}
}

// wrap frees the slot that a request took, after next has written the answer.
func (a *attachSlot) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hold := &attachHold{w: w}
		defer func() {
			hold.mu.Lock()
			defer hold.mu.Unlock()
			if hold.held {
				<-a.busy
			}
		}()
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), attachHoldKey{}, hold)))
	})
}

// acquire takes the slot for the request of ctx, waiting a limited time. A
// request gets it once: a second call in the same request would wait for an
// answer that waits for that call.
func (a *attachSlot) acquire(ctx context.Context) error {
	hold, ok := ctx.Value(attachHoldKey{}).(*attachHold)
	if !ok {
		return errors.New("no request to attach files to")
	}
	hold.mu.Lock()
	defer hold.mu.Unlock()
	if hold.held {
		return errAttachBusy
	}
	wait := time.NewTimer(cmp.Or(a.s.attachWait, defaultAttachWait))
	defer wait.Stop()
	select {
	case a.busy <- struct{}{}:
		hold.held = true
		if a.s.attachTaken != nil {
			a.s.attachTaken()
		}
		return nil
	case <-wait.C:
		return errAttachBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

// deadline bounds the time to write the answer of the request of ctx, so that
// a caller who stops reading cannot keep the slot or the memory. The HTTP
// server removes the deadline before the next request of the connection.
func (a *attachSlot) deadline(ctx context.Context) {
	hold, ok := ctx.Value(attachHoldKey{}).(*attachHold)
	if !ok {
		return
	}
	until := time.Now().Add(cmp.Or(a.s.attachTimeout, defaultAttachTimeout))
	if err := http.NewResponseController(hold.w).SetWriteDeadline(until); err != nil {
		log.Printf("setting the write deadline of run files: %v", err)
	}
}

// attachedFiles is the text of a get_run_files result: what is attached, in
// the order of the attachments, and what is not.
type attachedFiles struct {
	Run     string          `json:"run"`
	Files   []files.Info    `json:"files"`
	Skipped []files.Skipped `json:"skipped"`
}

// RunFiles returns the named files of a run as embedded resources, after one
// text that lists them. A file that cannot be attached is listed as skipped
// and does not fail the call.
func (s *Store) RunFiles(ctx context.Context, id *Identity, run string, names []string) (*mcp.CallToolResult, error) {
	cur, err := s.getRun(ctx, id, run)
	if err != nil {
		return nil, err
	}
	if len(names) == 0 || len(names) > maxAttachFiles {
		return nil, newAPIError(http.StatusUnprocessableEntity, "names", fmt.Sprintf("must name 1 to %d files", maxAttachFiles))
	}
	limit := cmp.Or(s.FilesAttachMax, defaultAttachMax)
	out := attachedFiles{Run: cur.Name, Files: []files.Info{}, Skipped: []files.Skipped{}}
	var attached []mcp.Content
	var total int64
	for i, name := range names {
		if slices.Contains(names[:i], name) {
			continue
		}
		info, data, reason, err := s.readRunFile(string(cur.UID), name, limit-total)
		if err != nil {
			log.Printf("reading file %q of run %q: %v", name, cur.Name, err)
			reason = "the server cannot read the file"
		}
		switch reason {
		case "":
		case overLimit:
			out.Skipped = append(out.Skipped, files.Skipped{Name: name, Reason: "over the " + byteSize(limit) + " limit of one call"})
			continue
		default:
			out.Skipped = append(out.Skipped, files.Skipped{Name: name, Reason: reason})
			continue
		}
		total += info.Size
		out.Files = append(out.Files, info)
		attached = append(attached, &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
			URI:      "agent-run://" + url.PathEscape(cur.Name) + "/" + url.PathEscape(info.Name),
			MIMEType: info.Type,
			Blob:     data,
		}})
	}
	res, _, _ := result(out, nil)
	res.Content = append(res.Content, attached...)
	return res, nil
}

// overLimit is the reason of readRunFile for a file larger than the room.
const overLimit = "over the limit"

// missingReason says why a run has no file of this name: the reason of its
// launcher when it listed the file as skipped.
func (s *Store) missingReason(uid, name string) string {
	const missing = "no such file"
	if s.Files == nil {
		return missing
	}
	_, skipped, err := s.Files.List(uid)
	if err != nil {
		log.Printf("listing the skipped files of run UID %q: %v", uid, err)
		return missing
	}
	for _, k := range skipped {
		if k.Name == name {
			return cmp.Or(k.Reason, missing)
		}
	}
	return missing
}

// readRunFile reads a stored file of at most room bytes. A reason says why
// the file is not returned.
func (s *Store) readRunFile(uid, name string, room int64) (files.Info, []byte, string, error) {
	if s.Files == nil {
		return files.Info{}, nil, s.missingReason(uid, name), nil
	}
	f, info, err := s.Files.File(uid, name)
	if errors.Is(err, files.ErrNotFound) {
		return files.Info{}, nil, s.missingReason(uid, name), nil
	}
	if err != nil {
		return files.Info{}, nil, "", err
	}
	defer func() { _ = f.Close() }()
	if info.Size > room {
		return files.Info{}, nil, overLimit, nil
	}
	data := make([]byte, info.Size)
	if _, err := io.ReadFull(f, data); err != nil {
		return files.Info{}, nil, "", err
	}
	return info, data, "", nil
}

// byteSize writes n in the largest binary unit that holds it exactly.
func byteSize(n int64) string {
	for _, u := range []struct {
		size int64
		name string
	}{{1 << 30, "GiB"}, {1 << 20, "MiB"}, {1 << 10, "KiB"}} {
		if n%u.size == 0 {
			return fmt.Sprintf("%d %s", n/u.size, u.name)
		}
	}
	return fmt.Sprintf("%d bytes", n)
}
