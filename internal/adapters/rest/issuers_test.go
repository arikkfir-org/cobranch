package rest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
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

// stubSigner is code.IDTokenSigner, which signs nothing: its tokens say only whom they are for.
type stubSigner struct{}

func (stubSigner) Sign(_ context.Context, _ idtokens.Run, audience string) (idtokens.Token, error) {
	if audience == "" || len(audience) > idtokens.MaxAudience {
		return idtokens.Token{}, idtokens.ErrAudience
	}
	return idtokens.Token{ID: uuid.New(), Signed: "token for " + audience, ExpiresAt: time.Date(2026, 12, 7, 9, 10, 0, 0, time.FixedZone("IST", 2*3600))}, nil
}

func (s stubSigner) SignDelivery(ctx context.Context, _ idtokens.Delivery, audience string) (idtokens.Token, error) {
	return s.Sign(ctx, idtokens.Run{}, audience)
}

// asRunningRun adds, after withRuns' runs, #4 of deploy, a script's run that runs, has the code service sign ID tokens
// and answers the run's own token: its job, acting in acme and on website as the job declared.
func asRunningRun(f *orgFixture) *auth.Authentication {
	return withRuns(func(f *orgFixture) *auth.Authentication {
		def := jobs.Job{Name: "deploy", Script: "make deploy", Permissions: jobs.DefaultPermissions}
		r := f.codeStore.AddRun(f.website.ID, code.Run{SHA: shaOf("c"), Ref: "refs/heads/main", Definition: def, State: jobs.StateRunning, OrgID: f.acme.ID,
			Job: code.Principal{ID: uuid.New(), DisplayName: def.Name}, Trigger: jobs.Event{Kind: jobs.EventPush, SHA: shaOf("c"), Ref: "refs/heads/main"},
			QueuedAt: time.Now()})
		f.codeStore.Now = time.Now()
		f.code.WithIDTokens(stubSigner{})
		return &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: r.Job.ID, Kind: auth.KindJob, DisplayName: def.Name}},
			Credential: auth.Credential{ID: r.ID, Kind: auth.CredentialRunToken, OrgID: f.acme.ID, RepoID: f.website.ID, Permissions: def.Permissions}}
	})(f)
}

// asRunThatReadsNothing is asRunningRun whose job declared no repo.read: its run still gets its token.
func asRunThatReadsNothing(f *orgFixture) *auth.Authentication {
	a := asRunningRun(f)
	a.Credential.Permissions = []string{"annotations.write"}
	return a
}

// asLimitedRun is asRunningRun once the run was issued every token its hour allows.
func asLimitedRun(f *orgFixture) *auth.Authentication {
	a := asRunningRun(f)
	f.codeStore.IDTokens = map[uuid.UUID][]codetest.IssuedIDToken{}
	for range code.IDTokenLimit {
		f.codeStore.IDTokens[a.Credential.ID] = append(f.codeStore.IDTokens[a.Credential.ID], codetest.IssuedIDToken{ID: uuid.New(), At: f.codeStore.Now})
	}
	return a
}

// maxBesideARun is Max, who develops website, beside asRunningRun's run.
func maxBesideARun(f *orgFixture) *auth.Authentication {
	asRunningRun(f)
	return maxDeveloping(f)
}

func TestRunIDTokenAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a run gets its token, never cached", viewer: asRunningRun, method: http.MethodGet, path: fixed(runsPath + "/4/id-token?audience=sts.example"),
			wantStatus: 200, wantHeader: http.Header{"Cache-Control": {"no-store"}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[RunIDToken](t, body)
				if got.Token != "token for sts.example" || !got.ExpiresAt.Equal(time.Date(2026, 12, 7, 7, 10, 0, 0, time.UTC)) || got.ExpiresAt.Location() != time.UTC {
					t.Errorf("token = %s", body)
				}
			}},
		{name: "a run whose job reads nothing of its repository", viewer: asRunThatReadsNothing, method: http.MethodGet,
			path: fixed(runsPath + "/4/id-token?audience=sts.example"), wantStatus: 200},
		{name: "another repository's path", viewer: asRunningRun, method: http.MethodGet,
			path: fixed("/v1/orgs/acme/repos/nope/runs/4/id-token?audience=sts.example"), wantStatus: 404, wantCode: "run.not_found"},
		{name: "no audience", viewer: asRunningRun, method: http.MethodGet, path: fixed(runsPath + "/4/id-token"), wantStatus: 400},
		{name: "an empty audience", viewer: asRunningRun, method: http.MethodGet, path: fixed(runsPath + "/4/id-token?audience="), wantStatus: 400},
		{name: "another run's number", viewer: asRunningRun, method: http.MethodGet, path: fixed(runsPath + "/3/id-token?audience=sts.example"), wantStatus: 404},
		{name: "a member who reads the run", viewer: maxBesideARun, method: http.MethodGet, path: fixed(runsPath + "/4/id-token?audience=sts.example"), wantStatus: 404},
		{name: "past the hour's limit", viewer: asLimitedRun, method: http.MethodGet, path: fixed(runsPath + "/4/id-token?audience=sts.example"),
			wantStatus: 429, wantCode: "id_token.limited"},
		{name: "a caller with no credential", method: http.MethodGet, path: fixed(runsPath + "/4/id-token?audience=sts.example"), wantStatus: 401},
	})
}

