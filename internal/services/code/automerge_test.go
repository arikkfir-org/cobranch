package code_test

import (
	"errors"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// enableCase turns auto-merge on for a branch, feature/x unless it names another, as viewer, at version, by method,
// once change changed feature/x; and expects the action it took and
// whether it queued the merge at once, or the error.
type enableCase struct {
	name       string
	viewer     func(f *mergeFixture) code.Viewer
	branch     string
	method     code.MergeMethod
	version    int64
	change     func(b *code.Branch)
	want       code.AutoMergeAction
	wantQueued bool
	wantErr    error
}

func TestEnableAutoMerge(t *testing.T) {
	dana := func(f *mergeFixture) code.Viewer { return f.dana }
	refused := func(c string) error { return &code.MergeError{Code: c} }
	invalid := func(c string) error { return &orgs.ValidationError{Code: c} }
	tests := []enableCase{
		{name: "on for a Ready branch, which merges at once", viewer: dana, want: code.AutoMergeOn, wantQueued: true},
		{name: "on for a Blocked branch, which waits", viewer: dana, want: code.AutoMergeOn,
			change: func(b *code.Branch) { b.Status = code.StatusBlocked }},
		{name: "on for a branch behind main, which the queue brings main into", viewer: dana, want: code.AutoMergeOn, wantQueued: true,
			change: func(b *code.Branch) { b.Facts.Behind = 1 }},
		{name: "taken over from its holder", viewer: func(f *mergeFixture) code.Viewer { return f.mo }, version: code.AnyAutoMerge,
			want: code.AutoMergeTakenOver, wantQueued: true},
		{name: "on while it is on refused", viewer: func(f *mergeFixture) code.Viewer { return f.mo }, wantErr: code.ErrAutoMergeChanged},
		{name: "main merges into nothing", viewer: dana, branch: "main", wantErr: refused(code.MergeDefault)},
		{name: "a branch with nothing to merge", viewer: dana, change: func(b *code.Branch) { b.Status = code.StatusMerged }, wantErr: refused(code.MergeNothing)},
		{name: "a fast-forward, which the queue doesn't make", viewer: dana, method: code.MethodFastForward, wantErr: invalid("method.invalid")},
		{name: "a method there is none of", viewer: dana, method: "rebase", wantErr: invalid("method.invalid")},
		{name: "a branch that isn't there", viewer: dana, branch: "gone", wantErr: repos.ErrNotFound},
		{name: "a Reader may not", viewer: func(f *mergeFixture) code.Viewer { return f.max }, wantErr: auth.ErrForbidden},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *mergeFixture) code.Viewer { return f.nia }, wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

// run runs the case on a fixture of its own, where Dana's auto-merge of feature/x is on already when the case names a
// version or expects one on.
func (tt enableCase) run(t *testing.T) {
	f := mergeCase{change: tt.change}.fixture()
	if tt.version != 0 || errors.Is(tt.wantErr, code.ErrAutoMergeChanged) {
		f.autoMergeFor(t, f.dana)
	}
	branch := tt.branch
	if branch == "" {
		branch = "feature/x"
	}
	v := tt.viewer(f)
	am, action, err := f.service.EnableAutoMerge(t.Context(), v, f.repo, branch, tt.version, tt.method)
	if !sameMergeError(err, tt.wantErr) {
		t.Fatalf("got error %v, want %v", err, tt.wantErr)
	}
	if err != nil {
		return
	}
	if action != tt.want || am.Holder.ID != v.ID || am.Method != tt.method {
		t.Errorf("EnableAutoMerge() = %+v, %q; want %q, held by %s", am, action, tt.want, v.DisplayName)
	}
	if queued := len(f.store.Queued) > 0 && f.store.Queued[len(f.store.Queued)-1].Version == am.Version; queued != tt.wantQueued {
		t.Errorf("queued = %v, want %v", queued, tt.wantQueued)
	}
}

// autoMergeFor turns feature/x's auto-merge on for v.
func (f *mergeFixture) autoMergeFor(t *testing.T, v code.Viewer) code.AutoMerge {
	t.Helper()
	am, _, err := f.service.EnableAutoMerge(t.Context(), v, f.repo, "feature/x", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	return am
}

func TestDisableAutoMerge(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(f *mergeFixture) code.Viewer
		version func(am code.AutoMerge) int64
		off     bool
		wantErr error
	}{
		{name: "off by someone who may merge, whoever holds it", viewer: func(f *mergeFixture) code.Viewer { return f.mo }},
		{name: "off at its version", viewer: func(f *mergeFixture) code.Viewer { return f.mo }, version: func(am code.AutoMerge) int64 { return am.Version }},
		{name: "off at another version refused", viewer: func(f *mergeFixture) code.Viewer { return f.mo },
			version: func(am code.AutoMerge) int64 { return am.Version + 1 }, wantErr: code.ErrAutoMergeChanged},
		{name: "off while it is off", viewer: func(f *mergeFixture) code.Viewer { return f.mo }, off: true, wantErr: code.ErrAutoMergeOff},
		{name: "a Reader may not", viewer: func(f *mergeFixture) code.Viewer { return f.max }, wantErr: auth.ErrForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newMergeFixture()
			version := code.AnyAutoMerge
			if !tt.off {
				am := f.autoMergeFor(t, f.dana)
				if tt.version != nil {
					version = tt.version(am)
				}
			}
			v := tt.viewer(f)
			if err := f.service.DisableAutoMerge(t.Context(), v, f.repo, "feature/x", version); !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			b, _ := f.store.Branch(t.Context(), f.repo, "feature/x")
			if off := b.AutoMerge == nil; off != (tt.wantErr == nil || tt.off) {
				t.Errorf("auto-merge off = %v after DisableAutoMerge()", off)
			}
			if tt.wantErr == nil && (b.AutoMergeEnded == nil || b.AutoMergeEnded.Reason != code.AutoMergeTurnedOff || b.AutoMergeEnded.By.ID != v.ID) {
				t.Errorf("AutoMergeEnded = %+v, want turned off by %s", b.AutoMergeEnded, v.DisplayName)
			}
		})
	}
}

func TestAutoMergeOf(t *testing.T) {
	f := newMergeFixture()
	if _, err := f.service.AutoMergeOf(t.Context(), f.max, f.repo, "feature/x"); !errors.Is(err, code.ErrAutoMergeOff) {
		t.Errorf("AutoMergeOf() while off = %v, want %v", err, code.ErrAutoMergeOff)
	}
	on := f.autoMergeFor(t, f.dana)
	if got, err := f.service.AutoMergeOf(t.Context(), f.max, f.repo, "feature/x"); err != nil || got != on {
		t.Errorf("AutoMergeOf() = %+v, %v; want %+v", got, err, on)
	}
	if _, err := f.service.AutoMergeOf(t.Context(), f.nia, f.repo, "feature/x"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("AutoMergeOf() by someone who doesn't read the repository = %v, want %v", err, repos.ErrNotFound)
	}
	public := publicFixture()
	b, err := public.store.Branch(t.Context(), public.repo, "feature/x")
	if err != nil {
		t.Fatal(err)
	}
	public.store.AutoMerges[b.ID] = on
	if _, err := public.service.AutoMergeOf(t.Context(), public.nia, public.repo, "feature/x"); !errors.Is(err, code.ErrAutoMergeOff) {
		t.Errorf("a visitor's AutoMergeOf() = %v, want %v", err, code.ErrAutoMergeOff)
	}
}
