package graphql

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// personalTokenCase is a query of the viewer's personal tokens, against Alice with one of hers, "Old laptop", already
// made.
type personalTokenCase struct {
	name     string
	viewer   func(alice auth.Authentication) *auth.Authentication
	query    func(token uuid.UUID) string
	wantBody []string
}

func TestPersonalTokens(t *testing.T) {
	runPersonalTokenCases(t, []personalTokenCase{
		{name: "list as Alice", viewer: asSelf, query: fixedQuery(`{ viewer { personalTokens { name hint permissions lastUsedAt } } }`),
			wantBody: []string{`"name":"Old laptop"`, `"permissions":["repo.push","repo.read"],"lastUsedAt":null`}},
		{name: "make one with the defaults", viewer: asSelf, query: fixedQuery(`mutation { createPersonalToken(input: {name: "Laptop"}) { token { name permissions version } secret } }`),
			wantBody: []string{`"name":"Laptop","permissions":["repo.push","repo.read"],"version":1`, `"secret":"cbp_`}},
		{name: "make one with permissions", viewer: asSelf,
			query:    fixedQuery(`mutation { createPersonalToken(input: {name: "CI", permissions: ["repo.read", "org.read"]}) { token { permissions } } }`),
			wantBody: []string{`"permissions":["org.read","repo.read"]`}},
		{name: "a permission that isn't one", viewer: asSelf, query: fixedQuery(`mutation { createPersonalToken(input: {name: "CI", permissions: ["repo.all"]}) { secret } }`),
			wantBody: []string{`"code":"BAD_USER_INPUT"`, `"reason":"token.permission_unknown"`}},
		{name: "make one under a token", viewer: underPersonalToken, query: fixedQuery(`mutation { createPersonalToken(input: {name: "Laptop"}) { secret } }`),
			wantBody: []string{`"code":"FORBIDDEN"`, `"reason":"token.session_required"`}},
		{name: "make one as anonymous", query: fixedQuery(`mutation { createPersonalToken(input: {name: "Laptop"}) { secret } }`),
			wantBody: []string{`"code":"UNAUTHENTICATED"`}},
		{name: "revoke one", viewer: asSelf, query: func(token uuid.UUID) string { return `mutation { revokePersonalToken(id: "` + token.String() + `") }` },
			wantBody: []string{`{"data":{"revokePersonalToken":true}}`}},
		{name: "revoke one nobody has", viewer: asSelf, query: fixedQuery(`mutation { revokePersonalToken(id: "` + uuid.NewString() + `") }`),
			wantBody: []string{`{"data":{"revokePersonalToken":false}}`}},
		{name: "revoke nonsense", viewer: asSelf, query: fixedQuery(`mutation { revokePersonalToken(id: "nope") }`),
			wantBody: []string{`{"data":{"revokePersonalToken":false}}`}},
	})
}

func TestSetPersonalTokenPermissions(t *testing.T) {
	runPersonalTokenCases(t, []personalTokenCase{
		{name: "change one", viewer: asSelf, query: changing(`permissions: ["repo.read", "org.read"], expectedVersion: 1`),
			wantBody: []string{`{"data":{"setPersonalTokenPermissions":{"name":"Old laptop","permissions":["org.read","repo.read"],"version":2}}}`}},
		{name: "change one from any version", viewer: asSelf, query: changing(`permissions: ["repo.read"]`), wantBody: []string{`"permissions":["repo.read"],"version":2`}},
		{name: "change one from another version", viewer: asSelf, query: changing(`permissions: ["repo.read"], expectedVersion: 2`),
			wantBody: []string{`"code":"CONFLICT"`, `"reason":"precondition.failed"`}},
		{name: "change one from a version below 1", viewer: asSelf, query: changing(`permissions: ["repo.read"], expectedVersion: 0`),
			wantBody: []string{`"code":"BAD_USER_INPUT"`, `"reason":"version.invalid"`}},
		{name: "change one to none", viewer: asSelf, query: changing(`permissions: []`), wantBody: []string{`"code":"BAD_USER_INPUT"`, `"reason":"token.permissions_empty"`}},
		{name: "change one under a token", viewer: underPersonalToken, query: changing(`permissions: ["org.manage"]`), wantBody: []string{`"code":"FORBIDDEN"`, `"reason":"token.session_required"`}},
		{name: "change one as anonymous", query: changing(`permissions: ["repo.read"]`), wantBody: []string{`"code":"UNAUTHENTICATED"`}},
		{name: "change one nobody has", viewer: asSelf, query: fixedQuery(`mutation { setPersonalTokenPermissions(id: "` + uuid.NewString() + `", permissions: ["repo.read"]) { name } }`),
			wantBody: []string{`"code":"NOT_FOUND"`, `"reason":"token.not_found"`}},
		{name: "change nonsense", viewer: asSelf, query: fixedQuery(`mutation { setPersonalTokenPermissions(id: "nope", permissions: ["repo.read"]) { name } }`),
			wantBody: []string{`"code":"NOT_FOUND"`, `"reason":"token.not_found"`}},
	})
}

func runPersonalTokenCases(t *testing.T, tests []personalTokenCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, alice, _ := signedIn(t)
			token, _, err := service.CreateToken(context.Background(), alice, auth.TokenInput{Name: "Old laptop"})
			if err != nil {
				t.Fatal(err)
			}
			var viewer *auth.Authentication
			if tt.viewer != nil {
				viewer = tt.viewer(alice)
			}
			req := httptest.NewRequest("POST", "/", strings.NewReader(`{"query":`+jsonString(tt.query(token.ID))+`}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			as(viewer, NewHandler("v1", "", service, emptyOrgs(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)).ServeHTTP(rec, req)
			for _, want := range tt.wantBody {
				if !strings.Contains(rec.Body.String(), want) {
					t.Errorf("body = %s, want %s in it", rec.Body, want)
				}
			}
		})
	}
}

func asSelf(alice auth.Authentication) *auth.Authentication { return &alice }

// underPersonalToken is Alice, signed in with one of her personal tokens rather than her session.
func underPersonalToken(alice auth.Authentication) *auth.Authentication {
	return &auth.Authentication{User: alice.User, Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialPersonalToken, Permissions: []string{"repo.read"}}}
}

// fixedQuery is a query that names no token.
func fixedQuery(query string) func(uuid.UUID) string { return func(uuid.UUID) string { return query } }

// changing is a mutation that changes the token the case starts with, given args beside its ID.
func changing(args string) func(uuid.UUID) string {
	return func(token uuid.UUID) string {
		return `mutation { setPersonalTokenPermissions(id: "` + token.String() + `", ` + args + `) { name permissions version } }`
	}
}
