package adminapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"cobranch.dev/internal/services/modelcatalog"
)

// GetModelCatalog answers the model catalog's state: where its content came from and when, its last failure, and how
// many models it holds of each provider.
func (a api) GetModelCatalog(ctx context.Context, _ GetModelCatalogRequestObject) (GetModelCatalogResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	state, err := a.admin.ModelCatalog(ctx, v)
	if err != nil {
		return nil, fail(err, "model catalog")
	}
	return GetModelCatalog200JSONResponse(modelCatalog(state)), nil
}

// SyncModelCatalog syncs the model catalog now, and answers its state: 409 for an installation that syncs none, 502
// for a sync that failed and changed nothing.
func (a api) SyncModelCatalog(ctx context.Context, _ SyncModelCatalogRequestObject) (SyncModelCatalogResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	state, err := a.admin.SyncModelCatalog(ctx, v)
	var failed *modelcatalog.SyncError
	switch {
	case errors.Is(err, modelcatalog.ErrSyncOff):
		return nil, refuse(http.StatusConflict, "model_catalog.sync_off",
			"This installation syncs no model catalog and stays on its release's: the operator sets models.catalog.url in the chart's values.")
	case errors.As(err, &failed):
		return nil, refuse(http.StatusBadGateway, "model_catalog.sync_failed", "The catalog stays as it was: "+failed.Failure)
	case err != nil:
		return nil, fail(err, "model catalog")
	}
	return SyncModelCatalog201JSONResponse{Body: modelCatalog(state),
		Headers: SyncModelCatalog201ResponseHeaders{Location: BaseURL + "/model-catalog"}}, nil
}

func modelCatalog(s modelcatalog.State) ModelCatalog {
	out := ModelCatalog{Url: s.URL, Source: optional(s.Source), LiteLLMCommit: optional(s.LiteLLMCommit), Failure: optional(s.Failure),
		SyncedAt: optionalTime(s.SyncedAt), FailedAt: optionalTime(s.FailedAt), Providers: make([]ModelCatalogProvider, 0, len(s.Providers))}
	for _, p := range s.Providers {
		out.Providers = append(out.Providers, ModelCatalogProvider{Provider: p.Provider, ListedCount: p.ListedCount, UnlistedCount: p.UnlistedCount})
	}
	return out
}

// optionalTime is t in UTC, or nil when it is zero.
func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	utc := t.UTC()
	return &utc
}
