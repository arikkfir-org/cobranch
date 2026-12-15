package modelcatalog_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/services/modelcatalog"
)

var now = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

// fakeStore is modelcatalog.Store in memory.
type fakeStore struct {
	state    modelcatalog.State
	models   []modelcatalog.Model
	replaces int
	writeErr error
}

func (f *fakeStore) State(context.Context) (modelcatalog.State, error) {
	return f.state, nil
}

func (f *fakeStore) Replace(_ context.Context, models []modelcatalog.Model, origin modelcatalog.Origin) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	f.replaces++
	f.models, f.state.Origin, f.state.FailedAt, f.state.Failure = models, origin, time.Time{}, ""
	counts := map[string]int{}
	for _, m := range models {
		counts[m.Provider]++
	}
	f.state.Providers = nil
	for _, p := range []string{"anthropic", "google"} {
		if counts[p] > 0 {
			f.state.Providers = append(f.state.Providers, modelcatalog.ProviderCount{Provider: p, ListedCount: counts[p]})
		}
	}
	return nil
}

func (f *fakeStore) Confirm(_ context.Context, syncedAt time.Time) error {
	f.state.SyncedAt, f.state.FailedAt, f.state.Failure = syncedAt, time.Time{}, ""
	return f.writeErr
}

func (f *fakeStore) Fail(_ context.Context, failure string, at time.Time) error {
	f.state.FailedAt, f.state.Failure = at, failure
	return f.writeErr
}

// fakeSource is modelcatalog.Source in memory: it answers fetched, or fetchErr, and records the ETag it was sent.
type fakeSource struct {
	fetched  modelcatalog.Fetched
	fetchErr error
	sentETag string
}

func (f *fakeSource) URL() string {
	return "https://catalog.example/models.json"
}

func (f *fakeSource) Fetch(_ context.Context, etag string) (modelcatalog.Fetched, error) {
	f.sentETag = etag
	return f.fetched, f.fetchErr
}

func model(provider, name string) modelcatalog.Model {
	return modelcatalog.Model{Provider: provider, Model: name, InputPrice: 3_000_000, OutputPrice: 15_000_000, Prices: []byte(`{}`), Listed: true}
}

func TestSeed(t *testing.T) {
	takenAt := now.Add(-24 * time.Hour)
	snapshot := modelcatalog.Snapshot{LiteLLMCommit: "abc", TakenAt: takenAt, Models: []modelcatalog.Model{model("anthropic", "claude-opus-5-5")}}
	tests := []struct {
		name   string
		held   modelcatalog.Origin
		seeded bool
	}{
		{name: "never synced", seeded: true},
		{name: "synced before the snapshot was taken", held: modelcatalog.Origin{Source: "https://catalog.example/models.json", SyncedAt: takenAt.Add(-time.Hour)}, seeded: true},
		{name: "synced after the snapshot was taken", held: modelcatalog.Origin{Source: "https://catalog.example/models.json", SyncedAt: takenAt.Add(time.Hour)}},
		{name: "seeded from the same snapshot", held: modelcatalog.Origin{Source: modelcatalog.SourceBundled, LiteLLMCommit: "abc", SyncedAt: takenAt}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeStore{state: modelcatalog.State{Origin: tt.held}}
			seeded, err := modelcatalog.NewService(store).Seed(context.Background(), snapshot)
			if err != nil || seeded != tt.seeded {
				t.Fatalf("Seed() = %v, %v, want %v", seeded, err, tt.seeded)
			}
			want := tt.held
			if tt.seeded {
				want = modelcatalog.Origin{Source: modelcatalog.SourceBundled, LiteLLMCommit: "abc", SyncedAt: takenAt}
			}
			if store.state.Origin != want || (store.replaces == 1) != tt.seeded {
				t.Errorf("the catalog is from %+v after %d replaces, want %+v", store.state.Origin, store.replaces, want)
			}
		})
	}
}

func TestSyncOff(t *testing.T) {
	store := &fakeStore{}
	service := modelcatalog.NewService(store)
	if _, err := service.Sync(context.Background()); !errors.Is(err, modelcatalog.ErrSyncOff) {
		t.Errorf("Sync() without a source = %v, want ErrSyncOff", err)
	}
	if state, err := service.State(context.Background()); err != nil || state.URL != "" {
		t.Errorf("State() without a source = %+v, %v, want no URL", state, err)
	}
}

// syncCase is one sync: the catalog it starts from, what the source answers, and what the sync must leave.
type syncCase struct {
	name     string
	held     modelcatalog.State
	fetched  modelcatalog.Fetched
	fetchErr error
	// sentETag is what the sync must send; failure, the failure it must record, empty for none.
	sentETag string
	failure  string
	// origin is the catalog's after the sync; replaced, whether the sync replaced its models.
	origin   modelcatalog.Origin
	replaced bool
}

