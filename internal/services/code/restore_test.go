package code_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// restoreCase restores an archived branch of the fixture's, fix/one if none, as viewer under name; and expects the
// name it answers and the restoring the Git server is asked for, or the error.
type restoreCase struct {
	name     string
	viewer   func(f *archivedFixture) code.Viewer
	id       func(f *archivedFixture) uuid.UUID
	as       string
	wantName string
	want     func(f *archivedFixture) code.RestoreRequest
	wantErr  error
}

func restoreCases() []restoreCase {
	dana := func(f *archivedFixture) code.Viewer { return f.dana }
	mo := func(f *archivedFixture) code.Viewer { return f.mo }
	return []restoreCase{
		{name: "under the name it was archived with", viewer: dana, wantName: "fix/one", want: func(f *archivedFixture) code.RestoreRequest {
			return code.RestoreRequest{ID: f.one.ID, Branch: "fix/one", Head: sha(1), By: f.dana.ID}
		}},
		{name: "under another name", viewer: dana, as: "fix/one-again", wantName: "fix/one-again", want: func(f *archivedFixture) code.RestoreRequest {
			return code.RestoreRequest{ID: f.one.ID, Branch: "fix/one-again", Head: sha(1), By: f.dana.ID}
		}},
		{name: "a merged branch, at the head it merged at", viewer: dana, id: func(f *archivedFixture) uuid.UUID { return f.two.ID }, wantName: "feature/two",
			want: func(f *archivedFixture) code.RestoreRequest {
				return code.RestoreRequest{ID: f.two.ID, Branch: "feature/two", Head: sha(2), By: f.dana.ID}
			}},
		{name: "repo.bypass passes merge requirements", viewer: mo, wantName: "fix/one", want: func(f *archivedFixture) code.RestoreRequest {
			return code.RestoreRequest{ID: f.one.ID, Branch: "fix/one", Head: sha(1), By: f.mo.ID, Bypass: true}
		}},
		{name: "a name that is no branch's", viewer: dana, as: "fix one", wantErr: &orgs.ValidationError{Code: "name.invalid"}},
		{name: "a commit's name is no branch's", viewer: dana, as: sha(9), wantErr: &orgs.ValidationError{Code: "name.invalid"}},
		{name: "no branch is restored as main", viewer: mo, as: "main", wantErr: &orgs.ValidationError{Code: "name.default"}},
		{name: "a live branch's ID", viewer: dana, id: func(f *archivedFixture) uuid.UUID { return codetest.BranchID(f.repo, "feature/x") },
			wantErr: repos.ErrNotFound},
		{name: "an ID no branch has", viewer: dana, id: func(*archivedFixture) uuid.UUID { return uuid.New() }, wantErr: repos.ErrNotFound},
		{name: "a Reader may not restore", viewer: func(f *archivedFixture) code.Viewer { return f.max }, wantErr: auth.ErrForbidden},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *archivedFixture) code.Viewer { return f.nia },
			wantErr: repos.ErrNotFound},
	}
}

func TestRestoreBranch(t *testing.T) {
	for _, tt := range restoreCases() {
		t.Run(tt.name, func(t *testing.T) {
			f := newArchivedFixture()
			id := f.one.ID
			if tt.id != nil {
				id = tt.id(f)
			}
			name, err := f.service.RestoreBranch(t.Context(), tt.viewer(f), f.repo, id, tt.as)
			if !sameError(err, tt.wantErr) || name != tt.wantName {
				t.Fatalf("RestoreBranch = %q, %v; want %q, %v", name, err, tt.wantName, tt.wantErr)
			}
			var want []code.RestoreRequest
			if tt.want != nil {
				want = []code.RestoreRequest{tt.want(f)}
			}
			if !reflect.DeepEqual(f.objects.Restorings, want) {
				t.Errorf("the Git server was asked for %+v, want %+v", f.objects.Restorings, want)
			}
		})
	}
}

func TestRestoreBranchRefused(t *testing.T) {
	taken := &code.RestoreError{Code: code.RestoreNameTaken, Message: "a live branch is named fix/one"}
	refused := &code.RestoreError{Code: code.RestoreRefused, Message: "cobranch/ is Cobranch's own"}
	tests := []struct {
		name              string
		fail              error
		restoredMeanwhile bool
		wantErr           error
	}{
		{name: "a name a live branch has", fail: taken, wantErr: taken},
		{name: "a branch another restoring brought back under that name meanwhile", fail: taken, restoredMeanwhile: true, wantErr: refused},
		{name: "a restoring the push refuses", fail: refused, wantErr: refused},
		{name: "no Git server", fail: code.ErrUnavailable, wantErr: code.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newArchivedFixture()
			f.objects.OnRestore = func(code.RestoreRequest) error {
				if tt.restoredMeanwhile {
					f.store.Archived[f.repo] = slices.DeleteFunc(f.store.Archived[f.repo], func(b code.ArchivedBranch) bool { return b.ID == f.one.ID })
				}
				return tt.fail
			}
			_, err := f.service.RestoreBranch(t.Context(), f.dana, f.repo, f.one.ID, "")
			var want, got *code.RestoreError
			if errors.As(tt.wantErr, &want) {
				if !errors.As(err, &got) || got.Code != want.Code {
					t.Errorf("got error %v, want a restoring refused with %s", err, want.Code)
				}
				return
			}
			if !sameError(err, tt.wantErr) {
				t.Errorf("got error %v, want %v", err, tt.wantErr)
			}
		})
	}
}
