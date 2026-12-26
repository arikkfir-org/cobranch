package graphql

import (
	"reflect"
	"testing"
)

// TestVisitorsReadIssues checks what a visitor, and someone signed in who belongs to neither organization, read of
// Acme's issues through the API: those attached to website, with their activity, branches and relations, and the issue
// website's branches work on, but not those attached to handbook or to no repository, nor Globex's; and that they change
// none.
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
				`addIssueRelation(organizationID: ` + acmeID + `, number: 1, kind: RELATED, other: 2) { kind }`,
				`removeIssueRelation(organizationID: ` + acmeID + `, number: 1, kind: RELATED, other: 2)`,
				`placeIssueInEpic(organizationID: ` + acmeID + `, epicNumber: 7, number: 8, beforeNumber: 1)`,
				`createIssueView(organizationID: ` + acmeID + `, input: {name: "spam"}) { id }`,
				`pinIssueView(organizationID: ` + acmeID + `, id: "all") { id }`,
			})
		})
	}
	t.Run("a visitor reads a relation only to an issue they read", func(t *testing.T) { visitorsReadRelations(t, s) })
	t.Run("a visitor lists website's issues alone", func(t *testing.T) {
		document := acme(`issues { issues { number } }`)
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

// visitorsReadRelations relates Acme's ACME-1, website's, to ACME-2, website's too, and to ACME-4, handbook's, and
// checks that a visitor and someone of neither organization read the first relation alone, and a member both.
func visitorsReadRelations(t *testing.T, s *leakStack) {
	for kind, other := range map[string]int{"blocks": 2, "related": 4} {
		s.Exec(t, `INSERT INTO issue_relations (from_issue_id, to_issue_id, org_id, kind)
			SELECT i.id, o.id, i.org_id, $1 FROM issues i JOIN issues o ON o.org_id = i.org_id JOIN organizations org ON org.id = i.org_id
			WHERE org.slug = 'acme' AND i.number = 1 AND o.number = $2`, kind, other)
	}
	document := acme(`issue(number: 1) { relations { issue { number } } }`)
	for caller, want := range map[string][]any{"anyone": numbers(2), "nia": numbers(2), "max": numbers(2, 4)} {
		got := s.query(t, caller, document)
		var related []any
		relations, _ := lookup(got.Data, "organization", "issue", "relations").([]any) // no relations reads as none
		for _, r := range relations {
			related = append(related, lookup(r, "issue", "number"))
		}
		if len(got.Errors) > 0 || !reflect.DeepEqual(related, want) {
			t.Errorf("%s: %+v, want relations to %v", caller, got, want)
		}
	}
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
		{document: acme(`issueGroups(groupBy: [REPOSITORY]) { groups { repository { slug } } }`), path: in("issueGroups", "groups", "0", "repository", "slug")},
		{document: acme(`issueViews { id }`), path: in("issueViews", "0", "id")},
		{document: `{ organization(slug: "globex") { issueGroups { count } } }`, path: in("issueGroups"), hidden: true},
		{document: website(`branch(name: "feature") { issues { issue { number } } }`), path: in("repository", "branch", "issues", "0", "issue", "number")},
		{document: website(`archivedBranch(id: "` + s.archived.Old.String() + `") { issues { issue { number } } }`),
			path: in("repository", "archivedBranch", "issues", "0", "issue", "number")},
		{document: `{ organization(slug: "globex") { issue(number: 1) { number } } }`, path: in("issue"), hidden: true},
	}
	for number, hidden := range map[string]bool{"1": false, "2": false, "4": true, "6": true} {
		cases = append(cases, read{document: issue(number, `number activity { kind } branches { name } relations { kind }`), path: in("issue", "number"),
			hidden: hidden})
	}
	return append(cases, read{document: issue("2", `branches { name }`), path: in("issue", "branches", "1", "name")},
		read{document: issue("1", `activity { kind }`), path: in("issue", "activity", "0", "kind")})
}
