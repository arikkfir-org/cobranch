package artifacts_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/artifacts/artifactstest"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
)

// quotas answers every organization's limits as they are.
type quotas limits.Limits

func (q quotas) Organization(context.Context, uuid.UUID) (limits.Limits, error) {
	return limits.Limits(q), nil
}

func upload(name, content string) artifacts.Upload {
	return artifacts.Upload{Name: name, Body: strings.NewReader(content), Size: int64(len(content))}
}

// storedFile is what an upload makes: a file, or a refusal.
type storedFile struct {
	err       error
	code      string // a validation error's
	exceeded  *limits.ExceededError
	title     string
	mediaType string
}

// matches says whether err is the refusal it names, or none when it names none.
func (w storedFile) matches(err error) bool {
	var verr *orgs.ValidationError
	var exceeded *limits.ExceededError
	switch {
	case w.code != "":
		return errors.As(err, &verr) && verr.Code == w.code
	case w.exceeded != nil:
		return errors.As(err, &exceeded) && *exceeded == *w.exceeded
	default:
		return errors.Is(err, w.err)
	}
}

func TestStoreFile(t *testing.T) {
	t.Parallel()
	hidden := func(up artifacts.Upload) artifacts.Upload { up.Size = -1; return up }
	stopped := errors.New("the connection broke")
	for _, tc := range []struct {
		name   string
		up     artifacts.Upload
		viewer func(f *fixture) artifacts.Viewer
		want   storedFile
	}{
		{name: "a log", up: upload(" crash.log ", "it broke\n"), want: storedFile{title: "crash.log", mediaType: "text/plain"}},
		{name: "a picture", up: upload("Screen.PNG", "\x89PNG\x00"), want: storedFile{title: "Screen.PNG", mediaType: "image/png"}},
		{name: "anything else", up: upload("core.gz", "\x1f\x8b\x00"), want: storedFile{title: "core.gz", mediaType: "application/octet-stream"}},
		{name: "one as large as a file may be, of an unsaid size", up: hidden(upload("a.txt", strings.Repeat("a", 20))), want: storedFile{title: "a.txt", mediaType: "text/plain"}},
		{name: "one said too large", up: upload("a.txt", strings.Repeat("a", 21)), want: storedFile{exceeded: &limits.ExceededError{Kind: limits.KindArtifactFile, Limit: 20, Adding: 21}}},
		{name: "one too large that doesn't say so", up: hidden(upload("a.txt", strings.Repeat("a", 90))),
			want: storedFile{exceeded: &limits.ExceededError{Kind: limits.KindArtifactFile, Limit: 20, Adding: 21}}},
		{name: "none", up: upload("a.txt", ""), want: storedFile{code: "artifact.file_empty"}},
		{name: "without a name", up: upload("  ", "a"), want: storedFile{code: "artifact.title_invalid"}},
		{name: "one that stops", up: artifacts.Upload{Name: "a.txt", Body: io.MultiReader(strings.NewReader("a"), iotest.ErrReader(stopped)), Size: 9},
			want: storedFile{err: artifacts.ErrUploadInterrupted}},
		{name: "a job's", up: upload("a.txt", "a"), viewer: func(f *fixture) artifacts.Viewer {
			return artifacts.Viewer{Principal: auth.Principal{ID: f.build, Kind: auth.KindJob, DisplayName: "build"}}
		}, want: storedFile{err: auth.ErrForbidden}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, files := newFixture(t), &artifactstest.Files{}
			f.service.WithFiles(files).WithLimits(quotas{ArtifactFileSize: 20, ArtifactsPerOrganization: 100})
			v := f.max
			if tc.viewer != nil {
				v = tc.viewer(f)
			}
			got, limit, err := f.service.StoreFile(t.Context(), v, f.acme, tc.up)
			if !tc.want.matches(err) {
				t.Fatalf("StoreFile() = %v, want %+v", err, tc.want)
			}
			if tc.want.title == "" {
				if files.Count() != 0 {
					t.Error("a refused file was stored")
				}
				return
			}
			a, first := got.Artifact, got.First
			if a.Title != tc.want.title || a.Kind != artifacts.KindFile || a.RepoID != uuid.Nil || a.Owner.ID != v.ID || first.MediaType != tc.want.mediaType ||
				first.File.Key != artifacts.FileKey(f.acme, a.ID, 1) || limit != 100 {
				t.Errorf("StoreFile() = %+v, %d", got, limit)
			}
		})
	}
}