func syncCases() []syncCase {
	url := "https://catalog.example/models.json"
	bundled := modelcatalog.Origin{Source: modelcatalog.SourceBundled, LiteLLMCommit: "abc", SyncedAt: now.Add(-time.Hour)}
	synced := modelcatalog.Origin{Source: url, ETag: `"v1"`, SyncedAt: now.Add(-time.Hour)}
	both := []string{"anthropic", "google"}
	file := modelcatalog.Fetched{ETag: `"v2"`, Providers: both, Models: []modelcatalog.Model{model("anthropic", "claude-opus-5-5"), model("google", "gemini-3-pro")}}
	heldBoth := []modelcatalog.ProviderCount{{Provider: "anthropic", ListedCount: 20}, {Provider: "google", ListedCount: 40}}
	return []syncCase{
		{name: "the first sync from the URL sends no ETag", held: modelcatalog.State{Origin: bundled, Providers: heldBoth}, fetched: file,
			origin: modelcatalog.Origin{Source: url, ETag: `"v2"`, SyncedAt: now}, replaced: true},
		{name: "a changed file replaces the catalog", held: modelcatalog.State{Origin: synced, Providers: heldBoth}, fetched: file, sentETag: `"v1"`,
			origin: modelcatalog.Origin{Source: url, ETag: `"v2"`, SyncedAt: now}, replaced: true},
		{name: "an unchanged file confirms the catalog", held: modelcatalog.State{Origin: synced, Providers: heldBoth},
			fetched: modelcatalog.Fetched{NotModified: true}, sentETag: `"v1"`, origin: modelcatalog.Origin{Source: url, ETag: `"v1"`, SyncedAt: now}},
		{name: "a source that fails changes nothing", held: modelcatalog.State{Origin: synced, Providers: heldBoth},
			fetchErr: errors.New("the source answered 503"), sentETag: `"v1"`, failure: "the source answered 503", origin: synced},
		{name: "a file without models changes nothing", held: modelcatalog.State{Origin: bundled, Providers: heldBoth},
			fetched: modelcatalog.Fetched{Providers: both}, failure: "the file lists no model of the providers Cobranch has adapters for", origin: bundled},
		{name: "a file without a provider's models changes nothing", held: modelcatalog.State{Origin: bundled, Providers: heldBoth},
			fetched: modelcatalog.Fetched{Providers: both, Models: file.Models[:1]}, failure: "the file lists no model of google, of which the catalog lists 40", origin: bundled},
		{name: "a provider the source doesn't read may go", held: modelcatalog.State{Origin: bundled, Providers: append(heldBoth, modelcatalog.ProviderCount{Provider: "retired", ListedCount: 3})},
			fetched: file, origin: modelcatalog.Origin{Source: url, ETag: `"v2"`, SyncedAt: now}, replaced: true},
		{name: "a provider of only unlisted models may have none", held: modelcatalog.State{Origin: bundled, Providers: []modelcatalog.ProviderCount{{Provider: "google", UnlistedCount: 1}}},
			fetched: modelcatalog.Fetched{Providers: both, Models: file.Models[:1]}, origin: modelcatalog.Origin{Source: url, SyncedAt: now}, replaced: true},
	}
}

func TestSync(t *testing.T) {
	for _, tt := range syncCases() {
		t.Run(tt.name, func(t *testing.T) {
			store, source := &fakeStore{state: tt.held}, &fakeSource{fetched: tt.fetched, fetchErr: tt.fetchErr}
			service := modelcatalog.NewService(store).WithSource(source)
			service.SetClock(func() time.Time { return now })
			state, err := service.Sync(context.Background())
			var failed *modelcatalog.SyncError
			switch {
			case tt.failure == "" && err != nil:
				t.Fatalf("Sync() = %v, want no error", err)
			case tt.failure != "" && (!errors.As(err, &failed) || failed.Failure != tt.failure):
				t.Fatalf("Sync() = %v, want a SyncError for %q", err, tt.failure)
			}
			if source.sentETag != tt.sentETag {
				t.Errorf("the sync sent ETag %q, want %q", source.sentETag, tt.sentETag)
			}
			if store.state.Origin != tt.origin || (store.replaces == 1) != tt.replaced || store.state.Failure != tt.failure {
				t.Errorf("the catalog is from %+v, failing for %q, after %d replaces; want %+v, failing for %q, replaced %v",
					store.state.Origin, store.state.Failure, store.replaces, tt.origin, tt.failure, tt.replaced)
			}
			if tt.failure == "" && (state.URL != source.URL() || state.Origin != tt.origin) {
				t.Errorf("Sync() answered %+v, want the catalog's state with its URL", state)
			}
		})
	}
}

func TestSyncFailures(t *testing.T) {
	store := &fakeStore{state: modelcatalog.State{Origin: modelcatalog.Origin{Source: modelcatalog.SourceBundled, SyncedAt: now}}}
	source := &fakeSource{fetchErr: errors.New(strings.Repeat("é", 600))}
	service := modelcatalog.NewService(store).WithSource(source)
	var failed *modelcatalog.SyncError
	if _, err := service.Sync(context.Background()); !errors.As(err, &failed) || len(failed.Failure) > 1000+len("…") ||
		!strings.HasSuffix(failed.Failure, "é…") {
		t.Errorf("Sync() = %v, want the failure cut to 1000 bytes at a character's start", err)
	}

	store.writeErr = errors.New("database down")
	source.fetchErr = nil
	source.fetched = modelcatalog.Fetched{Providers: []string{"anthropic"}, Models: []modelcatalog.Model{model("anthropic", "claude-opus-5-5")}}
	if _, err := service.Sync(context.Background()); !errors.Is(err, store.writeErr) || errors.As(err, &failed) {
		t.Errorf("Sync() = %v, want the store's failure, not a SyncError", err)
	}
	source.fetchErr = errors.New("the source answered 503")
	if _, err := service.Sync(context.Background()); !errors.Is(err, store.writeErr) || errors.As(err, &failed) {
		t.Errorf("Sync() = %v, want the store's failure to record the failed sync", err)
	}
}

func TestValidName(t *testing.T) {
	tests := []struct {
		name  string
		valid bool
	}{
		{"claude-opus-5-5", true},
		{"gpt-5.2-pro-2026-03-01", true},
		{"", false},
		{"two words", false},
		{"tab\there", false},
		{strings.Repeat("m", 200), true},
		{strings.Repeat("m", 201), false},
		{string([]byte{0xff}), false},
	}
	for _, tt := range tests {
		if got := modelcatalog.ValidName(tt.name); got != tt.valid {
			t.Errorf("ValidName(%q) = %v, want %v", tt.name, got, tt.valid)
		}
	}
}
