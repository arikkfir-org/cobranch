package graphql

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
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
				`{"kind":"APPROVALS","name":null,"status":null,"count":1,"met":false}],"requirements":null}`}},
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
		{name: "a commit no branch brought has none", viewer: olivia, document: repo(`commit(sha: "` + shaOf("c") + `") { branch { id } }`),
			want: []string{`"branch":null`}},
		{name: "a commit with the branch that brought it, archived", viewer: olivia,
			document: broughtBy(archivedSSO, repo(`commit(sha: "`+shaOf("c")+`") { branch { id name archived } }`)),
			want:     []string{`"branch":{"id":"` + archivedSSO.String() + `","name":"add-sso","archived":true}`}},
		{name: "history's commits come with their branches", viewer: olivia,
			document: broughtBy(archivedSSO, repo(`history(first: 1) { commits { sha branch { name archived } } }`)),
			want:     []string{`"commits":[{"sha":"` + shaOf("c") + `","branch":{"name":"add-sso","archived":true}}]`}},
		{name: "a commit the repository doesn't hold is null", viewer: olivia, document: repo(`commit(sha: "` + shaOf("e") + `") { sha }`),
			want: []string{`"commit":null`}},
		{name: "an abbreviated name", viewer: olivia, document: repo(`commit(sha: "ccc") { sha }`),
			wantCode: badUserInput, wantReason: "sha.invalid"},
	})
}

// TestVisitorCommitQueries checks that a visitor reads only a commit a live branch or tag reaches, and a reader any
// commit a push recorded.
func TestVisitorCommitQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "a visitor reads a commit a live ref reaches", viewer: nia, document: publicWebsite(repo(`commit(sha: "` + shaOf("c") + `") { sha }`)),
			want: []string{`"commit":{"sha":"` + shaOf("c") + `"}`}},
		{name: "a visitor finds none that no live ref reaches", viewer: nia, document: publicWebsite(repo(`commit(sha: "` + shaOf("f") + `") { sha }`)),
			want: []string{`"commit":null`}},
		{name: "a reader reads a commit no live ref reaches", viewer: olivia, document: publicWebsite(repo(`commit(sha: "` + shaOf("f") + `") { sha }`)),
			want: []string{`"commit":{"sha":"` + shaOf("f") + `"}`}},
	})
}

// publicWebsite is document once Acme and its website are public, and the website holds commit f on c, which a push
// recorded and only a branch since deleted held: no live ref reaches it.
func publicWebsite(document func(*orgFixture) string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		publicAcme(f)
		f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
		f.codeStore.Add(f.website.ID, f.push, code.Commit{SHA: shaOf("f"), Parents: []string{shaOf("c")}, Message: "Gone\n"})
		return document(f)
	}
}

// archivedSSO is the ID of branch add-sso, archived.
var archivedSSO = uuid.New()

// broughtBy is document once the fixture's website commit c names the archived branch add-sso of id as the branch that
// brought it.
func broughtBy(id uuid.UUID, document func(*orgFixture) string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		c := f.codeStore.Commits[f.website.ID][shaOf("c")]
		c.Branch = &code.CommitBranch{ID: id, Name: "add-sso", Archived: true}
		f.codeStore.Commits[f.website.ID][shaOf("c")] = c
		return document(f)
	}
}

