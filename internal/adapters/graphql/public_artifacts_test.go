package graphql

import (
	"context"
	"testing"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
)

// withPublicPlan turns Acme and website public, and opens Olivia's plan to everyone.
func (f *orgFixture) withPublicPlan() {
	f.withArtifacts()
	f.store.AllowPublicAccess(true)
	f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	if _, err := f.artifactStore.Update(context.Background(), f.olivia.User.ID, planID, artifacts.AnyVersion, artifacts.Changes{Title: "Plan",
		RepositoryAccess: artifacts.ReachNone, OrganizationAccess: artifacts.ReachNone, PublicAccess: artifacts.ReachView}); err != nil {
		panic(err)
	}
}

// publicPlanQuery is a query of the public plan, with selection.
func publicPlanQuery(selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		f.withPublicPlan()
		return `{ organization(slug: "acme") { artifact(id: "` + planID.String() + `") ` + selection + ` } }`
	}
}

func TestPublicArtifacts(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "open one to everyone", viewer: olivia, document: onArtifact(planID, "updateArtifact", `, input: {publicAccess: VIEW}, expectedVersion: 1`,
			` { publicAccess access { publicAccess } }`),
			want: []string{`"publicAccess":"VIEW","access":{"publicAccess":"VIEW"}`}},
		{name: "open a viewed one to everyone", viewer: maxim, document: onArtifact(chartID, "updateArtifact", `, input: {publicAccess: VIEW}`, ` { title }`),
			wantCode: forbidden},
		{name: "someone from elsewhere reads a public one", viewer: nia, document: publicPlanQuery(`{ title publicAccess permissions }`),
			want: []string{`"title":"Plan","publicAccess":"VIEW","permissions":["artifacts.list","artifacts.read"]`}},
		{name: "but not who reaches it", viewer: nia, document: publicPlanQuery(`{ access { publicAccess } }`), wantCode: notFound},
		{name: "someone from elsewhere lists it", viewer: nia, document: func(f *orgFixture) string {
			f.withPublicPlan()
			return `{ organization(slug: "acme") { repository(slug: "website") { artifacts { id } } } }`
		}, want: []string{`"artifacts":[{"id":"` + planID.String() + `"}]`}},
	})
}
