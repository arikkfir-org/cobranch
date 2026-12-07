package admin_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/idtokens"
)

// fakeIDTokenKeys is admin.IDTokenKeys in memory: it publishes one key, which Replace replaces unless replaceErr.
type fakeIDTokenKeys struct {
	keyID      uuid.UUID
	replacedBy uuid.UUID
	replaceErr error
}

func (f *fakeIDTokenKeys) Published(context.Context) (idtokens.Published, error) {
	return idtokens.Published{Keys: []idtokens.PublishedKey{{ID: f.keyID, SignsFrom: now, Signing: true}}}, nil
}

func (f *fakeIDTokenKeys) Replace(_ context.Context, actor uuid.UUID) error {
	if f.replaceErr != nil {
		return f.replaceErr
	}
	f.keyID, f.replacedBy = uuid.New(), actor
	return nil
}

func TestIDTokenKeys(t *testing.T) {
	f := newFixture(t)
	keys := &fakeIDTokenKeys{keyID: uuid.New()}
	f.service.SetIDTokenKeys(keys)
	ctx := context.Background()
	firstID := keys.keyID

	for _, v := range []auth.User{f.uma, f.max} {
		if _, err := f.service.IDTokenKeys(ctx, v); !errors.Is(err, auth.ErrForbidden) {
			t.Errorf("IDTokenKeys() for %s = %v, want ErrForbidden", v.DisplayName, err)
		}
		if _, err := f.service.ReplaceIDTokenKeys(ctx, v); !errors.Is(err, auth.ErrForbidden) || keys.keyID != firstID {
			t.Errorf("ReplaceIDTokenKeys() for %s = %v, want ErrForbidden and the key kept", v.DisplayName, err)
		}
	}
	got, err := f.service.IDTokenKeys(ctx, f.ada)
	if err != nil || len(got.Keys) != 1 || got.Keys[0].ID != firstID {
		t.Fatalf("IDTokenKeys() = %+v, %v, want the published key", got, err)
	}
	got, err = f.service.ReplaceIDTokenKeys(ctx, f.ada)
	if err != nil || len(got.Keys) != 1 || got.Keys[0].ID == firstID || keys.replacedBy != f.ada.ID {
		t.Fatalf("ReplaceIDTokenKeys() = %+v, %v, for %s; want a new key, replaced for the administrator", got, err, keys.replacedBy)
	}
	keys.replaceErr = idtokens.ErrNoSecretsKey
	if _, err := f.service.ReplaceIDTokenKeys(ctx, f.ada); !errors.Is(err, admin.ErrNoSecretsKey) {
		t.Errorf("ReplaceIDTokenKeys() without a secrets key = %v, want ErrNoSecretsKey", err)
	}
	keys.replaceErr = errors.New("database down")
	if _, err := f.service.ReplaceIDTokenKeys(ctx, f.ada); !errors.Is(err, keys.replaceErr) {
		t.Errorf("ReplaceIDTokenKeys() = %v, want the keys' failure", err)
	}
}
