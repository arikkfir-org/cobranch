package rest

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
)

// commitNames lists the first letters of commits' names.
func commitNames(commits []Commit) []string {
	var out []string
	for _, c := range commits {
		out = append(out, c.Sha[:1])
	}
	return out
}

// commitPage is a page of a branch's history.
type commitPage struct {
	Commits []Commit
	Total   *int
}

// counted checks that a page counts want commits in its history, or none when want is negative.
func counted(want int) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		got := decode[commitPage](t, body).Total
		if want < 0 && got != nil || want >= 0 && (got == nil || *got != want) {
			t.Errorf("total of %s, want %d", body, want)
		}
	}
}

// TestHistoryQueryAPI checks a history's query, carried to its next page, and the count of its first page.
func TestHistoryQueryAPI(t *testing.T) {
	t.Parallel()
	const commits = "/v1/orgs/acme/repos/website/commits"
	runOrgCases(t, []orgCase{
		{name: "the first page counts the history", viewer: olivia, method: "GET", path: fixed(commits + "?limit=1"), wantStatus: 200, check: counted(3)},
		{name: "a later page doesn't", viewer: olivia, method: "GET", path: fixed(commits + "?limit=1&cursor=" + shaOf("b")), wantStatus: 200, check: counted(-1)},
		{name: "the commits whose message holds a query, counted", viewer: olivia, method: "GET", path: fixed(commits + "?q=COMMIT+B"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				history("b")(t, f, body)
				counted(1)(t, f, body)
			}},
		{name: "a query's next page keeps the query", viewer: olivia, method: "GET", path: fixed(commits + "?q=commit&limit=1"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				history("c")(t, f, body)
				link := f.call(&f.olivia, "GET", commits+"?q=commit&limit=1", "").Header().Get("Link")
				next, _, _ := strings.Cut(strings.TrimPrefix(link, "<?"), ">")
				if !strings.Contains(next, "q=commit") {
					t.Fatalf("Link = %q, want the query's next page", link)
				}
				history("b")(t, f, f.call(&f.olivia, "GET", commits+"?"+next, "").Body.Bytes())
			}},
		{name: "every parent, queried and counted", viewer: olivia, method: "GET", path: fixed(commits + "?parents=all&q=commit+a"), wantStatus: 200,
			before: func(f *orgFixture) {
				for _, n := range []string{"a", "b", "c"} {
					f.objects.Messages[shaOf(n)] = "Commit " + n + "\n"
				}
			}, check: func(t *testing.T, f *orgFixture, body []byte) {
				history("a")(t, f, body)
				counted(1)(t, f, body)
			}},
		{name: "a query over two lines", viewer: olivia, method: "GET", path: fixed(commits + "?q=commit%0Ab"), wantStatus: 400, wantCode: "q.invalid"},
		{name: "a query too long", viewer: olivia, method: "GET", path: fixed(commits + "?q=" + strings.Repeat("a", 201)), wantStatus: 400, wantCode: "q.invalid"},
	})
}

// history checks that a page lists the commits want names, by their first letters.
func history(want ...string) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		if got := commitNames(decode[commitPage](t, body).Commits); !slices.Equal(got, want) {
			t.Errorf("commits = %v, want %v: %s", got, want, body)
		}
	}
}

// TestBranchArchivePolicyAPI checks that a branch says when the repository's policy archives it, and main doesn't.
func TestBranchArchivePolicyAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a branch, with when the policy archives it", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/feature"),
			wantStatus: 200, before: weekAfterMerging, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if want := `"archivePolicy":{"mergedAfterSeconds":604800}`; !strings.Contains(string(body), want) {
					t.Errorf("branch = %s, want %s", body, want)
				}
			}},
		{name: "the branches, main without the policy", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches"), wantStatus: 200,
			before: weekAfterMerging, check: func(t *testing.T, _ *orgFixture, body []byte) {
				for _, b := range decode[struct{ Branches []Branch }](t, body).Branches {
					if (b.ArchivePolicy == nil) != (b.Name == "main") {
						t.Errorf("%s's archivePolicy = %+v", b.Name, b.ArchivePolicy)
					}
				}
			}},
	})
}

func TestBranchesAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "the branches, main first", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Branches []Branch }](t, body).Branches
				if len(got) != 3 || got[0].Name != "main" || got[0].Commit == nil || got[0].Commit.Sha != shaOf("c") || got[1].Name != "feature" ||
					got[2].Name != "feature/login" {
					t.Errorf("branches = %s", body)
				}
			}},
		{name: "main, with what a merge into it needs", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/main"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				const want = `"checks":[],"commit":`
				if !strings.Contains(string(body), want) || !strings.Contains(string(body), `"requirements":{"annotations":["ci/build"],"linearHistory":false,"linkedIssue":true,"resolvedThreads":false}`) ||
					strings.Contains(string(body), `"status"`) || strings.Contains(string(body), `"base"`) {
					t.Errorf("main = %s, want its requirements and no status", body)
				}
			}},
		{name: "a branch with its status, checks, facts and last merge", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/feature"),
			wantStatus: 200, check: func(t *testing.T, f *orgFixture, body []byte) {
				for _, want := range []string{`"base":"main"`, `"status":"blocked"`, `"ahead":1`, `"behind":2`,
					`"checks":[{"kind":"annotation","met":false,"name":"ci/build"},{"count":1,"kind":"approvals","met":false,"required":2}]`,
					`"merge":{"at":"2026-11-01T09:00:00Z","by":{"displayName":"Olivia","id":"` + f.olivia.User.ID.String() + `"},"head":"` + shaOf("a") + `"}`} {
					if !strings.Contains(string(body), want) {
						t.Errorf("feature = %s, want %s", body, want)
					}
				}
				if strings.Contains(string(body), `"requirements"`) {
					t.Errorf("feature = %s, want no requirements, as /cobranch.yaml names none", body)
				}
			}},
		{name: "a branch named with a slash, escaped, that no push has worked out", viewer: olivia, method: "GET",
			path: fixed("/v1/orgs/acme/repos/website/branches/feature%2Flogin"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if b := decode[Branch](t, body); b.Name != "feature/login" || b.Status == nil || *b.Status != BranchStatusProcessing || b.Ahead != nil ||
					b.SettingsError == nil || *b.SettingsError != "/cobranch.yaml line 3: jobs is a map of jobs by name" {
					t.Errorf("feature/login = %s, want it processing, with no facts and its file's error", body)
				}
			}},
		{name: "a branch that doesn't live", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/gone"),
			wantStatus: 404, wantCode: "branch.not_found"},
		{name: "a Member who doesn't read it sees no branch", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/main"),
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "a Member who doesn't read it sees no branches", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches"),
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "a token with repo.read alone lists them", viewer: oliviaToken("repo.read"), method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches"),
			wantStatus: 200},
		{name: "an organization that isn't there", viewer: olivia, method: "GET", path: fixed("/v1/orgs/nobody/repos/website/branches"),
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestCommitsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "main's history, nearest first", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits"), wantStatus: 200,
			check: history("c", "b", "a")},
		{name: "another branch's", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits?branch=feature"), wantStatus: 200,
			check: history("d", "a")},
		{name: "a page links the next", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits?limit=2"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				history("c", "b")(t, f, body)
				rec := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website/commits?limit=2", "")
				want := `<?branch=main&cursor=` + shaOf("a") + `&limit=2>; rel="next"`
				if got := rec.Header().Get("Link"); got != want {
					t.Errorf("Link = %q, want %q", got, want)
				}
			}},
		{name: "the next page, the last", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits?limit=2&cursor=" + shaOf("a")), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				history("a")(t, f, body)
				if rec := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website/commits?limit=2&cursor="+shaOf("a"), ""); rec.Header().Get("Link") != "" {
					t.Errorf("the last page links %q", rec.Header().Get("Link"))
				}
			}},
		{name: "a branch that doesn't live", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits?branch=gone"),
			wantStatus: 404, wantCode: "branch.not_found"},
		{name: "a cursor that is no object name", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits?cursor=HEAD"),
			wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "a page too long", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits?limit=101"),
			wantStatus: 400, wantCode: "limit.invalid"},
		{name: "an Owner's token without repo.read sees no history", viewer: oliviaToken("org.read"), method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits"),
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "a token with repo.read alone reads it", viewer: oliviaToken("repo.read"), method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits"),
			wantStatus: 200, check: history("c", "b", "a")},
	})
}

