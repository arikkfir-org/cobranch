package runartifacts

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"cobranch.dev/internal/services/jobs"
)

// Restorer puts the artifacts a run takes into their directories, as `cobranch artifacts-restore` does before the
// job's containers start: it downloads each one's archive from Cobranch's REST API and unpacks it.
type Restorer struct {
	// RunsURL is the repository's runs in the REST API, and Token the run's own.
	RunsURL, Token string
	// Dir holds each taken artifact's directory, by the artifact's name.
	Dir    string
	Client *http.Client
	Stdout io.Writer
	// Patience is how long it tries to reach an archive: a pod starts a moment before its token and its network do.
	Patience time.Duration
}

// Restore unpacks each taken artifact that a run kept. One that can't be restored fails Restore when it is required,
// and is only said otherwise.
func (r Restorer) Restore(ctx context.Context, takes []jobs.TakenArtifact) error {
	for _, t := range takes {
		if t.RunNumber == 0 {
			r.say("no run kept artifact %s: its directory is empty", t.Name)
			continue
		}
		switch err := r.restore(ctx, t); {
		case err != nil && t.Required:
			return fmt.Errorf("restoring artifact %s of run #%d: %w", t.Name, t.RunNumber, err)
		case err != nil:
			r.say("skipped artifact %s of run #%d: %v", t.Name, t.RunNumber, err)
		default:
			r.say("restored artifact %s of run #%d", t.Name, t.RunNumber)
		}
	}
	return nil
}

// say tells the run's log what became of an artifact.
func (r Restorer) say(format string, args ...any) {
	_, _ = fmt.Fprintf(r.Stdout, format+"\n", args...) // stdout is gone; nothing to tell
}

// restore downloads one artifact's archive and unpacks it into its directory.
func (r Restorer) restore(ctx context.Context, t jobs.TakenArtifact) error {
	body, err := r.open(ctx, t)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }() // read to its end or abandoned; nothing to tell
	root, err := os.OpenRoot(filepath.Join(r.Dir, t.Name))
	if err != nil {
		return fmt.Errorf("opening its directory: %w", err)
	}
	defer func() { _ = root.Close() }() // files are closed as they are written; nothing to tell
	return unpack(root, body)
}

// open reads the archive from the REST API, which answers it or sends the client to the object store. It tries for as
// long as Patience.
func (r Restorer) open(ctx context.Context, t jobs.TakenArtifact) (io.ReadCloser, error) {
	url := r.RunsURL + "/" + strconv.FormatInt(t.RunNumber, 10) + "/artifacts/" + t.Name + "/content"
	for deadline := time.Now().Add(r.Patience); ; {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, fmt.Errorf("downloading it: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+r.Token)
		resp, err := r.Client.Do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			return resp.Body, nil
		}
		if err == nil {
			_ = resp.Body.Close() // an answer that isn't the archive; nothing to read
			err = errors.New(resp.Status)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("downloading it: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("downloading it: %w", ctx.Err())
		case <-time.After(r.Patience / 15):
		}
	}
}

// unpack writes a tar's files, directories and links into root, and its "./" entry's mode onto root itself. As root
// it gives each the owner its keeper wrote, as tar does; as anyone else, its own. root keeps every entry inside it: a
// name that leaves it, or one that passes through a link that does, is refused.
func unpack(root *os.Root, archive io.Reader) error {
	return unpackAs(root, archive, os.Geteuid() == 0)
}

// unpackAs is unpack, giving each entry its owner when owned.
func unpackAs(root *os.Root, archive io.Reader, owned bool) error {
	for tr := tar.NewReader(archive); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading the archive: %w", err)
		}
		if err := extract(root, h, tr, owned); err != nil {
			return fmt.Errorf("unpacking %s: %w", h.Name, err)
		}
	}
}

// extract writes one entry of an archive into root, with its mode, and its owner when owned.
func extract(root *os.Root, h *tar.Header, content io.Reader, owned bool) error {
	if h.Name == "./" && !owned {
		return nil // the directory is whoever mounted it's, not this process's to change
	}
	mode := fs.FileMode(h.Mode).Perm() //nolint:gosec // a tar's mode is 12 bits
	var err error
	switch h.Typeflag {
	case tar.TypeDir:
		if !owned {
			// Its owner writes into it, whatever its mode: the files that follow go there. Root needs no such help.
			mode |= 0o700
		}
		err = errors.Join(root.MkdirAll(h.Name, mode), root.Chmod(h.Name, mode))
	case tar.TypeSymlink:
		err = root.Symlink(h.Linkname, h.Name)
	case tar.TypeReg:
		err = write(root, h.Name, mode, content)
	default:
		err = errors.New("it is no file, directory or link")
	}
	if err == nil && owned {
		err = root.Lchown(h.Name, h.Uid, h.Gid)
	}
	if err != nil {
		return fmt.Errorf("writing it: %w", err)
	}
	return nil
}

// write writes a new file of root from content, with mode whatever this process's umask.
func write(root *os.Root, name string, mode fs.FileMode, content io.Reader) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("creating it: %w", err)
	}
	_, err = io.Copy(file, content)
	if err := errors.Join(err, file.Close(), root.Chmod(name, mode)); err != nil {
		return fmt.Errorf("filling it: %w", err)
	}
	return nil
}
