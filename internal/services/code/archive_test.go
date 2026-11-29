package code_test

import (
	"cmp"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// archiveCase archives branch, feature/x if none, as viewer at head, once change has changed feature/x and atWork are
// working on it, cancelling them when cancelTasks; and expects the archiving the Git server is asked for, or the error.
type archiveCase struct {
	name        string
	viewer      func(f *mergeFixture) code.Viewer
	branch      string
	head        string
	change      func(b *code.Branch)
	atWork      func(f *mergeFixture) []codetest.TaskAtWork
	cancelTasks bool
	want        func(f *mergeFixture) code.ArchiveRequest
	wantErr     error
}

// fixingLogin is task #12, an agent's, at work on the branch; or Dana's own when dana.
func fixingLogin(dana bool) func(f *mergeFixture) []codetest.TaskAtWork {
	return func(f *mergeFixture) []codetest.TaskAtWork {
		agent := uuid.New()
		if dana {
			agent = f.dana.ID
		}
		return []codetest.TaskAtWork{{AgentID: agent, Task: code.TaskAtWork{Number: 12, Title: "Fix the login", Agent: "Builder", State: "running"}}}
	}
}

// archiving is the archiving of feature/x at its head, for Dana, or for Mo past its requirements when bypass.
func archiving(bypass bool) func(f *mergeFixture) code.ArchiveRequest {
	return func(f *mergeFixture) code.ArchiveRequest {
		if bypass {
			return code.ArchiveRequest{Branch: "feature/x", Head: sha(6), By: f.mo.ID, Bypass: true}
		}
		return code.ArchiveRequest{Branch: "feature/x", Head: sha(6), By: f.dana.ID}
	}
}

func archiveCases() []archiveCase {
	dana := func(f *mergeFixture) code.Viewer { return f.dana }
	mo := func(f *mergeFixture) code.Viewer { return f.mo }
	named := func(b *code.Branch) {
		b.Requirements = &git.Requirements{Branch: b.Name, Annotations: []string{"ci/build"}}
	}
	return []archiveCase{
		{name: "a merged branch", viewer: dana, change: func(b *code.Branch) { b.Status = code.StatusMerged }, want: archiving(false)},
		{name: "a branch with commits main lacks", viewer: dana, want: archiving(false)},
		{name: "at the head the requester saw", viewer: dana, head: sha(6), want: archiving(false)},
		{name: "a head the branch moved from", viewer: dana, head: sha(5), wantErr: code.ErrBranchMoved},
		{name: "a head that names nothing", viewer: dana, head: "HEAD~1", wantErr: &orgs.ValidationError{Code: "head.invalid"}},
		{name: "main is never archived", viewer: mo, branch: "main", wantErr: &code.ArchiveError{Code: code.ArchiveDefault}},
		{name: "a branch /cobranch.yaml names takes repo.bypass", viewer: dana, change: named, wantErr: auth.ErrForbidden},
		{name: "repo.bypass archives a branch /cobranch.yaml names", viewer: mo, change: named, want: archiving(true)},
		{name: "a branch that isn't there", viewer: dana, branch: "gone", wantErr: repos.ErrNotFound},
		{name: "a Reader may not archive", viewer: func(f *mergeFixture) code.Viewer { return f.max }, wantErr: auth.ErrForbidden},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *mergeFixture) code.Viewer { return f.nia }, wantErr: repos.ErrNotFound},
		{name: "tasks at work name themselves", viewer: dana, atWork: fixingLogin(false), wantErr: &code.ArchiveError{Code: code.ArchiveTasksAtWork}},
		{name: "confirmed, it archives what tasks work on", viewer: dana, atWork: fixingLogin(false), cancelTasks: true, want: archiving(false)},
		{name: "the viewer's own task doesn't hold it back", viewer: dana, atWork: fixingLogin(true), want: archiving(false)},
	}
}

// fixture is the merge fixture with feature/x as the case changes it and the tasks at work on it.
func (tt archiveCase) fixture() *mergeFixture {
	f := newMergeFixture()
	if tt.change != nil {
		f.store.UpdateBranch(f.repo, "feature/x", tt.change)
	}
	if tt.atWork != nil {
		f.store.AtWork = map[uuid.UUID][]codetest.TaskAtWork{codetest.BranchID(f.repo, "feature/x"): tt.atWork(f)}
	}
	return f
}

