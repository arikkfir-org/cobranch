package restclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
)

// The branches of repository acme/website that branchesAPI holds: tidy live, footer archived, and the thread of
// footer's conversation; and the people behind them.
var (
	tidyID, footerID, footerThreadID = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000c2"), uuid.MustParse("0190f1b2-0000-7000-8000-0000000000c3"),
		uuid.MustParse("0190f1b2-0000-7000-8000-0000000000d1")
	oliviaID, noahID = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000e1"), uuid.MustParse("0190f1b2-0000-7000-8000-0000000000e2")
	footerSHA        = strings.Repeat("f", 40)
	branchesAt       = time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
)

// branchesAPI is the REST API's calls that the branches tool makes, over repository acme/website in memory.
type branchesAPI struct{}

func (branchesAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	repo, q := "/v1/orgs/acme/repos/website/", r.URL.Query()
	footer := "archived-branches/" + footerID.String()
	switch strings.TrimPrefix(r.URL.Path, repo) {
	case "branches":
		answer(w, http.StatusOK, map[string]any{"branches": []Branch{tidy(false)}})
	case "branches/tidy":
		answer(w, http.StatusOK, tidy(true))
	case "branches/tidy/description":
		describe(w, r)
	case "branch-numbers/2":
		answer(w, http.StatusOK, NumberedBranch{Number: 2, Id: tidyID, Name: "tidy"})
	case "branch-numbers/3":
		answer(w, http.StatusOK, NumberedBranch{Number: 3, Id: footerID, Name: "footer", Archived: true})
	case "branch-numbers/4":
		answer(w, http.StatusOK, NumberedBranch{Number: 4, Id: footerID, Name: "tidy"})
	case "archived-branches":
		if q.Get("name") == "footer" {
			footerNamesakes(w, q)
			return
		}
		if q.Get("name") != "foot" || q.Get("person") != noahID.String() || q.Get("issue") != "42" || q.Get("limit") != "2" {
			problem(w, http.StatusBadRequest, "query.invalid", "Unexpected query "+r.URL.RawQuery)
			return
		}
		answer(w, http.StatusOK, map[string]any{"branches": []ArchivedBranch{footerBranch(false), footerBranch(false)}, "archivedCount": 9})
	case footer:
		answer(w, http.StatusOK, footerBranch(true))
	case footer + "/chat":
		if q.Get("limit") != "2" {
			problem(w, http.StatusBadRequest, "query.invalid", "Unexpected query "+r.URL.RawQuery)
			return
		}
		thread := ChatThread{Id: footerThreadID, CreatedAt: branchesAt, StartedBy: &Principal{Id: oliviaID, DisplayName: "Olivia"}, ResolvedAt: &branchesAt,
			ReviewID: ptr(uuid.New()), Anchor: &ChatAnchor{Sha: footerSHA, Path: "footer.html", StartLine: 3, EndLine: 4},
			Messages: &[]ChatMessage{{Id: footerThreadID, Body: "Why?", CreatedAt: branchesAt, Author: &Principal{Id: oliviaID, DisplayName: "Olivia"}}}}
		answer(w, http.StatusOK, map[string]any{"threads": []ChatThread{thread}, "updatesCursor": "1"})
	case "commits/" + footerSHA:
		c := footerCommit()
		c.Push = &Push{Id: uuid.New(), Pusher: &Principal{Id: noahID, DisplayName: "Noah"}, Transport: "https", At: branchesAt, Branches: []string{"footer"}}
		c.Branch = &CommitBranch{Id: footerID, Name: "footer", Archived: true}
		answer(w, http.StatusOK, c)
	case "/v1/orgs/acme/issues/42/branches":
		answer(w, http.StatusOK, map[string]any{"branches": []IssueBranch{{Repository: IssueRepository{Id: uuid.New(), Slug: "website", Name: "Website"},
			Name: "footer", Head: footerSHA, Deleted: true, Verb: Fixes, LinkOrigin: LinkOriginName, VerbOrigin: VerbOriginText, LinkedAt: branchesAt}}})
	case "/v1/orgs/acme/members":
		answer(w, http.StatusOK, map[string]any{"members": []Member{{UserID: oliviaID, DisplayName: "Olivia", JoinedAt: branchesAt, Roles: []Role{}}}})
	default:
		problem(w, http.StatusNotFound, "branch.not_found", "No such branch.")
	}
}

