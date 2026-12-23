package idtokens

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// PublishedKey is one of the installation's keys as whoever runs the installation sees it: never its halves.
type PublishedKey struct {
	// ID is what a token names the key by (kid).
	ID uuid.UUID
	// PublishedAt is when the issuers started publishing it.
	PublishedAt time.Time
	// SignsFrom is when it starts, or started, signing.
	SignsFrom time.Time
	// Signing is whether tokens are signed with it now.
	Signing bool
}

// Published is the installation's keys and what the clock holds for them.
type Published struct {
	// Keys are the published keys, the first to sign first.
	Keys []PublishedKey
	// NextSignsFrom is when the next key starts signing: a published one that waits its turn, or the one the
	// controller has yet to make. Zero while there is no key, and so no rotation to wait for.
	NextSignsFrom time.Time
}

// Published returns the installation's keys, for whoever runs it to see which signs and when the next takes over:
// an installation that uploads its keys to a cloud repeats the upload by then. Its caller checks who asks.
func (s *Service) Published(ctx context.Context) (_ Published, err error) {
	ctx, span := tracer.Start(ctx, "idtokens.Service.Published")
	defer span.End()
	defer func() { record(span, err) }()
	keys, err := s.store.Keys(ctx)
	if err != nil {
		return Published{}, fmt.Errorf("reading the ID token keys: %w", err)
	}
	now := s.now()
	published := Published{Keys: make([]PublishedKey, 0, len(keys))}
	signingIndex := -1
	for i, k := range keys {
		published.Keys = append(published.Keys, PublishedKey{ID: k.ID, PublishedAt: k.PublishedAt, SignsFrom: k.SignsFrom})
		switch {
		case !k.SignsFrom.After(now):
			signingIndex = i
		case published.NextSignsFrom.IsZero():
			published.NextSignsFrom = k.SignsFrom
		}
	}
	if signingIndex >= 0 {
		published.Keys[signingIndex].Signing = true
	}
	if published.NextSignsFrom.IsZero() && len(keys) > 0 {
		// The key the controller has yet to make: a rotation after the newest, and published PublishAhead first.
		published.NextSignsFrom = keys[len(keys)-1].SignsFrom.Add(RotateEvery)
		if earliest := now.Add(PublishAhead); published.NextSignsFrom.Before(earliest) {
			published.NextSignsFrom = earliest
		}
	}
	return published, nil
}

// Replace publishes a new key that signs at once and removes every other, for actor, who runs the installation and
// found a key leaked: tokens the removed keys signed stop verifying as clouds refresh the issuers' keys, and the
// servers sign with the new key within keySetTTL. ErrNoSecretsKey for an installation without a secrets key. Its
// caller checks that actor may.
func (s *Service) Replace(ctx context.Context, actor uuid.UUID) (err error) {
	ctx, span := tracer.Start(ctx, "idtokens.Service.Replace", trace.WithAttributes(attribute.String("enduser.id", actor.String())))
	defer span.End()
	defer func() { record(span, err) }()
	if s.sealer == nil {
		return ErrNoSecretsKey
	}
	err = s.store.Change(ctx, actor, func(keys []Key) (Changes, error) {
		key, err := s.newKey(s.now())
		if err != nil {
			return Changes{}, err
		}
		span.SetAttributes(attribute.String("cobranch.id_token_key.id", key.ID.String()),
			attribute.Int("cobranch.id_token_keys.removed", len(keys)))
		changes := Changes{Add: []Key{key}}
		for _, k := range keys {
			changes.Remove = append(changes.Remove, k.ID)
		}
		return changes, nil
	})
	if err != nil {
		return fmt.Errorf("replacing the ID token keys: %w", err)
	}
	return nil
}