func TestArchiveBranch(t *testing.T) {
	for _, tt := range archiveCases() {
		t.Run(tt.name, func(t *testing.T) {
			f := tt.fixture()
			id, err := f.service.ArchiveBranch(t.Context(), tt.viewer(f), f.repo, cmp.Or(tt.branch, "feature/x"), tt.head, tt.cancelTasks)
			if !sameArchiveError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			var want []code.ArchiveRequest
			wantID := uuid.Nil
			if tt.want != nil {
				want, wantID = []code.ArchiveRequest{tt.want(f)}, codetest.BranchID(f.repo, "feature/x")
			}
			if id != wantID {
				t.Errorf("answered the branch %s, want %s", id, wantID)
			}
			if !reflect.DeepEqual(f.objects.Archivings, want) {
				t.Errorf("the Git server was asked for %+v, want %+v", f.objects.Archivings, want)
			}
		})
	}
}

// TestArchiveBranchNamesTasksAtWork checks what an archiving that tasks at work hold back says: each task, by number,
// title and agent, in the error's words and its Tasks.
func TestArchiveBranchNamesTasksAtWork(t *testing.T) {
	t.Parallel()
	writing := code.TaskAtWork{Number: 14, Title: "Write the docs", Agent: "Scribe", State: "queued"}
	for _, tc := range []struct {
		name string
		// private makes Write the docs private to the assigner it names, Dana or another.
		private func(f *mergeFixture) *uuid.UUID
		// alone leaves Fix the login the only task at work.
		alone     bool
		want      string
		wantTasks []code.TaskAtWork
	}{
		{name: "tasks anyone sees",
			want:      "2 tasks are at work on feature/x: #12 Fix the login (Builder), #14 Write the docs (Scribe). Archiving it cancels them: confirm to go ahead.",
			wantTasks: []code.TaskAtWork{{Number: 12, Title: "Fix the login", Agent: "Builder", State: "running"}, writing}},
		{name: "one task", alone: true,
			want:      "A task is at work on feature/x: #12 Fix the login (Builder). Archiving it cancels it: confirm to go ahead.",
			wantTasks: []code.TaskAtWork{{Number: 12, Title: "Fix the login", Agent: "Builder", State: "running"}}},
		{name: "a private task of the archiver's", private: func(f *mergeFixture) *uuid.UUID { return &f.dana.ID },
			want: "2 tasks are at work on feature/x: #12 Fix the login (Builder), #14 Write the docs (Scribe). Archiving it cancels them: confirm to go ahead."},
		{name: "a private task of another's", private: func(*mergeFixture) *uuid.UUID { other := uuid.New(); return &other },
			want:      "2 tasks are at work on feature/x: #12 Fix the login (Builder), #14, a private task (Scribe). Archiving it cancels them: confirm to go ahead.",
			wantTasks: []code.TaskAtWork{{Number: 12, Title: "Fix the login", Agent: "Builder", State: "running"}, {Number: 14, Agent: "Scribe", State: "queued", Private: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newMergeFixture()
			task := writing
			if tc.private != nil {
				task.Private, task.AssignedBy = true, tc.private(f)
			}
			atWork := fixingLogin(false)(f)
			if !tc.alone {
				atWork = append(atWork, codetest.TaskAtWork{AgentID: uuid.New(), Task: task})
			}
			f.store.AtWork = map[uuid.UUID][]codetest.TaskAtWork{codetest.BranchID(f.repo, "feature/x"): atWork}
			_, err := f.service.ArchiveBranch(t.Context(), f.dana, f.repo, "feature/x", "", false)
			var refused *code.ArchiveError
			if !errors.As(err, &refused) || refused.Code != code.ArchiveTasksAtWork || refused.Message != tc.want {
				t.Fatalf("ArchiveBranch() = %v, want %q", err, tc.want)
			}
			if tc.wantTasks != nil && !reflect.DeepEqual(refused.Tasks, tc.wantTasks) {
				t.Errorf("the refusal's tasks = %+v, want %+v", refused.Tasks, tc.wantTasks)
			}
			if len(f.objects.Archivings) != 0 {
				t.Errorf("the Git server was asked for %+v, want nothing", f.objects.Archivings)
			}
		})
	}
}

func TestArchiveBranchRefused(t *testing.T) {
	refused := &code.ArchiveError{Code: code.ArchiveRefused, Message: "cobranch/ is Cobranch's own"}
	tests := []struct {
		name    string
		fail    error
		wantErr error
	}{
		{name: "an archiving the push refuses", fail: refused, wantErr: refused},
		{name: "a branch that moved meanwhile", fail: code.ErrBranchMoved, wantErr: code.ErrBranchMoved},
		{name: "no Git server", fail: code.ErrUnavailable, wantErr: code.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newMergeFixture()
			f.objects.Fail = tt.fail
			if _, err := f.service.ArchiveBranch(t.Context(), f.dana, f.repo, "feature/x", "", false); !sameArchiveError(err, tt.wantErr) {
				t.Errorf("got error %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestArchiveBranchMovedMeanwhile(t *testing.T) {
	tests := []struct {
		name    string
		head    string
		moves   int
		want    []code.ArchiveRequest
		wantErr error
	}{
		{name: "wherever it is, at the head it moved to", moves: 1, want: []code.ArchiveRequest{{Branch: "feature/x", Head: sha(8)}}},
		{name: "wherever it is, after it moved twice", moves: 2, want: []code.ArchiveRequest{{Branch: "feature/x", Head: sha(9)}}},
		{name: "wherever it is, while it keeps moving", moves: 3, wantErr: code.ErrBranchMoved},
		{name: "at the head the requester saw, once it moved", head: sha(6), moves: 1, wantErr: code.ErrBranchMoved},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newMergeFixture()
			moved, next := 0, 7
			f.objects.OnArchive = func(code.ArchiveRequest) error {
				if moved == tt.moves {
					return nil
				}
				moved++
				next++
				f.store.UpdateBranch(f.repo, "feature/x", func(b *code.Branch) { b.Head = sha(next) })
				return code.ErrBranchMoved
			}
			_, err := f.service.ArchiveBranch(t.Context(), f.dana, f.repo, "feature/x", tt.head, false)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			for i := range tt.want {
				tt.want[i].By = f.dana.ID
			}
			if !reflect.DeepEqual(f.objects.Archivings, tt.want) {
				t.Errorf("the Git server recorded %+v, want %+v", f.objects.Archivings, tt.want)
			}
		})
	}
}

func TestArchivedBranchNamed(t *testing.T) {
	at := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		viewer   func(f *mergeFixture) code.Viewer
		branch   string
		wantHead string
		wantErr  error
	}{
		{name: "the branch of a name archived last", viewer: func(f *mergeFixture) code.Viewer { return f.max }, branch: "old", wantHead: sha(2)},
		{name: "a live branch's name", viewer: func(f *mergeFixture) code.Viewer { return f.max }, branch: "feature/x", wantErr: repos.ErrNotFound},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *mergeFixture) code.Viewer { return f.nia }, branch: "old",
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newMergeFixture()
			f.store.Archived[f.repo] = []code.ArchivedBranch{{Name: "old", Head: sha(1), ArchivedAt: at},
				{Name: "old", Head: sha(2), ArchivedAt: at.Add(time.Hour)}, {Name: "feature/x", Head: sha(3), ArchivedAt: at}}
			got, err := f.service.ArchivedBranchNamed(t.Context(), tt.viewer(f), f.repo, tt.branch)
			if !sameError(err, tt.wantErr) || got.Head != tt.wantHead {
				t.Errorf("ArchivedBranchNamed(%s) = %+v, %v; want at %q, %v", tt.branch, got, err, tt.wantHead, tt.wantErr)
			}
		})
	}
}

