package idtokens

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var tokenRun = Run{ID: uuid.MustParse("0193d400-0000-7000-8000-000000000001"), OrgID: uuid.MustParse("0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"),
	RepoID: uuid.MustParse("0193b700-0000-7000-8000-000000000002"), JobID: uuid.MustParse("0193c100-0000-7000-8000-000000000003"),
	OrgSlug: "acme", RepoSlug: "api", JobName: "deploy", Ref: "refs/heads/main", SHA: "4f2a", DefinitionRef: "refs/heads/main",
	Event: "push", Number: 42, Attempt: 1}

// verified checks token's signature against the key the service publishes under the token's kid, and returns its
// header and payload.
func verified(t *testing.T, s *Service, token string) (map[string]string, map[string]any) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("the token has %d parts, want 3", len(parts))
	}
	decode := func(part string) []byte {
		raw, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	var header map[string]string
	if err := json.Unmarshal(decode(parts[0]), &header); err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(decode(parts[1]), &payload); err != nil {
		t.Fatal(err)
	}
	s.keySetAt = time.Time{}
	set, err := s.KeySet(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, jwk := range set.Keys {
		if jwk.KeyID != header["kid"] {
			continue
		}
		public := &rsa.PublicKey{N: new(big.Int).SetBytes(decode(jwk.Modulus)), E: int(new(big.Int).SetBytes(decode(jwk.Exponent)).Int64())}
		digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(public, crypto.SHA256, digest[:], decode(parts[2])); err != nil {
			t.Fatalf("the token doesn't verify under key %s: %v", jwk.KeyID, err)
		}
		return header, payload
	}
	t.Fatalf("the token names key %s, which isn't published", header["kid"])
	return nil, nil
}

// TestSign checks that a token verifies under a published key and says what its run is, for the audience asked.
func TestSign(t *testing.T) {
	t.Parallel()
	now := start
	store := &memoryStore{}
	s := NewService(store, plainSealer{}).WithIssuers("https://api.example.com/").WithClock(func() time.Time { return now })
	if err := s.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	token, err := s.Sign(context.Background(), tokenRun, "//iam.example/providers/cobranch")
	if err != nil {
		t.Fatal(err)
	}
	header, payload := verified(t, s, token.Signed)
	if header["alg"] != "RS256" || header["typ"] != "JWT" || header["kid"] != store.keys[0].ID.String() {
		t.Errorf("header = %v, want RS256, JWT and the signing key", header)
	}
	if !token.ExpiresAt.Equal(start.Add(TokenLifetime)) {
		t.Errorf("expires at %s, want %s", token.ExpiresAt, start.Add(TokenLifetime))
	}
	want := map[string]any{
		"iss": "https://api.example.com/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90",
		"sub": "repo:0193b700-0000-7000-8000-000000000002:ref:refs/heads/main:job:deploy", "aud": "//iam.example/providers/cobranch",
		"iat": float64(start.Unix()), "nbf": float64(start.Unix()), "exp": float64(start.Add(TokenLifetime).Unix()), "jti": token.ID.String(),
		"org_id": tokenRun.OrgID.String(), "org": "acme", "repo_id": tokenRun.RepoID.String(), "repo": "api", "job": "deploy",
		"job_id": tokenRun.JobID.String(), "ref": "refs/heads/main", "ref_type": "branch", "sha": "4f2a", "definition_ref": "refs/heads/main",
		"event": "push", "run_id": tokenRun.ID.String(), "run_number": float64(42), "attempt": float64(1), "outside_push": false,
	}
	if len(payload) != len(want) {
		t.Errorf("the token carries %d claims, want %d", len(payload), len(want))
	}
	for name := range payload {
		if !slices.Contains(Claims, name) {
			t.Errorf("the issuer doesn't name claim %s", name)
		}
	}
	for name, value := range want {
		if payload[name] != value {
			t.Errorf("claim %s = %v, want %v", name, payload[name], value)
		}
	}
}

// TestSignDelivery checks that a delivery's token verifies under a published key and says what its delivery is.
func TestSignDelivery(t *testing.T) {
	t.Parallel()
	store := &memoryStore{}
	s := NewService(store, plainSealer{}).WithIssuers("https://api.example.com").WithClock(func() time.Time { return start })
	if err := s.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	d := Delivery{ID: uuid.MustParse("0193d400-0000-7000-8000-000000000005"), OrgID: tokenRun.OrgID, RepoID: tokenRun.RepoID,
		EnvironmentID: uuid.MustParse("0193d400-0000-7000-8000-000000000006"), OrgSlug: "acme", RepoSlug: "api", Environment: "production",
		Ref: "refs/heads/main", SHA: "4f2a", Workspace: "default", Action: ActionApply, Number: 7}
	token, err := s.SignDelivery(context.Background(), d, "sts.example")
	if err != nil {
		t.Fatal(err)
	}
	_, payload := verified(t, s, token.Signed)
	want := map[string]any{
		"iss": "https://api.example.com/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90",
		"sub": "repo:0193b700-0000-7000-8000-000000000002:ref:refs/heads/main:environment:production", "aud": "sts.example",
		"iat": float64(start.Unix()), "nbf": float64(start.Unix()), "exp": float64(start.Add(TokenLifetime).Unix()), "jti": token.ID.String(),
		"org_id": d.OrgID.String(), "org": "acme", "repo_id": d.RepoID.String(), "repo": "api", "ref": "refs/heads/main", "ref_type": "branch",
		"sha": "4f2a", "environment": "production", "environment_id": d.EnvironmentID.String(), "workspace": "default", "action": "apply",
		"delivery_id": d.ID.String(), "delivery_number": float64(7),
	}
	if len(payload) != len(want) {
		t.Errorf("the token carries %d claims, want %d", len(payload), len(want))
	}
	for name, value := range want {
		if payload[name] != value {
			t.Errorf("claim %s = %v, want %v", name, payload[name], value)
		}
		if !slices.Contains(Claims, name) {
			t.Errorf("the issuer doesn't name claim %s", name)
		}
	}
	if _, err := s.SignDelivery(context.Background(), d, ""); !errors.Is(err, ErrAudience) {
		t.Errorf("SignDelivery() without an audience = %v, want ErrAudience", err)
	}
}

// TestSignRefType checks that a run on a tag, and a delivery of one, say so, and that the delivery's subject names
// the tag.
func TestSignRefType(t *testing.T) {
	t.Parallel()
	s := NewService(&memoryStore{}, plainSealer{}).WithIssuers("https://api.example.com")
	if err := s.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	run := tokenRun
	run.Ref = "refs/tags/v1.2.0"
	token, err := s.Sign(context.Background(), run, "sts.example")
	if err != nil {
		t.Fatal(err)
	}
	if _, payload := verified(t, s, token.Signed); payload["ref_type"] != "tag" {
		t.Errorf("ref_type = %v, want tag", payload["ref_type"])
	}
	d := Delivery{ID: uuid.New(), OrgID: tokenRun.OrgID, RepoID: tokenRun.RepoID, Environment: "release", Ref: "refs/tags/v1.2.0", SHA: "4f2a",
		Action: ActionApply}
	if token, err = s.SignDelivery(context.Background(), d, "sts.example"); err != nil {
		t.Fatal(err)
	}
	_, payload := verified(t, s, token.Signed)
	if want := "repo:" + d.RepoID.String() + ":ref:refs/tags/v1.2.0:environment:release"; payload["ref_type"] != "tag" || payload["sub"] != want {
		t.Errorf("the delivery's ref_type = %v and sub = %v, want tag and %s", payload["ref_type"], payload["sub"], want)
	}
}

// TestSigningKey checks that a key signs only once its turn has come: the next one is published a day before.
func TestSigningKey(t *testing.T) {
	t.Parallel()
	now := start
	store := &memoryStore{}
	s := NewService(store, plainSealer{}).WithIssuers("https://api.example.com").WithClock(func() time.Time { return now })
	rotate := func() {
		t.Helper()
		if err := s.Rotate(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	signer := func() string {
		t.Helper()
		token, err := s.Sign(context.Background(), tokenRun, "sts.example")
		if err != nil {
			t.Fatal(err)
		}
		header, _ := verified(t, s, token.Signed)
		return header["kid"]
	}
	rotate()
	first := store.keys[0].ID.String()
	now = start.Add(RotateEvery - time.Hour)
	rotate()
	if len(store.keys) != 2 {
		t.Fatalf("%d keys an hour before the first's turn ends, want the next published", len(store.keys))
	}
	if got := signer(); got != first {
		t.Errorf("key %s signs before the next's turn, want the first, %s", got, first)
	}
	now = store.keys[1].SignsFrom.Add(time.Minute)
	if got, next := signer(), store.keys[1].ID.String(); got != next {
		t.Errorf("key %s signs after the next's turn came, want the next, %s", got, next)
	}
}

// TestSignRefuses checks what an installation or a request that can't have a token is told.
func TestSignRefuses(t *testing.T) {
	t.Parallel()
	ready := func() *memoryStore {
		store := &memoryStore{}
		if err := NewService(store, plainSealer{}).Rotate(context.Background()); err != nil {
			t.Fatal(err)
		}
		return store
	}
	down := errors.New("database down")
	tests := []struct {
		name     string
		service  *Service
		audience string
		want     error
	}{
		{name: "no audience", service: NewService(ready(), plainSealer{}).WithIssuers("https://api.example.com"), want: ErrAudience},
		{name: "an audience too long", service: NewService(ready(), plainSealer{}).WithIssuers("https://api.example.com"),
			audience: strings.Repeat("a", MaxAudience+1), want: ErrAudience},
		{name: "no public URL", service: NewService(ready(), plainSealer{}), audience: "sts.example", want: ErrNoIssuers},
		{name: "no secrets key", service: NewService(ready(), nil).WithIssuers("https://api.example.com"), audience: "sts.example", want: ErrNoSecretsKey},
		{name: "no key yet", service: NewService(&memoryStore{}, plainSealer{}).WithIssuers("https://api.example.com"), audience: "sts.example",
			want: ErrNoSigningKey},
		{name: "the keys can't be read", service: NewService(&memoryStore{err: down}, plainSealer{}).WithIssuers("https://api.example.com"),
			audience: "sts.example", want: down},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := tt.service.Sign(context.Background(), tokenRun, tt.audience); !errors.Is(err, tt.want) {
				t.Errorf("Sign = %v, want %v", err, tt.want)
			}
		})
	}
}

// TestMask checks that a log shows no token, whatever stands around it, and keeps everything else.
func TestMask(t *testing.T) {
	t.Parallel()
	s := NewService(&memoryStore{}, plainSealer{}).WithIssuers("https://api.example.com")
	if err := s.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	token, err := s.Sign(context.Background(), tokenRun, "sts.example")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, log, want string
	}{
		{name: "a token in a line", log: "Authorization: Bearer " + token.Signed + "\nnext", want: "Authorization: Bearer ***\nnext"},
		{name: "two tokens", log: token.Signed + " " + token.Signed, want: "*** ***"},
		{name: "another JSON Web Token stays", log: "eyJhbGciOiJIUzI1NiJ9.e30.c2ln", want: "eyJhbGciOiJIUzI1NiJ9.e30.c2ln"},
		{name: "a log with none", log: "built in 4s\n", want: "built in 4s\n"},
	}
	for _, tt := range tests {
		if got := string(Mask([]byte(tt.log))); got != tt.want {
			t.Errorf("%s: Mask() = %q, want %q", tt.name, got, tt.want)
		}
	}
}
