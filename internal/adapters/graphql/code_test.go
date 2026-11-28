package graphql

import (
	"slices"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
)

func TestCodeQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "the branches, main first", viewer: olivia, document: repo(`branches { name head commit { sha message } }`),
			want: []string{`"branches":[{"name":"main","head":"` + shaOf("c") + `","commit":{"sha":"` + shaOf("c") + `","message":"Commit c\n"}},{"name":"feature"`}},
		{name: "main, with what a merge into it needs", viewer: olivia, document: repo(`branch(name: "main") { base status checks { kind } requirements { annotations linearHistory } }`),
			want: []string{`"branch":{"base":null,"status":null,"checks":[],"requirements":{"annotations":["ci/build"],"linearHistory":false}}`}},
		{name: "a branch with its status, checks and facts", viewer: olivia,
			document: repo(`branch(name: "feature") { base status ahead behind checks { kind name status count met } requirements { annotations } }`),
			want: []string{`"branch":{"base":"main","status":"BLOCKED","ahead":1,"behind":2,"checks":[{"kind":"ANNOTATION","name":"ci/build","status":null,"count":null,"met":false},` +
				`{"kind":"UP_TO_DATE","name":null,"status":null,"count":2,"met":false}],"requirements":null}`}},
		{name: "a branch no push has worked out", viewer: olivia, document: repo(`branch(name: "feature/login") { status ahead merge { head } settingsError }`),
			want: []string{`"branch":{"status":"PROCESSING","ahead":null,"merge":null,"settingsError":"/cobranch.yaml line 3: jobs is a map of jobs by name"}`}},
		{name: "a branch whose file parses", viewer: olivia, document: repo(`branch(name: "feature") { settingsError }`),
			want: []string{`"branch":{"settingsError":null}`}},
		{name: "a branch's last merge", viewer: olivia, document: repo(`branch(name: "feature") { merge { head by { displayName } at } }`),
			want: []string{`"merge":{"head":"` + shaOf("a") + `","by":{"displayName":"Olivia"},"at":"2026-11-01T09:00:00Z"}`}},
		{name: "a branch that doesn't live is null", viewer: olivia, document: repo(`branch(name: "gone") { name }`),
			want: []string{`"branch":null`}},
		{name: "a page of main's history and where the next starts", viewer: olivia, document: repo(`history(first: 2) { commits { sha push { id } } nextCursor }`),
			want: []string{`"commits":[{"sha":"` + shaOf("c") + `","push":null},{"sha":"` + shaOf("b") + `","push":null}],"nextCursor":"` + shaOf("a") + `"`}},
		{name: "the last page", viewer: olivia, document: repo(`history(first: 2, after: "` + shaOf("a") + `") { commits { sha } nextCursor }`),
			want: []string{`"commits":[{"sha":"` + shaOf("a") + `"}],"nextCursor":null`}},
		{name: "another branch's", viewer: olivia, document: repo(`history(branch: "feature") { commits { parents } }`),
			want: []string{`"commits":[{"parents":["` + shaOf("a") + `"]},{"parents":[]}]`}},
		{name: "a branch that doesn't live", viewer: olivia, document: repo(`history(branch: "gone") { nextCursor }`),
			wantCode: notFound, wantReason: "branch.not_found"},
		{name: "a page too long", viewer: olivia, document: repo(`history(first: 101) { nextCursor }`),
			wantCode: badUserInput, wantReason: "limit.invalid"},
		{name: "every parent, newest first", viewer: olivia, document: repo(`history(parents: ALL) { commits { sha } nextCursor }`),
			want: []string{`"commits":[{"sha":"` + shaOf("c") + `"},{"sha":"` + shaOf("b") + `"},{"sha":"` + shaOf("a") + `"}],"nextCursor":null`}},
		{name: "every parent from a tag, a page at a time", viewer: olivia, document: repo(`history(ref: "v1.0.0", parents: ALL, first: 1) { commits { sha } nextCursor }`),
			want: []string{`"commits":[{"sha":"` + shaOf("b") + `"}],"nextCursor":"`}},
		{name: "every parent from a ref that names nothing", viewer: olivia, document: repo(`history(ref: "gone", parents: ALL) { nextCursor }`),
			wantCode: notFound, wantReason: "ref.not_found"},
		{name: "every parent from a cursor of nothing", viewer: olivia, document: repo(`history(parents: ALL, after: "nonsense") { nextCursor }`),
			wantCode: badUserInput, wantReason: "cursor.invalid"},
		{name: "the first page counts the history", viewer: olivia, document: repo(`history(first: 1) { total }`), want: []string{`"total":3`}},
		{name: "a later page doesn't", viewer: olivia, document: repo(`history(first: 1, after: "` + shaOf("b") + `") { total }`), want: []string{`"total":null`}},
		{name: "the commits whose message holds a query, counted", viewer: olivia, document: repo(`history(query: "COMMIT B") { commits { sha } total }`),
			want: []string{`"commits":[{"sha":"` + shaOf("b") + `"}],"total":1`}},
		{name: "a query over two lines", viewer: olivia, document: repo(`history(query: "commit\\nb") { total }`), wantCode: badUserInput, wantReason: "q.invalid"},
		{name: "a commit with its push and principals", viewer: olivia,
			document: repo(`commit(sha: "` + shaOf("c") + `") { sha author { name principal { displayName } } push { transport pusher { displayName } branches } }`),
			want: []string{`"author":{"name":"Pusher","principal":{"displayName":"Olivia"}}`,
				`"push":{"transport":"https","pusher":{"displayName":"Olivia"},"branches":["main"]}`}},
		{name: "a commit the repository doesn't hold is null", viewer: olivia, document: repo(`commit(sha: "` + shaOf("e") + `") { sha }`),
			want: []string{`"commit":null`}},
		{name: "an abbreviated name", viewer: olivia, document: repo(`commit(sha: "ccc") { sha }`),
			wantCode: badUserInput, wantReason: "sha.invalid"},
	})
}

