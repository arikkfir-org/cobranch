package idtokens

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// MaxAudience is the longest audience a token may be asked for, in characters.
const MaxAudience = 255

// ErrNoSigningKey is an installation asked for a token before its controller made its first key.
var ErrNoSigningKey = errors.New("this installation has no ID token signing key yet")

// ErrAudience is a token asked for no audience, or one longer than MaxAudience.
var ErrAudience = fmt.Errorf("an ID token needs an audience of at most %d characters", MaxAudience)

// Run is what a token says of the run it is issued to, every part of it read from the run's own row.
type Run struct {
	ID, OrgID, RepoID, JobID uuid.UUID
	// OrgSlug, RepoSlug and JobName are the names, which may change hands; the IDs never do.
	OrgSlug, RepoSlug, JobName string
	// Ref is the branch or tag the run is on, in full, and SHA its commit.
	Ref, SHA string
	// DefinitionRef is the ref whose /cobranch.yaml defined the run's job.
	DefinitionRef string
	// Event is the kind of event that triggered the run.
	Event   string
	Number  int64
	Attempt int32
	// OutsidePush is whether the ref's tip was pushed from outside the organization.
	OutsidePush bool
}

// Token is an ID token issued to a run or to a delivery.
type Token struct {
	// ID is the token's own (jti).
	ID uuid.UUID
	// Signed is the token: a JSON Web Token in its compact form.
	Signed    string
	ExpiresAt time.Time
}

// registered are the claims every token carries, whatever it is issued to.
type registered struct {
	Issuer    string    `json:"iss"`
	Subject   string    `json:"sub"`
	Audience  string    `json:"aud"`
	IssuedAt  int64     `json:"iat"`
	NotBefore int64     `json:"nbf"`
	ExpiresAt int64     `json:"exp"`
	ID        uuid.UUID `json:"jti"`
}

// claims is a run's token's payload.
type claims struct {
	registered
	OrgID         uuid.UUID `json:"org_id"`
	Org           string    `json:"org"`
	RepoID        uuid.UUID `json:"repo_id"`
	Repo          string    `json:"repo"`
	Job           string    `json:"job"`
	JobID         uuid.UUID `json:"job_id"`
	Ref           string    `json:"ref"`
	RefType       string    `json:"ref_type"`
	SHA           string    `json:"sha"`
	DefinitionRef string    `json:"definition_ref"`
	Event         string    `json:"event"`
	RunID         uuid.UUID `json:"run_id"`
	RunNumber     int64     `json:"run_number"`
	Attempt       int32     `json:"attempt"`
	OutsidePush   bool      `json:"outside_push"`
}

// header is a token's header, its fields in the order Mask finds a token by.
type header struct {
	Algorithm string `json:"alg"`
	KeyID     string `json:"kid"`
	Type      string `json:"typ"`
}

