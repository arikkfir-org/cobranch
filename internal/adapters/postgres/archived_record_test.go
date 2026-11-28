package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// An archived branch's runs and deliveries are those of its name while it had it: a branch pushed under the name again
// has its own, and the archived one keeps the teardown its archiving queued.
func TestCodeStoreReadsAnArchivedBranchRecord(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	author := person("Max", "max@example.com")
	settings := func(branch string) git.TipSettings { return tip(t, branch, "blob-1", deliveryFile+jobsFile) }
	f.push(t, pushOf(repo, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, author)), settings("main"))
	f.push(t, pushOf(repo, f.max, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: git.ZeroSHA, New: shaB}}, commit(shaB, author, shaA)),
		settings("feature/login"))
	f.push(t, pushOf(repo, f.max, "", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: shaB, New: git.ZeroSHA}}))
	first, err := f.c.ArchivedBranchNamed(ctx, repo, "feature/login")
	if err != nil {
		t.Fatal(err)
	}
	f.push(t, pushOf(repo, f.max, "pack-3", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: git.ZeroSHA, New: shaC}}, commit(shaC, author, shaA)),
		settings("feature/login"))
	again, err := f.c.Branch(ctx, repo, "feature/login")
	if err != nil {
		t.Fatal(err)
	}

	all := f.runs(t, repo)
	tests := []struct {
		name     string
		branchID uuid.UUID
		want     func(line string) bool
	}{
		{name: "the archived branch's", branchID: first.ID, want: func(line string) bool { return lineAt(line, "feature/login@b") }},
		{name: "the branch that took its name", branchID: again.ID, want: func(line string) bool { return lineAt(line, "feature/login@c") }},
		{name: "a branch that is none", branchID: uuid.New(), want: func(string) bool { return false }},
		{name: "the zero ID, which is no branch's", branchID: uuid.Nil, want: func(string) bool { return false }},
	}
	for _, tt := range tests {
		want := slices.DeleteFunc(slices.Clone(all), func(line string) bool { return !tt.want(line) })
		q := code.RunsQuery{BranchID: &tt.branchID, Limit: 100}
		list, err := f.c.Runs(ctx, repo, q)
		if err != nil {
			t.Fatal(err)
		}
		count, err := f.c.CountRuns(ctx, repo, q)
		if err != nil || len(list) != len(want) || count != len(want) || (tt.branchID == first.ID && len(want) == 0) {
			t.Errorf("%s runs: %d listed, %d counted, %v; want %q", tt.name, len(list), count, err, want)
		}
		for _, r := range list {
			if r.Ref != "refs/heads/feature/login" || !tt.want("feature/login@"+r.SHA[:1]) {
				t.Errorf("%s runs hold #%d on %s at %s", tt.name, r.Number, r.Ref, r.SHA)
			}
		}
	}
	f.checkArchivedDeliveries(t, first.ID, again.ID)
}

// lineAt reports whether a run's line names where, a branch and the start of its commit.
func lineAt(line, where string) bool {
	return slices.Contains(strings.Fields(line), where)
}

// checkArchivedDeliveries checks the deliveries of the archived feature/login, and that neither the live branch of its
// name nor another repository has any as an archived branch.
func (f *jobsFixture) checkArchivedDeliveries(t *testing.T, archivedID, liveID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	repo := f.website.ID
	list, err := f.c.ArchivedBranchDeliveries(ctx, repo, archivedID, nil, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range slices.Backward(list) {
		got = append(got, deliveryLine(d.Number, d.Target, d.Branch, d.SHA, d.Kind, d.State, d.Reason))
	}
	if len(got) == 0 || slices.ContainsFunc(list, func(d code.Delivery) bool { return d.Branch != "feature/login" || d.SHA == shaC }) {
		t.Errorf("ArchivedBranchDeliveries() = %q; want the archived branch's alone, none at c", got)
	}
	if !slices.ContainsFunc(list, func(d code.Delivery) bool { return d.SHA == shaB }) {
		t.Errorf("ArchivedBranchDeliveries() = %q; want the delivery of b", got)
	}
	teardowns, err := f.c.ArchivedBranchDeliveries(ctx, repo, archivedID, []code.DeliveryKind{code.Teardown}, 0, 100)
	if err != nil || len(teardowns) != 1 {
		t.Errorf("ArchivedBranchDeliveries(teardown) = %+v, %v; want the one its archiving queued", teardowns, err)
	}
	if page, err := f.c.ArchivedBranchDeliveries(ctx, repo, archivedID, nil, list[len(list)-1].Number, 100); err != nil || len(page) != 0 {
		t.Errorf("ArchivedBranchDeliveries(before its oldest) = %+v, %v; want none", page, err)
	}
	for name, ids := range map[string][2]uuid.UUID{"a live branch": {repo, liveID}, "another repository": {f.secret.ID, archivedID}} {
		if page, err := f.c.ArchivedBranchDeliveries(ctx, ids[0], ids[1], nil, 0, 100); err != nil || len(page) != 0 {
			t.Errorf("ArchivedBranchDeliveries(%s) = %+v, %v; want none", name, page, err)
		}
	}
}