// footerNamesakes answers a page of the archived branches whose name holds footer, as a read of footer's namesakes asks
// for them: three pages, the first with no branch named footer itself, the last with no next.
func footerNamesakes(w http.ResponseWriter, q url.Values) {
	pages := map[string][]string{"": {"footer-old", "Footer"}, "2": {"footer", "old-footer", "footer"}, "3": {"footer"}}
	names, ok := pages[q.Get("cursor")]
	if !ok || q.Get("limit") != "100" {
		problem(w, http.StatusBadRequest, "query.invalid", "Unexpected query "+q.Encode())
		return
	}
	var branches []ArchivedBranch
	for _, name := range names {
		b := footerBranch(false)
		b.Name = name
		branches = append(branches, b)
	}
	if next := map[string]string{"": "2", "2": "3"}[q.Get("cursor")]; next != "" {
		w.Header().Set("Link", `<?`+url.Values{"cursor": {next}, "limit": {"100"}, "name": {"footer"}}.Encode()+`>; rel="next"`)
	}
	answer(w, http.StatusOK, map[string]any{"branches": branches, "archivedCount": 6})
}

// describe answers a change to tidy's description: one of whatever version it is, to "Sweeps.".
func describe(w http.ResponseWriter, r *http.Request) {
	var in BranchDescriptionInput
	if r.Method != http.MethodPut || r.Header.Get("If-Match") != "*" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Description != "Sweeps." {
		problem(w, http.StatusBadRequest, "request.invalid", "Unexpected change "+r.Method+" "+r.Header.Get("If-Match"))
		return
	}
	w.Header().Set("ETag", `"3"`)
	answer(w, http.StatusOK, BranchDescription{Description: in.Description, DescriptionHTML: "<p>Sweeps.</p>", Version: 3})
}

// tidy is branch tidy as the API answers it, with its issues and description when read alone.
func tidy(withIssue bool) Branch {
	b := Branch{Id: tidyID, Number: 2, Name: "tidy", Head: strings.Repeat("a", 40), CreatedAt: branchesAt, UpdatedAt: branchesAt, Checks: []BranchCheck{},
		Status: ptr(BranchStatus("merged")), Ahead: ptr(0), Behind: ptr(1), Merge: &BranchMerge{Head: strings.Repeat("a", 40), At: branchesAt}}
	if withIssue {
		b.Issues = &[]BranchIssue{{Number: 42, Identifier: "ACME-42", Title: "Sweep", Status: "delivered", Priority: "low", Verb: Fixes, LinkOrigin: LinkOriginHand,
			VerbOrigin: VerbOriginText}, {Number: 7, Identifier: "ACME-7", Title: "Tidy up", Status: "in_progress", Priority: "low", Verb: PartOf,
			LinkOrigin: LinkOriginDescription, VerbOrigin: VerbOriginText}}
		b.Description = &BranchDescription{Description: "Sweeps.", DescriptionHTML: "<p>Sweeps.</p>", Version: 1}
	}
	return b
}

// footerBranch is archived branch footer as the API answers it, with its issues when read alone.
func footerBranch(withIssue bool) ArchivedBranch {
	c := footerCommit()
	b := ArchivedBranch{Id: footerID, Number: 3, Name: "footer", Head: footerSHA, Commit: &c, CreatedAt: branchesAt, ArchivedAt: branchesAt.Add(time.Hour),
		ArchivedBy: &Principal{Id: oliviaID, DisplayName: "Olivia"}, Cause: "push", Base: ptr(strings.Repeat("8", 40)), AheadCount: ptr(3)}
	if withIssue {
		b.Issues = &[]BranchIssue{{Number: 42, Identifier: "ACME-42", Title: "Sweep", Status: "delivered", Priority: "low", Verb: Fixes, LinkOrigin: LinkOriginName,
			VerbOrigin: VerbOriginText}}
	}
	return b
}

