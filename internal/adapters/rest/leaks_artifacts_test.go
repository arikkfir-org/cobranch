package rest

import (
	"net/http"
	"testing"

	"cobranch.dev/internal/adapters/stacktest"
)

// TestVisitorsReadArtifacts checks what a visitor, and someone signed in who belongs to neither organization, read of
// artifacts through the API: website's that their owner opened to everyone, with their versions, but not website's
// others, nor handbook's, nor who reaches them, nor the task that wrote them; and that they change none.
func TestVisitorsReadArtifacts(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	plan, notes := s.Artifact(t, stacktest.Website, "Plan", true), s.Artifact(t, stacktest.Website, "Notes", false)
	guide := s.Artifact(t, stacktest.Handbook, "Guide", true)
	const acme = "/v1/orgs/acme/artifacts/"
	cases := []leak{read("/v1/orgs/acme/artifacts"), read(websitePath + "/artifacts"), hidden(handbookPath + "/artifacts")}
	for id, readOf := range map[string]func(string) leak{plan.String(): read, notes.String(): hidden, guide.String(): hidden} {
		for _, path := range []string{"", "/versions", "/versions/1", "/versions/0/raw"} {
			cases = append(cases, readOf(acme+id+path))
		}
	}
	cases = append(cases, closed(http.MethodGet, acme+plan.String()+"/access"), closed(http.MethodPost, "/v1/orgs/acme/artifacts"),
		closed(http.MethodPost, websitePath+"/artifacts"), closed(http.MethodPatch, acme+plan.String()), closed(http.MethodDelete, acme+plan.String()),
		closed(http.MethodPost, acme+plan.String()+"/versions"), closed(http.MethodPost, acme+plan.String()+"/access"), closed(http.MethodDelete, acme+plan.String()+"/access/"+stacktest.Nia.String()))
	s.check(t, cases)
	t.Run("a visitor lists the public artifact alone, without its task", func(t *testing.T) {
		for _, path := range []string{"/v1/orgs/acme/artifacts", websitePath + "/artifacts"} {
			var page struct{ Artifacts []Artifact }
			decodeInto(t, s.call("anyone", http.MethodGet, path), &page)
			if len(page.Artifacts) != 1 || page.Artifacts[0].Id != plan || page.Artifacts[0].TaskNumber != nil {
				t.Errorf("%s: %+v, want the plan alone, without its task", path, page.Artifacts)
			}
		}
	})
	t.Run("a member alone reads the task that wrote it", func(t *testing.T) {
		for caller, written := range map[string]bool{"anyone": false, "nia": false, "max": true} {
			var a Artifact
			decodeInto(t, s.call(caller, http.MethodGet, acme+plan.String()), &a)
			var versions struct{ Versions []ArtifactVersion }
			decodeInto(t, s.call(caller, http.MethodGet, acme+plan.String()+"/versions"), &versions)
			if (a.TaskNumber != nil) != written || len(versions.Versions) != 1 || (versions.Versions[0].TaskNumber != nil) != written {
				t.Errorf("%s: %+v, versions %+v; want the task shown: %t", caller, a, versions.Versions, written)
			}
		}
	})
}
