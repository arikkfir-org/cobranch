package rest

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/stacktest"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// TestDeletingARepositoryDeletesItsIssues deletes website, whose issues ACME-1 to ACME-3, ACME-7, ACME-8 and epic ACME-9
// go with it at once, and checks what handbook's keep: ACME-4 leaves the epic and its relation, ACME-5, a duplicate, goes
// back to Backlog, and epic ACME-10 moves as the issue it lost had it move. handbook's branch works on no issue any more.
func TestDeletingARepositoryDeletesItsIssues(t *testing.T) {
	t.Parallel()
	s := stacktest.New(t)
	s.PushCode(t)
	ctx := context.Background()
	olivia := auth.User{ID: stacktest.Olivia}
	epicOver := func(title string, repoID uuid.UUID, numbers ...int) {
		t.Helper()
		epic, err := s.Issues.Create(ctx, olivia, stacktest.Acme, issues.Input{Kind: issues.KindEpic, Title: title, RepositoryID: repoID})
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range numbers {
			if _, err := s.Issues.Update(ctx, olivia, stacktest.Acme, n, issues.Patch{EpicNumber: &epic.Number}); err != nil {
				t.Fatal(err)
			}
		}
	}
	epicOver("Website's", stacktest.Website, 4)
	epicOver("Handbook's", stacktest.Handbook, 3, 6)
	for number, relation := range map[int]issues.RelationKind{4: issues.RelationBlocks, 5: issues.RelationDuplicates} {
		if _, err := s.Issues.Relate(ctx, olivia, stacktest.Acme, number, relation, 1); err != nil {
			t.Fatal(err)
		}
	}
	s.Push(t, stacktest.Handbook, map[string]string{"guide": "f"}, "f")
	if _, err := s.Issues.Link(ctx, olivia, stacktest.Acme, stacktest.Handbook, "guide", 2, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Repos.Delete(ctx, olivia, stacktest.Website); err != nil {
		t.Fatal(err)
	}
	for _, number := range []int{1, 2, 3, 7, 8, 9} {
		if _, err := s.Issues.Get(ctx, olivia, stacktest.Acme, number); !errors.Is(err, issues.ErrNotFound) {
			t.Errorf("Get(ACME-%d) = %v, want it gone with website", number, err)
		}
	}
	for number, want := range map[int]string{4: "todo", 5: "backlog", 6: "backlog in ACME-10", 10: "backlog"} {
		checkIssueLeft(t, s, number, want)
	}
	if links, err := s.Issues.OfBranch(ctx, olivia, stacktest.Acme, stacktest.Handbook, "guide"); err != nil || len(links) != 0 {
		t.Errorf("OfBranch(guide) = %+v, %v; want no issue", links, err)
	}
	var deletedNumbers []string
	if err := s.Pool.QueryRow(ctx, "SELECT array_agg(details ->> 'number' ORDER BY (details ->> 'number')::int) FROM events WHERE kind = 'issue.deleted'").
		Scan(&deletedNumbers); err != nil || !slices.Equal(deletedNumbers, []string{"1", "2", "3", "7", "8", "9"}) {
		t.Errorf("issue.deleted events of %v, %v; want one for each of website's", deletedNumbers, err)
	}
}

// checkIssueLeft checks that Acme's issue of number is as want says, its status and its epic, and relates to none.
func checkIssueLeft(t *testing.T, s *stacktest.Stack, number int, want string) {
	t.Helper()
	ctx, olivia := context.Background(), auth.User{ID: stacktest.Olivia}
	issue, err := s.Issues.Get(ctx, olivia, stacktest.Acme, number)
	if err != nil {
		t.Errorf("Get(ACME-%d) = %v, want it kept", number, err)
		return
	}
	got := string(issue.Status)
	if issue.Epic != nil {
		got += " in ACME-" + strconv.Itoa(issue.Epic.Number)
	}
	if got != want {
		t.Errorf("ACME-%d = %s, want %s", number, got, want)
	}
	if relations, err := s.Issues.Relations(ctx, olivia, stacktest.Acme, number); err != nil || len(relations) != 0 {
		t.Errorf("Relations(ACME-%d) = %+v, %v; want none", number, relations, err)
	}
}