// archivedFixture is a mergeFixture whose repository has four archived branches, an hour apart from at: fix/one, which
// Dana archived unmerged; feature/two, which merged at its head and works on issue 7; feature/three, which Mo merged
// at an earlier head and a push archived; and Fix/Four, the latest, whose head Dana wrote.
type archivedFixture struct {
	*mergeFixture
	at                    time.Time
	one, two, three, four code.ArchivedBranch
}

func newArchivedFixture() *archivedFixture {
	f := &archivedFixture{mergeFixture: newMergeFixture(), at: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)}
	dana, mo := &code.Principal{ID: f.dana.ID, DisplayName: "Dana"}, &code.Principal{ID: f.mo.ID, DisplayName: "Mo"}
	f.one = code.ArchivedBranch{ID: uuid.New(), Name: "fix/one", Head: sha(1), ArchivedAt: f.at, ArchivedBy: dana, Cause: git.ArchiveRequested}
	f.two = code.ArchivedBranch{ID: uuid.New(), Name: "feature/two", Head: sha(2), ArchivedAt: f.at.Add(time.Hour), Cause: git.ArchiveRequested,
		Merge: &code.Merge{Head: sha(2), At: f.at}}
	f.three = code.ArchivedBranch{ID: uuid.New(), Name: "feature/three", Head: sha(3), ArchivedAt: f.at.Add(2 * time.Hour), Cause: git.ArchivePushed,
		Merge: &code.Merge{Head: sha(1), By: mo, At: f.at}}
	f.four = code.ArchivedBranch{ID: uuid.New(), Name: "Fix/Four", Head: sha(4), ArchivedAt: f.at.Add(3 * time.Hour), Cause: git.ArchivePushed,
		Commit: &code.Commit{SHA: sha(4), Author: code.Person{Principal: dana}}}
	f.store.Archived[f.repo] = []code.ArchivedBranch{f.one, f.two, f.three, f.four}
	f.store.IssueBranches = map[int64][]uuid.UUID{7: {f.two.ID}}
	return f
}

