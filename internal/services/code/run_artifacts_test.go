package code_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/repos"
)

// archives is code.ArtifactStore in memory: it signs URLs when signs is set, and holds what was written by name.
type archives struct {
	signs   bool
	written map[string][]byte
}

func (a *archives) SignedURL(_ context.Context, _, _ uuid.UUID, name, method string) (string, error) {
	if !a.signs {
		return "", nil
	}
	return "https://store.example/" + name + "?method=" + method, nil
}

func (a *archives) Write(_ context.Context, _, _ uuid.UUID, name string, body io.Reader, size int64) error {
	b, err := io.ReadAll(body)
	if err != nil || int64(len(b)) != size {
		return errors.Join(err, code.ErrArtifactSize)
	}
	a.written[name] = b
	return nil
}

func (a *archives) Open(_ context.Context, _, _ uuid.UUID, name string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(a.written[name])), nil
}

// artifactFixture is a fixture whose service keeps artifacts of up to 100 bytes, for a day unless their job names
// another, of two days at most, with a run in state of a script that keeps image, report and old.
func artifactFixture(signs bool, state jobs.State) (*fixture, *archives, code.Run) {
	f, store := newFixture(), &archives{signs: signs, written: map[string][]byte{}}
	f.service.WithRunArtifacts(store, nil, 100, 24*time.Hour, 48*time.Hour)
	kept := []jobs.Artifact{{Name: "image"}, {Name: "report", SaveOnFailures: true, Retention: jobs.Duration(36 * time.Hour)},
		{Name: "old", Retention: jobs.Duration(72 * time.Hour)}}
	r := f.store.AddRun(f.repo, code.Run{State: state, Definition: jobs.Job{Name: "build", Script: "make", Artifacts: kept}, OrgID: uuid.New(),
		Job: code.Principal{ID: uuid.New(), DisplayName: "build"}})
	return f, store, r
}

func TestRegisterRunArtifact(t *testing.T) {
	var invalid *auth.ValidationError
	tests := []struct {
		name     string
		caller   string
		artifact code.RunArtifact
		signs    bool
		kept     bool
		ended    bool
		wantURL  string
		want     code.RunArtifact
		wantErr  error
		wantAs   any
	}{
		{name: "a store that signs answers a URL", artifact: code.RunArtifact{Name: "image", Size: 100}, signs: true,
			wantURL: "https://store.example/image?method=PUT"},
		{name: "a store that signs none answers no URL", artifact: code.RunArtifact{Name: "image", Size: 1}},
		{name: "another run's token finds none", caller: "another run", artifact: code.RunArtifact{Name: "image", Size: 1}, wantErr: repos.ErrNotFound},
		{name: "a member who reads the run finds none", caller: "a member", artifact: code.RunArtifact{Name: "image", Size: 1}, wantErr: repos.ErrNotFound},
		{name: "nobody finds none", caller: "nobody", artifact: code.RunArtifact{Name: "image", Size: 1}, wantErr: repos.ErrNotFound},
		{name: "a run that ended finds none", ended: true, artifact: code.RunArtifact{Name: "image", Size: 1}, wantErr: repos.ErrNotFound},
		{name: "what the job's file says of it, not the caller", artifact: code.RunArtifact{Name: "report", Size: 1},
			want: code.RunArtifact{Name: "report", Size: 1, SaveOnFailures: true, Retention: 36 * time.Hour}},
		{name: "no longer than the installation's longest", artifact: code.RunArtifact{Name: "old", Size: 1},
			want: code.RunArtifact{Name: "old", Size: 1, Retention: 48 * time.Hour}},
		{name: "one the job's file doesn't keep", artifact: code.RunArtifact{Name: "other", Size: 1}, wantAs: &invalid},
		{name: "a path is no name", artifact: code.RunArtifact{Name: "../image", Size: 1}, wantAs: &invalid},
		{name: "an empty archive", artifact: code.RunArtifact{Name: "image"}, wantAs: &invalid},
		{name: "an archive past the largest", artifact: code.RunArtifact{Name: "image", Size: 101}, wantAs: &invalid},
		{name: "one the run kept already", artifact: code.RunArtifact{Name: "image", Size: 1}, kept: true, wantErr: code.ErrArtifactKept},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := jobs.StateRunning
			if tt.ended {
				state = jobs.StateSucceeded
			}
			f, _, r := artifactFixture(tt.signs, state)
			if tt.kept {
				f.store.Kept = map[uuid.UUID][]string{r.ID: {tt.artifact.Name}}
			}
			url, err := f.service.RegisterRunArtifact(callerContext(t, f, r, tt.caller), f.repo, r.Number, tt.artifact.Name, tt.artifact.Size)
			switch {
			case tt.wantAs != nil:
				if !errors.As(err, tt.wantAs) {
					t.Fatalf("RegisterRunArtifact() error = %v, want a validation error", err)
				}
			case !errors.Is(err, tt.wantErr):
				t.Fatalf("RegisterRunArtifact() error = %v, want %v", err, tt.wantErr)
			case url != tt.wantURL:
				t.Errorf("RegisterRunArtifact() = %q, want %q", url, tt.wantURL)
			}
			got := f.store.Artifacts[r.ID]
			if (len(got) == 1) != (err == nil) || tt.want.Name != "" && !slices.Contains(got, tt.want) {
				t.Errorf("registered %+v after error %v, want %+v", got, err, tt.want)
			}
		})
	}
}

