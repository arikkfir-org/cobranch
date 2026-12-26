package rest

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
)

// listing checks that a tree lists the entries want names, in order, each as name:kind.
func listing(want ...string) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		tree := decode[Tree](t, body)
		var got []string
		for _, e := range tree.Entries {
			got = append(got, e.Name+":"+string(e.Kind))
		}
		if !slices.Equal(got, want) || tree.CommitSHA != shaOf("c") {
			t.Errorf("tree = %s, want entries %v at commit c", body, want)
		}
	}
}

func TestTagsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "the tags, each with its object", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tags"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Tags []Tag }](t, body).Tags; len(got) != 1 || got[0].Name != "v1.0.0" || got[0].Target != shaOf("b") {
					t.Errorf("tags = %s", body)
				}
			}},
		{name: "a Member who doesn't read it sees none", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tags"),
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestTreeAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "main's root, directories first", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree"), wantStatus: 200,
			check: listing("docs:tree", "vendor:tree", "README.md:blob", "latest.link:symlink", "logo.png:blob")},
		{name: "a directory", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?ref=main&path=docs"), wantStatus: 200,
			check: listing("deep:tree", "guide.md:blob")},
		{name: "the root's README, rendered", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				r := decode[Tree](t, body).Readme
				if r == nil || r.Path != "README.md" || r.Text == nil || *r.Text != "# Website\n" || r.Html == nil ||
					*r.Html != `<h1 id="user-content-website">Website</h1>`+"\n" {
					t.Errorf("tree = %s, want README.md rendered", body)
				}
			}},
		{name: "a directory without a README", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?path=docs"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if decode[Tree](t, body).Readme != nil {
					t.Errorf("tree = %s, want no README", body)
				}
			}},
		{name: "a submodule sorts with the directories", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?path=vendor"), wantStatus: 200,
			check: listing("lib.module:submodule")},
		{name: "at a commit's full name", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?ref=" + shaOf("c") + "&path=docs/deep"),
			wantStatus: 200, check: listing("notes.txt:blob")},
		{name: "at a tag", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?ref=v1.0.0"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if tree := decode[Tree](t, body); tree.CommitSHA != shaOf("b") || len(tree.Entries) != 1 {
					t.Errorf("tree = %s, want commit b's", body)
				}
			}},
		{name: "a ref that names nothing", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?ref=gone"),
			wantStatus: 404, wantCode: "ref.not_found"},
		{name: "a ref Git's revision syntax would read", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?ref=main~2"),
			wantStatus: 400, wantCode: "ref.invalid"},
		{name: "a path that climbs out", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?path=docs/../.."),
			wantStatus: 400, wantCode: "path.invalid"},
		{name: "a path that holds nothing", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?path=nothing"),
			wantStatus: 404, wantCode: "path.not_found"},
		{name: "a path that holds a file", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?path=README.md"),
			wantStatus: 404, wantCode: "path.file"},
		{name: "a submodule's files are another repository's", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree?path=vendor/lib.module"),
			wantStatus: 404, wantCode: "path.submodule"},
		{name: "a Member who doesn't read it sees no tree", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree"),
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "a token with repo.read alone reads it", viewer: oliviaToken("repo.read"), method: "GET", path: fixed("/v1/orgs/acme/repos/website/tree"),
			wantStatus: 200},
	})
}

