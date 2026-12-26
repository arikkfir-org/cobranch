package rest

import (
	"net/http"
	"net/url"
	"slices"
	"testing"

	"cobranch.dev/internal/adapters/stacktest"

	"github.com/google/uuid"
)

// TestVisitorsReadIssues checks what a visitor, and someone signed in who belongs to neither organization, read of
// Acme's issues through the API: those attached to website, with their activity, branches and relations, but not
// those attached to handbook, nor Globex's, nor the organization's labels; and that they change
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
	cases = append(cases, read(acme+"/issues"), read(acme+"/issues?groupBy=status,repository"), read(acme+"/issues/groups?groupBy=repository"),
		read(acme+"/issue-views"), read(acme+"/issue-views/all"), hidden(globex+"/issues"), hidden(globex+"/issues/groups"), hidden(globex+"/issue-views"),
		closed(http.MethodPost, acme+"/issue-views"), closed(http.MethodPut, acme+"/issue-views/all/pin"),
		hidden(globex+"/issues/1"), closed(http.MethodGet, acme+"/labels"), closed(http.MethodPost, acme+"/issues"),
		closed(http.MethodPatch, acme+"/issues/1"), closed(http.MethodDelete, acme+"/issues/1"), closed(http.MethodPost, acme+"/labels"),
		read(websitePath+"/branches/feature/issues"), closed(http.MethodPut, websitePath+"/branches/feature/issues/2"),
		closed(http.MethodDelete, websitePath+"/branches/feature/issues/2"),
		closed(http.MethodPut, acme+"/issues/7/order/8"), closed(http.MethodGet, acme+"/issues/1/access"), closed(http.MethodPost, acme+"/issues/1/access"),
		closed(http.MethodDelete, acme+"/issues/1/access/"+uuid.NewString()), closed(http.MethodPut, acme+"/issues/1/relations/related/2"), closed(http.MethodDelete, acme+"/issues/1/relations/related/2"))
	s.check(t, cases)
	t.Run("a visitor reads a relation only to an issue they read", func(t *testing.T) { visitorsReadRelations(t, s) })
	t.Run("a visitor lists website's issues alone", func(t *testing.T) { checkVisitorsList(t, s, acme) })
	t.Run("a filter by a repository a visitor doesn't read matches nothing", func(t *testing.T) { checkHiddenRepositoryFilter(t, s, acme) })
	t.Run("a filter by relations counts the issues a visitor reads alone", func(t *testing.T) { checkHiddenRelationFilter(t, s, acme) })
	t.Run("a visitor's groups count website's issues alone", func(t *testing.T) { checkVisitorsGroups(t, s, acme) })
	t.Run("a visitor reads an issue's branches", func(t *testing.T) {
		var issue Issue
		decodeInto(t, s.call("anyone", http.MethodGet, acme+"/issues/2"), &issue)
		var branches struct{ Branches []IssueBranch }
		decodeInto(t, s.call("anyone", http.MethodGet, acme+"/issues/2/branches"), &branches)
		if issue.Branch == nil || issue.Branch.Name != "feature" || len(branches.Branches) != 2 ||
			len(issue.Branches) != 2 || issue.Branches[0].Name != "feature" || !issue.Branches[1].Deleted {
			t.Errorf("issue %+v, branches %+v; want feature linked last, and feature and old", issue, branches.Branches)
		}
	})
}

