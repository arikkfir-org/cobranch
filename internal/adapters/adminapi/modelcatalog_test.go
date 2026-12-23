package adminapi

import (
	"context"
	"testing"
	"time"

	"cobranch.dev/internal/services/modelcatalog"
)

// fakeModelCatalog is admin.ModelCatalog in memory: Sync returns its state, or syncErr, and counts its calls.
type fakeModelCatalog struct {
	state   modelcatalog.State
	syncs   int
	syncErr error
}

func (f *fakeModelCatalog) State(context.Context) (modelcatalog.State, error) {
	return f.state, nil
}

func (f *fakeModelCatalog) Sync(context.Context) (modelcatalog.State, error) {
	f.syncs++
	if f.syncErr != nil {
		return modelcatalog.State{}, f.syncErr
	}
	return f.state, nil
}

func TestGetModelCatalog(t *testing.T) {
	f := newFixture(t)
	check(t, f.call(&f.olivia, "GET", "/v1/model-catalog", ""), 403, "auth.forbidden")
	check(t, f.call(nil, "GET", "/v1/model-catalog", ""), 401, "auth.unauthenticated")

	rec := f.call(&f.ada, "GET", "/v1/model-catalog", "")
	check(t, rec, 200, "")
	if got := decode[ModelCatalog](t, rec.Body.Bytes()); got.Url != "" || got.Source != nil || got.SyncedAt != nil || got.Providers == nil {
		t.Errorf("GET /v1/model-catalog before any sync = %s, want no URL, no source and an empty list", rec.Body)
	}

	// Times travel in UTC, whatever zone the domain holds them in.
	takenAt := time.Date(2026, 12, 15, 11, 6, 40, 0, time.FixedZone("IST", 2*3600))
	f.catalog.state = modelcatalog.State{
		Origin: modelcatalog.Origin{Source: modelcatalog.SourceBundled, LiteLLMCommit: "b8de3d1474db57d36b2cf0e43b79af6f20cf1503", SyncedAt: takenAt},
		URL:    "https://catalog.example/models.json", FailedAt: takenAt.Add(time.Hour), Failure: "the source answered 503",
		Providers: []modelcatalog.ProviderCount{{Provider: "anthropic", ListedCount: 24, UnlistedCount: 1}},
	}
	rec = f.call(&f.ada, "GET", "/v1/model-catalog", "")
	check(t, rec, 200, "")
	got := decode[ModelCatalog](t, rec.Body.Bytes())
	if got.Url != f.catalog.state.URL || deref(got.Source) != "bundled" || deref(got.LiteLLMCommit) != f.catalog.state.LiteLLMCommit ||
		got.SyncedAt == nil || got.SyncedAt.Location() != time.UTC || !got.SyncedAt.Equal(takenAt) ||
		got.FailedAt == nil || !got.FailedAt.Equal(takenAt.Add(time.Hour)) || deref(got.Failure) != f.catalog.state.Failure {
		t.Errorf("GET /v1/model-catalog = %s, want the bundled snapshot, its sync in UTC and the last failure", rec.Body)
	}
	if len(got.Providers) != 1 || got.Providers[0] != (ModelCatalogProvider{Provider: "anthropic", ListedCount: 24, UnlistedCount: 1}) {
		t.Errorf("the providers are %+v, want anthropic's counts", got.Providers)
	}
}

func TestSyncModelCatalog(t *testing.T) {
	f := newFixture(t)
	check(t, f.call(&f.olivia, "POST", "/v1/model-catalog/sync", ""), 403, "auth.forbidden")
	check(t, f.call(nil, "POST", "/v1/model-catalog/sync", ""), 401, "auth.unauthenticated")
	if f.catalog.syncs != 0 {
		t.Fatal("a refused caller synced the catalog")
	}

	syncedAt := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	f.catalog.state = modelcatalog.State{Origin: modelcatalog.Origin{Source: "https://catalog.example/models.json", SyncedAt: syncedAt},
		URL: "https://catalog.example/models.json"}
	rec := f.call(&f.ada, "POST", "/v1/model-catalog/sync", "")
	check(t, rec, 201, "")
	got := decode[ModelCatalog](t, rec.Body.Bytes())
	if f.catalog.syncs != 1 || deref(got.Source) != f.catalog.state.URL || got.SyncedAt == nil || !got.SyncedAt.Equal(syncedAt) ||
		rec.Header().Get("Location") != "/v1/model-catalog" {
		t.Errorf("POST /v1/model-catalog/sync = %s at %q after %d syncs; want one sync, its state, at /v1/model-catalog",
			rec.Body, rec.Header().Get("Location"), f.catalog.syncs)
	}

	f.catalog.syncErr = modelcatalog.ErrSyncOff
	check(t, f.call(&f.ada, "POST", "/v1/model-catalog/sync", ""), 409, "model_catalog.sync_off")
	f.catalog.syncErr = &modelcatalog.SyncError{Failure: "the source answered 503"}
	rec = f.call(&f.ada, "POST", "/v1/model-catalog/sync", "")
	check(t, rec, 502, "model_catalog.sync_failed")
	if problem := decode[Problem](t, rec.Body.Bytes()); problem.Detail == nil || *problem.Detail != "The catalog stays as it was: the source answered 503" {
		t.Errorf("the failed sync's detail is %v, want the failure", problem.Detail)
	}
}
