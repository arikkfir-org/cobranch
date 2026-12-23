package code_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// describedFixture is the fixture with feature/x described at version 3, and Max a developer of the repository, who
// may push to it.
func describedFixture() *fixture {
	f := newFixture()
	f.orgs.Grant(f.max.ID, auth.RoleDeveloper, auth.ScopeRepository, f.repo)
	f.store.Descriptions[codetest.BranchID(f.repo, "feature/x")] = code.BranchDescription{Markdown: "Adds x.", Version: 3}
	return f
}

func TestDescribe(t *testing.T) {
	tests := []struct {
		name     string
		viewer   func(*fixture) code.Viewer
		branch   string
		version  int64
		markdown string
		want     code.BranchDescription
		wantErr  error
	}{
		{name: "a change from the version read, rendered on the branch", branch: "feature/x", version: 3, markdown: "Adds *x*.",
			want: code.BranchDescription{Markdown: "Adds *x*.", HTML: `<div data-doc="acme/website@feature/x:` + sha(6) + `:">Adds *x*.</div>`, Version: 4}},
		{name: "a change from whatever it is", branch: "feature/x", version: code.AnyDescription, markdown: "", want: code.BranchDescription{Version: 4}},
		{name: "a change from a version since replaced", branch: "feature/x", version: 2, markdown: "Adds y.", wantErr: code.ErrDescriptionChanged},
		{name: "a branch never described", branch: "stray", markdown: "Strays.",
			want: code.BranchDescription{Markdown: "Strays.", HTML: `<div data-doc="acme/website@stray:` + sha(99) + `:">Strays.</div>`, Version: 1}},
		{name: "main, which merges into nothing", branch: "main", markdown: "Main.", wantErr: &orgs.ValidationError{Code: "branch.default"}},
		{name: "a version no description has", branch: "feature/x", version: -2, wantErr: &orgs.ValidationError{Code: "version.invalid"}},
		{name: "too long", branch: "feature/x", version: 3, markdown: strings.Repeat("é", code.MaxDescription+1),
			wantErr: &orgs.ValidationError{Code: "description.invalid"}},
		{name: "not UTF-8", branch: "feature/x", version: 3, markdown: "\xff", wantErr: &orgs.ValidationError{Code: "description.invalid"}},
		{name: "the longest", branch: "feature/x", version: 3, markdown: strings.Repeat("é", code.MaxDescription),
			want: code.BranchDescription{Markdown: strings.Repeat("é", code.MaxDescription), Version: 4}},
		{name: "a branch that isn't there", branch: "gone", markdown: "Gone.", wantErr: repos.ErrNotFound},
		{name: "a reader, who may not push", viewer: func(f *fixture) code.Viewer { return f.nia }, branch: "feature/x", version: 3, markdown: "Adds y.",
			wantErr: auth.ErrForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := describedFixture()
			f.orgs.Grant(f.nia.ID, auth.RoleReader, auth.ScopeRepository, f.repo)
			v := f.max
			if tt.viewer != nil {
				v = tt.viewer(f)
			}
			got, err := f.service.Describe(t.Context(), v, f.repo, tt.branch, tt.version, tt.markdown)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if tt.want.HTML == "" {
				got.HTML = ""
			}
			if err == nil && got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestBranchDescription(t *testing.T) {
	tests := []struct {
		name   string
		branch string
		want   code.BranchDescription
	}{
		{name: "a branch's, rendered on it", branch: "feature/x",
			want: code.BranchDescription{Markdown: "Adds x.", HTML: `<div data-doc="acme/website@feature/x:` + sha(6) + `:">Adds x.</div>`, Version: 3}},
		{name: "none for a branch never described", branch: "stray"},
		{name: "none for main, which merges into nothing", branch: "main"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := describedFixture()
			for _, name := range []string{"feature/x", "stray"} {
				f.store.UpdateBranch(f.repo, name, func(b *code.Branch) { b.Base = "main" })
			}
			b, err := f.service.Branch(t.Context(), f.max, f.repo, tt.branch)
			if err != nil || b.Description != tt.want {
				t.Errorf("got %+v, %v, want %+v", b.Description, err, tt.want)
			}
			d, err := f.service.Description(t.Context(), f.max, f.repo, tt.branch)
			if err != nil || d != tt.want && tt.branch != "main" {
				t.Errorf("Description() = %+v, %v, want %+v", d, err, tt.want)
			}
		})
	}
}

func TestArchivedDescription(t *testing.T) {
	f := describedFixture()
	id := uuid.New()
	f.store.Archived[f.repo] = []code.ArchivedBranch{{ID: id, Name: "old", Head: sha(4), ArchivedAt: now.Add(-time.Hour)}}
	f.store.Descriptions[id] = code.BranchDescription{Markdown: "Was old.", Version: 2}
	got, err := f.service.ArchivedDescription(t.Context(), f.max, f.repo, id)
	want := code.BranchDescription{Markdown: "Was old.", HTML: `<div data-doc="acme/website@` + sha(4) + `:` + sha(4) + `:">Was old.</div>`, Version: 2}
	if err != nil || got != want {
		t.Errorf("got %+v, %v, want %+v", got, err, want)
	}
	if _, err := f.service.ArchivedDescription(t.Context(), f.nia, f.repo, id); !sameError(err, repos.ErrNotFound) {
		t.Errorf("a viewer who doesn't read the repository got %v, want repos.ErrNotFound", err)
	}
}
