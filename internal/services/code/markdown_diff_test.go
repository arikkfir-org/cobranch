package code_test

import (
	"errors"
	"strings"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/repos"
)

// markdownDiffCase is a rendered change asked of the fixture's repository, whose commit 4 main's commit 5 follows.
type markdownDiffCase struct {
	name               string
	nia, plain         bool
	base, head         string
	oldPath, path      string
	fail               error
	wantBase, wantHead string
	wantOldPath        string
	wantHTML           string
	unchanged          bool
	wantErr            error
}

func markdownDiffCases() []markdownDiffCase {
	place := func(ref string, n int, path string) string { return "acme/website@" + ref + ":" + sha(n) + ":" + path }
	return []markdownDiffCase{
		{name: "a file both commits hold", base: sha(4), head: "main", path: "README.md", wantBase: sha(4), wantHead: sha(5), wantOldPath: "README.md",
			wantHTML: `<div data-old="` + place(sha(4), 4, "README.md") + `" data-new="` + place("main", 5, "README.md") + `"># Hi|# Hello</div>`},
		{name: "a renamed file", base: sha(4), head: "main", oldPath: "docs/old.md", path: "docs/guide.md", wantBase: sha(4), wantHead: sha(5),
			wantOldPath: "docs/old.md",
			wantHTML:    `<div data-old="` + place(sha(4), 4, "docs/old.md") + `" data-new="` + place("main", 5, "docs/guide.md") + `">Guide|Guide</div>`,
			unchanged:   true},
		{name: "a file the head added renders whole", base: sha(4), head: "main", path: "NEW.MD", wantHead: sha(5), wantOldPath: "NEW.MD",
			wantHTML: `<div data-doc="` + place("main", 5, "NEW.MD") + `">New</div>`},
		{name: "a file the head deleted renders whole", base: sha(4), head: "main", path: "gone.md", wantBase: sha(4), wantOldPath: "gone.md",
			wantHTML: `<div data-doc="` + place(sha(4), 4, "gone.md") + `">Gone</div>`},
		{name: "without a base, the head's file whole", head: "main", path: "README.md", wantHead: sha(5), wantOldPath: "README.md",
			wantHTML: `<div data-doc="` + place("main", 5, "README.md") + `"># Hello</div>`},
		{name: "a file neither commit holds", base: sha(4), head: "main", path: "nowhere.md", wantErr: code.ErrPathNotFound},
		{name: "a file that isn't Markdown's", base: sha(4), head: "main", path: "main.go", wantErr: invalid("path.markdown")},
		{name: "an old path that isn't Markdown's", base: sha(4), head: "main", oldPath: "main.go", path: "README.md", wantErr: invalid("path.markdown")},
		{name: "a binary file", base: sha(4), head: "main", path: "logo.md", wantErr: invalid("path.text")},
		{name: "a file over the text the API shows", base: sha(4), head: "main", path: "big.md", wantErr: invalid("path.text")},
		{name: "the root", base: sha(4), head: "main", wantErr: code.ErrNotBlob},
		{name: "a base git would read as a revision", base: "main~2", head: "main", path: "README.md", wantErr: invalid("ref.invalid")},
		{name: "a head git would read as a revision", base: sha(4), head: "main~2", path: "README.md", wantErr: invalid("ref.invalid")},
		{name: "an old path that climbs out", base: sha(4), head: "main", oldPath: "../README.md", path: "README.md", wantErr: invalid("path.invalid")},
		{name: "a base that names nothing", base: "gone", head: "main", path: "README.md", wantErr: code.ErrRefNotFound},
		{name: "an installation that renders no Markdown", plain: true, base: sha(4), head: "main", path: "README.md", wantErr: code.ErrUnavailable},
		{name: "the renderer's failure", base: sha(4), head: "main", path: "README.md", fail: errors.New("no render"), wantErr: errors.New("no render")},
		{name: "a viewer who doesn't read the repository", nia: true, base: sha(4), head: "main", path: "README.md", wantErr: repos.ErrNotFound},
	}
}

func TestMarkdownDiff(t *testing.T) {
	for _, tt := range markdownDiffCases() {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture()
			f.objects.Commit(sha(4), map[string]string{"README.md": "# Hi", "docs/old.md": "Guide", "gone.md": "Gone", "logo.md": "\x89PNG\x00",
				"big.md": "x", "main.go": "package main"})
			f.objects.Commit(sha(5), map[string]string{"README.md": "# Hello", "docs/guide.md": "Guide", "NEW.MD": "New", "logo.md": "\x89PNG\x00",
				"big.md": strings.Repeat("x", code.MaxText+1), "main.go": "package main"}, "main")
			f.markdown.Fail = tt.fail
			if tt.plain {
				f.service = code.NewService(f.store, f.objects, nil, f.authz)
			}
			v := f.max
			if tt.nia {
				v = f.nia
			}
			got, err := f.service.MarkdownDiff(t.Context(), v, f.repo, tt.base, tt.head, tt.oldPath, tt.path)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			want := code.MarkdownDiff{Base: tt.wantBase, Head: tt.wantHead, OldPath: tt.wantOldPath, Path: tt.path, HTML: tt.wantHTML,
				Changed: !tt.unchanged}
			if got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}
