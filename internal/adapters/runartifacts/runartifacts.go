// Package runartifacts keeps a run's artifacts from inside its pod, as `cobranch artifacts` does once the job's
// containers end: it archives each artifact's directory and uploads the archive where Cobranch's REST API says.
package runartifacts

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"cobranch.dev/internal/services/jobs"
)

// Keeper keeps a run's artifacts.
type Keeper struct {
	// URL is the run's artifacts in the REST API, and Token the run's own.
	URL, Token string
	// Dir holds each artifact's directory, by the artifact's name, and Workspace the run's workspace, which holds the
	// directory of an artifact whose source is in it.
	Dir, Workspace string
	Client         *http.Client
	Stdout         io.Writer
	// Patience is how long Check tries.
	Patience time.Duration
}

// Keep archives and uploads each artifact, and says what became of each. It fails, once it tried them all, when a
// required one wasn't kept, naming each and why: its directory empty, unreadable, or its upload failed.
func (k Keeper) Keep(ctx context.Context, artifacts []jobs.Artifact) error {
	var missing []string
	for _, a := range artifacts {
		size, err := k.keep(ctx, a)
		if errors.Is(err, fs.ErrPermission) && os.Geteuid() != 0 {
			err = fmt.Errorf("%w: Cobranch reads artifacts as root, which Pod Security level restricted forbids in this namespace", err)
		}
		switch {
		case err != nil && a.Required:
			missing = append(missing, fmt.Sprintf("artifact %s wasn't kept: %v", a.Name, err))
			k.say("%s", missing[len(missing)-1])
		case err != nil:
			k.say("skipped artifact %s: %v", a.Name, err)
		default:
			k.say("kept artifact %s, %d bytes", a.Name, size)
		}
	}
	if len(missing) > 0 {
		return errors.New(strings.Join(missing, "; "))
	}
	return nil
}

// Check fails when the run can't keep its first required artifact from here: it registers the artifact, as Keep will
// again with its size, and connects to where its archive would go. It tries for as long as Patience, since a pod
// starts a moment before its run's token and its namespace's network do.
func (k Keeper) Check(ctx context.Context, artifacts []jobs.Artifact) error {
	i := slices.IndexFunc(artifacts, func(a jobs.Artifact) bool { return a.Required })
	if i < 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, k.Patience)
	defer cancel()
	var reason error
	for {
		err := k.reach(ctx, artifacts[i])
		if err == nil {
			return nil
		}
		// An attempt the deadline cut short says nothing of why the ones before it failed.
		if reason == nil || ctx.Err() == nil {
			reason = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("this run can't keep its artifacts: %w", reason)
		case <-time.After(k.Patience / 15):
		}
	}
}

// reach registers the artifact and connects to the host that takes its archive: the object store's, where it signs
// URLs. The REST API's own answered the registration.
func (k Keeper) reach(ctx context.Context, a jobs.Artifact) error {
	uploadURL, err := k.register(ctx, a, 1)
	if err != nil || uploadURL == "" {
		return err
	}
	address, err := addressOf(uploadURL)
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("reaching the object store: %w", err)
	}
	_ = conn.Close() // it connected, which is all that was asked
	return nil
}

// addressOf is the host and port a URL's requests connect to: its scheme's port when it names none.
func addressOf(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("reading the object store's URL: %w", err)
	}
	return net.JoinHostPort(u.Hostname(), cmp.Or(u.Port(), map[string]string{"http": "80"}[u.Scheme], "443")), nil
}

// say tells the run's log what became of an artifact.
func (k Keeper) say(format string, args ...any) {
	_, _ = fmt.Fprintf(k.Stdout, format+"\n", args...) // stdout is gone; nothing to tell
}

// errEmpty is an artifact's directory that holds nothing.
var errEmpty = errors.New("its directory is empty")

// keep uploads one artifact's archive and answers its size. It archives twice: registering needs the archive's size,
// and no archive is held in memory or on disk.
func (k Keeper) keep(ctx context.Context, a jobs.Artifact) (int64, error) {
	root, inWorkspace, err := k.open(a)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }() // only read; nothing to tell
	var size counter
	switch entries, err := archive(&size, root, !inWorkspace); {
	case err != nil:
		return 0, err
	case entries == 0:
		return 0, errEmpty
	case inWorkspace && int64(size) > a.Size:
		// No volume of its size holds it back there.
		return 0, fmt.Errorf("its archive is %d bytes, more than its size, %d", size, a.Size)
	}
	uploadURL, err := k.register(ctx, a, int64(size))
	if err != nil {
		return 0, err
	}
	body, w := io.Pipe()
	go func() {
		_, err := archive(w, root, !inWorkspace)
		w.CloseWithError(err)
	}()
	return int64(size), k.upload(ctx, uploadURL, a.Name, body, int64(size))
}