// TestPathHistoryAPI checks the history of a path, which follows every parent.
func TestPathHistoryAPI(t *testing.T) {
	t.Parallel()
	const commits = "/v1/orgs/acme/repos/website/commits"
	runOrgCases(t, []orgCase{
		{name: "a path's, every parent, its next page keeping the path", viewer: olivia, method: "GET", path: fixed(commits + "?path=docs&limit=1"),
			before: func(f *orgFixture) {
				f.objects.PathHistory(shaOf("c"), "docs", []code.LogEntry{logged("c", "a"), logged("a")})
			}, wantStatus: 200, check: func(t *testing.T, f *orgFixture, body []byte) {
				history("c")(t, f, body)
				link := f.call(&f.olivia, "GET", commits+"?path=docs&limit=1", "").Header().Get("Link")
				next, _, _ := strings.Cut(strings.TrimPrefix(link, "<?"), ">")
				if !strings.Contains(next, "path=docs") {
					t.Fatalf("Link = %q, want the path's next page", link)
				}
				history("a")(t, f, f.call(&f.olivia, "GET", commits+"?"+next, "").Body.Bytes())
			}},
		{name: "a path's along first parents", viewer: olivia, method: "GET", path: fixed(commits + "?path=docs&parents=first"), wantStatus: 400,
			wantCode: "parents.path"},
	})
}

func TestEveryParentAPI(t *testing.T) {
	t.Parallel()
	const commits = "/v1/orgs/acme/repos/website/commits"
	runOrgCases(t, []orgCase{
		{name: "every parent, newest first", viewer: olivia, method: "GET", path: fixed(commits + "?parents=all"), wantStatus: 200, check: history("c", "b", "a")},
		{name: "a page links the next, which holds still", viewer: olivia, method: "GET", path: fixed(commits + "?parents=all&limit=2"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				history("c", "b")(t, f, body)
				link := f.call(&f.olivia, "GET", commits+"?parents=all&limit=2", "").Header().Get("Link")
				next, ok := strings.CutPrefix(link, "<?")
				next, _, _ = strings.Cut(next, ">")
				if !ok || !strings.Contains(next, "parents=all") || !strings.Contains(next, "limit=2") {
					t.Fatalf("Link = %q, want the next page of every parent", link)
				}
				f.objects.Refs["main"] = shaOf("b")
				rec := f.call(&f.olivia, "GET", commits+"?"+next, "")
				history("a")(t, f, rec.Body.Bytes())
				if rec.Header().Get("Link") != "" {
					t.Errorf("the last page links %q", rec.Header().Get("Link"))
				}
			}},
		{name: "from a tag", viewer: olivia, method: "GET", path: fixed(commits + "?parents=all&ref=v1.0.0"), wantStatus: 200, check: history("b", "a")},
		{name: "first parents from a tag", viewer: olivia, method: "GET", path: fixed(commits + "?ref=v1.0.0"), wantStatus: 200, check: history("b", "a")},
		{name: "a ref that names nothing", viewer: olivia, method: "GET", path: fixed(commits + "?parents=all&ref=gone"), wantStatus: 404, wantCode: "ref.not_found"},
		{name: "a cursor of nothing", viewer: olivia, method: "GET", path: fixed(commits + "?parents=all&cursor=nonsense"), wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "parents that are neither", viewer: olivia, method: "GET", path: fixed(commits + "?parents=some"), wantStatus: 400},
		{name: "a page's ETag answers 304 while it holds", viewer: olivia, method: "GET", path: fixed(commits + "?parents=all"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				tag := f.call(&f.olivia, "GET", commits+"?parents=all", "").Header().Get("ETag")
				revalidate := func() *httptest.ResponseRecorder {
					req := httptest.NewRequest("GET", commits+"?parents=all", nil)
					req.Header.Set("If-None-Match", tag)
					return f.serve(&f.olivia, req)
				}
				if rec := revalidate(); tag == "" || rec.Code != 304 || rec.Body.Len() != 0 {
					t.Fatalf("ETag %q answered %d", tag, rec.Code)
				}
				f.codeStore.Add(f.website.ID, f.push, code.Commit{SHA: shaOf("c"), Parents: []string{shaOf("b")}, Message: "Reworded\n"})
				if rec := revalidate(); rec.Code != 200 || rec.Header().Get("ETag") == tag {
					t.Errorf("a page whose commit changed answered %d with ETag %q", rec.Code, rec.Header().Get("ETag"))
				}
			}},
		{name: "without a Git server", viewer: olivia, method: "GET", path: fixed(commits + "?parents=all"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				f.objects.Fail = code.ErrUnavailable
				if rec := f.call(&f.olivia, "GET", commits+"?parents=all", ""); rec.Code != 503 {
					t.Errorf("every parent without a Git server answered %d, want 503", rec.Code)
				}
			}},
	})
}

func TestCommitAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a commit with its push", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("c")), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				c := decode[Commit](t, body)
				if c.Sha != shaOf("c") || !slices.Equal(c.Parents, []string{shaOf("b")}) || c.Push == nil || c.Push.Id != f.push.ID ||
					c.Push.Pusher == nil || c.Push.Pusher.DisplayName != "Olivia" || c.Push.Transport != "https" ||
					!slices.Equal(c.Push.Branches, []string{"main", "feature"}) || c.Author.Principal == nil || c.Author.Principal.Id != f.olivia.User.ID {
					t.Errorf("commit = %s", body)
				}
			}},
		{name: "a list's commits come without pushes", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits?limit=1"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[commitPage](t, body).Commits; len(got) != 1 || got[0].Push != nil {
					t.Errorf("commits = %s", body)
				}
			}},
		{name: "a commit no branch brought leaves its branch out", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("c")),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if decode[Commit](t, body).Branch != nil || strings.Contains(string(body), `"branch"`) {
					t.Errorf("commit = %s, want no branch", body)
				}
			}},
		{name: "a commit with the branch that brought it, live", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("c")),
			before: broughtBy(code.CommitBranch{ID: liveSSO, Name: "add-sso"}), wantStatus: 200, check: cameWith(liveSSO, "add-sso", false)},
		{name: "a commit with the branch that brought it, archived", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("c")),
			before: broughtBy(code.CommitBranch{ID: archivedSSO, Name: "add-sso", Archived: true}), wantStatus: 200, check: cameWith(archivedSSO, "add-sso", true)},
		{name: "a list's commits come with their branches", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits?limit=1"),
			before: broughtBy(code.CommitBranch{ID: archivedSSO, Name: "add-sso", Archived: true}), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[commitPage](t, body).Commits
				if len(got) != 1 || got[0].Branch == nil || got[0].Branch.Id != archivedSSO || !got[0].Branch.Archived {
					t.Errorf("commits = %s, want c with archived add-sso", body)
				}
			}},
		{name: "a Member who doesn't read it learns no branch", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("c")),
			before: broughtBy(code.CommitBranch{ID: archivedSSO, Name: "add-sso", Archived: true}), wantStatus: 404, wantCode: "repository.not_found",
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if strings.Contains(string(body), "add-sso") || strings.Contains(string(body), archivedSSO.String()) {
					t.Errorf("answer = %s, which names the branch", body)
				}
			}},
		{name: "a commit the repository doesn't hold", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("e")),
			wantStatus: 404, wantCode: "commit.not_found"},
		{name: "an abbreviated name", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/cccccc"), wantStatus: 400, wantCode: "sha.invalid"},
		{name: "a Member who doesn't read it sees no commit", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("c")),
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "a token with repo.read alone reads it", viewer: oliviaToken("repo.read"), method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("c")),
			wantStatus: 200},
		{name: "a visitor reads a commit a live ref reaches", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("c")),
			before: publicWebsite, wantStatus: 200},
		{name: "a visitor finds none that no live ref reaches", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("f")),
			before: publicWebsite, wantStatus: 404, wantCode: "commit.not_found"},
		{name: "a visitor walks no history from a commit no live ref reaches", viewer: nia, method: "GET",
			path: fixed("/v1/orgs/acme/repos/website/commits?ref=" + shaOf("f")), before: publicWebsite, wantStatus: 404, wantCode: "ref.not_found"},
		{name: "a visitor finds no annotations on a commit no live ref reaches", viewer: nia, method: "GET",
			path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("f") + "/annotations"), before: publicWebsite, wantStatus: 404, wantCode: "commit.not_found"},
		{name: "a reader reads a commit no live ref reaches", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/commits/" + shaOf("f")),
			before: publicWebsite, wantStatus: 200},
	})
}

