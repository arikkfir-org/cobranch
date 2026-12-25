package rest

import (
	"net/http"
	"slices"
	"testing"
)

// TestVisitorsReadIssues checks what a visitor, and someone signed in who belongs to neither organization, read of
// Acme's issues through the API: those attached to website, with their activity and branches, but not those attached
// to handbook or to no repository, nor Globex's, nor the organization's labels; and that they change none.
func TestVisitorsReadIssues(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	const acme, globex = "/v1/orgs/acme", "/v1/orgs/globex"
	var cases []leak
	for number, readOf := range map[string]func(string) leak{"1": read, "2": read, "4": hidden, "6": hidden} {
		for _, path := range []string{"", "/activity", "/branches"} {
			cases = append(cases, readOf(acme+"/issues/"+number+path))
		}
	}
	cases = append(cases, read(acme+"/issues"), read(acme+"/issues?status=delivered&status=canceled"), hidden(globex+"/issues"),
		hidden(globex+"/issues/1"), closed(http.MethodGet, acme+"/labels"), closed(http.MethodPost, acme+"/issues"),
		closed(http.MethodPatch, acme+"/issues/1"), closed(http.MethodDelete, acme+"/issues/1"), closed(http.MethodPost, acme+"/labels"),
		read(websitePath+"/branches/feature/issues"), closed(http.MethodPut, websitePath+"/branches/feature/issues/2"),
		closed(http.MethodDelete, websitePath+"/branches/feature/issues/2"))
	s.check(t, cases)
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