// visitorsReadRelations relates Acme's ACME-1, website's, to ACME-2, website's too, and to ACME-4, handbook's, and
// checks that a visitor and someone of neither organization read the first relation alone, as website's Developer does, and the Owner
// both.
func visitorsReadRelations(t *testing.T, s *leakStack) {
	for kind, other := range map[string]int{"blocks": 2, "related": 4} {
		s.Exec(t, `INSERT INTO issue_relations (from_issue_id, to_issue_id, org_id, kind)
			SELECT i.id, o.id, i.org_id, $1 FROM issues i JOIN issues o ON o.org_id = i.org_id JOIN organizations org ON org.id = i.org_id
			WHERE org.slug = 'acme' AND i.number = 1 AND o.number = $2`, kind, other)
	}
	for caller, want := range map[string][]string{"anyone": {"ACME-2"}, "nia": {"ACME-2"}, "max": {"ACME-2"}, "olivia": {"ACME-2", "ACME-4"}} {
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

// checkVisitorsList checks that a visitor lists website's issues alone, as website's Developer does, and the Owner
// every issue.
func checkVisitorsList(t *testing.T, s *leakStack, acme string) {
	t.Helper()
	for _, caller := range []string{"anyone", "nia", "max", "olivia"} {
		var page struct{ Issues []Issue }
		decodeInto(t, s.call(caller, http.MethodGet, acme+"/issues"), &page)
		var numbers []int
		for _, i := range page.Issues {
			numbers = append(numbers, i.Number)
		}
		want := []int{8, 7, 3, 2, 1}
		if caller == "olivia" {
			want = []int{8, 7, 6, 5, 4, 3, 2, 1}
		}
		if !slices.Equal(numbers, want) {
			t.Errorf("%s: issues %v, want %v", caller, numbers, want)
		}
	}
}

// checkHiddenRepositoryFilter checks that a filter by handbook, which a visitor doesn't read, finds them nothing.
func checkHiddenRepositoryFilter(t *testing.T, s *leakStack, acme string) {
	t.Helper()
	filter := url.QueryEscape(`{"conditions":[{"property":"repository","operator":"is","values":["` + stacktest.Handbook.String() + `"]}]}`)
	for caller, want := range map[string]int{"anyone": 0, "nia": 0, "max": 0, "olivia": 3} {
		var page struct{ Issues []Issue }
		decodeInto(t, s.call(caller, http.MethodGet, acme+"/issues?filter="+filter), &page)
		if len(page.Issues) != want {
			t.Errorf("%s: %d issues about handbook, want %d", caller, len(page.Issues), want)
		}
	}
}

// checkHiddenRelationFilter checks that a filter by relations counts only the issues a visitor reads: after
// visitorsReadRelations, ACME-1 relates to ACME-2, website's, and to ACME-4, handbook's, which a visitor doesn't read.
func checkHiddenRelationFilter(t *testing.T, s *leakStack, acme string) {
	t.Helper()
	var hidden Issue
	decodeInto(t, s.call("olivia", http.MethodGet, acme+"/issues/4"), &hidden)
	for _, tc := range []struct {
		filter string
		want   map[string][]int
	}{
		{`{"conditions":[{"property":"relations","operator":"is","values":["` + hidden.Id.String() + `"]}]}`,
			map[string][]int{"anyone": nil, "nia": nil, "olivia": {1}}},
		{`{"conditions":[{"property":"relations","operator":"is_set"}]}`, map[string][]int{"anyone": {2, 1}, "nia": {2, 1}, "olivia": {4, 2, 1}}},
	} {
		for caller, want := range tc.want {
			var page struct{ Issues []Issue }
			decodeInto(t, s.call(caller, http.MethodGet, acme+"/issues?filter="+url.QueryEscape(tc.filter)), &page)
			var numbers []int
			for _, i := range page.Issues {
				numbers = append(numbers, i.Number)
			}
			if !slices.Equal(numbers, want) {
				t.Errorf("%s: %s lists %v, want %v", caller, tc.filter, numbers, want)
			}
		}
	}
}

// checkVisitorsGroups checks that a visitor's groups count website's issues alone.
func checkVisitorsGroups(t *testing.T, s *leakStack, acme string) {
	t.Helper()
	for _, caller := range []string{"anyone", "nia"} {
		var groups IssueGroups
		decodeInto(t, s.call(caller, http.MethodGet, acme+"/issues/groups?groupBy=repository"), &groups)
		if groups.Count != 5 || len(groups.Groups) != 1 || groups.Groups[0].Repository == nil || groups.Groups[0].Repository.Slug != "website" {
			t.Errorf("%s: groups %+v, want website's 5 issues alone", caller, groups)
		}
	}
}