// quotas are every organization's limits, or the failure to read them.
type quotas struct {
	limits.Limits
	err error
}

func (q quotas) Organization(context.Context, uuid.UUID) (limits.Limits, error) {
	return q.Limits, q.err
}

// A run registers within its organization's limit and the installation's: image's 60 bytes are registered already.
func TestRegisterRunArtifactWithinLimits(t *testing.T) {
	broken := errors.New("broken")
	tests := []struct {
		name     string
		quotas   quotas
		wantKind limits.Kind
		wantErr  error
	}{
		{name: "no limits"},
		{name: "at its organization's", quotas: quotas{Limits: limits.Limits{RunArtifactsPerOrganization: 100, RunArtifactsTotal: 100}}},
		{name: "over its organization's", quotas: quotas{Limits: limits.Limits{RunArtifactsPerOrganization: 99}}, wantKind: limits.KindRunArtifacts},
		{name: "over the installation's", quotas: quotas{Limits: limits.Limits{RunArtifactsTotal: 99}}, wantKind: limits.KindRunArtifactsTotal},
		{name: "limits that can't be read", quotas: quotas{err: broken}, wantErr: broken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, store, r := artifactFixture(false, jobs.StateRunning)
			f.service.WithRunArtifacts(store, tt.quotas, 100, 24*time.Hour, 0)
			own := callerContext(t, f, r, "")
			if _, err := f.service.RegisterRunArtifact(own, f.repo, r.Number, "image", 60); tt.wantErr == nil && err != nil {
				t.Fatal(err)
			}
			_, err := f.service.RegisterRunArtifact(own, f.repo, r.Number, "report", 40)
			var exceeded *limits.ExceededError
			switch errors.As(err, &exceeded); {
			case tt.wantKind != "" && (exceeded == nil || *exceeded != (limits.ExceededError{Kind: tt.wantKind, Limit: 99, Used: 60, Adding: 40})),
				tt.wantKind == "" && !errors.Is(err, tt.wantErr):
				t.Fatalf("RegisterRunArtifact() error = %v, want %v or a refusal by %q", err, tt.wantErr, tt.wantKind)
			}
			if registered := len(f.store.Artifacts[r.ID]); (registered == 2) != (err == nil) {
				t.Errorf("%d artifacts registered after error %v", registered, err)
			}
		})
	}
}

func TestWriteRunArtifact(t *testing.T) {
	tests := []struct {
		name    string
		caller  string
		write   string
		body    string
		wantErr error
	}{
		{name: "the run writes what it registered", write: "image", body: "tar"},
		{name: "a body of another size", write: "image", body: "tarball", wantErr: code.ErrArtifactSize},
		{name: "one it never registered", write: "other", body: "tar", wantErr: repos.ErrNotFound},
		{name: "a member finds none", caller: "a member", write: "image", body: "tar", wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, store, r := artifactFixture(false, jobs.StateRunning)
			own := callerContext(t, f, r, "")
			if _, err := f.service.RegisterRunArtifact(own, f.repo, r.Number, "image", 3); err != nil {
				t.Fatal(err)
			}
			err := f.service.WriteRunArtifact(callerContext(t, f, r, tt.caller), f.repo, r.Number, tt.write, bytes.NewBufferString(tt.body))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("WriteRunArtifact() error = %v, want %v", err, tt.wantErr)
			}
			if got := string(store.written["image"]); (got == "tar") != (err == nil) {
				t.Errorf("the store holds %q after error %v", got, err)
			}
		})
	}
}