// footerCommit is footer's head commit as the API answers it, without its push and its branch.
func footerCommit() Commit {
	return Commit{Sha: footerSHA, Message: "Fix the footer\n\nIt overflowed.", Author: Person{Name: "Noah", Email: "noah@example.com", At: branchesAt,
		Principal: &Principal{Id: noahID, DisplayName: "Noah"}}, Committer: Person{Name: "Noah", At: branchesAt}, Parents: []string{}, Annotations: []Annotation{},
		Reviews: []Review{}}
}

func TestBranchesReads(t *testing.T) {
	t.Parallel()
	c, ctx := codeClient(t, branchesAPI{}), context.Background()
	olivia, noah := &agents.Principal{ID: oliviaID, DisplayName: "Olivia"}, &agents.Principal{ID: noahID, DisplayName: "Noah"}
	commit := harness.Commit{SHA: footerSHA, Subject: "Fix the footer", Author: "Noah", AuthorPrincipal: noah, AuthoredAt: branchesAt}
	liveTidy := harness.Branch{ID: tidyID, Number: 2, Name: "tidy", Head: strings.Repeat("a", 40), CreatedAt: branchesAt, UpdatedAt: branchesAt, Status: "merged",
		Ahead: ptr(0), Behind: ptr(1), Merged: true, Merge: &harness.BranchMerge{Head: strings.Repeat("a", 40), At: branchesAt}}
	archivedFooter := harness.Branch{ID: footerID, Number: 3, Name: "footer", Archived: true, Head: footerSHA, Commit: commit, CreatedAt: branchesAt,
		ArchivedAt: branchesAt.Add(time.Hour), ArchivedBy: olivia, Cause: "push", Base: strings.Repeat("8", 40), Ahead: ptr(3)}
	described := func(b harness.Branch) harness.Branch {
		b.Description = "Sweeps."
		return b
	}
	withIssues := func(b harness.Branch, issues ...harness.BranchIssue) harness.Branch {
		b.Issues = issues
		return b
	}
	sweep := func(origin string) harness.BranchIssue {
		return harness.BranchIssue{Number: 42, Identifier: "ACME-42", Title: "Sweep", Status: "delivered", Verb: "fixes", LinkOrigin: origin}
	}
	tidyUp := harness.BranchIssue{Number: 7, Identifier: "ACME-7", Title: "Tidy up", Status: "in_progress", Verb: "part-of", LinkOrigin: "description"}
	pushed := commit
	pushed.Pusher, pushed.Branch = noah, &harness.CommitBranch{ID: footerID, Name: "footer", Archived: true}
	tt := []struct {
		name string
		call func() (any, error)
		want any
	}{
		{"live branches", func() (any, error) { return c.Branches(ctx, "acme", "website") }, []harness.Branch{liveTidy}},
		{"a live branch, with its issues and description", func() (any, error) { return c.Branch(ctx, "acme", "website", "tidy") }, described(withIssues(liveTidy, sweep("hand"), tidyUp))},
		{"a description", func() (any, error) { return nil, c.DescribeBranch(ctx, "acme", "website", "tidy", "Sweeps.") }, nil},
		{"archived branches, one more than asked for", func() (any, error) {
			b, more, err := c.ArchivedBranches(ctx, "acme", "website", harness.ArchivedBranchQuery{Name: "foot", Person: noahID, Issue: 42, Limit: 1})
			return []any{b, more}, err
		}, []any{[]harness.Branch{archivedFooter}, true}},
		{"an archived branch, with its issue", func() (any, error) { return c.ArchivedBranch(ctx, "acme", "website", footerID) }, withIssues(archivedFooter, sweep("name"))},
		{"a live branch by its number", func() (any, error) { return c.NumberedBranch(ctx, "acme", "website", 2) }, described(withIssues(liveTidy, sweep("hand"), tidyUp))},
		{"an archived branch by its number", func() (any, error) { return c.NumberedBranch(ctx, "acme", "website", 3) }, withIssues(archivedFooter, sweep("name"))},
		{"a commit, with its push and its branch", func() (any, error) { return c.Commit(ctx, "acme", "website", footerSHA) }, pushed},
		{"an issue's branches", func() (any, error) { return c.IssueBranches(ctx, "acme", 42) }, []harness.IssueBranch{{Repo: "website", Name: "footer", Deleted: true}}},
		{"the members", func() (any, error) { return c.Members(ctx, "acme") }, []agents.Principal{*olivia}},
		{"an archived branch's threads", func() (any, error) {
			threads, more, err := c.Threads(ctx, "acme", harness.Chat{Repo: "website", Branch: "footer", ArchivedBranchID: footerID}, 1)
			return []any{threads, more}, err
		}, []any{[]harness.ChatThread{{ID: footerThreadID, StartedBy: "Olivia", At: branchesAt, Resolved: true, Review: true,
			Anchor:   &harness.ChatAnchor{SHA: footerSHA, Path: "footer.html", StartLine: 3, EndLine: 4},
			Messages: []harness.ChatMessage{{ID: footerThreadID, Author: "Olivia", At: branchesAt, Body: "Why?"}}}}, false}},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := tc.call()
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestArchivedBranchesNamed(t *testing.T) {
	t.Parallel()
	c := codeClient(t, branchesAPI{})
	tt := []struct {
		name      string
		limit     int
		wantCount int
		wantMore  bool
	}{
		{"pages until one more than asked for", 1, 1, true},
		{"pages to the end", 5, 3, false},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, more, err := c.ArchivedBranches(context.Background(), "acme", "website", harness.ArchivedBranchQuery{Name: "footer", ExactName: true, Limit: tc.limit})
			if err != nil || len(got) != tc.wantCount || more != tc.wantMore || slices.ContainsFunc(got, func(b harness.Branch) bool { return b.Name != "footer" }) {
				t.Errorf("ArchivedBranches(footer, exactly, %d) = %+v, %v, %v, want %d named footer, more: %v", tc.limit, got, more, err, tc.wantCount, tc.wantMore)
			}
		})
	}
}

