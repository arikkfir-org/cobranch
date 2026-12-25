package rest

import (
	"net/http"
	"slices"
	"testing"
)

// TestVisitorsReadIssues checks what a visitor, and someone signed in who belongs to neither organization, read of
// Acme's issues through the API: those attached to website, with their activity, branches and relations, but not
// those attached to handbook or to no repository, nor Globex's, nor the organization's labels; and that they change
// none.
func TestVisitorsReadIssues(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	const acme, globex = "/v1/orgs/acme", "/v1/orgs/globex"
	var cases []leak
	for number, readOf := range map[string]func(string) leak{"1": read, "2": read, "4": hidden, "6": hidden} {
		for _, path := range []string{"", "/activity", "/branches", "/relations"} {
			cases = append(cases, readOf(acme+"/issues/"+number+path))
		}
	}
	cases = append(cases, read(acme+"/issues"), read(acme+"/issues?status=delivered&status=canceled"), hidden(globex+"/issues"),
		hidden(globex+"/issues/1"), closed(http.MethodGet, acme+"/labels"), closed(http.MethodPost, acme+"/issues"),
		closed(http.MethodPatch, acme+"/issues/1"), closed(http.MethodDelete, acme+"/issues/1"), closed(http.MethodPost, acme+"/labels"),
		read(websitePath+"/branches/feature/issues"), closed(http.MethodPut, websitePath+"/branches/feature/issues/2"),
		closed(http.MethodDelete, websitePath+"/branches/feature/issues/2"),
		closed(http.MethodPut, acme+"/issues/1/relations/related/2"), closed(http.MethodDelete, acme+"/issues/1/relations/related/2"))
	s.check(t, cases)
	t.Run("a visitor reads a relation only to an issue they read", func(t *testing.T) { visitorsReadRelations(t, s) })
	t.Run("a visitor lists website's issues alone", func(t *testing.T) {
		for _, caller := range []string{"anyone", "nia", "max"} {
			var page struct{ Issues []Issue }
			decodeInto(t, s.call(caller, http.MethodGet, acme+"/issues?status=backlog&status=todo&status=in_progress&status=in_review&status=merged&status=delivered&status=canceled"), &page)
			var numbers []int
			for _, i := range page.Issues {
				numbers = append(numbers, i.Number)
			}
			want := []int{8, 7, 3, 2, 1}
			if caller == "max" {
				want = []int{8, 7, 6, 5, 4, 3, 2, 1}
			}
			if !slices.Equal(numbers, want) {
				t.Errorf("%s: issues %v, want %v", caller, numbers, want)
			}
		}
	})
	t.Run("a visitor reads an issue's branches", func(t *testing.T) {
		var issue Issue
		decodeInto(t, s.call("anyone", http.MethodGet, acme+"/issues/2"), &issue)
		var branches struct{ Branches []IssueBranch }
		decodeInto(t, s.call("anyone", http.MethodGet, acme+"/issues/2/branches"), &branches)
		if issue.Branch == nil || issue.Branch.Name != "feature" || len(branches.Branches) != 2 {
			t.Errorf("issue %+v, branches %+v; want feature linked last, and feature and old", issue, branches.Branches)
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
	for caller, want := range map[string][]string{"anyone": {"ACME-2"}, "nia": {"ACME-2"}, "max": {"ACME-2", "ACME-4"}} {
		var list struct{ Relations []IssueRelation }
		decodeInto(t, s.call(caller, http.MethodGet, "/v1/orgs/acme/issues/1/relations"), &list)
		var identifiers []string
		for _, r := range list.Relations {
			identifiers = append(identifiers, r.Issue.Identifier)
		}
		if !slices.Equal(identifiers, want) {
			t.Errorf("%s: ACME-1 relates to %v, want %v", caller, identifiers, want)
		}
	}
}