// TestBranchArchivePolicyQuery checks that a branch says when the repository's policy archives it, and main doesn't.
func TestBranchArchivePolicyQuery(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "when the policy archives a branch", viewer: weekAfterMerging, document: repo(`branch(name: "feature") { archivePolicy { mergedAfterSeconds inactiveAfterSeconds } }`),
			want: []string{`"branch":{"archivePolicy":{"mergedAfterSeconds":604800,"inactiveAfterSeconds":null}}`}},
		{name: "main, which the policy never archives", viewer: weekAfterMerging, document: repo(`branch(name: "main") { archivePolicy { mergedAfterSeconds } }`),
			want: []string{`"branch":{"archivePolicy":null}`}},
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
		{name: "a Markdown file's rendered change, marked",
			document: repo(`markdownDiff(base: "main", head: "edit", path: "README.md") { baseSHA headSHA path oldPath html changed }`),
			viewer: oliviaAfter(func(f *orgFixture) {
				f.objects.Commit(shaOf("f"), map[string]string{"README.md": "# Website\n\nHello.\n"}, "edit")
			}),
			want: []string{`"markdownDiff":{"baseSHA":"` + shaOf("c") + `","headSHA":"` + shaOf("f") + `","path":"README.md","oldPath":"README.md",` +
				`"html":"\u003ch1 id=\"user-content-website\"\u003eWebsite\u003c/h1\u003e\n\u003cp class=\"md-added\"\u003eHello.\u003c/p\u003e\n","changed":true}`}},
		{name: "a file's rendered change without a base", viewer: olivia, document: repo(`markdownDiff(head: "main", path: "docs/guide.md") { baseSHA html }`),
			want: []string{`"markdownDiff":{"baseSHA":null,"html":"\u003cp\u003eRead me.\u003c/p\u003e\n"}`}},
		{name: "the rendered change of a file that isn't Markdown's", viewer: olivia, document: repo(`markdownDiff(head: "main", path: "logo.png") { html }`),
			wantCode: badUserInput, wantReason: "path.markdown"},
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
	// merge asks for a merge of branch that skips the merge queue, as every merge the API makes does, with fields.
	merge := func(branch, fields string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			args := `repositoryID: "` + f.website.ID.String() + `", branch: "` + branch + `", input: {skipQueue: true` + fields + `}`
			return `mutation { mergeBranch(` + args + `) { base head commitSHA } }`
		}
	}
	merged := `"mergeBranch":{"base":"main","head":"` + shaOf("d") + `","commitSHA":"` + shaOf("d") + `"}`
	runOrgCases(t, []orgCase{
		{name: "an Owner merges a Blocked branch past main's requirements", viewer: olivia, document: merge("feature", ""), want: []string{merged}},
		{name: "at the head the viewer saw, by a merge commit", viewer: olivia, document: merge("feature", `, head: "`+shaOf("d")+`", method: MERGE`),
			want: []string{merged}},
		{name: "a head the branch moved from", viewer: olivia, document: merge("feature", `, head: "`+shaOf("c")+`"`),
			wantCode: conflict, wantReason: "branch.moved"},
		{name: "a fast-forward of a branch behind main", viewer: olivia, document: merge("feature", `, method: FAST_FORWARD`),
			wantCode: conflict, wantReason: code.MergeNotFastForward, want: []string{`feature is 2 commits behind main, so it can't fast-forward`}},
		{name: "a Developer may not skip the queue", viewer: maxHolding(auth.RoleDeveloper), document: merge("feature", ""), wantCode: forbidden},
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

func TestArchiveBranchMutation(t *testing.T) {
	archiveBranch := func(field, branch, expected string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			args := `repositoryID: "` + f.website.ID.String() + `", branch: "` + branch + `"`
			if expected != "" {
				args += `, expectedHead: "` + expected + `"`
			}
			return `mutation { ` + field + `(` + args + `) }`
		}
	}
	archive := func(branch, expected string) func(*orgFixture) string {
		return archiveBranch("archiveBranch", branch, expected)
	}
	// answersID checks that the mutation answered the ID of the live branch feature, which its archived branch keeps.
	answersID := func(t *testing.T, f *orgFixture, body string) {
		if want := `"archiveBranch":"` + codetest.BranchID(f.website.ID, "feature").String() + `"`; !strings.Contains(body, want) {
			t.Errorf("answered %s, want %s", body, want)
		}
		archivingOf("feature", shaOf("d"))(t, f, body)
	}
	runOrgCases(t, []orgCase{
		{name: "wherever it is", viewer: olivia, document: archive("feature", ""), check: answersID},
		{name: "at the head the viewer saw", viewer: olivia, document: archive("feature", shaOf("d")), check: answersID},
		{name: "a head the branch moved from", viewer: olivia, document: archive("feature", shaOf("c")), wantCode: conflict, wantReason: "branch.moved",
			check: archivingOf("", "")},
		{name: "main is never archived", viewer: olivia, document: archive("main", ""), wantCode: conflict, wantReason: code.ArchiveDefault},
		{name: "a Reader may not archive", viewer: maxHolding(auth.RoleReader), document: archive("feature", ""), wantCode: forbidden},
		{name: "a Developer archives", viewer: maxHolding(auth.RoleDeveloper), document: archive("feature", ""), want: []string{`"archiveBranch":"`}},
		{name: "a branch that doesn't live", viewer: olivia, document: archive("gone", ""), wantCode: notFound, wantReason: "branch.not_found"},
		{name: "an archiving the push refuses", viewer: failingFor(&code.ArchiveError{Code: code.ArchiveRefused, Message: "refused"}),
			document: archive("feature", ""), wantCode: conflict, wantReason: code.ArchiveRefused},
		{name: "a branch that moved while the Git server archived it", viewer: failingFor(code.ErrBranchMoved), document: archive("feature", ""),
			wantCode: conflict, wantReason: "branch.moved"},
		{name: "an installation without a Git server", viewer: failingFor(code.ErrUnavailable), document: archive("feature", ""),
			wantCode: unavailable, wantReason: "git.unavailable"},
		{name: "deleteBranch, deprecated, archives it too", viewer: olivia, document: archiveBranch("deleteBranch", "feature", ""),
			want: []string{`"deleteBranch":true`}, check: archivingOf("feature", shaOf("d"))},
		{name: "deleteBranch refuses as archiveBranch does", viewer: olivia, document: archiveBranch("deleteBranch", "main", ""),
			wantCode: conflict, wantReason: code.ArchiveDefault},
		{name: "tasks at work, named until confirmed", viewer: fixingFeature, document: archive("feature", ""), wantCode: conflict,
			wantReason: code.ArchiveTasksAtWork, want: []string{"#12 Fix the login (Builder)"}, check: archivingOf("", "")},
		{name: "tasks at work, confirmed", viewer: fixingFeature, check: answersID, document: func(f *orgFixture) string {
			return strings.Replace(archive("feature", "")(f), `branch: "feature"`, `branch: "feature", cancelTasks: true`, 1)
		}},
		{name: "deleteBranch confirms as archiveBranch does", viewer: fixingFeature, want: []string{`"deleteBranch":true`}, document: func(f *orgFixture) string {
			return strings.Replace(archiveBranch("deleteBranch", "feature", "")(f), `branch: "feature"`, `branch: "feature", cancelTasks: true`, 1)
		}},
	})
}

func TestRestoreBranchMutation(t *testing.T) {
	// restore is the mutation that restores the archived branch of id, under name unless "", once website has its
	// archived branches.
	restore := func(id, name string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			addArchived(f)
			args := `repositoryID: "` + f.website.ID.String() + `", id: "` + id + `"`
			if name != "" {
				args += `, name: "` + name + `"`
			}
			return `mutation { restoreBranch(` + args + `) }`
		}
	}
	one := archivedID(1).String()
	// restoringOf checks that the Git server was asked to restore fix/one as branch for the viewer, past merge
	// requirements when bypass, or nothing for "".
	restoringOf := func(branch string, bypass bool) func(t *testing.T, f *orgFixture, body string) {
		return func(t *testing.T, f *orgFixture, _ string) {
			var want []code.RestoreRequest
			if branch != "" {
				want = []code.RestoreRequest{{ID: archivedID(1), Branch: branch, Head: shaOf("a"), By: f.olivia.User.ID, Bypass: bypass}}
			}
			if !slices.Equal(f.objects.Restorings, want) {
				t.Errorf("the Git server was asked for %+v, want %+v", f.objects.Restorings, want)
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "under the name it was archived with", viewer: olivia, document: restore(one, ""), want: []string{`"restoreBranch":"fix/one"`},
			check: restoringOf("fix/one", true)},
		{name: "under another name", viewer: olivia, document: restore(one, "fix-one"), want: []string{`"restoreBranch":"fix-one"`},
			check: restoringOf("fix-one", true)},
		{name: "a name a live branch has", viewer: failingFor(&code.RestoreError{Code: code.RestoreNameTaken, Message: "taken"}),
			document: restore(one, ""), wantCode: conflict, wantReason: code.RestoreNameTaken},
		{name: "a restoring the push refuses", viewer: failingFor(&code.RestoreError{Code: code.RestoreRefused, Message: "refused"}),
			document: restore(one, ""), wantCode: conflict, wantReason: code.RestoreRefused},
		{name: "a name that is no branch's", viewer: olivia, document: restore(one, "fix one"), wantCode: badUserInput, wantReason: "name.invalid",
			check: restoringOf("", false)},
		{name: "never as main", viewer: olivia, document: restore(one, "main"), wantCode: badUserInput, wantReason: "name.default"},
		{name: "a Reader may not restore", viewer: maxHolding(auth.RoleReader), document: restore(one, ""), wantCode: forbidden},
		{name: "a live branch's ID", viewer: olivia, wantCode: notFound, wantReason: "branch.not_found", document: func(f *orgFixture) string {
			return restore(codetest.BranchID(f.website.ID, "feature").String(), "")(f)
		}},
		{name: "an ID that is none", viewer: olivia, document: restore("one", ""), wantCode: notFound, wantReason: "branch.not_found"},
		{name: "a Member who doesn't read it finds no repository", viewer: maxim, document: restore(one, ""), wantCode: notFound},
		{name: "an installation without a Git server", viewer: failingFor(code.ErrUnavailable), document: restore(one, ""),
			wantCode: unavailable, wantReason: "git.unavailable"},
	})
}

