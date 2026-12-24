package code_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// An archived branch's change runs to the head it was archived at: from main's tip then, or, for one that merged at
// that head, from the tip its merge was made onto.
func TestArchivedBranchDiff(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(f *archivedFixture) code.Viewer
		branch  code.ArchivedBranch
		live    bool
		want    code.DiffRequest
		wantErr error
	}{
		{name: "one archived unmerged, against main's tip then", branch: code.ArchivedBranch{Head: sha(6), Base: sha(5)},
			want: code.DiffRequest{Base: sha(5), Head: sha(6), FromMergeBase: true}},
		{name: "one merged at its head, against the tip its merge was made onto",
			branch: code.ArchivedBranch{Head: sha(6), Base: sha(5), Merge: &code.Merge{Head: sha(6), Base: sha(4)}},
			want:   code.DiffRequest{Base: sha(4), Head: sha(6), FromMergeBase: true}},
		{name: "one pushed again since its merge, against main's tip then",
			branch: code.ArchivedBranch{Head: sha(6), Base: sha(5), Merge: &code.Merge{Head: sha(1), Base: sha(4)}},
			want:   code.DiffRequest{Base: sha(5), Head: sha(6), FromMergeBase: true}},
		{name: "one whose merge kept no tip, against main's tip then",
			branch: code.ArchivedBranch{Head: sha(6), Base: sha(5), Merge: &code.Merge{Head: sha(6)}},
			want:   code.DiffRequest{Base: sha(5), Head: sha(6), FromMergeBase: true}},
		{name: "one archived while the repository had no main", branch: code.ArchivedBranch{Head: sha(6)},
			wantErr: &orgs.ValidationError{Code: "branch.no_base"}},
		{name: "a live branch's ID", live: true, wantErr: repos.ErrNotFound},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *archivedFixture) code.Viewer { return f.nia },
			branch: code.ArchivedBranch{Head: sha(6), Base: sha(5)}, wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newArchivedFixture()
			withDiffs(f.fixture)
			tt.branch.ID = uuid.New()
			f.store.Archived[f.repo] = append(f.store.Archived[f.repo], tt.branch)
			viewer, id := f.max, tt.branch.ID
			if tt.viewer != nil {
				viewer = tt.viewer(f)
			}
			if tt.live {
				id = codetest.BranchID(f.repo, "feature/x")
			}
			got, err := f.service.ArchivedBranchDiff(t.Context(), viewer, f.repo, id, code.DiffFilter{})
			counts, countsErr := f.service.ArchivedBranchDiffCounts(t.Context(), viewer, f.repo, id)
			if !sameError(err, tt.wantErr) || !sameError(countsErr, tt.wantErr) {
				t.Fatalf("ArchivedBranchDiff error = %v, ArchivedBranchDiffCounts error = %v; want %v", err, countsErr, tt.wantErr)
			}
			if want := diffAndCounts(tt.want, tt.wantErr); !reflect.DeepEqual(f.objects.Diffs, want) {
				t.Errorf("asked Git for %v, want %v", f.objects.Diffs, want)
			}
			if tt.wantErr == nil && (got.Head != sha(6) || counts.Head != sha(6) || counts.Files != len(got.Files)) {
				t.Errorf("got %+v and counts %+v, want the change to 6, counted alike", got, counts)
			}
		})
	}
}

// diffAndCounts is what a diff and then its counts ask Git for: want, then want counted only; nothing when wantErr
// refuses them first.
func diffAndCounts(want code.DiffRequest, wantErr error) []code.DiffRequest {
	if wantErr != nil {
		return nil
	}
	counted := want
	counted.CountsOnly = true
	return []code.DiffRequest{want, counted}
}

