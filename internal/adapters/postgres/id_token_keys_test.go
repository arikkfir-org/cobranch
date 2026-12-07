package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/idtokens"
)

func TestIDTokenKeyStore(t *testing.T) {
	t.Parallel()
	pool := schemaDatabase(t)
	s := NewIDTokenKeyStore(pool)
	ctx := context.Background()
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	key := func(signsFrom time.Time) idtokens.Key {
		id := uuid.Must(uuid.NewV7())
		return idtokens.Key{ID: id, PublicJWK: json.RawMessage(`{"kid": "` + id.String() + `"}`), SealedPrivateKey: []byte("sealed " + id.String()),
			SignsFrom: signsFrom}
	}
	later, first := key(at.Add(time.Hour)), key(at)

	if keys, err := s.Keys(ctx); err != nil || len(keys) != 0 {
		t.Fatalf("Keys() of a new installation = %v, %v, want none", keys, err)
	}
	// What a turn decides to add and remove is applied, and the next turn sees it, the first to sign first.
	if err := s.Change(ctx, func(keys []idtokens.Key) (idtokens.Changes, error) {
		if len(keys) != 0 {
			t.Errorf("the first turn sees %d keys, want none", len(keys))
		}
		return idtokens.Changes{Add: []idtokens.Key{later, first}}, nil
	}); err != nil {
		t.Fatalf("Change() = %v", err)
	}
	keys, err := s.Keys(ctx)
	if err != nil || len(keys) != 2 || keys[0].ID != first.ID || keys[1].ID != later.ID {
		t.Fatalf("Keys() = %v, %v, want the two keys in signing order", keys, err)
	}
	if got := keys[0]; string(got.SealedPrivateKey) != string(first.SealedPrivateKey) || !got.SignsFrom.Equal(first.SignsFrom) {
		t.Errorf("Keys()[0] = %+v, want what was published", got)
	}
	var published struct {
		KeyID string `json:"kid"`
	}
	if err := json.Unmarshal(keys[0].PublicJWK, &published); err != nil || published.KeyID != first.ID.String() {
		t.Errorf("Keys()[0]'s public half names %q, %v; want %s", published.KeyID, err, first.ID)
	}
	if err := s.Change(ctx, func(keys []idtokens.Key) (idtokens.Changes, error) {
		return idtokens.Changes{Remove: []uuid.UUID{keys[0].ID}}, nil
	}); err != nil {
		t.Fatalf("Change() = %v", err)
	}
	if keys, err := s.Keys(ctx); err != nil || len(keys) != 1 || keys[0].ID != later.ID {
		t.Fatalf("Keys() after removing the first = %v, %v, want the later key alone", keys, err)
	}
	// A turn that fails changes nothing.
	failure := errors.New("no key today")
	if err := s.Change(ctx, func([]idtokens.Key) (idtokens.Changes, error) { return idtokens.Changes{}, failure }); !errors.Is(err, failure) {
		t.Fatalf("Change() = %v, want the turn's failure", err)
	}
	// The audit log records a key's publication and removal, never its private half.
	var logged, withPrivateHalf int
	if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE coalesce(before, after) ? 'private_key') FROM audit_log
		WHERE table_name = 'id_token_keys'`).Scan(&logged, &withPrivateHalf); err != nil {
		t.Fatal(err)
	}
	if logged != 3 || withPrivateHalf != 0 {
		t.Errorf("the audit log has %d rows about the keys, %d with a private half; want 3 and 0", logged, withPrivateHalf)
	}
}