func TestBranchesNotFound(t *testing.T) {
	t.Parallel()
	c, ctx := codeClient(t, branchesAPI{}), context.Background()
	tt := []struct {
		name string
		call func() error
	}{
		{"a live branch", func() error { _, err := c.Branch(ctx, "acme", "website", "gone"); return err }},
		{"a live branch to describe", func() error { return c.DescribeBranch(ctx, "acme", "website", "gone", "Sweeps.") }},
		{"an archived branch", func() error { _, err := c.ArchivedBranch(ctx, "acme", "website", tidyID); return err }},
		{"a number", func() error { _, err := c.NumberedBranch(ctx, "acme", "website", 9); return err }},
		{"a commit", func() error { _, err := c.Commit(ctx, "acme", "website", strings.Repeat("0", 40)); return err }},
		{"an issue", func() error { _, err := c.IssueBranches(ctx, "acme", 7); return err }},
	}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.call(); !errors.Is(err, harness.ErrNotFound) || !strings.Contains(err.Error(), "No such branch.") {
				t.Errorf("got %v, want harness.ErrNotFound", err)
			}
		})
	}
	if b, err := c.NumberedBranch(ctx, "acme", "website", 4); !errors.Is(err, harness.ErrNotFound) {
		t.Errorf("NumberedBranch(4), whose name another branch took since = %+v, %v; want harness.ErrNotFound", b, err)
	}
	if _, _, err := c.ArchivedBranches(ctx, "acme", "website", harness.ArchivedBranchQuery{Limit: 1}); err == nil || errors.Is(err, harness.ErrNotFound) ||
		!strings.Contains(err.Error(), "400") {
		t.Errorf("ArchivedBranches(a query the API refuses) = %v", err)
	}
}
