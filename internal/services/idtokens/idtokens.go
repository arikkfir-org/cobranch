// Package idtokens is the domain of the ID tokens job runs prove themselves to other systems with: the installation's
// signing keys, their rotation, and what each organization's issuer publishes for whoever verifies a token
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-id-tokens.mdx).
package idtokens

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/idtokens")

// record records on span the failure err of the operation it follows, unless err is an answer the installation
// earns: it has no secrets key, no public URL or no signing key yet, or a token was asked for no audience.
func record(span trace.Span, err error) {
	if err == nil || errors.Is(err, ErrNoSecretsKey) || errors.Is(err, ErrNoIssuers) || errors.Is(err, ErrAudience) || errors.Is(err, ErrNoSigningKey) {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}

const (
	// Algorithm is the signature every token carries: the one every cloud's federation accepts.
	Algorithm = "RS256"
	// keyBits is the size of a signing key.
	keyBits = 2048
	// RotateEvery is how long a key signs before the next takes over.
	RotateEvery = 30 * 24 * time.Hour
	// PublishAhead is how long a key is published before it signs, so that whoever cached an issuer's keys has
	// fetched it by then.
	PublishAhead = 24 * time.Hour
	// TokenLifetime is how long a token is valid.
	TokenLifetime = 10 * time.Minute
	// publishedAfter is how long a key stays published after the next took over: until its last token expired and
	// every cache has let go of it.
	publishedAfter = 24*time.Hour + TokenLifetime
	// keySetTTL is how long a server answers the key set from memory, so that a caller without a credential costs
	// no query.
	keySetTTL = time.Minute
)

// ErrNoSecretsKey is an installation without a secrets key asked for its ID token keys: it has nothing to seal
// their private halves with.
var ErrNoSecretsKey = errors.New("this installation has no secrets key, so it issues no ID tokens")

// ErrNoIssuers is an installation whose REST API has no public URL asked for an issuer: nothing outside could
// reach one.
var ErrNoIssuers = errors.New("this installation's REST API has no public URL, so its organizations have no issuers")

// Key is one of the installation's signing keys as the database keeps it, its private half sealed.
type Key struct {
	// ID is what a token names its key by (kid).
	ID uuid.UUID
	// PublicJWK is the public half, a JSON Web Key.
	PublicJWK json.RawMessage
	// SealedPrivateKey is the private half, PKCS #8, sealed for SealedAbout(ID).
	SealedPrivateKey []byte
	// SignsFrom is when it starts signing: the newest key whose SignsFrom has passed signs.
	SignsFrom time.Time
	// PublishedAt is when the database first kept it, which the database sets.
	PublishedAt time.Time
}

// SealedAbout is what the private half of key id is sealed for.
func SealedAbout(id uuid.UUID) string {
	return "id_token_keys/" + id.String()
}

// Changes are what a turn at the keys leaves: keys to publish and keys to remove.
type Changes struct {
	Add    []Key
	Remove []uuid.UUID
}

// Store keeps the installation's keys.
type Store interface {
	// Keys lists the keys, the first to sign first.
	Keys(ctx context.Context) ([]Key, error)
	// Change runs decide on the keys, alone among every caller's turns, and applies what it returns, acting for
	// actor: uuid.Nil for Cobranch itself.
	Change(ctx context.Context, actor uuid.UUID, decide func(keys []Key) (Changes, error)) error
}

// Sealer seals and opens the keys' private halves with the installation's secrets key: auth.Sealer.
type Sealer interface {
	Seal(plain []byte, about string) ([]byte, error)
	Open(sealed []byte, about string) ([]byte, error)
}

// Service publishes the installation's keys, rotates them and signs the runs' tokens with them.
type Service struct {
	store   Store
	sealer  Sealer
	restURL string
	now     func() time.Time

	keySetLock sync.Mutex
	keySet     KeySet
	keySetAt   time.Time

	signingLock sync.Mutex
	signingKey  signingKey
	signingAt   time.Time
}

// NewService returns the ID tokens' domain over store, sealing with sealer: nil for an installation without a
// secrets key, which makes no keys.
func NewService(store Store, sealer Sealer) *Service {
	return &Service{store: store, sealer: sealer, now: time.Now}
}

// WithIssuers returns s with the organizations' issuers under restURL, the REST API's public URL: the servers that
// publish them. Without it s has none.
func (s *Service) WithIssuers(restURL string) *Service {
	s.restURL = strings.TrimSuffix(restURL, "/")
	return s
}

// WithClock returns s reading the time from now, for tests.
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

// Rotate keeps the installation's keys in step with the clock, which the controller calls every sweep: it makes the
// first key, which signs at once, publishes the next one PublishAhead before the signing key has signed for
// RotateEvery, and removes each key the next took over from long enough ago that nothing it signed verifies. A
// signing key the secrets key no longer opens, after that key was lost, is followed by one that signs at once. An
// installation without a secrets key makes none.
func (s *Service) Rotate(ctx context.Context) (err error) {
	ctx, span := tracer.Start(ctx, "idtokens.Service.Rotate")
	defer span.End()
	defer func() { record(span, err) }()
	if s.sealer == nil {
		return nil
	}
	err = s.store.Change(ctx, uuid.Nil, func(keys []Key) (Changes, error) {
		now := s.now()
		keys, unopenedIDs, signerOpens := s.opened(keys, now)
		changes := Changes{Remove: append(unopenedIDs, retired(keys, now)...)}
		span.SetAttributes(attribute.Int("cobranch.id_token_keys.removed", len(changes.Remove)))
		signsFrom, due := nextSignsFrom(keys, now)
		if !signerOpens {
			signsFrom, due = now, true
		}
		if !due {
			return changes, nil
		}
		key, err := s.newKey(signsFrom)
		if err != nil {
			return Changes{}, err
		}
		span.SetAttributes(attribute.String("cobranch.id_token_key.id", key.ID.String()))
		changes.Add = []Key{key}
		return changes, nil
	})
	if err != nil {
		return fmt.Errorf("rotating the ID token keys: %w", err)
	}
	return nil
}

// opened returns keys, in signing order, without those the secrets key doesn't open that have yet to sign, whose IDs
// it returns for removal: nothing was signed with them and nothing could be. One that has signed stays published
// until it retires, for the tokens it signed. It also tells whether the key that signs now opens, which no key
// does when there is none.
func (s *Service) opened(keys []Key, now time.Time) (kept []Key, unopenedIDs []uuid.UUID, signerOpens bool) {
	signerOpens = len(keys) == 0
	for _, k := range keys {
		_, err := s.sealer.Open(k.SealedPrivateKey, SealedAbout(k.ID))
		if k.SignsFrom.After(now) {
			if err != nil {
				unopenedIDs = append(unopenedIDs, k.ID)
				continue
			}
		} else {
			signerOpens = err == nil
		}
		kept = append(kept, k)
	}
	return kept, unopenedIDs, signerOpens
}

// nextSignsFrom is when the key to make now starts signing, and whether one is due: at once when there is none, and
// RotateEvery after the newest started, once that is PublishAhead away or nearer. A newest key long past its turn,
// after a controller that didn't run, is followed by one that still waits out PublishAhead.
func nextSignsFrom(keys []Key, now time.Time) (time.Time, bool) {
	if len(keys) == 0 {
		return now, true
	}
	next := keys[len(keys)-1].SignsFrom.Add(RotateEvery)
	if now.Before(next.Add(-PublishAhead)) {
		return time.Time{}, false
	}
	if earliest := now.Add(PublishAhead); next.Before(earliest) {
		next = earliest
	}
	return next, true
}

// retired lists the keys whose successor has signed for publishedAfter: keys is in signing order.
func retired(keys []Key, now time.Time) []uuid.UUID {
	var ids []uuid.UUID
	for i := 0; i+1 < len(keys); i++ {
		if !now.Before(keys[i+1].SignsFrom.Add(publishedAfter)) {
			ids = append(ids, keys[i].ID)
		}
	}
	return ids
}

// newKey makes a key that signs from signsFrom, its private half sealed.
func (s *Service) newKey(signsFrom time.Time) (Key, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Key{}, fmt.Errorf("naming a key: %w", err)
	}
	private, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		return Key{}, fmt.Errorf("generating a key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return Key{}, fmt.Errorf("encoding key %s: %w", id, err)
	}
	sealed, err := s.sealer.Seal(der, SealedAbout(id))
	if err != nil {
		return Key{}, fmt.Errorf("sealing key %s: %w", id, err)
	}
	public, err := json.Marshal(publicJWK(id, &private.PublicKey))
	if err != nil {
		return Key{}, fmt.Errorf("encoding key %s's public half: %w", id, err)
	}
	return Key{ID: id, PublicJWK: public, SealedPrivateKey: sealed, SignsFrom: signsFrom}, nil
}