// tokenPattern matches a token Sign made: every one starts with its header's algorithm and the name of its key's ID.
var tokenPattern = regexp.MustCompile(regexp.QuoteMeta(base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"`+Algorithm+`","kid":`))) +
	`[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

// Mask replaces each token in text with ***, as a run's logs show its secrets: a step that prints its token leaks
// nothing to whoever reads the log.
func Mask(text []byte) []byte {
	return tokenPattern.ReplaceAll(text, []byte("***"))
}

// Subject is what a token names its run by, for systems that match on the subject alone: the repository's ID, the
// ref and the job.
func Subject(run Run) string {
	return "repo:" + run.RepoID.String() + ":ref:" + run.Ref + ":job:" + run.JobName
}

// refType is the kind of ref a run is on: tag, or branch.
func refType(ref string) string {
	if strings.HasPrefix(ref, "refs/tags/") {
		return "tag"
	}
	return "branch"
}

// signingKey is the key that signs, opened.
type signingKey struct {
	id      uuid.UUID
	private *rsa.PrivateKey
}

// Sign issues run a token for audience, signed by the installation's signing key and valid for TokenLifetime, from
// its organization's issuer. Whoever calls it has checked that the caller is the run. ErrAudience for an audience
// that is empty or too long, ErrNoIssuers without a public URL, ErrNoSecretsKey without a secrets key, and
// ErrNoSigningKey before the first key.
func (s *Service) Sign(ctx context.Context, run Run, audience string) (_ Token, err error) {
	ctx, span := tracer.Start(ctx, "idtokens.Service.Sign", trace.WithAttributes(attribute.String("cobranch.organization.id", run.OrgID.String()),
		attribute.String("cobranch.repository.id", run.RepoID.String()), attribute.String("cobranch.run.id", run.ID.String())))
	defer span.End()
	defer func() { record(span, err) }()
	return s.issue(ctx, run.OrgID, audience, "run "+run.ID.String(), func(r registered) any {
		r.Subject = Subject(run)
		return claims{registered: r, OrgID: run.OrgID, Org: run.OrgSlug, RepoID: run.RepoID, Repo: run.RepoSlug, Job: run.JobName,
			JobID: run.JobID, Ref: run.Ref, RefType: refType(run.Ref), SHA: run.SHA, DefinitionRef: run.DefinitionRef, Event: run.Event,
			RunID: run.ID, RunNumber: run.Number, Attempt: run.Attempt, OutsidePush: run.OutsidePush}
	})
}

// issue signs a token for audience from orgID's issuer, with the claims payload adds to the registered ones, for
// holder, the run or the delivery it is issued to, as failures name it.
func (s *Service) issue(ctx context.Context, orgID uuid.UUID, audience, holder string, payload func(registered) any) (Token, error) {
	switch {
	case audience == "" || len([]rune(audience)) > MaxAudience:
		return Token{}, ErrAudience
	case s.restURL == "":
		return Token{}, ErrNoIssuers
	case s.sealer == nil:
		return Token{}, ErrNoSecretsKey
	}
	key, err := s.signing(ctx)
	if err != nil {
		return Token{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Token{}, fmt.Errorf("naming a token: %w", err)
	}
	now := s.now()
	expiresAt := now.Add(TokenLifetime)
	encodedPayload, err := json.Marshal(payload(registered{Issuer: Issuer(s.restURL, orgID), Audience: audience, IssuedAt: now.Unix(),
		NotBefore: now.Unix(), ExpiresAt: expiresAt.Unix(), ID: id}))
	if err != nil {
		return Token{}, fmt.Errorf("encoding %s's token: %w", holder, err)
	}
	header, err := json.Marshal(header{Algorithm: Algorithm, KeyID: key.id.String(), Type: "JWT"})
	if err != nil {
		return Token{}, fmt.Errorf("encoding %s's token: %w", holder, err)
	}
	signed := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(encodedPayload)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key.private, crypto.SHA256, digest[:])
	if err != nil {
		return Token{}, fmt.Errorf("signing %s's token with key %s: %w", holder, key.id, err)
	}
	return Token{ID: id, Signed: signed + "." + base64.RawURLEncoding.EncodeToString(signature), ExpiresAt: expiresAt}, nil
}

// signing is the key that signs now, the newest whose turn has come, opened: read from the database at most once
// every keySetTTL, so a run that asks often costs one query a minute.
func (s *Service) signing(ctx context.Context) (signingKey, error) {
	s.signingLock.Lock()
	defer s.signingLock.Unlock()
	now := s.now()
	if s.signingKey.private != nil && now.Sub(s.signingAt) < keySetTTL {
		return s.signingKey, nil
	}
	keys, err := s.store.Keys(ctx)
	if err != nil {
		return signingKey{}, fmt.Errorf("reading the ID token keys: %w", err)
	}
	var current *Key
	for i := range keys {
		if !keys[i].SignsFrom.After(now) {
			current = &keys[i]
		}
	}
	if current == nil {
		return signingKey{}, ErrNoSigningKey
	}
	if current.ID != s.signingKey.id {
		private, err := s.open(*current)
		if err != nil {
			return signingKey{}, err
		}
		s.signingKey = signingKey{id: current.ID, private: private}
	}
	s.signingAt = now
	return s.signingKey, nil
}

// open opens key's private half.
func (s *Service) open(key Key) (*rsa.PrivateKey, error) {
	der, err := s.sealer.Open(key.SealedPrivateKey, SealedAbout(key.ID))
	if err != nil {
		return nil, fmt.Errorf("opening key %s: %w", key.ID, err)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("decoding key %s: %w", key.ID, err)
	}
	private, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("key %s is a %T, not an RSA key", key.ID, parsed)
	}
	return private, nil
}
