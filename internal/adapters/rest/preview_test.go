package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/adapters/stacktest"
)

// callPreviewing answers method at path for caller, named in tokens or anyone without a credential, asking to preview
// scope.
func (s *leakStack) callPreviewing(caller, scope, method, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if token, ok := s.tokens[caller]; ok {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set(server.PreviewHeader, scope)
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, r)
	return rec
}

// TestPreviews checks who previews what through the API: Olivia, Acme's Owner, previews handbook, its private
// repository, which reads as public, and nothing outside what a visitor reads; Max, Acme's Member, may not, and
// previews Globex, which he owns, without its private repository; Nia previews nothing she can't see; nobody previews
// without a credential, and a preview does nothing a visitor can't.
func TestPreviews(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	s.tokens["olivia"] = s.Token(t, stacktest.Olivia)
	for _, tc := range []struct {
		name, caller, scope, method, path string
		status                            int
		code                              string
	}{
		{"an Owner previews a private repository", "olivia", "acme/handbook", http.MethodGet, handbookPath, http.StatusOK, ""},
		{"an Owner previews its branches", "olivia", "acme/handbook", http.MethodGet, handbookPath + "/branches", http.StatusOK, ""},
		{"a preview reads what is public already", "olivia", "acme/handbook", http.MethodGet, websitePath, http.StatusOK, ""},
		{"a preview reads nothing private outside its scope", "max", "globex", http.MethodGet, handbookPath, http.StatusNotFound, "repository.not_found"},
		{"a preview of an organization hides its private repositories", "max", "globex", http.MethodGet, ledgerPath, http.StatusNotFound, "repository.not_found"},
		{"an Owner previews an organization", "max", "globex", http.MethodGet, "/v1/orgs/globex", http.StatusOK, ""},
		{"a preview writes nothing", "olivia", "acme/handbook", http.MethodPatch, handbookPath, http.StatusForbidden, "preview.read_only"},
		{"a preview reads nothing visitors don't", "olivia", "acme/handbook", http.MethodGet, "/v1/me", http.StatusForbidden, "preview.read_only"},
		{"a preview reads what needs no credential", "olivia", "acme/handbook", http.MethodGet, "/v1/version", http.StatusOK, ""},
		{"a Member may not preview", "max", "acme/handbook", http.MethodGet, handbookPath, http.StatusForbidden, "preview.forbidden"},
		{"a repository of a private organization can't be previewed", "max", "globex/ledger", http.MethodGet, ledgerPath, http.StatusForbidden, "preview.forbidden"},
		{"a non-member previews no private repository", "nia", "acme/handbook", http.MethodGet, websitePath, http.StatusNotFound, "repository.not_found"},
		{"a non-member previews no private organization", "nia", "globex", http.MethodGet, websitePath, http.StatusNotFound, "organization.not_found"},
		{"a visitor previews nothing", "anyone", "acme/website", http.MethodGet, websitePath, http.StatusUnauthorized, "auth.unauthenticated"},
		{"a scope names an organization or a repository", "olivia", "acme/handbook/main", http.MethodGet, websitePath, http.StatusBadRequest, "preview.invalid"},
		{"a repository's scope names its organization", "olivia", "/handbook", http.MethodGet, websitePath, http.StatusBadRequest, "preview.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := s.callPreviewing(tc.caller, tc.scope, tc.method, tc.path)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if !slices.Contains(rec.Header().Values("Vary"), server.PreviewHeader) {
				t.Errorf("Vary = %q, want it to name %s", rec.Header().Values("Vary"), server.PreviewHeader)
			}
			var p Problem
			if tc.code != "" && (json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Code != tc.code) {
				t.Errorf("problem = %s, want %s", rec.Body, tc.code)
			}
		})
	}
	t.Run("a previewed repository reads as public, with what a visitor holds", s.checkPreviewedRepository)
	t.Run("a previewed organization reads as public, and lists no private repository", func(t *testing.T) {
		var org Organization
		decodeInto(t, s.callPreviewing("max", "globex", http.MethodGet, "/v1/orgs/globex"), &org)
		var body struct{ Repositories []Repository }
		decodeInto(t, s.callPreviewing("max", "globex", http.MethodGet, "/v1/orgs/globex/repos"), &body)
		if org.Visibility != OrganizationVisibilityPublic || len(body.Repositories) != 0 {
			t.Errorf("organization = %s, repositories = %+v, want public with none", org.Visibility, body.Repositories)
		}
	})
}

// checkPreviewedRepository checks that Olivia's preview of handbook reads it public, holding what a visitor of a public
// repository does, while she reads it private, holding all she does, without one.
func (s *leakStack) checkPreviewedRepository(t *testing.T) {
	var previewed, own Repository
	decodeInto(t, s.callPreviewing("olivia", "acme/handbook", http.MethodGet, handbookPath), &previewed)
	decodeInto(t, s.call("olivia", http.MethodGet, handbookPath), &own)
	if previewed.Visibility != RepositoryVisibilityPublic || !slices.Equal(previewed.ViewerPermissions, []string{"issues.read", "repo.read"}) {
		t.Errorf("previewed = %s with %v, want public with issues.read and repo.read", previewed.Visibility, previewed.ViewerPermissions)
	}
	if own.Visibility == RepositoryVisibilityPublic || !slices.Contains(own.ViewerPermissions, "repo.manage") {
		t.Errorf("as herself = %s with %s, want private with repo.manage", own.Visibility, strings.Join(own.ViewerPermissions, " "))
	}
}