// JWK is a signing key's public half as a JSON Web Key (RFC 7517).
type JWK struct {
	KeyType   string `json:"kty"`
	Use       string `json:"use"`
	Algorithm string `json:"alg"`
	KeyID     string `json:"kid"`
	Modulus   string `json:"n"`
	Exponent  string `json:"e"`
}

func publicJWK(id uuid.UUID, key *rsa.PublicKey) JWK {
	return JWK{KeyType: "RSA", Use: "sig", Algorithm: Algorithm, KeyID: id.String(),
		Modulus:  base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		Exponent: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}
}

// KeySet is what an issuer publishes for verifying its tokens (RFC 7517's JWK Set): every key that signs, will sign
// or signed tokens that may still be valid.
type KeySet struct {
	Keys []JWK `json:"keys"`
}

// KeySet returns the installation's published keys, which every organization's issuer serves, to anyone: read from
// the database at most once every keySetTTL. ErrNoIssuers without a public URL.
func (s *Service) KeySet(ctx context.Context) (_ KeySet, err error) {
	ctx, span := tracer.Start(ctx, "idtokens.Service.KeySet")
	defer span.End()
	defer func() { record(span, err) }()
	if s.restURL == "" {
		return KeySet{}, ErrNoIssuers
	}
	s.keySetLock.Lock()
	defer s.keySetLock.Unlock()
	if now := s.now(); !s.keySetAt.IsZero() && now.Sub(s.keySetAt) < keySetTTL {
		return s.keySet, nil
	}
	keys, err := s.store.Keys(ctx)
	if err != nil {
		return KeySet{}, fmt.Errorf("reading the ID token keys: %w", err)
	}
	set := KeySet{Keys: make([]JWK, 0, len(keys))}
	for _, k := range keys {
		var jwk JWK
		if err := json.Unmarshal(k.PublicJWK, &jwk); err != nil {
			return KeySet{}, fmt.Errorf("reading key %s's public half: %w", k.ID, err)
		}
		set.Keys = append(set.Keys, jwk)
	}
	s.keySet, s.keySetAt = set, s.now()
	return set, nil
}