// TestPathQueries checks a path's history, what last changed a directory and each of its entries, a tree's paths and a
// file's blame.
func TestPathQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "a path's history follows every parent", document: repo(`history(path: "docs", first: 1) { commits { sha } nextCursor }`),
			viewer: oliviaAfter(func(f *orgFixture) {
				f.objects.PathHistory(shaOf("c"), "docs", []code.LogEntry{logged("c", "a"), logged("a")})
			}), want: []string{`"commits":[{"sha":"` + shaOf("c") + `"}],"nextCursor":"`}},
		{name: "a path's history along first parents", viewer: olivia, document: repo(`history(path: "docs", parents: FIRST) { nextCursor }`),
			wantCode: badUserInput, wantReason: "parents.path"},
		{name: "what last changed a directory and each of its entries",
			document: repo(`treeCommits(path: "docs") { commitSHA path count latestCommit { sha } entries { name commit { sha } } }`),
			viewer: oliviaAfter(func(f *orgFixture) {
				f.objects.LastChanged(code.LastCommits{Commit: shaOf("c"), Path: "docs", Count: 2, Latest: shaOf("c"),
					Entries: map[string]string{"guide.md": shaOf("b"), "deep": shaOf("c"), "lost.md": shaOf("z")}})
			}),
			want: []string{`"treeCommits":{"commitSHA":"` + shaOf("c") + `","path":"docs","count":2,"latestCommit":{"sha":"` + shaOf("c") + `"},` +
				`"entries":[{"name":"deep","commit":{"sha":"` + shaOf("c") + `"}},{"name":"guide.md","commit":{"sha":"` + shaOf("b") + `"}}]}`}},
		{name: "a directory nothing changed in the walk", viewer: olivia, document: repo(`treeCommits { count latestCommit { sha } entries { name } }`),
			want: []string{`"treeCommits":{"count":0,"latestCommit":null,"entries":[]}`}},
		{name: "what last changed a file's path", viewer: olivia, document: repo(`treeCommits(path: "README.md") { count }`),
			wantCode: notFound, wantReason: "path.file"},
		{name: "every file and symlink's path", viewer: olivia, document: repo(`paths { commitSHA paths truncated }`),
			want: []string{`"paths":{"commitSHA":"` + shaOf("c") + `","paths":["README.md","docs/deep/notes.txt","docs/guide.md","latest` + codetest.Symlink +
				`","logo.png"],"truncated":false}`}},
		{name: "a file's blame, each run with its commit when a push recorded it",
			document: repo(`blame(path: "docs/guide.md") { commitSHA path ranges { start lines sha commit { sha } } }`),
			viewer: oliviaAfter(func(f *orgFixture) {
				f.objects.Blamed(shaOf("c"), "docs/guide.md", []code.BlameRange{{SHA: shaOf("b"), Start: 1, Lines: 2}, {SHA: shaOf("z"), Start: 3, Lines: 1}})
			}),
			want: []string{`"blame":{"commitSHA":"` + shaOf("c") + `","path":"docs/guide.md","ranges":[{"start":1,"lines":2,"sha":"` + shaOf("b") +
				`","commit":{"sha":"` + shaOf("b") + `"}},{"start":3,"lines":1,"sha":"` + shaOf("z") + `","commit":null}]}`}},
		{name: "a binary file's blame", viewer: olivia, document: repo(`blame(path: "logo.png") { commitSHA }`), wantCode: badUserInput, wantReason: "path.text"},
	})
}

func TestFileQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "the tags", viewer: olivia, document: repo(`tags { name target }`),
			want: []string{`"tags":[{"name":"v1.0.0","target":"` + shaOf("b") + `"}]`}},
		{name: "main's root, directories first", viewer: olivia, document: repo(`tree { commitSHA path entries { name kind size } }`),
			want: []string{`"commitSHA":"` + shaOf("c") + `","path":"","entries":[{"name":"docs","kind":"TREE","size":null},{"name":"vendor","kind":"TREE","size":null},` +
				`{"name":"README.md","kind":"BLOB","size":10},{"name":"latest.link","kind":"SYMLINK","size":13},{"name":"logo.png","kind":"BLOB","size":6}]`}},
		{name: "a directory at a tag", viewer: olivia, document: repo(`tree(ref: "v1.0.0", path: "") { commitSHA entries { path } }`),
			want: []string{`"commitSHA":"` + shaOf("b") + `","entries":[{"path":"README.md"}]`}},
		{name: "a ref that names nothing", viewer: olivia, document: repo(`tree(ref: "gone") { sha }`), wantCode: notFound, wantReason: "ref.not_found"},
		{name: "a file's path", viewer: olivia, document: repo(`tree(path: "README.md") { sha }`), wantCode: notFound, wantReason: "path.file"},
		{name: "a path that climbs out", viewer: olivia, document: repo(`tree(path: "..") { sha }`), wantCode: badUserInput, wantReason: "path.invalid"},
		{name: "a text file", viewer: olivia, document: repo(`blob(path: "docs/guide.md") { name kind size binary truncated text }`),
			want: []string{`"blob":{"name":"guide.md","kind":"BLOB","size":9,"binary":false,"truncated":false,"text":"Read me.\n"}`}},
		{name: "a binary file has no text", viewer: olivia, document: repo(`blob(path: "logo.png") { binary text }`),
			want: []string{`"blob":{"binary":true,"text":null}`}},
		{name: "a Markdown file, rendered", viewer: olivia, document: repo(`blob(path: "docs/guide.md") { html }`),
			want: []string{`"blob":{"html":"\u003cp\u003eRead me.\u003c/p\u003e\n"}`}},
		{name: "a file that isn't Markdown has no HTML", viewer: olivia, document: repo(`blob(path: "logo.png") { html }`),
			want: []string{`"blob":{"html":null}`}},
		{name: "the root's README", viewer: olivia, document: repo(`tree { readme { path text html } }`),
			want: []string{`"readme":{"path":"README.md","text":"# Website\n","html":"\u003ch1 id=\"user-content-website\"\u003eWebsite\u003c/h1\u003e\n"}`}},
		{name: "a directory without one", viewer: olivia, document: repo(`tree(path: "docs") { readme { path } }`),
			want: []string{`"tree":{"readme":null}`}},
		{name: "a directory is no file", viewer: olivia, document: repo(`blob(path: "docs") { sha }`), wantCode: notFound, wantReason: "path.directory"},
		{name: "a submodule is no file", viewer: olivia, document: repo(`blob(path: "vendor/lib.module") { sha }`), wantCode: notFound, wantReason: "path.submodule"},
	})
}