// publicWebsite turns Acme and its website public, and gives the website commit f on c, which a push recorded and only
// a branch since deleted held: no live ref reaches it.
func publicWebsite(f *orgFixture) {
	publicAcme(f)
	f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	f.codeStore.Add(f.website.ID, f.push, code.Commit{SHA: shaOf("f"), Parents: []string{shaOf("c")}, Message: "Gone\n"})
}

// liveSSO and archivedSSO are the IDs of branches add-sso, the live one and the one archived before it.
var liveSSO, archivedSSO = uuid.New(), uuid.New()

// broughtBy readies the fixture with website's commit c brought by branch.
func broughtBy(branch code.CommitBranch) func(f *orgFixture) {
	return func(f *orgFixture) {
		c := f.codeStore.Commits[f.website.ID][shaOf("c")]
		c.Branch = &branch
		f.codeStore.Commits[f.website.ID][shaOf("c")] = c
	}
}

// cameWith checks that the commit answered came with the branch of id and name, archived or not.
func cameWith(id uuid.UUID, name string, archived bool) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		if b := decode[Commit](t, body).Branch; b == nil || b.Id != id || b.Name != name || b.Archived != archived {
			t.Errorf("commit = %s, want it brought by %s %s, archived %t", body, name, id, archived)
		}
	}
}

// asked checks that the Git server was asked for one merge of feature at d, by method, for Olivia, past main's
// requirements when bypass, and that the answer names main at d.
func asked(method code.MergeMethod, bypass bool) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, f *orgFixture, body []byte) {
		want := code.MergeRequest{Branch: "feature", Head: shaOf("d"), Base: "main", Method: method,
			By: code.Merger{ID: f.olivia.User.ID, Name: "Olivia", Email: "olivia@example.com"}, Bypass: bypass}
		if len(f.objects.Merges) != 1 || f.objects.Merges[0] != want {
			t.Errorf("the Git server was asked for %+v, want %+v", f.objects.Merges, want)
		}
		if got := decode[MergeResult](t, body); got != (MergeResult{Base: "main", Head: shaOf("d"), CommitSHA: shaOf("d")}) {
			t.Errorf("merge = %s, want main at feature's head", body)
		}
	}
}

