package code_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
)

func TestRefreshIcons(t *testing.T) {
	tests := []struct {
		name     string
		files    map[string]string
		recorded *codetest.Icon // what the store held before
		fail     error          // the Git server's failure
		want     *codetest.Icon
		wantErr  bool
	}{
		{name: "the first image of the repository's own", files: map[string]string{
			"README.md":     "# Acme\n\n![CI](https://ci.example.com/badge.svg)\n![logo](docs/logo.png)\n![other](other.png)\n",
			"docs/logo.png": "\x89PNG\x00", "other.png": "\x89PNG\x00"},
			want: &codetest.Icon{Commit: sha(5), Path: "docs/logo.png"}},
		{name: "an image the commit doesn't hold skipped", files: map[string]string{
			"README.md": "![gone](gone.png)\n![logo](logo.svg)\n", "logo.svg": "<svg/>"},
			want: &codetest.Icon{Commit: sha(5), Path: "logo.svg"}},
		{name: "a file that isn't an image skipped", files: map[string]string{
			"README.md": "![doc](notes.txt)\n![logo](logo.webp)\n", "notes.txt": "x", "logo.webp": "RIFF"},
			want: &codetest.Icon{Commit: sha(5), Path: "logo.webp"}},
		{name: "a symlink skipped", files: map[string]string{
			"README.md": "![logo](logo.png" + codetest.Symlink + ")\n", "logo.png" + codetest.Symlink: "elsewhere.png"},
			want: &codetest.Icon{Commit: sha(5)}},
		{name: "a directory skipped", files: map[string]string{"README.md": "![d](assets.png)\n", "assets.png/a.png": "\x89PNG\x00"},
			want: &codetest.Icon{Commit: sha(5)}},
		{name: "a README of another case", files: map[string]string{"readme.markdown": "![logo](logo.gif)\n", "logo.gif": "GIF89a"},
			want: &codetest.Icon{Commit: sha(5), Path: "logo.gif"}},
		{name: "no images", files: map[string]string{"README.md": "# Acme\n"}, want: &codetest.Icon{Commit: sha(5)}},
		{name: "a README that isn't Markdown", files: map[string]string{"README.txt": "![logo](logo.png)\n", "logo.png": "\x89PNG\x00"},
			want: &codetest.Icon{Commit: sha(5)}},
		{name: "no README", files: map[string]string{"logo.png": "\x89PNG\x00"}, want: &codetest.Icon{Commit: sha(5)}},
		{name: "an icon already worked out at main's head kept", files: map[string]string{"README.md": "![logo](logo.png)\n", "logo.png": "\x89PNG\x00"},
			recorded: &codetest.Icon{Commit: sha(5), Path: "kept.png"}, want: &codetest.Icon{Commit: sha(5), Path: "kept.png"}},
		{name: "a main that moved works it out again", files: map[string]string{"README.md": "![logo](logo.png)\n", "logo.png": "\x89PNG\x00"},
			recorded: &codetest.Icon{Commit: sha(4), Path: "old.png"}, want: &codetest.Icon{Commit: sha(5), Path: "logo.png"}},
		{name: "the Git server's failure leaves it due", files: map[string]string{"README.md": "# Acme\n"}, fail: errors.New("down"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture()
			f.service.WithIcons(f.objects, f.markdown)
			f.objects.Commit(sha(5), tt.files)
			f.store.Mains = []code.IconDue{{OrgID: f.orgs.Repos[f.repo], RepoID: f.repo, Head: sha(5)}}
			if tt.recorded != nil {
				f.store.Icons = map[uuid.UUID]codetest.Icon{f.repo: *tt.recorded}
			}
			f.objects.Fail = tt.fail
			err := f.service.RefreshIcons(t.Context())
			if (err != nil) != tt.wantErr {
				t.Fatalf("got error %v, want one: %v", err, tt.wantErr)
			}
			if f.objects.Opened != f.objects.Closed {
				t.Errorf("opened %d readers and closed %d", f.objects.Opened, f.objects.Closed)
			}
			got, ok := f.store.Icons[f.repo]
			switch {
			case tt.want == nil && ok:
				t.Errorf("recorded %+v, want nothing", got)
			case tt.want != nil && (!ok || got != *tt.want):
				t.Errorf("recorded %+v (%v), want %+v", got, ok, *tt.want)
			}
		})
	}
}

func TestRefreshIconsWithoutImages(t *testing.T) {
	f := newFixture()
	f.objects.Commit(sha(5), map[string]string{"README.md": "![logo](logo.png)\n", "logo.png": "\x89PNG\x00"})
	f.store.Mains = []code.IconDue{{OrgID: f.orgs.Repos[f.repo], RepoID: f.repo, Head: sha(5)}}
	if err := f.service.RefreshIcons(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.store.Icons) != 0 {
		t.Errorf("recorded %v, want nothing from a Service that works out no icons", f.store.Icons)
	}
}
