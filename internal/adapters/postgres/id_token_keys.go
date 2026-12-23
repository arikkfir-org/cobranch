package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/idtokens"
)

// idTokenKeys is why the ID token keys' queries span organizations.
const idTokenKeys = "the installation's ID token keys belong to no organization"

// IDTokenKeyStore keeps the installation's ID token keys (db/migrations/00101_id_token_keys.sql): idtokens.Store on
// PostgreSQL.
type IDTokenKeyStore struct {
	db *DB
}

// NewIDTokenKeyStore returns the ID token keys' store on pool's database.
func NewIDTokenKeyStore(pool *pgxpool.Pool) *IDTokenKeyStore {
	return &IDTokenKeyStore{db: newDB(pool)}
}

var _ idtokens.Store = (*IDTokenKeyStore)(nil)

// Keys lists the keys, the first to sign first.
func (s *IDTokenKeyStore) Keys(ctx context.Context) ([]idtokens.Key, error) {
	rows, err := s.db.Everywhere(idTokenKeys).IDTokenKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the ID token keys: %w", err)
	}
	return idTokenKeysOf(rows), nil
}

// Change runs decide on the keys under their lock and inserts and deletes what it returns in the same transaction,
// which acts for actor, so the audit log names who replaced a key: uuid.Nil for Cobranch itself.
func (s *IDTokenKeyStore) Change(ctx context.Context, actor uuid.UUID, decide func(keys []idtokens.Key) (idtokens.Changes, error)) error {
	return s.db.Everywhere(idTokenKeys).Transact(ctx, "changing the ID token keys", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockIDTokenKeys(ctx); err != nil {
			return fmt.Errorf("waiting for a turn at the keys: %w", err)
		}
		rows, err := q.IDTokenKeys(ctx)
		if err != nil {
			return fmt.Errorf("listing the keys: %w", err)
		}
		changes, err := decide(idTokenKeysOf(rows))
		if err != nil {
			return err
		}
		for _, k := range changes.Add {
			if err := q.InsertIDTokenKey(ctx, queries.InsertIDTokenKeyParams{ID: k.ID, PublicJwk: k.PublicJWK, PrivateKey: k.SealedPrivateKey,
				SignsFrom: k.SignsFrom}); err != nil {
				return fmt.Errorf("publishing key %s: %w", k.ID, err)
			}
		}
		if len(changes.Remove) == 0 {
			return nil
		}
		if err := q.DeleteIDTokenKeys(ctx, changes.Remove); err != nil {
			return fmt.Errorf("removing %d keys: %w", len(changes.Remove), err)
		}
		return nil
	})
}

func idTokenKeysOf(rows []queries.IDTokenKey) []idtokens.Key {
	keys := make([]idtokens.Key, 0, len(rows))
	for _, r := range rows {
		keys = append(keys, idtokens.Key{ID: r.ID, PublicJWK: r.PublicJwk, SealedPrivateKey: r.PrivateKey, SignsFrom: r.SignsFrom,
			PublishedAt: r.CreatedAt})
	}
	return keys
}
