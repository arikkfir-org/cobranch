package code_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

func TestDeleteArchivedBranch(t *testing.T) {
	mo := func(f *archivedFixture) code.Viewer { return f.mo }
	fixing := codetest.TaskAtWork{AgentID: uuid.New(), Task: code.TaskAtWork{Number: 12, Title: "Fix the login", Agent: "Builder", State: "running"}}
	tests := []struct {
		name    string
		viewer  func(f *archivedFixture) code.Viewer
		id      func(f *archivedFixture) uuid.UUID
		head    string
		atWork  func(f *archivedFixture) []codetest.TaskAtWork
		wantErr error
	}{
		{name: "a Maintainer deletes one at the head they saw", viewer: mo, head: sha(1)},
		{name: "or at whatever head it has", viewer: mo},
		{name: "a merged one too", viewer: mo, id: func(f *archivedFixture) uuid.UUID { return f.two.ID }, head: sha(2)},
		{name: "at another head it is refused", viewer: mo, head: sha(2), wantErr: code.ErrBranchMoved},
		{name: "a head that is no commit's name", viewer: mo, head: "main", wantErr: &orgs.ValidationError{Code: "head.invalid"}},
		{name: "while an agent task works on it", viewer: mo, atWork: func(*archivedFixture) []codetest.TaskAtWork { return []codetest.TaskAtWork{fixing} },
			wantErr: &code.TasksAtWorkError{Message: "A task is at work on fix/one: #12 Fix the login (Builder). Delete it once the task ends."}},
		{name: "a Developer, who archives and restores, may not", viewer: func(f *archivedFixture) code.Viewer { return f.dana },
			wantErr: auth.ErrForbidden},
		{name: "a Reader may not", viewer: func(f *archivedFixture) code.Viewer { return f.max }, wantErr: auth.ErrForbidden},
		{name: "a live branch's ID", viewer: mo, id: func(f *archivedFixture) uuid.UUID { return codetest.BranchID(f.repo, "feature/x") },
			wantErr: repos.ErrNotFound},
		{name: "an ID no branch has", viewer: mo, id: func(*archivedFixture) uuid.UUID { return uuid.New() }, wantErr: repos.ErrNotFound},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *archivedFixture) code.Viewer { return f.nia },
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newArchivedFixture()
			id := f.one.ID
			if tt.id != nil {
				id = tt.id(f)
			}
			if tt.atWork != nil {
				f.store.AtWork[id] = tt.atWork(f)
			}
			err := f.service.DeleteArchivedBranch(t.Context(), tt.viewer(f), f.repo, id, tt.head)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("DeleteArchivedBranch = %v, want %v", err, tt.wantErr)
			}
			_, readErr := f.service.ArchivedBranch(t.Context(), f.mo, f.repo, id)
			deletedBy, deleted := f.store.Deleted[id]
			switch {
			case tt.wantErr == nil && (!deleted || deletedBy != f.mo.ID || !errors.Is(readErr, repos.ErrNotFound)):
				t.Errorf("after the deletion, deleted by %v (%t), read %v; want gone, deleted by Mo", deletedBy, deleted, readErr)
			case tt.wantErr != nil && deleted:
				t.Errorf("a refused deletion deleted the branch")
			}
		})
	}
}

// TestDeleteArchivedBranchNamesTasksAtWork checks what a deletion that tasks at work hold back says: each task by its
// number, title and agent, as archiving's refusal names them, and another's private task by its number and agent only.
func TestDeleteArchivedBranchNamesTasksAtWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// private makes Write the docs private to the assigner it names, Mo or another.
		private func(f *archivedFixture) *uuid.UUID
		want    string
	}{
		{name: "tasks anyone sees",
			want: "2 tasks are at work on fix/one: #12 Fix the login (Builder), #14 Write the docs (Scribe). Delete it once they end."},
		{name: "a private task of the deleter's", private: func(f *archivedFixture) *uuid.UUID { return &f.mo.ID },
			want: "2 tasks are at work on fix/one: #12 Fix the login (Builder), #14 Write the docs (Scribe). Delete it once they end."},
		{name: "a private task of another's", private: func(*archivedFixture) *uuid.UUID { other := uuid.New(); return &other },
			want: "2 tasks are at work on fix/one: #12 Fix the login (Builder), #14, a private task (Scribe). Delete it once they end."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newArchivedFixture()
			writing := code.TaskAtWork{Number: 14, Title: "Write the docs", Agent: "Scribe", State: "queued"}
			if tc.private != nil {
				writing.Private, writing.AssignedBy = true, tc.private(f)
			}
			f.store.AtWork[f.one.ID] = []codetest.TaskAtWork{
				{AgentID: uuid.New(), Task: code.TaskAtWork{Number: 12, Title: "Fix the login", Agent: "Builder", State: "running"}},
				{AgentID: uuid.New(), Task: writing}}
			err := f.service.DeleteArchivedBranch(t.Context(), f.mo, f.repo, f.one.ID, "")
			var atWork *code.TasksAtWorkError
			if !errors.As(err, &atWork) || atWork.Message != tc.want {
				t.Fatalf("DeleteArchivedBranch() = %v, want %q", err, tc.want)
			}
			if _, deleted := f.store.Deleted[f.one.ID]; deleted {
				t.Errorf("a refused deletion deleted the branch")
			}
		})
	}
}