// TestFilesWithoutGitServer checks that an installation without a Git server answers UNAVAILABLE for a tree.
func TestFilesWithoutGitServer(t *testing.T) {
	f := newOrgFixture()
	f.code = code.NewService(f.codeStore, nil, nil, auth.NewAuthorizer(f.store))
	body := f.query(&f.olivia, `{ organization(slug: "acme") { repository(slug: "website") { tree { sha } } } }`)
	if !strings.Contains(body, `"code":"UNAVAILABLE"`) || !strings.Contains(body, `"reason":"git.unavailable"`) {
		t.Errorf("body = %s, want UNAVAILABLE", body)
	}
}

// oliviaAfter is Olivia once setup has readied the fixture.
func oliviaAfter(setup func(f *orgFixture)) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		setup(f)
		return &f.olivia
	}
}

// failingFor is Olivia once the Git server fails every merge with err.
func failingFor(err error) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.objects.Fail = err
		return &f.olivia
	}
}

func TestMergeMutation(t *testing.T) {
	merge := func(branch, input string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			args := `repositoryId: "` + f.website.ID.String() + `", branch: "` + branch + `"`
			if input != "" {
				args += ", input: " + input
			}
			return `mutation { mergeBranch(` + args + `) { base head commitSHA } }`
		}
	}
	merged := `"mergeBranch":{"base":"main","head":"` + shaOf("d") + `","commitSHA":"` + shaOf("d") + `"}`
	runOrgCases(t, []orgCase{
		{name: "an Owner merges a Blocked branch past main's requirements", viewer: olivia, document: merge("feature", ""), want: []string{merged}},
		{name: "at the head the viewer saw, by a merge commit", viewer: olivia, document: merge("feature", `{head: "`+shaOf("d")+`", method: MERGE}`),
			want: []string{merged}},
		{name: "a head the branch moved from", viewer: olivia, document: merge("feature", `{head: "`+shaOf("c")+`"}`),
			wantCode: conflict, wantReason: "branch.moved"},
		{name: "a fast-forward of a branch behind main", viewer: olivia, document: merge("feature", `{method: FAST_FORWARD}`),
			wantCode: conflict, wantReason: code.MergeNotFastForward, want: []string{`feature is 2 commits behind main, so it can't fast-forward`}},
		{name: "a Developer may not merge a Blocked branch", viewer: maxHolding(auth.RoleDeveloper), document: merge("feature", ""),
			wantCode: conflict, wantReason: code.MergeNotReady},
		{name: "a Reader may not merge", viewer: maxHolding(auth.RoleReader), document: merge("feature", ""), wantCode: forbidden},
		{name: "main merges into nothing", viewer: olivia, document: merge("main", ""), wantCode: badUserInput, wantReason: "branch.default"},
		{name: "a branch that doesn't live", viewer: olivia, document: merge("gone", ""), wantCode: notFound, wantReason: "branch.not_found"},
		{name: "a Member who doesn't read it finds no branch", viewer: maxim, document: merge("feature", ""),
			wantCode: notFound, wantReason: "branch.not_found"},
		{name: "a merge the Git server won't make", viewer: failingFor(&code.MergeError{Code: code.MergeConflict, Message: "feature and main both change README.md"}),
			document: merge("feature", ""), wantCode: conflict, wantReason: code.MergeConflict, want: []string{`feature and main both change README.md`}},
		{name: "a branch that moved while the Git server merged it", viewer: failingFor(code.ErrBranchMoved), document: merge("feature", ""),
			wantCode: conflict, wantReason: "branch.moved"},
		{name: "an installation without a Git server", viewer: failingFor(code.ErrUnavailable), document: merge("feature", ""),
			wantCode: unavailable, wantReason: "git.unavailable"},
	})
}