// A number finds its branch, live or archived, for a viewer who reads the repository.
func TestNumberedBranch(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(f *archivedFixture) code.Viewer
		number  int
		want    func(f *archivedFixture) code.NumberedBranch
		wantErr error
	}{
		{name: "a live branch", number: 3, want: func(f *archivedFixture) code.NumberedBranch {
			return code.NumberedBranch{Number: 3, ID: codetest.BranchID(f.repo, "feature/x"), Name: "feature/x"}
		}},
		{name: "an archived branch", number: 30, want: func(f *archivedFixture) code.NumberedBranch {
			return code.NumberedBranch{Number: 30, ID: f.one.ID, Name: "fix/one", Archived: true}
		}},
		{name: "a number no branch has", number: 31, wantErr: repos.ErrNotFound},
		{name: "a viewer who doesn't read the repository finds none", number: 3, viewer: func(f *archivedFixture) code.Viewer { return f.nia },
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newArchivedFixture()
			f.store.Archived[f.repo][0].Number = 30
			viewer, want := f.max, code.NumberedBranch{}
			if tt.viewer != nil {
				viewer = tt.viewer(f)
			}
			if tt.want != nil {
				want = tt.want(f)
			}
			if got, err := f.service.NumberedBranch(t.Context(), viewer, f.repo, tt.number); !sameError(err, tt.wantErr) || got != want {
				t.Errorf("NumberedBranch(%d) = %+v, %v; want %+v, %v", tt.number, got, err, want, tt.wantErr)
			}
		})
	}
}

// An archived branch's deliveries are those under its name since it was created and before another branch took the
// name, the teardown of its archiving included, whatever became of their environments.
func TestArchivedBranchDeliveries(t *testing.T) {
	tests := []struct {
		name     string
		viewer   func(f *archivedFixture) code.Viewer
		id       func(f *archivedFixture) uuid.UUID
		kinds    []code.DeliveryKind
		before   int64
		limit    int
		want     []int64
		wantNext int64
		wantErr  error
	}{
		{name: "every delivery of its life, newest first", want: []int64{4, 3, 2}},
		{name: "of a kind", kinds: []code.DeliveryKind{code.Teardown}, want: []int64{4}},
		{name: "a page, and where the next starts", limit: 2, want: []int64{4, 3}, wantNext: 3},
		{name: "the page before a delivery", before: 3, want: []int64{2}},
		{name: "a kind that is none", kinds: []code.DeliveryKind{"rollback"}, wantErr: &orgs.ValidationError{Code: "kind.invalid"}},
		{name: "a page too long", limit: code.MaxDeliveriesPage + 1, wantErr: &orgs.ValidationError{Code: "limit.invalid"}},
		{name: "a live branch's ID", id: func(f *archivedFixture) uuid.UUID { return codetest.BranchID(f.repo, "feature/x") }, wantErr: repos.ErrNotFound},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *archivedFixture) code.Viewer { return f.nia },
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newArchivedFixture()
			created := f.at.Add(-24 * time.Hour)
			f.store.Archived[f.repo][0].CreatedAt = created
			f.store.DeliveryList[f.repo] = []code.Delivery{
				{Number: 1, Branch: "fix/one", Kind: code.DeliverCommit, QueuedAt: created.Add(-time.Hour)}, // of a branch of its name before it
				{Number: 2, Branch: "fix/one", Kind: code.DeliverCommit, QueuedAt: created.Add(time.Hour)},
				{Number: 3, Branch: "fix/one", Kind: code.Resync, QueuedAt: created.Add(2 * time.Hour)},
				{Number: 4, Branch: "fix/one", Kind: code.Teardown, QueuedAt: f.at},
				{Number: 5, Branch: "feature/x", Kind: code.DeliverCommit, QueuedAt: f.at},
			}
			viewer, id := f.max, f.one.ID
			if tt.viewer != nil {
				viewer = tt.viewer(f)
			}
			if tt.id != nil {
				id = tt.id(f)
			}
			page, err := f.service.ArchivedBranchDeliveries(t.Context(), viewer, f.repo, id, tt.kinds, tt.before, tt.limit)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("ArchivedBranchDeliveries error = %v, want %v", err, tt.wantErr)
			}
			var got []int64
			for _, d := range page.Deliveries {
				got = append(got, d.Number)
			}
			if !reflect.DeepEqual(got, tt.want) || page.Next != tt.wantNext {
				t.Errorf("ArchivedBranchDeliveries = %v, next %d; want %v, next %d", got, page.Next, tt.want, tt.wantNext)
			}
		})
	}
}