// weekAfterMerging is Olivia, with website's policy archiving a merged branch a week after its merge.
func weekAfterMerging(f *orgFixture) *auth.Authentication {
	week := int64(7 * 24 * 60 * 60)
	f.codeStore.Policies = map[uuid.UUID]*code.ArchivePolicy{f.website.ID: {MergedAfterSeconds: &week}}
	return &f.olivia
}

func TestDeleteArchivedBranchMutation(t *testing.T) {
	// deletion is the mutation that deletes the archived branch of id for good at head, once website has its archived
	// branches.
	deletion := func(id, head string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			addArchived(f)
			return `mutation { deleteArchivedBranch(repositoryID: "` + f.website.ID.String() + `", id: "` + id + `", expectedHead: "` + head + `") }`
		}
	}
	one, head := archivedID(1).String(), shaOf("a")
	// deletedBy checks that the viewer who is by deleted fix/one for good, or that nobody did for nil.
	deletedBy := func(by func(f *orgFixture) *auth.Authentication) func(t *testing.T, f *orgFixture, body string) {
		return func(t *testing.T, f *orgFixture, _ string) {
			got, ok := f.codeStore.Deleted[archivedID(1)]
			if ok != (by != nil) || by != nil && got != by(f).User.ID {
				t.Errorf("fix/one deleted by %v (%t), want deleted %t", got, ok, by != nil)
			}
		}
	}
	// atWork is Olivia while the agent Builder works on fix/one, as task 3, Fix the login.
	atWork := func(f *orgFixture) *auth.Authentication {
		f.codeStore.AtWork[archivedID(1)] = []codetest.TaskAtWork{
			{AgentID: uuid.New(), Task: code.TaskAtWork{Number: 3, Title: "Fix the login", Agent: "Builder", State: "running"}}}
		return &f.olivia
	}
	runOrgCases(t, []orgCase{
		{name: "at the head it was seen at", viewer: olivia, document: deletion(one, head), want: []string{`"deleteArchivedBranch":true`},
			check: deletedBy(olivia)},
		{name: "a Maintainer deletes it", viewer: maxHolding(auth.RoleMaintainer), document: deletion(one, head), want: []string{`"deleteArchivedBranch":true`},
			check: deletedBy(maxim)},
		{name: "at another head", viewer: olivia, document: deletion(one, shaOf("b")), wantCode: conflict, wantReason: "precondition.failed",
			check: deletedBy(nil)},
		{name: "a head that is no commit's name", viewer: olivia, document: deletion(one, "main"), wantCode: badUserInput, wantReason: "expectedHead.invalid",
			check: deletedBy(nil)},
		{name: "while an agent task works on it", viewer: atWork, document: deletion(one, head), wantCode: conflict, wantReason: code.DeleteTasksAtWork,
			want: []string{"A task is at work on fix/one: #3 Fix the login (Builder). Delete it once the task ends."}, check: deletedBy(nil)},
		{name: "a Developer, who archives and restores, may not", viewer: maxHolding(auth.RoleDeveloper), document: deletion(one, head), wantCode: forbidden,
			check: deletedBy(nil)},
		{name: "a live branch's ID", viewer: olivia, wantCode: notFound, wantReason: "branch.not_found", document: func(f *orgFixture) string {
			return deletion(codetest.BranchID(f.website.ID, "feature").String(), head)(f)
		}},
		{name: "an ID that is none", viewer: olivia, document: deletion("one", head), wantCode: notFound, wantReason: "branch.not_found"},
		{name: "a Member who doesn't read it finds no repository", viewer: maxim, document: deletion(one, head), wantCode: notFound, check: deletedBy(nil)},
	})
}