// open opens the artifact's directory, and says whether it is in the workspace: its volume, or its source for one in
// the workspace, which no link of the checkout leads out of.
func (k Keeper) open(a jobs.Artifact) (root *os.Root, inWorkspace bool, err error) {
	dir, inWorkspace := strings.CutPrefix(a.Source, k.Workspace+"/")
	if inWorkspace = inWorkspace && k.Workspace != ""; !inWorkspace {
		root, err = os.OpenRoot(filepath.Join(k.Dir, a.Name))
	} else if workspace, wErr := os.OpenRoot(k.Workspace); wErr != nil {
		err = wErr
	} else {
		root, err = workspace.OpenRoot(dir)
		_ = workspace.Close() // only read; nothing to tell
	}
	if err != nil {
		return nil, inWorkspace, fmt.Errorf("opening its directory: %w", err)
	}
	return root, inWorkspace, nil
}

// register registers the artifact and answers the object store's URL that takes its archive, or "" when the REST API
// takes it.
func (k Keeper) register(ctx context.Context, a jobs.Artifact, size int64) (string, error) {
	body, err := json.Marshal(map[string]any{"name": a.Name, "sizeBytes": size})
	if err != nil {
		return "", fmt.Errorf("encoding its registration: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.URL, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("registering it: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+k.Token)
	var registered struct{ UploadURL string }
	return registered.UploadURL, k.do(req, "registering it", &registered)
}

// upload puts the archive at uploadURL, the object store's, or at the REST API with the run's token when there is none.
func (k Keeper) upload(ctx context.Context, uploadURL, name string, body io.Reader, size int64) error {
	url, token := uploadURL, ""
	if url == "" {
		url, token = k.URL+"/"+name+"/content", k.Token
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, body)
	if err != nil {
		return fmt.Errorf("uploading it: %w", err)
	}
	req.ContentLength = size
	// The object store's URL is signed without a content type, and takes none.
	if token != "" {
		req.Header.Set("Content-Type", "application/x-tar")
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return k.do(req, "uploading it", nil)
}

// do sends req and reads its answer into out, when there is one; an answer that isn't a success fails with its status
// and what the server says: a problem's detail, such as the limit that left the artifact no room.
func (k Keeper) do(req *http.Request, doing string, out any) error {
	resp, err := k.Client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", doing, err)
	}
	defer func() { _ = resp.Body.Close() }() // read to its end or abandoned; nothing to tell
	if resp.StatusCode >= http.StatusMultipleChoices {
		said, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10)) // a body that can't be read says nothing more
		var problem struct{ Detail string }
		if json.Unmarshal(said, &problem) == nil && problem.Detail != "" {
			said = []byte(problem.Detail)
		}
		return fmt.Errorf("%s: %s: %s", doing, resp.Status, bytes.TrimSpace(said))
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s: reading the answer: %w", doing, err)
	}
	return nil
}

// counter counts the bytes written to it.
type counter int64

func (c *counter) Write(p []byte) (int, error) {
	*c += counter(len(p))
	return len(p), nil
}

// archive writes root, for its owner and mode, and its files, directories and links as a tar to w, each with its
// owner, and answers how many it holds. It follows no link, and leaves out a volume's lost+found, which is its file
// system's own.
func archive(w io.Writer, root *os.Root, volume bool) (int, error) {
	tw := tar.NewWriter(w)
	entries := 0
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return fmt.Errorf("reading %s: %w", name, err)
		case volume && name == "lost+found" && d.IsDir():
			return fs.SkipDir
		case name != ".":
			entries++
		}
		return add(tw, root, name, d)
	})
	if err != nil {
		return 0, fmt.Errorf("archiving its directory: %w", err)
	}
	if err := tw.Close(); err != nil {
		return 0, fmt.Errorf("ending the archive: %w", err)
	}
	return entries, nil
}

// add writes one of root's entries to the archive.
func add(tw *tar.Writer, root *os.Root, name string, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return fmt.Errorf("reading %s: %w", name, err)
	}
	link := ""
	switch mode := info.Mode(); {
	case mode&fs.ModeSymlink != 0:
		if link, err = root.Readlink(name); err != nil {
			return fmt.Errorf("reading link %s: %w", name, err)
		}
	case !mode.IsRegular() && !mode.IsDir():
		return fmt.Errorf("%s is no file, directory or link", name)
	}
	header, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return fmt.Errorf("describing %s: %w", name, err)
	}
	if header.Name = name; info.IsDir() {
		header.Name += "/"
	}
	if err := tw.WriteHeader(header); err != nil {
		return fmt.Errorf("archiving %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	file, err := root.Open(name)
	if err != nil {
		return fmt.Errorf("opening %s: %w", name, err)
	}
	defer func() { _ = file.Close() }() // only read; nothing to tell
	if _, err := io.Copy(tw, file); err != nil {
		return fmt.Errorf("archiving %s: %w", name, err)
	}
	return nil
}
