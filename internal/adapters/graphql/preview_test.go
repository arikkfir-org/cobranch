package graphql

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/adapters/stacktest"
)

// queryPreviewing answers document for caller, named in tokens or anyone without a credential, asking to preview
// scope, and checks the answer varies by it.
func (s *leakStack) queryPreviewing(t *testing.T, caller, scope, document string) answer {
	t.Helper()
	body, err := json.Marshal(map[string]string{"query": document})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(server.PreviewHeader, scope)
	if token, ok := s.tokens[caller]; ok {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, r)
	if !slices.Contains(rec.Header().Values("Vary"), server.PreviewHeader) {
		t.Errorf("Vary = %q, want it to name %s", rec.Header().Values("Vary"), server.PreviewHeader)
	}
	var out answer
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v", rec.Body, err)
	}
	return out
}

// TestPreviews checks who previews what through the API: Olivia, Acme's Owner, previews handbook, its private
// repository, which reads as public, and nothing outside what a visitor reads; Max, Acme's Member, may not, and
// previews Globex, which he owns, without its private repository; Nia previews nothing she can't see; nobody previews
// without a credential, and a preview does nothing a visitor can't.
func TestPreviews(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	s.tokens["olivia"] = s.Token(t, stacktest.Olivia)
	handbook := acme(`repository(slug: "handbook") { visibility viewerPermissions branches { name } }`)
	for _, tc := range []struct {
		name, caller, scope, document string
		// data is what the answer's data holds, when its errors are none, or else the codes of its errors.
		data  map[string]any
		codes []string
	}{
		{"an Owner previews a private repository", "olivia", "acme/handbook", handbook, map[string]any{"organization": map[string]any{"repository": map[string]any{
			"visibility": "PUBLIC", "viewerPermissions": []any{"issues.read", "repo.read"}, "branches": []any{map[string]any{"name": "main"}}}}}, nil},
		{"a preview reads nothing private outside its scope", "max", "globex", handbook, map[string]any{"organization": map[string]any{"repository": nil}}, nil},
		{"a preview of an organization hides its private repositories", "max", "globex",
			`{ organization(slug: "globex") { visibility repositories { slug } } }`,
			map[string]any{"organization": map[string]any{"visibility": "PUBLIC", "repositories": []any{}}}, nil},
		{"a preview reads nothing visitors don't", "olivia", "acme/handbook", `{ permissions(scope: ORGANIZATION) }`, nil, []string{forbidden}},
		{"a preview writes nothing", "olivia", "acme/handbook", `mutation { revokeSession(id: "` + stacktest.Acme.String() + `") }`, nil, []string{forbidden}},
		{"a preview reads what needs no credential", "olivia", "acme/handbook", `{ version }`, map[string]any{"version": "v1"}, nil},
		{"a Member may not preview", "max", "acme/handbook", handbook, nil, []string{forbidden}},
		{"a repository of a private organization can't be previewed", "max", "globex/ledger", handbook, nil, []string{forbidden}},
		{"a non-member previews no private repository", "nia", "acme/handbook", handbook, nil, []string{notFound}},
		{"a visitor previews nothing", "anyone", "acme/website", handbook, nil, []string{unauthenticated}},
		{"a scope names an organization or a repository", "olivia", "acme/handbook/main", handbook, nil, []string{badUserInput}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := s.queryPreviewing(t, tc.caller, tc.scope, tc.document)
			if !slices.Equal(got.codes(), tc.codes) || (tc.codes == nil && !reflect.DeepEqual(got.Data, tc.data)) {
				t.Errorf("%+v, want %v with errors %v", got, tc.data, tc.codes)
			}
		})
	}
}
