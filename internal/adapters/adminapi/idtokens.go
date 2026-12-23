package adminapi

import (
	"context"
	"errors"
	"net/http"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/idtokens"
)

// ListIDTokenKeys answers the keys the organizations' issuers publish, never their halves.
func (a api) ListIDTokenKeys(ctx context.Context, _ ListIDTokenKeysRequestObject) (ListIDTokenKeysResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	published, err := a.admin.IDTokenKeys(ctx, v)
	if err != nil {
		return nil, fail(err, "key")
	}
	return ListIDTokenKeys200JSONResponse(idTokenKeys(published)), nil
}

// ReplaceIDTokenKeys publishes a key that signs at once in place of every other, and answers the keys as that
// leaves them.
func (a api) ReplaceIDTokenKeys(ctx context.Context, _ ReplaceIDTokenKeysRequestObject) (ReplaceIDTokenKeysResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	published, err := a.admin.ReplaceIDTokenKeys(ctx, v)
	if errors.Is(err, admin.ErrNoSecretsKey) {
		return nil, refuse(http.StatusConflict, "secrets_key.missing", "The installation has no secrets key, so it has no ID token keys: the operator sets one in the chart's values.")
	}
	if err != nil {
		return nil, fail(err, "key")
	}
	return ReplaceIDTokenKeys201JSONResponse{Body: idTokenKeys(published),
		Headers: ReplaceIDTokenKeys201ResponseHeaders{Location: BaseURL + "/id-token-keys"}}, nil
}

func idTokenKeys(p idtokens.Published) IDTokenKeys {
	out := IDTokenKeys{Keys: make([]IDTokenKey, 0, len(p.Keys))}
	for _, k := range p.Keys {
		out.Keys = append(out.Keys, IDTokenKey{Id: k.ID, PublishedAt: k.PublishedAt.UTC(), SignsFrom: k.SignsFrom.UTC(), Signing: k.Signing})
	}
	if !p.NextSignsFrom.IsZero() {
		next := p.NextSignsFrom.UTC()
		out.NextSignsFrom = &next
	}
	return out
}