func TestMergeBranchAPI(t *testing.T) {
	t.Parallel()
	const feature = "/v1/orgs/acme/repos/website/branches/feature/merge"
	const skip = `{"skipQueue":true}` // every merge goes through the queue, but one that says it skips it
	// failingFor is Olivia once the Git server fails every merge with err.
	failingFor := func(err error) func(f *orgFixture) *auth.Authentication {
		return func(f *orgFixture) *auth.Authentication {
			f.objects.Fail = err
			return &f.olivia
		}
	}
	runOrgCases(t, []orgCase{
		{name: "an Owner merges a Blocked branch past main's requirements", viewer: olivia, method: "POST", path: fixed(feature), body: skip, wantStatus: 200,
			check: asked(code.MethodMerge, true)},
		{name: "at the head the viewer saw, by a merge commit", viewer: olivia, method: "POST", path: fixed(feature),
			body: `{"head":"` + shaOf("d") + `","method":"merge","skipQueue":true}`, wantStatus: 200, check: asked(code.MethodMerge, true)},
		{name: "a head the branch moved from", viewer: olivia, method: "POST", path: fixed(feature), body: `{"head":"` + shaOf("c") + `","skipQueue":true}`,
			wantStatus: 409, wantCode: "branch.moved"},
		{name: "a fast-forward of a branch behind main", viewer: olivia, method: "POST", path: fixed(feature), body: `{"method":"fast_forward","skipQueue":true}`,
			wantStatus: 409, wantCode: code.MergeNotFastForward},
		{name: "a method there is none of", viewer: olivia, method: "POST", path: fixed(feature), body: `{"method":"rebase","skipQueue":true}`,
			wantStatus: 400, wantCode: "method.invalid"},
		{name: "a merge that doesn't skip the queue", viewer: olivia, method: "POST", path: fixed(feature), wantStatus: 409, wantCode: code.MergeQueueRequired},
		{name: "a token without repo.bypass may not skip the queue", viewer: oliviaToken("repo.read", "repo.merge"), method: "POST",
			path: fixed(feature), body: skip, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a token without repo.merge may not merge", viewer: oliviaToken("repo.read"), method: "POST", path: fixed(feature),
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "main merges into nothing", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/repos/website/branches/main/merge"),
			wantStatus: 400, wantCode: "branch.default"},
		{name: "a branch that doesn't live", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/repos/website/branches/gone/merge"),
			wantStatus: 404, wantCode: "branch.not_found"},
		{name: "a Member who doesn't read it finds no repository", viewer: maxim, method: "POST", path: fixed(feature),
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "a merge the Git server won't make", viewer: failingFor(&code.MergeError{Code: code.MergeConflict, Message: "feature and main both change README.md"}),
			method: "POST", path: fixed(feature), body: skip, wantStatus: 409, wantCode: code.MergeConflict},
		{name: "a branch that moved while the Git server merged it", viewer: failingFor(code.ErrBranchMoved), method: "POST", path: fixed(feature), body: skip,
			wantStatus: 409, wantCode: "branch.moved"},
		{name: "an installation without a Git server", viewer: failingFor(code.ErrUnavailable), method: "POST", path: fixed(feature), body: skip,
			wantStatus: 503, wantCode: "git.unavailable"},
	})
}

// archived checks that the Git server was asked for one archiving of branch at head, for Olivia, past its
// requirements when bypass.
func archived(branch, head string, bypass bool) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, f *orgFixture, _ []byte) {
		want := code.ArchiveRequest{Branch: branch, Head: head, By: f.olivia.User.ID, Bypass: bypass}
		if len(f.objects.Archivings) != 1 || f.objects.Archivings[0] != want {
			t.Errorf("the Git server was asked for %+v, want %+v", f.objects.Archivings, want)
		}
	}
}

