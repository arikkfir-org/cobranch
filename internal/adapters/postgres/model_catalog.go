package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/modelcatalog"
)

// modelCatalog is why the model catalog's queries span organizations.
const modelCatalog = "the installation's model catalog belongs to no organization"

// ModelCatalogStore keeps the installation's model catalog (db/migrations/00120_model_catalog.sql): modelcatalog.Store
// on PostgreSQL.
type ModelCatalogStore struct {
	db *DB
}

// NewModelCatalogStore returns the model catalog's store on pool's database.
func NewModelCatalogStore(pool *pgxpool.Pool) *ModelCatalogStore {
	return &ModelCatalogStore{db: newDB(pool)}
}

var _ modelcatalog.Store = (*ModelCatalogStore)(nil)

// State reads the catalog's origin, its last failure and its counts by provider.
func (s *ModelCatalogStore) State(ctx context.Context) (modelcatalog.State, error) {
	var state modelcatalog.State
	err := s.db.Everywhere(modelCatalog).Transact(ctx, "reading the model catalog", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.ModelCatalogSync(ctx)
		if err != nil {
			return fmt.Errorf("reading where the catalog came from: %w", err)
		}
		counts, err := q.ModelCatalogCounts(ctx)
		if err != nil {
			return fmt.Errorf("counting the catalog's models: %w", err)
		}
		state = modelcatalog.State{Origin: modelcatalog.Origin{Source: derefString(row.Source), LiteLLMCommit: derefString(row.LitellmCommit),
			ETag: derefString(row.Etag), SyncedAt: derefTime(row.SyncedAt)}, FailedAt: derefTime(row.FailedAt), Failure: derefString(row.Failure)}
		for _, c := range counts {
			state.Providers = append(state.Providers, modelcatalog.ProviderCount{Provider: c.Provider, ListedCount: int(c.ListedCount),
				UnlistedCount: int(c.UnlistedCount)})
		}
		return nil
	})
	if err != nil {
		return modelcatalog.State{}, err
	}
	return state, nil
}

// catalogRow is a model as the replacing queries read it, from a JSON array.
type catalogRow struct {
	Provider        string          `json:"provider"`
	Model           string          `json:"model"`
	InputPrice      int64           `json:"input_price"`
	OutputPrice     int64           `json:"output_price"`
	Prices          json.RawMessage `json:"prices"`
	MaxInputTokens  *int64          `json:"max_input_tokens"`
	MaxOutputTokens *int64          `json:"max_output_tokens"`
	DeprecationDate *string         `json:"deprecation_date"`
}

// Replace makes models the catalog, listed, from origin, and clears its failure, in one transaction that waits its turn
// behind any other replacement: a model it held that models lack stays, unlisted, while an agent of any organization
// runs on it, and goes otherwise. An organization whose default model the catalog doesn't list, before or after, is
// left with none.
func (s *ModelCatalogStore) Replace(ctx context.Context, models []modelcatalog.Model, origin modelcatalog.Origin) error {
	rows := make([]catalogRow, 0, len(models))
	for _, m := range models {
		row := catalogRow{Provider: m.Provider, Model: m.Model, InputPrice: m.InputPrice, OutputPrice: m.OutputPrice, Prices: m.Prices,
			MaxInputTokens: positive(m.MaxInputTokens), MaxOutputTokens: positive(m.MaxOutputTokens)}
		if !m.DeprecationDate.IsZero() {
			day := m.DeprecationDate.Format(time.DateOnly)
			row.DeprecationDate = &day
		}
		rows = append(rows, row)
	}
	listed, err := json.Marshal(rows)
	if err != nil {
		return fmt.Errorf("writing the catalog's models: %w", err)
	}
	syncedAt := origin.SyncedAt
	return s.db.Everywhere(modelCatalog).Transact(ctx, "replacing the model catalog", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.ClearDefaultsOffCatalog(ctx, listed); err != nil {
			return fmt.Errorf("clearing the default models the catalog won't list: %w", err)
		}
		if err := q.LockModelCatalog(ctx); err != nil {
			return fmt.Errorf("waiting for a turn at the catalog: %w", err)
		}
		if err := q.UpsertModelCatalog(ctx, listed); err != nil {
			return fmt.Errorf("writing %d models: %w", len(rows), err)
		}
		if err := q.DropUnlistedModels(ctx, listed); err != nil {
			return fmt.Errorf("dropping the models the catalog no longer lists: %w", err)
		}
		if err := q.SetModelCatalogOrigin(ctx, queries.SetModelCatalogOriginParams{Source: &origin.Source,
			LitellmCommit: nullableString(origin.LiteLLMCommit), Etag: nullableString(origin.ETag), SyncedAt: &syncedAt}); err != nil {
			return fmt.Errorf("recording where the catalog came from: %w", err)
		}
		return nil
	})
}

// Confirm records that the source still serves what the catalog holds, at syncedAt, and clears its failure.
func (s *ModelCatalogStore) Confirm(ctx context.Context, syncedAt time.Time) error {
	if err := s.db.Everywhere(modelCatalog).ConfirmModelCatalog(ctx, &syncedAt); err != nil {
		return fmt.Errorf("recording the catalog's sync: %w", err)
	}
	return nil
}

// Fail records that a sync failed at at, for failure.
func (s *ModelCatalogStore) Fail(ctx context.Context, failure string, at time.Time) error {
	if err := s.db.Everywhere(modelCatalog).FailModelCatalog(ctx, &at, &failure); err != nil {
		return fmt.Errorf("recording the catalog's failed sync: %w", err)
	}
	return nil
}

// positive is n, or nil unless it is above 0.
func positive(n int64) *int64 {
	if n <= 0 {
		return nil
	}
	return &n
}