// archivedCase lists the archived branches filter keeps as viewer, max if none, from before, limit long, and expects
// their names in order, where the next page starts, or the error.
type archivedCase struct {
	name     string
	viewer   func(f *archivedFixture) code.Viewer
	filter   func(f *archivedFixture) code.ArchivedFilter
	before   func(f *archivedFixture) code.ArchivedCursor
	limit    int
	want     []string
	wantNext func(f *archivedFixture) code.ArchivedCursor
	wantErr  error
}

// asked is what the case asks of f, and where it wants the next page to start: Max, every branch, from the latest
// and no next page, unless the case says otherwise.
func (tt archivedCase) asked(f *archivedFixture) (code.Viewer, code.ArchivedFilter, code.ArchivedCursor, code.ArchivedCursor) {
	viewer, filter, before, wantNext := f.max, code.ArchivedFilter{}, code.ArchivedCursor{}, code.ArchivedCursor{}
	if tt.viewer != nil {
		viewer = tt.viewer(f)
	}
	if tt.filter != nil {
		filter = tt.filter(f)
	}
	if tt.before != nil {
		before = tt.before(f)
	}
	if tt.wantNext != nil {
		wantNext = tt.wantNext(f)
	}
	return viewer, filter, before, wantNext
}

func archivedCases() []archivedCase {
	merged, unmerged := true, false
	filter := func(filter code.ArchivedFilter) func(*archivedFixture) code.ArchivedFilter {
		return func(*archivedFixture) code.ArchivedFilter { return filter }
	}
	invalid := func(code string) error { return &orgs.ValidationError{Code: code} }
	return []archivedCase{
		{name: "all of them, the latest archived first", want: []string{"Fix/Four", "feature/three", "feature/two", "fix/one"}},
		{name: "a page, and where the next starts", limit: 2, want: []string{"Fix/Four", "feature/three"},
			wantNext: func(f *archivedFixture) code.ArchivedCursor {
				return code.ArchivedCursor{At: f.three.ArchivedAt, ID: f.three.ID}
			}},
		{name: "the page before a cursor", limit: 2, want: []string{"feature/two", "fix/one"},
			before: func(f *archivedFixture) code.ArchivedCursor {
				return code.ArchivedCursor{At: f.three.ArchivedAt, ID: f.three.ID}
			}},
		{name: "part of a name, ignoring case", filter: filter(code.ArchivedFilter{NamePart: "FIX/"}), want: []string{"Fix/Four", "fix/one"}},
		{name: "merged at their head", filter: filter(code.ArchivedFilter{Merged: &merged}), want: []string{"feature/two"}},
		{name: "not merged at their head", filter: filter(code.ArchivedFilter{Merged: &unmerged}), want: []string{"Fix/Four", "feature/three", "fix/one"}},
		{name: "a person's: archived, or head written", filter: func(f *archivedFixture) code.ArchivedFilter { return code.ArchivedFilter{PersonID: f.dana.ID} },
			want: []string{"Fix/Four", "fix/one"}},
		{name: "a person's: merged", filter: func(f *archivedFixture) code.ArchivedFilter { return code.ArchivedFilter{PersonID: f.mo.ID} },
			want: []string{"feature/three"}},
		{name: "an issue's", filter: filter(code.ArchivedFilter{IssueNumber: 7}), want: []string{"feature/two"}},
		{name: "from a time on and before another", want: []string{"feature/three", "feature/two"}, filter: func(f *archivedFixture) code.ArchivedFilter {
			return code.ArchivedFilter{Since: f.at.Add(time.Hour), Until: f.at.Add(3 * time.Hour)}
		}},
		{name: "a page too long", limit: code.MaxArchivedPage + 1, wantErr: invalid("limit.invalid")},
		{name: "a negative page", limit: -1, wantErr: invalid("limit.invalid")},
		{name: "a name too long", filter: filter(code.ArchivedFilter{NamePart: strings.Repeat("a", 256)}), wantErr: invalid("name.too_long")},
		{name: "until before since", wantErr: invalid("until.invalid"), filter: func(f *archivedFixture) code.ArchivedFilter {
			return code.ArchivedFilter{Since: f.at.Add(time.Hour), Until: f.at}
		}},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *archivedFixture) code.Viewer { return f.nia }, wantErr: repos.ErrNotFound},
	}
}