func TestTreeCommitsAPI(t *testing.T) {
	t.Parallel()
	const at = "/v1/orgs/acme/repos/website/tree/commits"
	lastChanged := func(f *orgFixture) {
		f.objects.LastChanged(code.LastCommits{Commit: shaOf("c"), Path: "docs", Count: 2, Latest: shaOf("c"),
			Entries: map[string]string{"guide.md": shaOf("b"), "deep": shaOf("c"), "lost.md": shaOf("z")}})
	}
	runOrgCases(t, []orgCase{
		{name: "a directory's count, latest and entries, each commit once", viewer: olivia, method: "GET", path: fixed(at + "?path=docs"), before: lastChanged,
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[TreeCommits](t, body)
				var commits []string
				for _, c := range got.Commits {
					commits = append(commits, c.Sha)
				}
				if got.CommitSHA != shaOf("c") || got.Path != "docs" || got.Count != 2 || got.LatestSHA == nil || *got.LatestSHA != shaOf("c") ||
					len(got.Entries) != 2 || got.Entries["guide.md"] != shaOf("b") || got.Entries["deep"] != shaOf("c") ||
					len(commits) != 2 || !slices.Contains(commits, shaOf("b")) || !slices.Contains(commits, shaOf("c")) {
					t.Errorf("tree commits = %s, want docs' count, latest c, guide.md at b, deep at c, without what no push recorded", body)
				}
			}},
		{name: "nothing changed it in the walk", viewer: olivia, method: "GET", path: fixed(at), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[TreeCommits](t, body); got.LatestSHA != nil || len(got.Entries) != 0 || len(got.Commits) != 0 || got.CommitSHA != shaOf("c") {
					t.Errorf("tree commits = %s, want none", body)
				}
			}},
		{name: "its ETag answers 304 while it holds", viewer: olivia, method: "GET", path: fixed(at + "?path=docs"), before: lastChanged, wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				tag := f.call(&f.olivia, "GET", at+"?path=docs", "").Header().Get("ETag")
				req := httptest.NewRequest("GET", at+"?path=docs", nil)
				req.Header.Set("If-None-Match", tag)
				if rec := f.serve(&f.olivia, req); tag == "" || rec.Code != 304 {
					t.Errorf("ETag %q answered %d, want 304", tag, rec.Code)
				}
			}},
		{name: "a ref that names nothing", viewer: olivia, method: "GET", path: fixed(at + "?ref=gone"), wantStatus: 404, wantCode: "ref.not_found"},
		{name: "a path that climbs out", viewer: olivia, method: "GET", path: fixed(at + "?path=.."), wantStatus: 400, wantCode: "path.invalid"},
		{name: "a Member who doesn't read it", viewer: maxim, method: "GET", path: fixed(at), wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestBlobAPI(t *testing.T) {
	t.Parallel()
	file := func(check func(t *testing.T, f File)) func(t *testing.T, _ *orgFixture, body []byte) {
		return func(t *testing.T, _ *orgFixture, body []byte) { check(t, decode[File](t, body)) }
	}
	runOrgCases(t, []orgCase{
		{name: "a text file", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/blob?path=docs/guide.md"), wantStatus: 200,
			check: file(func(t *testing.T, f File) {
				if f.Name != "guide.md" || f.Kind != FileKindBlob || f.Binary || f.Text == nil || *f.Text != "Read me.\n" || f.Size != 9 || f.CommitSHA != shaOf("c") ||
					f.Html == nil || *f.Html != "<p>Read me.</p>\n" {
					t.Errorf("file = %+v", f)
				}
			})},
		{name: "a binary file has no text", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/blob?path=logo.png"), wantStatus: 200,
			check: file(func(t *testing.T, f File) {
				if !f.Binary || f.Text != nil || f.Html != nil {
					t.Errorf("file = %+v, want binary without text", f)
				}
			})},
		{name: "a symlink's text is its target", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/blob?path=latest.link"), wantStatus: 200,
			check: file(func(t *testing.T, f File) {
				if f.Kind != FileKindSymlink || f.Text == nil || *f.Text != "docs/guide.md" {
					t.Errorf("file = %+v", f)
				}
			})},
		{name: "a directory is no file", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/blob?path=docs"),
			wantStatus: 404, wantCode: "path.directory"},
		{name: "the root is no file", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/blob?path="),
			wantStatus: 404, wantCode: "path.directory"},
		{name: "a path is required", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/blob"),
			wantStatus: 400, wantCode: "request.invalid"},
		{name: "a Member who doesn't read it sees no file", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/repos/website/blob?path=README.md"),
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestRawAPI(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		path            string
		wantStatus      int
		wantType        string
		wantDisposition string
		wantBody        string
	}{
		{name: "text as text", path: "docs/guide.md", wantStatus: 200, wantType: "text/plain; charset=utf-8", wantBody: "Read me.\n"},
		{name: "an image as its type", path: "logo.png", wantStatus: 200, wantType: "image/png", wantBody: "\x89PNG\x00\x01"},
		{name: "text as an attachment when asked", path: "docs/guide.md&download=true", wantStatus: 200, wantType: "text/plain; charset=utf-8",
			wantDisposition: "attachment; filename=guide.md", wantBody: "Read me.\n"},
		{name: "a submodule has no bytes", path: "vendor/lib.module", wantStatus: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOrgFixture(t)
			rec := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website/raw?path="+tt.path, "")
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.wantStatus != 200 {
				return
			}
			h := rec.Header()
			if h.Get("Content-Type") != tt.wantType || h.Get("Content-Disposition") != tt.wantDisposition || rec.Body.String() != tt.wantBody {
				t.Errorf("type %q, disposition %q, body %q", h.Get("Content-Type"), h.Get("Content-Disposition"), rec.Body)
			}
			if h.Get("Content-Security-Policy") != rawPolicy || h.Get("X-Content-Type-Options") != "nosniff" ||
				h.Get("Cross-Origin-Resource-Policy") != "same-site" || h.Get("Cache-Control") != "private, no-cache" {
				t.Errorf("headers = %v, want the raw bytes' guards", h)
			}
		})
	}
}

// TestRawCache checks that raw bytes asked at their commit's full name are kept for a year, revalidations included,
// and that those asked at a branch, even one named like a commit, are revalidated each time.
func TestRawCache(t *testing.T) {
	t.Parallel()
	const immutable, revalidated = "private, max-age=31536000, immutable", "private, no-cache"
	tests := []struct {
		name, ref, ifNoneMatch, want string
		wantStatus                   int
	}{
		{name: "at a branch", ref: "main", want: revalidated, wantStatus: 200},
		{name: "at the commit's full name", ref: shaOf("c"), want: immutable, wantStatus: 200},
		{name: "revalidated at the commit's full name", ref: shaOf("c"), ifNoneMatch: "*", want: immutable, wantStatus: 304},
		{name: "at a branch named like a commit", ref: shaOf("e"), want: revalidated, wantStatus: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOrgFixture(t)
			f.objects.Commit(shaOf("f"), map[string]string{"README.md": "# Moved\n"}, shaOf("e"))
			req := httptest.NewRequest("GET", "/v1/orgs/acme/repos/website/raw?path=README.md&ref="+tt.ref, nil)
			if tt.ifNoneMatch != "" {
				req.Header.Set("If-None-Match", tt.ifNoneMatch)
			}
			rec := f.serve(&f.olivia, req)
			if rec.Code != tt.wantStatus || rec.Header().Get("Cache-Control") != tt.want {
				t.Errorf("status %d, Cache-Control %q; want %d, %q", rec.Code, rec.Header().Get("Cache-Control"), tt.wantStatus, tt.want)
			}
		})
	}
}

// serve serves req to viewer.
func (f *orgFixture) serve(viewer *auth.Authentication, req *http.Request, opts ...Option) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	as(viewer, f.handler(opts...)).ServeHTTP(rec, req)
	return rec
}

// handler is the REST API over the fixture's services.
func (f *orgFixture) handler(opts ...Option) http.Handler {
	return NewHandler("v1", nil, f.service, f.repos, f.code, f.issues, f.chats, f.agents, f.secrets, f.mirrors, f.publication, f.artifacts, f.overview, opts...)
}

// TestRawAttachment checks that bytes neither text nor an image are an attachment, under their name.
func TestRawAttachment(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	f.objects.Commit(shaOf("f"), map[string]string{"build/app.bin": "\x00\x01\x02"}, "release")
	rec := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website/raw?ref=release&path=build/app.bin", "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/octet-stream" ||
		rec.Header().Get("Content-Disposition") != "attachment; filename=app.bin" {
		t.Errorf("status %d, headers %v", rec.Code, rec.Header())
	}
}

// TestFilesConditional checks that every read of a file answers 304 for the ETag the caller holds, that a tree's and a
// file's change with the commit their ref names, and that the same commit asked at another ref is another answer,
// since a rendered README's links name the ref.
func TestFilesConditional(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	f.objects.Commit(shaOf("c"), map[string]string{"README.md": "# Website\n"}, "v2.0.0")
	atMain := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website/blob?path=README.md&ref=main", "").Header().Get("ETag")
	atTag := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website/blob?path=README.md&ref=v2.0.0", "").Header().Get("ETag")
	if atMain == "" || atMain == atTag {
		t.Errorf("the same commit's ETag at main and at a tag: %q, %q", atMain, atTag)
	}
	for _, path := range []string{"/v1/orgs/acme/repos/website/tree?path=docs", "/v1/orgs/acme/repos/website/blob?path=README.md",
		"/v1/orgs/acme/repos/website/raw?path=README.md"} {
		t.Run(path, func(t *testing.T) {
			f := newOrgFixture(t)
			first := f.call(&f.olivia, "GET", path, "")
			tag := first.Header().Get("ETag")
			if first.Code != 200 || tag == "" {
				t.Fatalf("status %d, ETag %q", first.Code, tag)
			}
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set("If-None-Match", "W/"+tag)
			if rec := f.serve(&f.olivia, req); rec.Code != http.StatusNotModified || rec.Header().Get("ETag") != tag || rec.Body.Len() != 0 {
				t.Errorf("revalidating: status %d, ETag %q, body %q", rec.Code, rec.Header().Get("ETag"), rec.Body)
			}
			f.objects.Commit(shaOf("f"), map[string]string{"README.md": "# New\n", "docs/guide.md": "Read me.\n"}, "main")
			if rec := f.serve(&f.olivia, req); rec.Code != 200 || rec.Header().Get("ETag") == tag {
				t.Errorf("after main moved: status %d, ETag %q", rec.Code, rec.Header().Get("ETag"))
			}
		})
	}
}

// TestFilesWithoutGitServer checks that an installation without a Git server answers 503 for files, and still lists
// branches.
func TestPathsAPI(t *testing.T) {
	t.Parallel()
	const at = "/v1/orgs/acme/repos/website/paths"
	runOrgCases(t, []orgCase{
		{name: "main's files and symlinks, without its submodule", viewer: olivia, method: "GET", path: fixed(at), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[Paths](t, body)
				want := []string{"README.md", "docs/deep/notes.txt", "docs/guide.md", "latest" + codetest.Symlink, "logo.png"}
				if got.CommitSHA != shaOf("c") || got.Truncated || !slices.Equal(got.Paths, want) {
					t.Errorf("paths = %s, want %q at c", body, want)
				}
			}},
		{name: "at a tag", viewer: olivia, method: "GET", path: fixed(at + "?ref=v1.0.0"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[Paths](t, body); got.CommitSHA != shaOf("b") || !slices.Equal(got.Paths, []string{"README.md"}) {
					t.Errorf("paths = %s, want b's README.md", body)
				}
			}},
		{name: "its ETag answers 304 while it holds", viewer: olivia, method: "GET", path: fixed(at), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				tag := f.call(&f.olivia, "GET", at, "").Header().Get("ETag")
				req := httptest.NewRequest("GET", at, nil)
				req.Header.Set("If-None-Match", tag)
				if rec := f.serve(&f.olivia, req); tag == "" || rec.Code != 304 {
					t.Errorf("ETag %q answered %d, want 304", tag, rec.Code)
				}
			}},
		{name: "a ref that names nothing", viewer: olivia, method: "GET", path: fixed(at + "?ref=gone"), wantStatus: 404, wantCode: "ref.not_found"},
		{name: "a Member who doesn't read it", viewer: maxim, method: "GET", path: fixed(at), wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestBlameAPI(t *testing.T) {
	t.Parallel()
	const at = "/v1/orgs/acme/repos/website/blame"
	blamed := func(f *orgFixture) {
		f.objects.Blamed(shaOf("c"), "docs/guide.md", []code.BlameRange{{SHA: shaOf("b"), Start: 1, Lines: 2}, {SHA: shaOf("z"), Start: 3, Lines: 1},
			{SHA: shaOf("c"), Start: 4, Lines: 1}})
	}
	runOrgCases(t, []orgCase{
		{name: "the runs, and each recorded commit once", viewer: olivia, method: "GET", path: fixed(at + "?path=docs/guide.md"), before: blamed, wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[Blame](t, body)
				var commits []string
				for _, c := range got.Commits {
					commits = append(commits, c.Sha)
				}
				want := []BlameRange{{Sha: shaOf("b"), Start: 1, Lines: 2}, {Sha: shaOf("z"), Start: 3, Lines: 1}, {Sha: shaOf("c"), Start: 4, Lines: 1}}
				if got.CommitSHA != shaOf("c") || got.Path != "docs/guide.md" || !slices.Equal(got.Ranges, want) ||
					len(commits) != 2 || !slices.Contains(commits, shaOf("b")) || !slices.Contains(commits, shaOf("c")) {
					t.Errorf("blame = %s, want three runs, and b and c without what no push recorded", body)
				}
			}},
		{name: "its ETag answers 304 while it holds", viewer: olivia, method: "GET", path: fixed(at + "?path=README.md"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				tag := f.call(&f.olivia, "GET", at+"?path=README.md", "").Header().Get("ETag")
				req := httptest.NewRequest("GET", at+"?path=README.md", nil)
				req.Header.Set("If-None-Match", tag)
				if rec := f.serve(&f.olivia, req); tag == "" || rec.Code != 304 {
					t.Errorf("ETag %q answered %d, want 304", tag, rec.Code)
				}
			}},
		{name: "a binary file", viewer: olivia, method: "GET", path: fixed(at + "?path=logo.png"), wantStatus: 400, wantCode: "path.text"},
		{name: "a symlink", viewer: olivia, method: "GET", path: fixed(at + "?path=latest" + codetest.Symlink), wantStatus: 400, wantCode: "path.text"},
		{name: "a directory", viewer: olivia, method: "GET", path: fixed(at + "?path=docs"), wantStatus: 404, wantCode: "path.directory"},
		{name: "without a path", viewer: olivia, method: "GET", path: fixed(at), wantStatus: 400},
		{name: "a Member who doesn't read it", viewer: maxim, method: "GET", path: fixed(at + "?path=README.md"), wantStatus: 404, wantCode: "repository.not_found"},
	})
}

// TestMarkdownDiffAPI checks a Markdown file's rendered change: its marks, a file only one commit holds, its ETag and
// what it refuses.
func TestMarkdownDiffAPI(t *testing.T) {
	t.Parallel()
	const at = "/v1/orgs/acme/repos/website/markdown-diff"
	edited := func(f *orgFixture) {
		f.objects.Commit(shaOf("f"), map[string]string{"README.md": "# Website\n\nHello.\n", "docs/manual.md": "Read me.\n", "NEW.md": "New.\n"}, "edit")
	}
	html := func(want string, changed bool, base, head string) func(t *testing.T, f *orgFixture, body []byte) {
		return func(t *testing.T, _ *orgFixture, body []byte) {
			t.Helper()
			got := decode[MarkdownDiff](t, body)
			if got.Html != want || got.Changed != changed || val(got.BaseSHA) != base || val(got.HeadSHA) != head {
				t.Errorf("rendered change = %s, want %q, changed %t, from %q to %q", body, want, changed, base, head)
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "what the change added, marked", viewer: olivia, method: "GET", path: fixed(at + "?base=main&head=edit&path=README.md"), before: edited,
			wantStatus: 200, check: html("<h1 id=\"user-content-website\">Website</h1>\n<p class=\"md-added\">Hello.</p>\n", true, shaOf("c"), shaOf("f"))},
		{name: "a renamed file whose document didn't change", viewer: olivia, method: "GET", before: edited,
			path:       fixed(at + "?base=main&head=edit&path=docs/manual.md&oldPath=docs/guide.md"),
			wantStatus: 200, check: html("<p>Read me.</p>\n", false, shaOf("c"), shaOf("f"))},
		{name: "a file the head added, whole", viewer: olivia, method: "GET", path: fixed(at + "?base=main&head=edit&path=NEW.md"), before: edited,
			wantStatus: 200, check: html("<p>New.</p>\n", true, "", shaOf("f"))},
		{name: "without a base, the head's file whole", viewer: olivia, method: "GET", path: fixed(at + "?head=main&path=README.md"),
			wantStatus: 200, check: html("<h1 id=\"user-content-website\">Website</h1>\n", true, "", shaOf("c"))},
		{name: "its ETag answers 304 while it holds", viewer: olivia, method: "GET", path: fixed(at + "?head=main&path=README.md"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				tag := f.call(&f.olivia, "GET", at+"?head=main&path=README.md", "").Header().Get("ETag")
				req := httptest.NewRequest("GET", at+"?head=main&path=README.md", nil)
				req.Header.Set("If-None-Match", tag)
				if rec := f.serve(&f.olivia, req); tag == "" || rec.Code != 304 {
					t.Errorf("ETag %q answered %d, want 304", tag, rec.Code)
				}
			}},
		{name: "a file neither commit holds", viewer: olivia, method: "GET", path: fixed(at + "?base=main&head=main&path=gone.md"), wantStatus: 404,
			wantCode: "path.not_found"},
		{name: "a file that isn't Markdown's", viewer: olivia, method: "GET", path: fixed(at + "?head=main&path=logo.png"), wantStatus: 400,
			wantCode: "path.markdown"},
		{name: "a head that names nothing", viewer: olivia, method: "GET", path: fixed(at + "?head=gone&path=README.md"), wantStatus: 404,
			wantCode: "ref.not_found"},
		{name: "without a head", viewer: olivia, method: "GET", path: fixed(at + "?path=README.md"), wantStatus: 400},
		{name: "a Member who doesn't read it", viewer: maxim, method: "GET", path: fixed(at + "?head=main&path=README.md"), wantStatus: 404,
			wantCode: "repository.not_found"},
	})
}

func TestFilesWithoutGitServer(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	f.code = code.NewService(f.codeStore, nil, nil, auth.NewAuthorizer(f.store))
	if rec := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website/tree", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("tree: status %d, want 503: %s", rec.Code, rec.Body)
	} else {
		checkBody(t, rec, "", "git.unavailable")
	}
	if rec := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website/branches", ""); rec.Code != 200 {
		t.Errorf("branches: status %d", rec.Code)
	}
}