func TestDeleteBranchMutation(t *testing.T) {
	deleteBranch := func(branch, expected string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			args := `repositoryId: "` + f.website.ID.String() + `", branch: "` + branch + `"`
			if expected != "" {
				args += `, expectedHead: "` + expected + `"`
			}
			return `mutation { deleteBranch(` + args + `) }`
		}
	}
	runOrgCases(t, []orgCase{
		{name: "wherever it is", viewer: olivia, document: deleteBranch("feature", ""), want: []string{`"deleteBranch":true`},
			check: deletionOf("feature", shaOf("d"))},
		{name: "at the head the viewer saw", viewer: olivia, document: deleteBranch("feature", shaOf("d")), want: []string{`"deleteBranch":true`},
			check: deletionOf("feature", shaOf("d"))},
		{name: "a head the branch moved from", viewer: olivia, document: deleteBranch("feature", shaOf("c")), wantCode: conflict, wantReason: "branch.moved",
			check: deletionOf("", "")},
		{name: "main is never deleted", viewer: olivia, document: deleteBranch("main", ""), wantCode: conflict, wantReason: code.DeleteDefault},
		{name: "a Reader may not delete", viewer: maxHolding(auth.RoleReader), document: deleteBranch("feature", ""), wantCode: forbidden},
		{name: "a Developer deletes", viewer: maxHolding(auth.RoleDeveloper), document: deleteBranch("feature", ""), want: []string{`"deleteBranch":true`}},
		{name: "a branch that doesn't live", viewer: olivia, document: deleteBranch("gone", ""), wantCode: notFound, wantReason: "branch.not_found"},
		{name: "a deletion the push refuses", viewer: failingFor(&code.DeleteError{Code: code.DeleteRefused, Message: "refused"}),
			document: deleteBranch("feature", ""), wantCode: conflict, wantReason: code.DeleteRefused},
		{name: "a branch that moved while the Git server deleted it", viewer: failingFor(code.ErrBranchMoved), document: deleteBranch("feature", ""),
			wantCode: conflict, wantReason: "branch.moved"},
		{name: "an installation without a Git server", viewer: failingFor(code.ErrUnavailable), document: deleteBranch("feature", ""),
			wantCode: unavailable, wantReason: "git.unavailable"},
	})
}

// deletionOf checks that the Git server was asked to delete branch at head for Olivia, or nothing for "".
func deletionOf(branch, head string) func(t *testing.T, f *orgFixture, body string) {
	return func(t *testing.T, f *orgFixture, _ string) {
		var want []code.DeleteRequest
		if branch != "" {
			want = []code.DeleteRequest{{Branch: branch, Head: head, By: f.olivia.User.ID}}
		}
		if !slices.Equal(f.objects.Deletions, want) {
			t.Errorf("the Git server was asked for %+v, want %+v", f.objects.Deletions, want)
		}
	}
}

func TestDeletedBranchQuery(t *testing.T) {
	deleted := func(name string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			by := &code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}
			at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
			f.codeStore.Deleted[f.website.ID] = []code.DeletedBranch{{Name: "old", Head: shaOf("d"), CreatedAt: at, DeletedAt: at.Add(time.Hour),
				DeletedBy: by, Merge: &code.Merge{Head: shaOf("d"), By: by, At: at}}}
			return `{ organization(slug: "acme") { repository(slug: "website") { deletedBranch(name: "` + name + `") { name head deletedAt deletedBy { displayName } merge { head } } } } }`
		}
	}
	runOrgCases(t, []orgCase{
		{name: "who deleted it and when, and its merge", viewer: olivia, document: deleted("old"),
			want: []string{`"deletedBranch":{"name":"old","head":"` + shaOf("d") + `","deletedAt":"2026-11-02T10:00:00Z","deletedBy":{"displayName":"Olivia"},"merge":{"head":"` + shaOf("d") + `"}}`}},
		{name: "a live branch's name is null", viewer: olivia, document: deleted("feature"), want: []string{`"deletedBranch":null`}},
	})
}
