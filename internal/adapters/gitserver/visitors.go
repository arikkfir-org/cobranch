package gitserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// A visitor reads a commit, a tree or a blob only while a live ref, one of the repository's branches or tags, names or
// reaches it: a branch deleted, archived or rewritten since takes its commits out of a visitor's reach, though the
// repository keeps them for its readers. Git's own uploadpack.allowReachableSHA1InWant holds a fetch to that for
// commits alone, in protocol v0 alone, and lets any tree or blob through by its name, so the Git server checks a
// visitor's wants itself (unreached), before upload-pack runs, and a visitor's fetch speaks v0 (protocolEnv).

// maxWantsSize is how much of a visitor's fetch the Git server reads for its wants: far more than the want lines of a
// fetch of every ref of a large repository take.
const maxWantsSize = 8 << 20

// objectName is the full name of an object, in SHA-1 or SHA-256.
var objectName = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// readWants reads the wants of a fetch in protocol v0 from body: the objects its want lines name, up to the flush
// packet that ends them. It returns them with the whole body, what it read followed by the rest. A request in protocol
// v2 has none to read, since a delimiter packet ends its command first, and upload-pack, which speaks v0 to a visitor,
// refuses it.
func readWants(body io.Reader) ([]string, io.Reader, error) {
	var read bytes.Buffer
	r := io.TeeReader(io.LimitReader(body, maxWantsSize), &read)
	var wants []string
	for {
		var size [4]byte
		if _, err := io.ReadFull(r, size[:]); err != nil {
			return nil, nil, fmt.Errorf("reading a packet line's size: %w", err)
		}
		n, err := strconv.ParseUint(string(size[:]), 16, 16)
		if err != nil {
			return nil, nil, fmt.Errorf("reading a packet line's size %q: %w", size, err)
		}
		if n < 4 { // a flush, delimiter or response-end packet
			return wants, io.MultiReader(&read, body), nil
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(r, line); err != nil {
			return nil, nil, fmt.Errorf("reading a packet line: %w", err)
		}
		if want, ok := strings.CutPrefix(string(line), "want "); ok {
			name, _, _ := strings.Cut(strings.TrimSuffix(want, "\n"), " ") // the first want line carries capabilities
			wants = append(wants, name)
		}
	}
}

// unreached returns the first of wants that no ref of the repository at dir names or reaches, or "" when they name or
// reach them all. A want that isn't an object's full name counts as unreached, and so does a tree or a blob that no ref
// names, since a fetch wants one only as a ref's target.
func (s *Server) unreached(ctx context.Context, dir string, wants []string) (string, error) {
	if len(wants) == 0 {
		return "", nil
	}
	for _, want := range wants {
		if !objectName.MatchString(want) {
			return want, nil
		}
	}
	listed := strings.Join(wants, "\n") + "\n"
	if want, err := s.unnamed(ctx, dir, listed, wants); want != "" || err != nil {
		return want, err
	}
	// What rev-list lists is what the wants reach and no ref does: an unreached want first among them, or its ancestor.
	out, err := s.read(ctx, dir, strings.NewReader(listed), "rev-list", "--stdin", "--not", "--all")
	if err != nil {
		return "", err
	}
	reaching := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		reaching[strings.TrimSpace(line)] = true
	}
	for _, want := range wants {
		if reaching[want] {
			return want, nil
		}
	}
	return "", nil
}

// unnamed returns the first of wants, listed one a line, that is no commit and that no ref of the repository at dir
// names, or "" when there is none. A missing object is one, which cat-file answers "<name> missing" for.
func (s *Server) unnamed(ctx context.Context, dir, listed string, wants []string) (string, error) {
	types, err := s.read(ctx, dir, strings.NewReader(listed), "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return "", err
	}
	kinds := strings.Split(strings.TrimSuffix(string(types), "\n"), "\n")
	if len(kinds) != len(wants) {
		return "", fmt.Errorf("git cat-file answered %d types for %d wants", len(kinds), len(wants))
	}
	var tips map[string]bool
	for i, kind := range kinds {
		if kind == "commit" {
			continue
		}
		if tips == nil {
			if tips, err = s.tips(ctx, dir); err != nil {
				return "", err
			}
		}
		if !tips[wants[i]] {
			return wants[i], nil
		}
	}
	return "", nil
}