func TestStoreFileRefusals(t *testing.T) {
	t.Parallel()
	t.Run("no room left", func(t *testing.T) {
		t.Parallel()
		f, files := newFixture(t), &artifactstest.Files{}
		usedBytes, err := f.store.UsedBytes(t.Context(), f.acme)
		if err != nil {
			t.Fatal(err)
		}
		f.service.WithFiles(files).WithLimits(quotas{ArtifactsPerOrganization: usedBytes + 3})
		up := upload("a.txt", "four")
		up.Size = -1
		want := limits.ExceededError{Kind: limits.KindArtifacts, Limit: usedBytes + 3, Used: usedBytes, Adding: 4}
		var exceeded *limits.ExceededError
		if _, _, err := f.service.StoreFile(t.Context(), f.max, f.acme, up); !errors.As(err, &exceeded) || *exceeded != want || files.Count() != 0 {
			t.Errorf("StoreFile() = %v with %d files, want %v with none", err, files.Count(), &want)
		}
	})
	t.Run("no store", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		if _, _, err := f.service.StoreFile(t.Context(), f.max, f.acme, upload("a.txt", "a")); !errors.Is(err, artifacts.ErrFilesUnavailable) {
			t.Errorf("StoreFile() = %v, want %v", err, artifacts.ErrFilesUnavailable)
		}
	})
	t.Run("more uploads than a server takes", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.service.WithFiles(&artifactstest.Files{})
		send, results := make(chan struct{}), make(chan error)
		// Each upload is held once it reads its body, so all of them are under way before the last one starts.
		for range 16 {
			reading := make(chan struct{})
			go func() {
				_, _, err := f.service.StoreFile(t.Context(), f.max, f.acme, artifacts.Upload{Name: "a.txt", Body: &heldBody{reading: reading, send: send}, Size: 1})
				results <- err
			}()
			<-reading
		}
		if _, _, err := f.service.StoreFile(t.Context(), f.max, f.acme, upload("a.txt", "a")); !errors.Is(err, artifacts.ErrFilesBusy) {
			t.Errorf("StoreFile() of one too many = %v, want %v", err, artifacts.ErrFilesBusy)
		}
		close(send)
		for range 16 {
			if err := <-results; err != nil {
				t.Errorf("StoreFile() of a held upload = %v", err)
			}
		}
		if _, _, err := f.service.StoreFile(t.Context(), f.max, f.acme, upload("a.txt", "a")); err != nil {
			t.Errorf("StoreFile() once they ended = %v", err)
		}
	})
}

func TestCheckFile(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.service.WithFiles(&artifactstest.Files{})
	if err := f.service.CheckFile(t.Context(), f.max, f.acme, "a.txt"); err != nil {
		t.Errorf("CheckFile() = %v", err)
	}
	f.service.WithLimits(quotas{ArtifactsPerOrganization: 1})
	err := f.service.CheckFile(t.Context(), f.max, f.acme, "a.txt")
	if exceeded, ok := errors.AsType[*limits.ExceededError](err); !ok || exceeded.Kind != limits.KindArtifacts {
		t.Errorf("CheckFile() without room = %v, want an exceeded limit", err)
	}
}

// heldBody is a body of one byte, which says when it is first read and arrives once send closes.
type heldBody struct {
	reading chan struct{}
	send    <-chan struct{}
	sent    bool
}

func (b *heldBody) Read(p []byte) (int, error) {
	if b.sent {
		return 0, io.EOF
	}
	close(b.reading)
	<-b.send
	b.sent = true
	return copy(p, "a"), nil
}

// A file an agent's task adds is whoever assigned the task's, as every artifact it makes.
func TestStoreFileOnTask(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.service.WithFiles(&artifactstest.Files{})
	got, _, err := f.service.StoreFile(f.onTask(t.Context(), f.max.ID), f.scout, f.acme, upload("a.txt", "a"))
	if err != nil {
		t.Fatal(err)
	}
	roles := []uuid.UUID{}
	for _, g := range got.Grants {
		if g.RoleID == auth.RoleArtifactOwner {
			roles = append(roles, g.PrincipalID)
		}
	}
	if got.Artifact.Owner.ID != f.max.ID || got.Artifact.Agent.ID != f.scout.ID || got.Artifact.TaskID != f.task || !slices.Equal(roles, []uuid.UUID{f.max.ID}) {
		t.Errorf("StoreFile() on a task = %+v", got)
	}
}

func TestRaw(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.service.WithFiles(&artifactstest.Files{})
	n, limit, err := f.service.StoreFile(t.Context(), f.max, f.acme, upload("crash.log", "it broke\n"))
	if err != nil {
		t.Fatal(err)
	}
	file, err := f.store.Create(t.Context(), f.max.ID, n, limit)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		viewer artifacts.Viewer
		id     uuid.UUID
		want   string
		err    error
	}{
		{name: "a file, by its owner", viewer: f.max, id: file.ID, want: "it broke\n"},
		{name: "a file, by who it isn't shared with", viewer: f.rita, id: file.ID, err: artifacts.ErrNotFound},
		{name: "a written artifact", viewer: f.max, id: f.report.ID, want: "# Report\n"},
	} {
		_, _, body, err := f.service.Raw(t.Context(), tc.viewer, f.acme, tc.id, 0)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: Raw() = %v, want %v", tc.name, err, tc.err)
		}
		if err != nil {
			continue
		}
		if content, err := io.ReadAll(body); err != nil || string(content) != tc.want {
			t.Errorf("%s: Raw() reads %q, %v; want %q", tc.name, content, err, tc.want)
		}
	}
	_, _, _, err = f.service.AddVersion(t.Context(), f.max, f.acme, file.ID, artifacts.AnyVersion, artifacts.VersionInput{MediaType: artifacts.MediaMarkdown, Body: "# No"})
	if !errors.Is(err, artifacts.ErrFileVersion) {
		t.Errorf("AddVersion() to a file = %v, want %v", err, artifacts.ErrFileVersion)
	}
}