// Discovery is an issuer's OpenID Provider metadata (OpenID Connect Discovery 1.0), as far as verifying a token
// needs it: Cobranch signs people in elsewhere, so it names no authorization endpoint.
type Discovery struct {
	Issuer                           string   `json:"issuer"`
	JWKSURI                          string   `json:"jwks_uri"`
	ResponseTypesSupported           []string `json:"response_types_supported"`
	SubjectTypesSupported            []string `json:"subject_types_supported"`
	IDTokenSigningAlgValuesSupported []string `json:"id_token_signing_alg_values_supported"`
	ClaimsSupported                  []string `json:"claims_supported"`
}

// Claims names every claim a token may carry: those of a run's token, then those only a delivery's has.
var Claims = []string{"iss", "sub", "aud", "iat", "nbf", "exp", "jti", "org_id", "org", "repo_id", "repo", "job", "job_id", "ref",
	"ref_type", "sha", "definition_ref", "event", "run_id", "run_number", "attempt", "outside_push",
	"environment", "environment_id", "workspace", "action", "delivery_id", "delivery_number"}

// Issuer is the issuer of the organization with ID orgID in an installation whose REST API is at restURL: the
// organization's ID, never its slug, so that renaming it changes nothing a cloud trusts.
func Issuer(restURL string, orgID uuid.UUID) string {
	return restURL + "/v1/oidc/orgs/" + orgID.String()
}

// Discovery is what the issuer of the organization with ID orgID publishes, to anyone. It reads nothing, and answers
// for any ID, so it tells nobody which organizations exist. ErrNoIssuers without a public URL.
func (s *Service) Discovery(ctx context.Context, orgID uuid.UUID) (Discovery, error) {
	_, span := tracer.Start(ctx, "idtokens.Service.Discovery", trace.WithAttributes(attribute.String("cobranch.organization.id", orgID.String())))
	defer span.End()
	if s.restURL == "" {
		return Discovery{}, ErrNoIssuers
	}
	issuer := Issuer(s.restURL, orgID)
	return Discovery{Issuer: issuer, JWKSURI: issuer + "/jwks", ResponseTypesSupported: []string{"id_token"},
		SubjectTypesSupported: []string{"public"}, IDTokenSigningAlgValuesSupported: []string{Algorithm}, ClaimsSupported: Claims}, nil
}
