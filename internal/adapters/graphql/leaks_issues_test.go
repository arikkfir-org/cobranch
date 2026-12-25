package graphql

import (
	"reflect"
	"testing"
)

// TestVisitorsReadIssues checks what a visitor, and someone signed in who belongs to neither organization, read of
// Acme's issues through the API: those attached to website, with their activity and branches, and the issue website's
// branches work on, but not those attached to handbook or to no repository, nor Globex's; and that they change none.
func TestVisitorsReadIssues(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	for _, caller := range []string{"anyone", "nia"} {
		t.Run(caller, func(t *testing.T) {
			s.checkReads(t, caller, issuesReads(s))
			s.checkChanges(t, caller, []string{
				`createIssue(organizationID: ` + acmeID + `, input: {title: "Spam"}) { number }`,
				`updateIssue(organizationID: ` + acmeID + `, number: 1, input: {title: "Spam"}) { number }`,
				`deleteIssue(organizationID: ` + acmeID + `, number: 1)`,
				`linkBranch(organizationID: ` + acmeID + `, repositoryID: ` + websiteID + `, branch: "feature", number: 1) { __typename }`,
				`unlinkBranch(organizationID: ` + acmeID + `, repositoryID: ` + websiteID + `, branch: "feature", number: 2)`,
				`createLabel(organizationID: ` + acmeID + `, input: {name: "spam"}) { id }`,
			})
		})
	}
	t.Run("a visitor lists website's issues alone", func(t *testing.T) {
		document := acme(`issues(filter: {statuses: [BACKLOG, TODO, IN_PROGRESS, IN_REVIEW, MERGED, DELIVERED, CANCELED]}) { issues { number } }`)
		for caller, want := range map[string][]any{"anyone": numbers(8, 7, 3, 2, 1), "nia": numbers(8, 7, 3, 2, 1), "max": numbers(8, 7, 6, 5, 4, 3, 2, 1)} {
			got := s.query(t, caller, document)
			var listed []any
			issues, _ := lookup(got.Data, "organization", "issues", "issues").([]any)
			for _, issue := range issues {
				listed = append(listed, lookup(issue, "number"))
			}
			if len(got.Errors) > 0 || !reflect.DeepEqual(listed, want) {
				t.Errorf("%s: %+v, want issues %v", caller, got, want)
			}
		}
	})
}

// numbers are issues' numbers as a GraphQL answer holds them.
func numbers(of ...float64) []any {
	out := make([]any, len(of))
	for i, n := range of {
		out[i] = n
	}
	return out
}

// issuesReads are the reads of Acme's issues: website's 1 and 2, the issue website's feature and archived old work
// on, which a visitor reads, and handbook's 4, 6, attached to none, and Globex's, which they don't.
func issuesReads(s *leakStack) []read {
	issue := func(number, selection string) string {
		return acme(`issue(number: ` + number + `) { ` + selection + ` }`)
	}
	in := func(path ...string) []string { return append([]string{"organization"}, path...) }
	cases := []read{
		{document: acme(`issues { issues { number } }`), path: in("issues", "issues", "0")},
		{document: website(`branch(name: "feature") { issues { issue { number } } }`), path: in("repository", "branch", "issues", "0", "issue", "number")},
		{document: website(`archivedBranch(id: "` + s.archived.Old.String() + `") { issues { issue { number } } }`),
			path: in("repository", "archivedBranch", "issues", "0", "issue", "number")},
		{document: `{ organization(slug: "globex") { issue(number: 1) { number } } }`, path: in("issue"), hidden: true},
	}
	for number, hidden := range map[string]bool{"1": false, "2": false, "4": true, "6": true} {
		cases = append(cases, read{document: issue(number, `number activity { kind } branches { name }`), path: in("issue", "number"), hidden: hidden})
	}
	return append(cases, read{document: issue("2", `branches { name }`), path: in("issue", "branches", "1", "name")},
		read{document: issue("1", `activity { kind }`), path: in("issue", "activity", "0", "kind")})
}
