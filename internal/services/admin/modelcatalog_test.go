package admin_test

import (
	"context"
	"errors"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/modelcatalog"
)

// fakeModelCatalog is admin.ModelCatalog in memory: Sync counts its calls and fails with syncErr.
type fakeModelCatalog struct {
	state    modelcatalog.State
	syncs    int
	syncErr  error
	stateErr error
}

func (f *fakeModelCatalog) State(context.Context) (modelcatalog.State, error) {
	return f.state, f.stateErr
}

func (f *fakeModelCatalog) Sync(context.Context) (modelcatalog.State, error) {
	f.syncs++
	if f.syncErr != nil {
		return modelcatalog.State{}, f.syncErr
	}
	return f.state, nil
}

func TestModelCatalog(t *testing.T) {
	f := newFixture(t)
	catalog := &fakeModelCatalog{state: modelcatalog.State{URL: "https://catalog.example/models.json"}}
	f.service.SetModelCatalog(catalog)
	ctx := context.Background()

	for _, v := range []auth.User{f.uma, f.max} {
		if _, err := f.service.ModelCatalog(ctx, v); !errors.Is(err, auth.ErrForbidden) {
			t.Errorf("ModelCatalog() for %s = %v, want ErrForbidden", v.DisplayName, err)
		}
		if _, err := f.service.SyncModelCatalog(ctx, v); !errors.Is(err, auth.ErrForbidden) || catalog.syncs != 0 {
			t.Errorf("SyncModelCatalog() for %s = %v after %d syncs, want ErrForbidden and none", v.DisplayName, err, catalog.syncs)
		}
	}
	if got, err := f.service.ModelCatalog(ctx, f.ada); err != nil || got.URL != catalog.state.URL {
		t.Fatalf("ModelCatalog() = %+v, %v, want the catalog's state", got, err)
	}
	if got, err := f.service.SyncModelCatalog(ctx, f.ada); err != nil || got.URL != catalog.state.URL || catalog.syncs != 1 {
		t.Fatalf("SyncModelCatalog() = %+v, %v after %d syncs, want one sync and its state", got, err, catalog.syncs)
	}

	failed := &modelcatalog.SyncError{Failure: "the source answered 503"}
	for _, syncErr := range []error{modelcatalog.ErrSyncOff, failed, errors.New("database down")} {
		catalog.syncErr = syncErr
		if _, err := f.service.SyncModelCatalog(ctx, f.ada); !errors.Is(err, syncErr) {
			t.Errorf("SyncModelCatalog() = %v, want %v", err, syncErr)
		}
	}
	catalog.stateErr = errors.New("database down")
	if _, err := f.service.ModelCatalog(ctx, f.ada); !errors.Is(err, catalog.stateErr) {
		t.Errorf("ModelCatalog() = %v, want the catalog's failure", err)
	}
}
