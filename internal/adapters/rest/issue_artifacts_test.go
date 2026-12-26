package rest

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// withPlan is withIssues with Max's plan, an artifact that reaches nobody else, whose ID is planID.
func withPlan(planID *uuid.UUID, viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withIssues(func(f *orgFixture) *auth.Authentication {
		*planID = f.issueStore.AddArtifact(orgstest.ArtifactScope{OrgID: f.acme.ID, OwnerID: f.max.User.ID}, "Plan")
		return viewer(f)
	})
}

// onIssue is withPlan with the plan on ACME-1, open to its readers or not.
func onIssue(planID *uuid.UUID, openToReaders bool, viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withPlan(planID, func(f *orgFixture) *auth.Authentication {
		if _, err := f.issues.Attach(context.Background(), f.max.User, f.acme.ID, 1, *planID, &openToReaders); err != nil {
			panic(err)
		}
		return viewer(f)
	})
}

// publicly is viewer, reading public Acme and website.
func publicly(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		publicAcme(f)
		f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
		return viewer(f)
	}
}

// issueArtifactsPath is where ACME-1's artifacts are.
const issueArtifactsPath = "/v1/orgs/acme/issues/1/artifacts"

func TestIssueArtifactsAPI(t *testing.T) {
	t.Parallel()
	const list = issueArtifactsPath
	// Each case runs on its own, so planID is the plan of the case at hand.
	var planID uuid.UUID
	attaching := func(rest string) func(*orgFixture) string {
		return func(*orgFixture) string { return `{"artifactID":"` + planID.String() + `"` + rest + `}` }
	}
	listing := func(readable, manageable bool) func(*testing.T, *orgFixture, []byte) {
		return func(t *testing.T, f *orgFixture, body []byte) {
			got := decode[struct{ Artifacts []IssueArtifact }](t, body).Artifacts
			if len(got) != 1 || got[0].Id != planID || got[0].Title != "Plan" || got[0].Readable != readable || got[0].Manageable != manageable ||
				got[0].AttachedBy == nil || got[0].AttachedBy.Id != f.max.User.ID || got[0].Version != 1 {
				t.Errorf("artifacts = %s", body)
			}
		}
	}
	none := func(t *testing.T, _ *orgFixture, body []byte) {
		if strings.TrimSpace(string(body)) != `{"artifacts":[]}` {
			t.Errorf("artifacts = %s, want none", body)
		}
	}
	runOrgCases(t, []orgCase{
		{name: "its owner attaches one open", viewer: withPlan(&planID, maxim), method: http.MethodPost, path: fixed(list), bodyOf: attaching(`,"openToReaders":true`),
			wantStatus: 201, wantHeader: http.Header{"Etag": {`"1"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if a := decode[IssueArtifact](t, body); a.Id != planID || !a.OpenToReaders || !a.Readable || !a.Manageable {
					t.Errorf("artifact = %s", body)
				}
			}},
		{name: "without the answer", viewer: withPlan(&planID, maxim), method: http.MethodPost, path: fixed(list), bodyOf: attaching(""),
			wantStatus: 400, wantCode: "artifact.open_to_readers_required"},
		{name: "one the caller may not read", viewer: withPlan(&planID, olivia), method: http.MethodPost, path: fixed(list), bodyOf: attaching(`,"openToReaders":false`),
			wantStatus: 404, wantCode: "artifact.not_found"},
		{name: "one that is there already", viewer: onIssue(&planID, false, maxim), method: http.MethodPost, path: fixed(list), bodyOf: attaching(`,"openToReaders":true`),
			wantStatus: 409, wantCode: "artifact.already_attached"},
		{name: "on an issue that isn't", viewer: withPlan(&planID, maxim), method: http.MethodPost, path: fixed("/v1/orgs/acme/issues/99/artifacts"),
			bodyOf: attaching(`,"openToReaders":true`), wantStatus: 404, wantCode: "issue.not_found"},
		{name: "a reader of the issue sees one closed", viewer: onIssue(&planID, false, olivia), method: http.MethodGet, path: fixed(list), wantStatus: 200,
			check: listing(false, false)},
		{name: "and opens one open", viewer: onIssue(&planID, true, olivia), method: http.MethodGet, path: fixed(list), wantStatus: 200, check: listing(true, false)},
		{name: "a visitor sees nothing of one closed", viewer: onIssue(&planID, false, publicly(nia)), method: http.MethodGet, path: fixed(list), wantStatus: 200, check: none},
		{name: "and opens one open on a public issue", viewer: onIssue(&planID, true, publicly(nia)), method: http.MethodGet, path: fixed(list), wantStatus: 200,
			check: listing(true, false)},
		{name: "an outsider of a private organization", viewer: onIssue(&planID, true, nia), method: http.MethodGet, path: fixed(list), wantStatus: 404},
		{name: "the list the caller holds", viewer: onIssue(&planID, true, olivia), method: http.MethodGet, path: fixed(list), headerFor: held(olivia, fixed(list)), wantStatus: 304},
	})
}

func TestChangeIssueArtifactAPI(t *testing.T) {
	t.Parallel()
	var planID uuid.UUID
	one := func(*orgFixture) string { return issueArtifactsPath + "/" + planID.String() }
	runOrgCases(t, []orgCase{
		{name: "its owner opens one", viewer: onIssue(&planID, false, maxim), method: http.MethodPatch, path: one, header: mergePatchAt(`"1"`), body: `{"openToReaders":true}`,
			wantStatus: 200, wantHeader: http.Header{"Etag": {`"2"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if a := decode[IssueArtifact](t, body); !a.OpenToReaders || a.Version != 2 {
					t.Errorf("artifact = %s", body)
				}
			}},
		{name: "one changed meanwhile", viewer: onIssue(&planID, false, maxim), method: http.MethodPatch, path: one, header: mergePatchAt(`"7"`), body: `{"openToReaders":true}`,
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a change without its version", viewer: onIssue(&planID, false, maxim), method: http.MethodPatch, path: one, header: mergePatch, body: `{"openToReaders":true}`,
			wantStatus: 428, wantCode: "precondition.required"},
		{name: "who doesn't manage it may not open it", viewer: onIssue(&planID, false, olivia), method: http.MethodPatch, path: one, header: mergePatchAt(`"1"`),
			body: `{"openToReaders":true}`, wantStatus: 403},
		{name: "who writes the issue takes it off", viewer: onIssue(&planID, false, olivia), method: http.MethodDelete, path: one, header: matchHeader(`"1"`), wantStatus: 204,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				if left, err := f.issues.Artifacts(context.Background(), f.max.User, f.acme.ID, 1); err != nil || len(left) != 0 {
					t.Errorf("artifacts left = %+v, %v", left, err)
				}
			}},
		{name: "taken off without its version", viewer: onIssue(&planID, false, olivia), method: http.MethodDelete, path: one, wantStatus: 428, wantCode: "precondition.required"},
		{name: "one that isn't there taken off", viewer: withPlan(&planID, olivia), method: http.MethodDelete, path: one, header: matchHeader("*"), wantStatus: 404,
			wantCode: "artifact.not_found"},
		{name: "the activity names it", viewer: onIssue(&planID, false, olivia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1/activity"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if !strings.Contains(string(body), `"artifact":{"id":"`+planID.String()+`","title":"Plan"}`) || !strings.Contains(string(body), `"kind":"issue.artifact_added"`) {
					t.Errorf("activity = %s", body)
				}
			}},
	})
}
