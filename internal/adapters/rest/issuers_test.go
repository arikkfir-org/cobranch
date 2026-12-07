package rest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/idtokens"
)

// fakeIDTokens answers one key under issuers at restURL, or err.
type fakeIDTokens struct {
	restURL string
	err     error
}

func (f fakeIDTokens) Discovery(_ context.Context, orgID uuid.UUID) (idtokens.Discovery, error) {
	issuer := idtokens.Issuer(f.restURL, orgID)
	return idtokens.Discovery{Issuer: issuer, JWKSURI: issuer + "/jwks", IDTokenSigningAlgValuesSupported: []string{idtokens.Algorithm}}, f.err
}

func (f fakeIDTokens) KeySet(context.Context) (idtokens.KeySet, error) {
	return idtokens.KeySet{Keys: []idtokens.JWK{{KeyType: "RSA", Use: "sig", Algorithm: idtokens.Algorithm, KeyID: "key-1", Modulus: "bW9k", Exponent: "AQAB"}}}, f.err
}

// TestIssuers checks that an organization's issuer answers its metadata and keys to a caller with no credential,
// for any ID, and that an installation without issuers answers 404.
func TestIssuers(t *testing.T) {
	t.Parallel()
	served := []Option{WithIDTokens(fakeIDTokens{restURL: "https://api.example.com"})}
	tests := []struct {
		name       string
		opts       []Option
		path       string
		wantStatus int
		wantCode   string
		check      func(t *testing.T, body []byte)
	}{
		{name: "the metadata names the issuer and its keys", opts: served, path: "/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90/.well-known/openid-configuration",
			wantStatus: http.StatusOK, check: checkDiscovery},
		{name: "the keys are a JSON Web Key Set", opts: served, path: "/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90/jwks", wantStatus: http.StatusOK,
			check: checkKeySet},
		{name: "an ID that isn't one is a bad request", opts: served, path: "/v1/oidc/orgs/acme/jwks", wantStatus: http.StatusBadRequest, wantCode: "request.invalid"},
		{name: "a handler without the service has no issuers", path: "/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90/jwks", wantStatus: http.StatusNotFound,
			wantCode: "issuer.not_found"},
		{name: "an installation without a public URL has no metadata", opts: []Option{WithIDTokens(fakeIDTokens{err: idtokens.ErrNoIssuers})},
			path: "/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90/.well-known/openid-configuration", wantStatus: http.StatusNotFound, wantCode: "issuer.not_found"},
		{name: "nor keys", opts: []Option{WithIDTokens(fakeIDTokens{err: idtokens.ErrNoIssuers})},
			path: "/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90/jwks", wantStatus: http.StatusNotFound, wantCode: "issuer.not_found"},
		{name: "a failure reading the keys is hidden", opts: []Option{WithIDTokens(fakeIDTokens{err: errors.New("database down")})},
			path: "/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90/jwks", wantStatus: http.StatusInternalServerError, wantCode: "internal"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			NewHandler("v1", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, tt.opts...).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if rec.Code != tt.wantStatus {
				t.Fatalf("GET %s = %d %s, want %d", tt.path, rec.Code, rec.Body, tt.wantStatus)
			}
			if tt.check != nil {
				tt.check(t, rec.Body.Bytes())
				return
			}
			var p Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Code != tt.wantCode {
				t.Errorf("GET %s refused with %q (%v), want %q", tt.path, p.Code, err, tt.wantCode)
			}
		})
	}
}

// checkDiscovery fails the test unless body is the metadata of the issuer TestIssuers asks for.
func checkDiscovery(t *testing.T, body []byte) {
	t.Helper()
	const issuer = "https://api.example.com/v1/oidc/orgs/0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"
	var d IssuerDiscovery
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	if d.Issuer != issuer || d.JwksUri != issuer+"/jwks" || len(d.IdTokenSigningAlgValuesSupported) != 1 {
		t.Errorf("metadata = %+v, want issuer %s and its keys", d, issuer)
	}
}

// checkKeySet fails the test unless body is a JSON Web Key Set holding the one key fakeIDTokens publishes.
func checkKeySet(t *testing.T, body []byte) {
	t.Helper()
	var set JSONWebKeySet
	if err := json.Unmarshal(body, &set); err != nil {
		t.Fatal(err)
	}
	want := JSONWebKey{Kty: "RSA", Use: "sig", Alg: "RS256", Kid: "key-1", N: "bW9k", E: "AQAB"}
	if len(set.Keys) != 1 || set.Keys[0] != want {
		t.Errorf("keys = %+v, want %+v", set.Keys, want)
	}
}