// signingTerraform is runningTerraform's fixture with the code service signing ID tokens; limited is once the
// delivery was issued every token its hour allows.
func signingTerraform(other, limited bool) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		token := runningTerraform(other)(f)
		f.codeStore.Now = time.Now()
		f.code.WithIDTokens(stubSigner{})
		f.codeStore.IDTokens = map[uuid.UUID][]codetest.IssuedIDToken{}
		for range code.IDTokenLimit {
			if !limited {
				break
			}
			id := f.codeStore.DeliveryList[f.website.ID][1].ID
			f.codeStore.IDTokens[id] = append(f.codeStore.IDTokens[id], codetest.IssuedIDToken{ID: uuid.New(), At: f.codeStore.Now})
		}
		return token
	}
}

func TestDeliveryIDTokenAPI(t *testing.T) {
	t.Parallel()
	const path = "/v1/orgs/acme/repos/website/deliveries/2/id-token"
	runOrgCases(t, []orgCase{
		{name: "a delivery gets its token, never cached", viewer: signingTerraform(false, false), method: http.MethodGet,
			path: fixed(path + "?audience=sts.example"), wantStatus: 200, wantHeader: http.Header{"Cache-Control": {"no-store"}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[DeliveryIDToken](t, body)
				if got.Token != "token for sts.example" || got.ExpiresAt.Location() != time.UTC {
					t.Errorf("token = %s", body)
				}
			}},
		{name: "no audience", viewer: signingTerraform(false, false), method: http.MethodGet, path: fixed(path), wantStatus: 400},
		{name: "another delivery's token", viewer: signingTerraform(true, false), method: http.MethodGet, path: fixed(path + "?audience=sts.example"),
			wantStatus: 404, wantCode: "delivery.not_found"},
		{name: "a delivery without Terraform roots", viewer: rendering(false), method: http.MethodGet, path: fixed(path + "?audience=sts.example"),
			wantStatus: 404},
		{name: "a member who reads the repository", viewer: withEnvironments(maxReading), method: http.MethodGet,
			path: fixed(path + "?audience=sts.example"), wantStatus: 404},
		{name: "past the hour's limit", viewer: signingTerraform(false, true), method: http.MethodGet, path: fixed(path + "?audience=sts.example"),
			wantStatus: 429, wantCode: "id_token.limited"},
		{name: "a caller with no credential", viewer: withEnvironments(nil), method: http.MethodGet, path: fixed(path + "?audience=sts.example"),
			wantStatus: 401},
	})
}

// TestIDTokenProblems checks what each refusal of an ID token answers.
func TestIDTokenProblems(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err        error
		wantStatus int
		wantCode   string
	}{
		{err: idtokens.ErrAudience, wantStatus: http.StatusBadRequest, wantCode: "request.invalid"},
		{err: idtokens.ErrNoIssuers, wantStatus: http.StatusNotFound, wantCode: "issuer.not_found"},
		{err: idtokens.ErrNoSecretsKey, wantStatus: http.StatusConflict, wantCode: "secrets_key.missing"},
		{err: idtokens.ErrNoSigningKey, wantStatus: http.StatusConflict, wantCode: "id_token.no_key"},
		{err: code.ErrIDTokenLimit, wantStatus: http.StatusTooManyRequests, wantCode: "id_token.limited"},
		{err: repos.ErrNotFound, wantStatus: http.StatusNotFound, wantCode: "run.not_found"},
	}
	for _, tt := range tests {
		var refused *apiError
		if err := idTokenFail(tt.err, "run"); !errors.As(err, &refused) || refused.status != tt.wantStatus || refused.code != tt.wantCode {
			t.Errorf("idTokenFail(%v) = %v, want %d %s", tt.err, err, tt.wantStatus, tt.wantCode)
		}
	}
}