func TestArchiveBranchAPI(t *testing.T) {
	t.Parallel()
	const feature = "/v1/orgs/acme/repos/website/branches/feature"
	at := func(sha string) http.Header { return http.Header{"If-Match": {`"` + sha + `"`}} }
	// failingFor is Olivia once the Git server fails every archiving with err.
	failingFor := func(err error) func(f *orgFixture) *auth.Authentication {
		return func(f *orgFixture) *auth.Authentication {
			f.objects.Fail = err
			return &f.olivia
		}
	}
	// located checks that the answer names the archived branch, which keeps the ID of the live one of name.
	located := func(name string) func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
		return func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
			want := "/v1/orgs/acme/repos/website/archived-branches/" + codetest.BranchID(f.website.ID, name).String()
			if got := rec.Header().Get("Location"); got != want {
				t.Errorf("Location = %q, want %q", got, want)
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "at the head the viewer saw", viewer: olivia, method: "DELETE", path: fixed(feature), header: at(shaOf("d")), wantStatus: 204,
			check: archived("feature", shaOf("d"), false), checkAnswer: located("feature")},
		{name: "wherever it is", viewer: olivia, method: "DELETE", path: fixed(feature), header: http.Header{"If-Match": {"*"}}, wantStatus: 204,
			check: archived("feature", shaOf("d"), false)},
		{name: "a branch named with a slash, escaped", viewer: olivia, method: "DELETE", path: fixed(feature + "%2Flogin"), header: at(shaOf("c")),
			wantStatus: 204, check: archived("feature/login", shaOf("c"), false), checkAnswer: located("feature/login")},
		{name: "a head the branch moved from", viewer: olivia, method: "DELETE", path: fixed(feature), header: at(shaOf("c")),
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a weak tag", viewer: olivia, method: "DELETE", path: fixed(feature), header: http.Header{"If-Match": {`W/"` + shaOf("d") + `"`}},
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "the ETag its read answered", viewer: olivia, method: "DELETE", path: fixed(feature), wantStatus: 204,
			headerFor: func(f *orgFixture) http.Header {
				return http.Header{"If-Match": {f.call(&f.olivia, "GET", feature, "").Header().Get("Etag")}}
			}, check: archived("feature", shaOf("d"), false)},
		{name: "no If-Match", viewer: olivia, method: "DELETE", path: fixed(feature), wantStatus: 428, wantCode: "precondition.required"},
		{name: "main is never archived", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme/repos/website/branches/main"), header: at(shaOf("c")),
			wantStatus: 409, wantCode: code.ArchiveDefault},
		{name: "a token without repo.push may not archive", viewer: oliviaToken("repo.read", "repo.merge"), method: "DELETE", path: fixed(feature),
			header: at(shaOf("d")), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a branch that doesn't live", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme/repos/website/branches/gone"),
			header: http.Header{"If-Match": {"*"}}, wantStatus: 404, wantCode: "branch.not_found"},
		{name: "a Member who doesn't read it finds no repository", viewer: maxim, method: "DELETE", path: fixed(feature), header: at(shaOf("d")),
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "an archiving the push refuses", viewer: failingFor(&code.ArchiveError{Code: code.ArchiveRefused, Message: "refused"}), method: "DELETE",
			path: fixed(feature), header: at(shaOf("d")), wantStatus: 409, wantCode: code.ArchiveRefused},
		{name: "a branch that moved while the Git server archived it", viewer: failingFor(code.ErrBranchMoved), method: "DELETE", path: fixed(feature),
			header: at(shaOf("d")), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "an installation without a Git server", viewer: failingFor(code.ErrUnavailable), method: "DELETE", path: fixed(feature),
			header: at(shaOf("d")), wantStatus: 503, wantCode: "git.unavailable"},
		{name: "tasks at work, named until confirmed", viewer: olivia, method: "DELETE", path: fixed(feature), header: at(shaOf("d")),
			before: fixingFeature, wantStatus: 409, wantCode: code.ArchiveTasksAtWork, check: func(t *testing.T, f *orgFixture, body []byte) {
				if want := "#12 Fix the login (Builder)"; !strings.Contains(string(body), want) || len(f.objects.Archivings) != 0 {
					t.Errorf("answered %s and archived %+v, want %q named and nothing archived", body, f.objects.Archivings, want)
				}
			}},
		{name: "tasks at work, confirmed", viewer: olivia, method: "DELETE", path: fixed(feature + "?cancelTasks=true"), header: at(shaOf("d")),
			before: fixingFeature, wantStatus: 204, check: archived("feature", shaOf("d"), false)},
	})
}