// fixingFeature is Olivia, with the agent Builder at work on website's feature, as task 12, Fix the login.
func fixingFeature(f *orgFixture) *auth.Authentication {
	f.codeStore.AtWork = map[uuid.UUID][]codetest.TaskAtWork{codetest.BranchID(f.website.ID, "feature"): {
		{AgentID: uuid.New(), Task: code.TaskAtWork{Number: 12, Title: "Fix the login", Agent: "Builder", State: "running"}}}}
	return &f.olivia
}

// archivingOf checks that the Git server was asked to archive branch at head for Olivia, or nothing for "".
func archivingOf(branch, head string) func(t *testing.T, f *orgFixture, body string) {
	return func(t *testing.T, f *orgFixture, _ string) {
		var want []code.ArchiveRequest
		if branch != "" {
			want = []code.ArchiveRequest{{Branch: branch, Head: head, By: f.olivia.User.ID}}
		}
		if !slices.Equal(f.objects.Archivings, want) {
			t.Errorf("the Git server was asked for %+v, want %+v", f.objects.Archivings, want)
		}
	}
}

// archivedID is the ID of website's archived branch numbered n.
func archivedID(n int) uuid.UUID {
	return uuid.MustParse("00000000-0000-4000-8000-00000000000" + strconv.Itoa(n))
}

