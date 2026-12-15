package admin

import (
	"context"
	"fmt"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/modelcatalog"
)

// ModelCatalog is what the administration needs of the model catalog's domain: modelcatalog.Service.
type ModelCatalog interface {
	State(ctx context.Context) (modelcatalog.State, error)
	Sync(ctx context.Context) (modelcatalog.State, error)
}

// SetModelCatalog gives the administration the installation's model catalog to show and sync.
func (s *Service) SetModelCatalog(catalog ModelCatalog) {
	s.modelCatalog = catalog
}

// ModelCatalog returns the model catalog's state: where it came from and when, its last failure, and how many models
// it holds of each provider; it takes installation.manage.
func (s *Service) ModelCatalog(ctx context.Context, v auth.User) (modelcatalog.State, error) {
	if err := s.require(ctx, v, PermManage); err != nil {
		return modelcatalog.State{}, err
	}
	state, err := s.modelCatalog.State(ctx)
	if err != nil {
		return modelcatalog.State{}, fmt.Errorf("reading the model catalog: %w", err)
	}
	return state, nil
}

// SyncModelCatalog syncs the model catalog from its URL now, and returns its state; it takes installation.manage.
// modelcatalog.ErrSyncOff for an installation that syncs none, and a *modelcatalog.SyncError for a sync that failed and
// changed nothing.
func (s *Service) SyncModelCatalog(ctx context.Context, v auth.User) (modelcatalog.State, error) {
	if err := s.require(ctx, v, PermManage); err != nil {
		return modelcatalog.State{}, err
	}
	state, err := s.modelCatalog.Sync(ctx)
	if err != nil {
		return modelcatalog.State{}, fmt.Errorf("syncing the model catalog: %w", err)
	}
	return state, nil
}
