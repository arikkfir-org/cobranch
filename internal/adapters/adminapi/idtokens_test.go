package adminapi

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/idtokens"
)

// fakeIDTokenKeys is admin.IDTokenKeys in memory: the keys it publishes, which Replace replaces with one that signs
// at once, unless replaceErr.
type fakeIDTokenKeys struct {
	keys       []idtokens.PublishedKey
	replaceErr error
}

func (f *fakeIDTokenKeys) Published(context.Context) (idtokens.Published, error) {
	if len(f.keys) == 0 {
		return idtokens.Published{}, nil
	}
	return idtokens.Published{Keys: f.keys, NextSignsFrom: f.keys[len(f.keys)-1].SignsFrom.Add(idtokens.RotateEvery)}, nil
}

func (f *fakeIDTokenKeys) Replace(context.Context, uuid.UUID) error {
	if f.replaceErr != nil {
		return f.replaceErr
	}
	f.keys = []idtokens.PublishedKey{{ID: uuid.New(), PublishedAt: now, SignsFrom: now, Signing: true}}
	return nil
}

func TestListIDTokenKeys(t *testing.T) {
	f := newFixture(t)
	check(t, f.call(&f.olivia, "GET", "/v1/id-token-keys", ""), 403, "auth.forbidden")
	check(t, f.call(nil, "GET", "/v1/id-token-keys", ""), 401, "auth.unauthenticated")

	rec := f.call(&f.ada, "GET", "/v1/id-token-keys", "")
	check(t, rec, 200, "")
	if got := decode[IDTokenKeys](t, rec.Body.Bytes()); got.Keys == nil || len(got.Keys) != 0 || got.NextSignsFrom != nil {
		t.Errorf("GET /v1/id-token-keys before any key = %s, want an empty list and no rotation", rec.Body)
	}

	// Times travel in UTC, whatever zone the domain holds them in.
	signsFrom := time.Date(2026, 12, 7, 11, 0, 0, 0, time.FixedZone("IST", 2*3600))
	f.keys.keys = []idtokens.PublishedKey{{ID: uuid.New(), PublishedAt: signsFrom, SignsFrom: signsFrom, Signing: true}}
	rec = f.call(&f.ada, "GET", "/v1/id-token-keys", "")
	check(t, rec, 200, "")
	got := decode[IDTokenKeys](t, rec.Body.Bytes())
	if len(got.Keys) != 1 || got.Keys[0].Id != f.keys.keys[0].ID || !got.Keys[0].Signing || got.Keys[0].SignsFrom.Location() != time.UTC ||
		!got.Keys[0].SignsFrom.Equal(signsFrom) {
		t.Errorf("GET /v1/id-token-keys = %s, want the signing key, in UTC", rec.Body)
	}
	if got.NextSignsFrom == nil || !got.NextSignsFrom.Equal(signsFrom.Add(idtokens.RotateEvery)) {
		t.Errorf("the next key signs from %v, want a rotation after %v", got.NextSignsFrom, signsFrom)
	}
}

func TestReplaceIDTokenKeys(t *testing.T) {
	f := newFixture(t)
	oldID := uuid.New()
	f.keys.keys = []idtokens.PublishedKey{{ID: oldID, PublishedAt: now, SignsFrom: now, Signing: true}}
	check(t, f.call(&f.olivia, "POST", "/v1/id-token-keys", ""), 403, "auth.forbidden")
	check(t, f.call(nil, "POST", "/v1/id-token-keys", ""), 401, "auth.unauthenticated")
	if f.keys.keys[0].ID != oldID {
		t.Fatal("a refused caller replaced the key")
	}

	rec := f.call(&f.ada, "POST", "/v1/id-token-keys", "")
	check(t, rec, 201, "")
	got := decode[IDTokenKeys](t, rec.Body.Bytes())
	if len(got.Keys) != 1 || got.Keys[0].Id == oldID || !got.Keys[0].Signing || rec.Header().Get("Location") != "/v1/id-token-keys" {
		t.Errorf("POST /v1/id-token-keys = %s, at %q; want one new signing key at /v1/id-token-keys", rec.Body, rec.Header().Get("Location"))
	}

	f.keys.replaceErr = idtokens.ErrNoSecretsKey
	check(t, f.call(&f.ada, "POST", "/v1/id-token-keys", ""), 409, "secrets_key.missing")
}