// weekAfterMerging gives website the policy that archives a merged branch a week after its merge.
func weekAfterMerging(f *orgFixture) {
	week := int64(7 * 24 * 60 * 60)
	f.codeStore.Policies = map[uuid.UUID]*code.ArchivePolicy{f.website.ID: {MergedAfterSeconds: &week}}
}

// fixingFeature has the agent Builder at work on website's feature, as task 12, Fix the login.
func fixingFeature(f *orgFixture) {
	f.codeStore.AtWork = map[uuid.UUID][]codetest.TaskAtWork{codetest.BranchID(f.website.ID, "feature"): {
		{AgentID: uuid.New(), Task: code.TaskAtWork{Number: 12, Title: "Fix the login", Agent: "Builder", State: "running"}}}}
}

// repositoryLists are what website's Branches tab, its archived list, a branch's page with its head's annotations and
// reviews, main's Commits and the Jobs tab read, which a read may wait on.
var repositoryLists = []string{"/v1/orgs/acme/repos/website/branches", "/v1/orgs/acme/repos/website/branches/feature",
	"/v1/orgs/acme/repos/website/commits/" + shaOf("d") + "/annotations", "/v1/orgs/acme/repos/website/commits/" + shaOf("d") + "/reviews",
	"/v1/orgs/acme/repos/website/commits?branch=main", "/v1/orgs/acme/repos/website/runs", "/v1/orgs/acme/repos/website/archived-branches"}

func TestRepositoryListsTagged(t *testing.T) {
	t.Parallel()
	for _, list := range repositoryLists {
		t.Run(list, func(t *testing.T) {
			t.Parallel()
			stale := http.Header{"If-None-Match": {`"stale"`}}
			wait := "&waitSeconds="
			if !strings.Contains(list, "?") {
				wait = "?waitSeconds="
			}
			runOrgCases(t, []orgCase{
				{name: "tagged", viewer: withRuns(olivia), method: "GET", path: fixed(list), wantStatus: 200, wantTag: `"`},
				{name: "still the list the caller holds", viewer: withRuns(olivia), method: "GET", path: fixed(list), wantStatus: 304, wantTag: `"`,
					headerFor: held(olivia, fixed(list))},
				{name: "a wait that sees no change", viewer: withRuns(olivia), method: "GET", path: fixed(list + wait + "1"), wantStatus: 304,
					wantTag: `"`, headerFor: held(olivia, fixed(list))},
				{name: "another list", viewer: withRuns(olivia), method: "GET", path: fixed(list + wait + "15"), header: stale, wantStatus: 200, wantTag: `"`},
				{name: "a wait without a tag answers at once", viewer: withRuns(olivia), method: "GET", path: fixed(list + wait + "15"), wantStatus: 200},
				{name: "a wait past 15 seconds", viewer: withRuns(olivia), method: "GET", path: fixed(list + wait + "16"), header: stale,
					wantStatus: 400, wantCode: "wait.invalid"},
				{name: "a wait by a Member who doesn't read it", viewer: withRuns(maxim), method: "GET", path: fixed(list + wait + "1"), header: stale,
					wantStatus: 404, wantCode: "repository.not_found"},
			})
		})
	}
}

func TestRepositoryWaitGone(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a branch that doesn't live", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/gone?waitSeconds=1"),
			header: http.Header{"If-None-Match": {`"` + shaOf("d") + `-x"`}}, wantStatus: 404, wantCode: "branch.not_found"},
	})
}
