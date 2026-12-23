package rest

import (
	"strings"
	"testing"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
)

// publicPlan turns Acme and website public, and opens Olivia's plan to everyone.
func publicPlan(t *testing.T, suffix string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		path := artifactPath(t, planID, suffix)(f)
		f.store.AllowPublicAccess(true)
		f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
		f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
		if _, err := f.artifactStore.Update(t.Context(), f.olivia.User.ID, planID, artifacts.AnyVersion, artifacts.Changes{Title: "Plan",
			RepositoryAccess: artifacts.ReachNone, OrganizationAccess: artifacts.ReachNone, PublicAccess: artifacts.ReachView}); err != nil {
			t.Fatal(err)
		}
		return path
	}
}

func TestPublicArtifactAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "open one to everyone", viewer: olivia, method: "PATCH", path: artifactPath(t, planID, ""), body: `{"publicAccess":"view"}`,
			header: ifMatchHeader(`"1"`), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[Artifact](t, body); val(got.PublicAccess) != ArtifactPublicAccessView {
					t.Errorf("opened %s", body)
				}
			}},
		{name: "open a viewed one to everyone", viewer: maxim, method: "PATCH", path: artifactPath(t, chartID, ""), body: `{"publicAccess":"view"}`,
			header: ifMatchHeader("*"), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "who reaches one", viewer: olivia, method: "GET", path: artifactPath(t, planID, "/access"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if !strings.Contains(string(body), `"publicAccess":"none"`) {
					t.Errorf("access %s", body)
				}
			}},
		{name: "someone from elsewhere reads a public one", viewer: nia, method: "GET", path: publicPlan(t, ""), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[Artifact](t, body)
				if val(got.PublicAccess) != ArtifactPublicAccessView || got.Permissions == nil ||
					strings.Join(*got.Permissions, ",") != "artifacts.list,artifacts.read" {
					t.Errorf("got %s", body)
				}
			}},
		{name: "someone from elsewhere lists it", viewer: nia, method: "GET", path: func(f *orgFixture) string {
			publicPlan(t, "")(f)
			return "/v1/orgs/acme/repos/website/artifacts"
		}, wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
			if !strings.Contains(string(body), planID.String()) || strings.Contains(string(body), chartID.String()) {
				t.Errorf("listed %s", body)
			}
		}},
		{name: "someone from elsewhere doesn't learn who reaches it", viewer: nia, method: "GET", path: publicPlan(t, "/access"), wantStatus: 404,
			wantCode: "organization.not_found"},
	})
}