// An artifact expires its retention, or the installation's, after its run registered it, unless a delivery holds it.
func TestRunArtifactsExpire(t *testing.T) {
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		retention time.Duration
		artifact  code.RunArtifact
		want      time.Time
	}{
		{name: "the installation's retention", retention: 24 * time.Hour, artifact: code.RunArtifact{Name: "image"}, want: at.Add(24 * time.Hour)},
		{name: "its own", retention: 24 * time.Hour, artifact: code.RunArtifact{Name: "image", Retention: 2 * time.Hour}, want: at.Add(2 * time.Hour)},
		{name: "its own, where the installation keeps them", artifact: code.RunArtifact{Name: "image", Retention: 2 * time.Hour}, want: at.Add(2 * time.Hour)},
		{name: "never, where the installation keeps them", artifact: code.RunArtifact{Name: "image"}},
		{name: "never while a delivery holds it", retention: 24 * time.Hour, artifact: code.RunArtifact{Name: "image", Held: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, store, r := artifactFixture(false, jobs.StateSucceeded)
			f.service.WithRunArtifacts(store, nil, 100, tt.retention, 0)
			tt.artifact.CreatedAt = at
			f.store.Artifacts = map[uuid.UUID][]code.RunArtifact{r.ID: {tt.artifact}}
			f.store.Kept = map[uuid.UUID][]string{r.ID: {"image"}}
			list, err := f.service.RunArtifacts(t.Context(), f.max, f.repo, r.Number)
			if err != nil || len(list) != 1 {
				t.Fatalf("RunArtifacts() = %+v, %v", list, err)
			}
			one, _, err := f.service.RunArtifact(t.Context(), f.max, f.repo, r.Number, "image")
			if err != nil {
				t.Fatal(err)
			}
			for _, got := range []*time.Time{list[0].ExpiresAt, one.ExpiresAt} {
				if (got == nil) != tt.want.IsZero() || got != nil && !got.Equal(tt.want) {
					t.Errorf("ExpiresAt = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

func TestReadRunArtifacts(t *testing.T) {
	tests := []struct {
		name     string
		viewer   func(*fixture) code.Viewer
		signs    bool
		open     string
		wantList []string
		wantURL  string
		wantBody string
		wantErr  error
	}{
		{name: "a reader lists what the run kept and reads it", viewer: func(f *fixture) code.Viewer { return f.max }, open: "image",
			wantList: []string{"image"}, wantBody: "tar"},
		{name: "a store that signs answers a URL", viewer: func(f *fixture) code.Viewer { return f.max }, signs: true, open: "image",
			wantList: []string{"image"}, wantURL: "https://store.example/image?method=GET"},
		{name: "one not kept yet isn't there", viewer: func(f *fixture) code.Viewer { return f.max }, open: "report",
			wantList: []string{"image"}, wantErr: repos.ErrNotFound},
		{name: "someone who doesn't read the repository finds no run", viewer: func(f *fixture) code.Viewer { return f.nia }, open: "image",
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, store, r := artifactFixture(tt.signs, jobs.StateSucceeded)
			f.store.Artifacts = map[uuid.UUID][]code.RunArtifact{r.ID: {{Name: "image", Size: 3}, {Name: "report", Size: 3}}}
			f.store.Kept = map[uuid.UUID][]string{r.ID: {"image"}}
			store.written["image"] = []byte("tar")
			v := tt.viewer(f)
			list, err := f.service.RunArtifacts(t.Context(), v, f.repo, r.Number)
			if (err != nil) != (tt.wantList == nil) || len(list) != len(tt.wantList) {
				t.Fatalf("RunArtifacts() = %v, %v, want %v", list, err, tt.wantList)
			}
			_, url, err := f.service.RunArtifact(t.Context(), v, f.repo, r.Number, tt.open)
			if !errors.Is(err, tt.wantErr) || url != tt.wantURL {
				t.Fatalf("RunArtifact() = %q, %v, want %q, %v", url, err, tt.wantURL, tt.wantErr)
			}
			_, body, err := f.service.OpenRunArtifact(t.Context(), v, f.repo, r.Number, tt.open)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("OpenRunArtifact() error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantBody != "" {
				got, _ := io.ReadAll(body)
				if string(got) != tt.wantBody {
					t.Errorf("OpenRunArtifact() body = %q, want %q", got, tt.wantBody)
				}
			}
		})
	}
}