// archivedAt is when website's archived branch numbered n was archived: n hours after nine.
func archivedAt(n int) time.Time {
	return time.Date(2026, 11, 2, 9+n, 0, 0, 0, time.UTC)
}

// ofArchived is a query of website's fields once it has the archived branches addArchived gives it.
func ofArchived(fields func(f *orgFixture) string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		addArchived(f)
		return `{ organization(slug: "acme") { repository(slug: "website") { ` + fields(f) + ` } } }`
	}
}

// addArchived gives website three archived branches, an hour apart: fix/one, which Olivia archived unmerged;
// feature/two, which her auto-merge merged at its head, works on issue 7 and a push archived; and fix/three, the latest.
func addArchived(f *orgFixture) {
	by := &code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}
	ahead := 2
	f.codeStore.Archived[f.website.ID] = []code.ArchivedBranch{
		{ID: archivedID(1), Number: 11, Name: "fix/one", Head: shaOf("a"), CreatedAt: archivedAt(0), ArchivedAt: archivedAt(1), ArchivedBy: by,
			Cause: git.ArchiveRequested, Base: shaOf("c"), Ahead: &ahead},
		{ID: archivedID(2), Number: 12, Name: "feature/two", Head: shaOf("d"), CreatedAt: archivedAt(0), ArchivedAt: archivedAt(2), Cause: git.ArchivePushed,
			Base: shaOf("d"), Merge: &code.Merge{Head: shaOf("d"), By: by, At: archivedAt(0)},
			AutoMergeEnded: &code.AutoMergeEnded{Reason: code.AutoMergeMerged, At: archivedAt(0), By: by, Head: shaOf("d")}},
		{ID: archivedID(3), Number: 13, Name: "fix/three", Head: shaOf("b"), CreatedAt: archivedAt(0), ArchivedAt: archivedAt(3), Cause: git.ArchiveRequested},
	}
	f.codeStore.IssueBranches = map[int64][]uuid.UUID{7: {archivedID(2)}}
}