// tips lists the objects the repository at dir's refs name: their targets, and an annotated tag's object.
func (s *Server) tips(ctx context.Context, dir string) (map[string]bool, error) {
	out, err := s.read(ctx, dir, nil, "for-each-ref", "--format=%(objectname)%0a%(*objectname)")
	if err != nil {
		return nil, err
	}
	tips := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		if name := strings.TrimSpace(line); name != "" {
			tips[name] = true
		}
	}
	return tips, nil
}

// errPacket is message as Git's ERR packet, which its client shows as the remote's error.
func errPacket(message string) string {
	return pktLine("ERR upload-pack: " + message + "\n")
}

// notOurRef is Git's own message for a want that its refs neither name nor reach.
func notOurRef(want string) string {
	return "not our ref " + want
}

// mayWant checks a visitor's wants of a fetch over HTTPS in the repository at dir, and reports whether its fetch goes
// on. Anonymous wanting what no ref reaches gets a challenge, since Git sends its credential only once asked: a
// reader's client that fetched as nobody so far then asks again as the reader, as an agent's fetch of an archived
// branch's head by its name does. A visitor with a credential of its own gets Git's refusal.
func (s *Server) mayWant(w http.ResponseWriter, r *http.Request, req request, dir string, wants []string) bool {
	if !req.visiting {
		return true
	}
	want, err := s.unreached(r.Context(), dir, wants)
	switch {
	case err != nil:
		slog.ErrorContext(r.Context(), "Checking a visitor's wants failed", "repository", req.repo.ID, "error", err)
		http.Error(w, "the repository could not be read", http.StatusInternalServerError)
	case want == "":
		return true
	case req.viewer.User.ID == auth.AnonymousID:
		challenge(w)
	default:
		w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
		noCache(w)
		_, _ = io.WriteString(w, errPacket(notOurRef(want))) // a client gone away gets nothing more
	}
	return false
}

// checkedWants is what upload-pack reads of a visitor's fetch over SSH: the client's side, once its wants are checked
// (unreached). A fetch that wants what no ref reaches gets Git's refusal from it instead, and upload-pack a flush
// packet alone, a fetch of nothing, with which it ends as a listing of refs does.
type checkedWants struct {
	// ctx is the session's, which Read, called by io.Copy, has no other way to take.
	ctx    context.Context
	s      *Server
	dir    string
	client io.Reader
	// ch is the session's channel, on which the client reads upload-pack's side, and a refusal.
	ch io.Writer
	// checked is what upload-pack reads, once the wants are checked.
	checked io.Reader
	// refused is whether the client got a refusal.
	refused atomic.Bool
}

// Read reads the client's side for upload-pack, checking the fetch's wants first.
func (c *checkedWants) Read(p []byte) (int, error) {
	if c.checked == nil {
		c.checked = c.check()
	}
	n, err := c.checked.Read(p)
	switch {
	case errors.Is(err, io.EOF):
		return n, io.EOF // as it is, which io.Copy compares with
	case err != nil:
		return n, fmt.Errorf("reading the client's side: %w", err)
	}
	return n, nil
}

// check reads the fetch's wants and returns what upload-pack reads: the client's side whole, or a flush packet once
// the client has Git's refusal.
func (c *checkedWants) check() io.Reader {
	wants, rest, err := readWants(c.client)
	if err != nil {
		c.refuse("the fetch's packet lines can't be read")
		return strings.NewReader("0000")
	}
	want, err := c.s.unreached(c.ctx, c.dir, wants)
	switch {
	case err != nil:
		slog.ErrorContext(c.ctx, "Checking a visitor's wants failed", "error", err)
		c.refuse("the repository could not be read")
	case want != "":
		c.refuse(notOurRef(want))
	default:
		return rest
	}
	return strings.NewReader("0000")
}

// refuse sends the client message as Git's ERR packet.
func (c *checkedWants) refuse(message string) {
	c.refused.Store(true)
	_, _ = io.WriteString(c.ch, errPacket(message)) // a client gone away reads nothing
}

// resolveFor resolves ref in o's repository as resolve does, and for a visitor only to a commit a live ref names or
// reaches (unreached), or code.ErrRefNotFound.
func (s *Server) resolveFor(ctx context.Context, o objects, ref string) (string, error) {
	commit, err := s.resolve(ctx, o.dir, ref)
	if err != nil || !o.visiting {
		return commit, err
	}
	want, err := s.unreached(ctx, o.dir, []string{commit})
	if err != nil {
		return "", err
	}
	if want != "" {
		return "", code.ErrRefNotFound
	}
	return commit, nil
}