func TestArchivedBranches(t *testing.T) {
	for _, tt := range archivedCases() {
		t.Run(tt.name, func(t *testing.T) {
			f := newArchivedFixture()
			viewer, filter, before, wantNext := tt.asked(f)
			page, err := f.service.ArchivedBranches(t.Context(), viewer, f.repo, filter, before, tt.limit)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			var names []string
			for _, b := range page.Branches {
				names = append(names, b.Name)
			}
			if !reflect.DeepEqual(names, tt.want) || page.Next != wantNext {
				t.Errorf("listed %v, next %+v; want %v, next %+v", names, page.Next, tt.want, wantNext)
			}
			if wantCount := len(f.store.Archived[f.repo]); tt.wantErr == nil && page.ArchivedCount != wantCount {
				t.Errorf("counted %d archived branches, want every one of the repository's %d", page.ArchivedCount, wantCount)
			}
		})
	}
}

func TestArchivedBranch(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(f *archivedFixture) code.Viewer
		id      func(f *archivedFixture) uuid.UUID
		want    string
		wantErr error
	}{
		{name: "an archived branch by its ID", viewer: func(f *archivedFixture) code.Viewer { return f.max },
			id: func(f *archivedFixture) uuid.UUID { return f.two.ID }, want: "feature/two"},
		{name: "a live branch's ID", viewer: func(f *archivedFixture) code.Viewer { return f.max },
			id: func(f *archivedFixture) uuid.UUID { return codetest.BranchID(f.repo, "feature/x") }, wantErr: repos.ErrNotFound},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *archivedFixture) code.Viewer { return f.nia },
			id: func(f *archivedFixture) uuid.UUID { return f.two.ID }, wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newArchivedFixture()
			got, err := f.service.ArchivedBranch(t.Context(), tt.viewer(f), f.repo, tt.id(f))
			if !sameError(err, tt.wantErr) || got.Name != tt.want {
				t.Errorf("ArchivedBranch = %+v, %v; want %q, %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// sameArchiveError reports whether err is want: a *code.ArchiveError of the same code, or the same error.
func sameArchiveError(err, want error) bool {
	var wantRefused, gotRefused *code.ArchiveError
	if errors.As(want, &wantRefused) {
		return errors.As(err, &gotRefused) && gotRefused.Code == wantRefused.Code
	}
	return sameError(err, want)
}

// TestBranchesArchivePolicy checks that every branch the repository's policy may archive carries it, on the list and
// read alone, and that main, a branch main's /cobranch.yaml names, and every branch of a repository whose policy is
// unknown carry none.
func TestBranchesArchivePolicy(t *testing.T) {
	t.Parallel()
	week := int64(7 * 24 * 60 * 60)
	policy := &code.ArchivePolicy{MergedAfterSeconds: &week}
	for _, tc := range []struct {
		name   string
		policy *code.ArchivePolicy
		want   map[string]*code.ArchivePolicy
	}{
		{name: "a policy", policy: policy, want: map[string]*code.ArchivePolicy{"feature/x": policy, "stray": policy}},
		{name: "none known", want: map[string]*code.ArchivePolicy{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture()
			f.store.SetBranch(f.repo, "release", sha(4))
			f.store.UpdateBranch(f.repo, "release", func(b *code.Branch) { b.Requirements = &git.Requirements{Branch: "release"} })
			f.store.Policies = map[uuid.UUID]*code.ArchivePolicy{f.repo: tc.policy}
			branches, err := f.service.Branches(t.Context(), f.max, f.repo)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range branches {
				if got, want := b.ArchivePolicy, tc.want[b.Name]; got != want {
					t.Errorf("Branches() gives %s the policy %+v, want %+v", b.Name, got, want)
				}
				one, err := f.service.Branch(t.Context(), f.max, f.repo, b.Name)
				if err != nil || one.ArchivePolicy != tc.want[b.Name] {
					t.Errorf("Branch(%s) = policy %+v, %v, want %+v", b.Name, one.ArchivePolicy, err, tc.want[b.Name])
				}
			}
		})
	}
}