// withArchivedLink is viewer with archived branch feature/two linked to ACME-1 by its name, as it was when archived.
func withArchivedLink(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		b := f.issueStore.AddBranch(f.website.ID, "feature/two")
		delete(f.issueStore.Live, b.ID)
		b.ID = archivedID(2)
		b.Links = []issues.BranchLink{{IssueID: f.issueStore.Issues[0].ID, Verb: issues.VerbFixes, LinkOrigin: issues.LinkOriginName, VerbOrigin: issues.VerbOriginText}}
		f.issueStore.Archived[b.ID] = b
		return viewer(f)
	}
}

func TestArchivedBranchesQuery(t *testing.T) {
	cursor := strconv.FormatInt(archivedAt(2).UnixMicro(), 10) + "." + archivedID(2).String()
	list := func(args string) func(*orgFixture) string {
		return ofArchived(func(*orgFixture) string { return `archivedBranches` + args + ` { branches { name } nextCursor }` })
	}
	names := func(next string, names ...string) []string {
		quoted := make([]string, len(names))
		for i, name := range names {
			quoted[i] = `{"name":"` + name + `"}`
		}
		return []string{`"archivedBranches":{"branches":[` + strings.Join(quoted, ",") + `],"nextCursor":` + next + `}`}
	}
	runOrgCases(t, []orgCase{
		{name: "the latest archived first", viewer: olivia, document: list(""), want: names("null", "fix/three", "feature/two", "fix/one")},
		{name: "a page and where the next starts", viewer: olivia, document: list("(first: 2)"), want: names(`"`+cursor+`"`, "fix/three", "feature/two")},
		{name: "the next page", viewer: olivia, document: list(`(first: 2, after: "` + cursor + `")`), want: names("null", "fix/one")},
		{name: "how many the repository has, whatever the arguments keep", viewer: olivia,
			document: ofArchived(func(*orgFixture) string { return `archivedBranches(name: "two", first: 1) { archivedCount }` }),
			want:     []string{`"archivedBranches":{"archivedCount":3}`}},
		{name: "part of a name", viewer: olivia, document: list(`(name: "FIX")`), want: names("null", "fix/three", "fix/one")},
		{name: "merged", viewer: olivia, document: list("(merged: true)"), want: names("null", "feature/two")},
		{name: "an issue's", viewer: olivia, document: list("(issue: 7)"), want: names("null", "feature/two")},
		{name: "a person's", viewer: olivia, want: names("null", "feature/two", "fix/one"), document: func(f *orgFixture) string {
			return list(`(personID: "` + f.olivia.User.ID.String() + `")`)(f)
		}},
		{name: "between two times", viewer: olivia, want: names("null", "feature/two"),
			document: list(`(since: "` + archivedAt(2).Format(time.RFC3339) + `", until: "` + archivedAt(3).Format(time.RFC3339) + `")`)},
		{name: "a cursor no page named", viewer: olivia, document: list(`(after: "soon")`), wantCode: badUserInput, wantReason: "cursor.invalid"},
		{name: "a person named by no ID", viewer: olivia, document: list(`(personID: "olivia")`), wantCode: badUserInput, wantReason: "person.invalid"},
		{name: "an issue numbered nothing", viewer: olivia, document: list("(issue: 0)"), wantCode: badUserInput, wantReason: "issue.invalid"},
		{name: "a page too long", viewer: olivia, document: list("(first: 101)"), wantCode: badUserInput, wantReason: "limit.invalid"},
	})
}

