package admin

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/idtokens"
)

// IDTokenKeys is what the administration needs of the ID tokens' domain: idtokens.Service.
type IDTokenKeys interface {
	Published(ctx context.Context) (idtokens.Published, error)
	Replace(ctx context.Context, actor uuid.UUID) error
}

// SetIDTokenKeys gives the administration the installation's ID token keys to show and replace.
func (s *Service) SetIDTokenKeys(keys IDTokenKeys) {
	s.idTokenKeys = keys
}

// IDTokenKeys returns the keys the organizations' issuers publish, with which signs and when the next takes over;
// it takes installation.manage.
func (s *Service) IDTokenKeys(ctx context.Context, v auth.User) (idtokens.Published, error) {
	if err := s.require(ctx, v, PermManage); err != nil {
		return idtokens.Published{}, err
	}
	published, err := s.idTokenKeys.Published(ctx)
	if err != nil {
		return idtokens.Published{}, fmt.Errorf("reading the ID token keys: %w", err)
	}
	return published, nil
}

// ReplaceIDTokenKeys publishes a new key that signs at once and removes every other, for an administrator who found
// a key leaked, and returns the keys as that leaves them; it takes installation.manage. ErrNoSecretsKey for an
// installation that has no secrets key, and so no keys.
func (s *Service) ReplaceIDTokenKeys(ctx context.Context, v auth.User) (idtokens.Published, error) {
	if err := s.require(ctx, v, PermManage); err != nil {
		return idtokens.Published{}, err
	}
	if err := s.idTokenKeys.Replace(ctx, v.ID); err != nil {
		if errors.Is(err, idtokens.ErrNoSecretsKey) {
			return idtokens.Published{}, ErrNoSecretsKey
		}
		return idtokens.Published{}, fmt.Errorf("replacing the ID token keys: %w", err)
	}
	published, err := s.idTokenKeys.Published(ctx)
	if err != nil {
		return idtokens.Published{}, fmt.Errorf("reading the ID token keys: %w", err)
	}
	return published, nil
}
