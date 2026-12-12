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

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mudler/agent-controller/internal/files"
)

// An MCP caller gets the files of a run as attachments of a tool result, for
// a client that cannot use a download link. They are held in memory and sent
// in one answer, so one call is limited. The files come from a sandbox and
// are not trusted.

const (
	// maxAttachFiles is how many files one call can name.
	maxAttachFiles = 10
	// defaultAttachMax limits the bytes of one call, see Store.FilesAttachMax.
	defaultAttachMax int64 = 64 << 20
)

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
	for _, name := range names {
		info, data, reason, err := s.readRunFile(string(cur.UID), name, limit-total)
		if err != nil {
			log.Printf("reading file %q of run %q: %v", name, cur.Name, err)
			return nil, err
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

// readRunFile reads a stored file of at most room bytes. A reason says why
// the file is not returned.
func (s *Store) readRunFile(uid, name string, room int64) (files.Info, []byte, string, error) {
	const missing = "no such file"
	if s.Files == nil {
		return files.Info{}, nil, missing, nil
	}
	f, info, err := s.Files.File(uid, name)
	if errors.Is(err, files.ErrNotFound) {
		return files.Info{}, nil, missing, nil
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