func TestArchivedBranchQuery(t *testing.T) {
	one := func(id string, fields string) func(*orgFixture) string {
		return ofArchived(func(*orgFixture) string { return `archivedBranch(id: "` + id + `") { ` + fields + ` }` })
	}
	runOrgCases(t, []orgCase{
		{name: "who archived it, why, and what it had", viewer: olivia,
			document: one(archivedID(1).String(), "id name head archivedAt archivedBy { displayName } cause base aheadCount merged merge { head }"),
			want: []string{`"archivedBranch":{"id":"` + archivedID(1).String() + `","name":"fix/one","head":"` + shaOf("a") +
				`","archivedAt":"2026-11-02T10:00:00Z","archivedBy":{"displayName":"Olivia"},"cause":"REQUEST","base":"` + shaOf("c") +
				`","aheadCount":2,"merged":false,"merge":null}`}},
		{name: "one a push archived after its merge", viewer: olivia, document: one(archivedID(2).String(), "cause merged merge { head } archivedBy { displayName }"),
			want: []string{`"archivedBranch":{"cause":"PUSH","merged":true,"merge":{"head":"` + shaOf("d") + `"},"archivedBy":null}`}},
		{name: "one its auto-merge merged", viewer: olivia, document: one(archivedID(2).String(), "autoMergeEnded { reason by { displayName } head }"),
			want: []string{`"archivedBranch":{"autoMergeEnded":{"reason":"MERGED","by":{"displayName":"Olivia"},"head":"` + shaOf("d") + `"}}`}},
		{name: "one that never had auto-merge on", viewer: olivia, document: one(archivedID(1).String(), "autoMergeEnded { reason }"),
			want: []string{`"archivedBranch":{"autoMergeEnded":null}`}},
		{name: "the issues it worked on", viewer: withIssues(withArchivedLink(olivia)), document: one(archivedID(2).String(), "issues { issue { identifier } verb linkOrigin }"),
			want: []string{`"archivedBranch":{"issues":[{"issue":{"identifier":"ACME-1"},"verb":"FIXES","linkOrigin":"NAME"}]}`}},
		{name: "one that worked on no issue", viewer: withIssues(withArchivedLink(olivia)), document: one(archivedID(1).String(), "issues { verb }"),
			want: []string{`"archivedBranch":{"issues":[]}`}},
		{name: "an ID no archived branch has is null", viewer: olivia, document: one(archivedID(9).String(), "name"), want: []string{`"archivedBranch":null`}},
		{name: "an ID that is none is null", viewer: olivia, document: one("one", "name"), want: []string{`"archivedBranch":null`}},
		{name: "a live branch names its ID, which its archived branch keeps", viewer: olivia, want: []string{`"branch":{"id":"`},
			document: fixed(`{ organization(slug: "acme") { repository(slug: "website") { branch(name: "feature") { id } } } }`)},
	})
}

func TestNumberedBranchQuery(t *testing.T) {
	one := func(number, fields string) func(*orgFixture) string {
		return ofArchived(func(*orgFixture) string { return `numberedBranch(number: ` + number + `) { ` + fields + ` }` })
	}
	runOrgCases(t, []orgCase{
		{name: "a live branch", viewer: olivia, document: one("2", "number name archived"),
			want: []string{`"numberedBranch":{"number":2,"name":"feature","archived":false}`}},
		{name: "an archived branch", viewer: olivia, document: one("12", "number id name archived"),
			want: []string{`"numberedBranch":{"number":12,"id":"` + archivedID(2).String() + `","name":"feature/two","archived":true}`}},
		{name: "a number no branch has is null", viewer: olivia, document: one("99", "name"), want: []string{`"numberedBranch":null`}},
		{name: "a live branch's own number", viewer: olivia, want: []string{`"branch":{"number":2}`},
			document: fixed(`{ organization(slug: "acme") { repository(slug: "website") { branch(name: "feature") { number } } } }`)},
		{name: "an archived branch's own number", viewer: olivia, want: []string{`"archivedBranch":{"number":11}`},
			document: ofArchived(func(*orgFixture) string { return `archivedBranch(id: "` + archivedID(1).String() + `") { number }` })},
	})
}

func TestDeletedBranchQuery(t *testing.T) {
	deleted := func(name string) func(*orgFixture) string {
		return ofArchived(func(*orgFixture) string {
			return `deletedBranch(name: "` + name + `") { name head deletedAt deletedBy { displayName } merge { head } }`
		})
	}
	runOrgCases(t, []orgCase{
		{name: "who archived it and when, and its merge", viewer: olivia, document: deleted("feature/two"),
			want: []string{`"deletedBranch":{"name":"feature/two","head":"` + shaOf("d") + `","deletedAt":"2026-11-02T11:00:00Z","deletedBy":null,"merge":{"head":"` + shaOf("d") + `"}}`}},
		{name: "a live branch's name is null", viewer: olivia, document: deleted("feature"), want: []string{`"deletedBranch":null`}},
	})
}
