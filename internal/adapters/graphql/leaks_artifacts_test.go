package graphql

import (
	"slices"
	"testing"

	"cobranch.dev/internal/adapters/stacktest"
)

// TestVisitorsReadArtifacts checks what a visitor, and someone signed in who belongs to neither organization, read of
// artifacts through the API: website's that their owner opened to everyone, with their versions, but not website's
// others, nor handbook's, nor who reaches them; and that they change none.
func TestVisitorsReadArtifacts(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	plan, notes := s.Artifact(t, stacktest.Website, "Plan", true).String(), s.Artifact(t, stacktest.Website, "Notes", false).String()
	guide := s.Artifact(t, stacktest.Handbook, "Guide", true).String()
	in := func(path ...string) []string { return append([]string{"organization"}, path...) }
	artifact := func(id, selection string) string { return acme(`artifact(id: "` + id + `") { ` + selection + ` }`) }
	reads := []read{
		{document: acme(`artifacts { id }`), path: in("artifacts", "0", "id")},
		{document: website(`artifacts { id }`), path: in("repository", "artifacts", "0", "id")},
		{document: artifact(plan, `versions { number }`), path: in("artifact", "versions", "0", "number")},
		{document: artifact(plan, `versionByNumber(number: 0) { body }`), path: in("artifact", "versionByNumber", "body")},
		{document: artifact(notes, `title`), path: in("artifact"), hidden: true},
		{document: artifact(guide, `title`), path: in("artifact"), hidden: true},
		{document: acme(`artifacts { id }`), path: in("artifacts", "1"), hidden: true},
	}
	for _, caller := range []string{"anyone", "nia"} {
		t.Run(caller, func(t *testing.T) {
			s.checkReads(t, caller, reads)
			s.checkChanges(t, caller, []string{
				`createArtifact(organizationID: ` + acmeID + `, repositoryID: ` + websiteID +
					`, input: {title: "Spam", kind: DOCUMENT, mediaType: "text/markdown", body: "Spam"}) { id }`,
				`updateArtifact(organizationID: ` + acmeID + `, id: "` + plan + `", input: {title: "Spam"}) { id }`,
				`addArtifactVersion(organizationID: ` + acmeID + `, id: "` + plan + `", input: {mediaType: "text/markdown", body: "Spam"}) { number }`,
				`deleteArtifact(organizationID: ` + acmeID + `, id: "` + plan + `")`,
				`shareArtifact(organizationID: ` + acmeID + `, id: "` + plan + `", principalID: "` + stacktest.Nia.String() + `", role: VIEWER)`,
				`unshareArtifact(organizationID: ` + acmeID + `, id: "` + plan + `", principalID: "` + stacktest.Nia.String() + `")`,
			})
		})
	}
	t.Run("a visitor reads neither who reaches it nor the task that wrote it", func(t *testing.T) {
		for caller, want := range map[string]string{"anyone": unauthenticated, "nia": notFound} {
			if got := s.query(t, caller, artifact(plan, `access { publicAccess }`)); !slices.Equal(got.codes(), []string{want}) {
				t.Errorf("%s: access: %+v, want %s alone", caller, got, want)
			}
		}
		document := artifact(plan, `taskNumber versions { taskNumber }`)
		for caller, written := range map[string]bool{"anyone": false, "nia": false, "max": true} {
			got := s.query(t, caller, document)
			if len(got.Errors) > 0 || (lookup(got.Data, in("artifact", "taskNumber")...) != nil) != written ||
				(lookup(got.Data, in("artifact", "versions", "0", "taskNumber")...) != nil) != written {
				t.Errorf("%s: %+v, want the task shown: %t", caller, got, written)
			}
		}
	})
}
