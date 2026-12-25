package rest

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
)

// archivedID is the ID of website's archived branch numbered n.
func archivedID(n int) uuid.UUID {
	return uuid.MustParse("00000000-0000-4000-8000-00000000000" + strconv.Itoa(n))
}

// withArchived is viewer once website has three archived branches, an hour apart from now: fix/one, which Olivia
// archived unmerged; feature/two, which her auto-merge merged at its head, works on issue 7 and a push archived; and
// fix/three, the latest.
func withArchived(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		by := &code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}
		ahead := 2
		f.codeStore.Archived[f.website.ID] = []code.ArchivedBranch{
			{ID: archivedID(1), Number: 11, Name: "fix/one", Head: shaOf("a"), CreatedAt: now, ArchivedAt: now.Add(time.Hour), ArchivedBy: by,
				Cause: git.ArchiveRequested, Base: shaOf("c"), Ahead: &ahead},
			{ID: archivedID(2), Number: 12, Name: "feature/two", Head: shaOf("d"), CreatedAt: now, ArchivedAt: now.Add(2 * time.Hour), Cause: git.ArchivePushed,
				Base: shaOf("d"), Merge: &code.Merge{Head: shaOf("d"), By: by, At: now},
				AutoMergeEnded: &code.AutoMergeEnded{Reason: code.AutoMergeMerged, At: now, By: by, Head: shaOf("d")}},
			{ID: archivedID(3), Number: 13, Name: "fix/three", Head: shaOf("b"), CreatedAt: now, ArchivedAt: now.Add(3 * time.Hour), Cause: git.ArchiveRequested},
		}
		f.codeStore.IssueBranches = map[int64][]uuid.UUID{7: {archivedID(2)}}
		return viewer(f)
	}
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

// wantArchived checks that the answer lists the archived branches of those names, in order.
func wantArchived(names ...string) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		var got []string
		for _, b := range decode[struct{ Branches []ArchivedBranch }](t, body).Branches {
			got = append(got, b.Name)
		}
		if !slices.Equal(got, names) {
			t.Errorf("listed %v, want %v: %s", got, names, body)
		}
	}
}

func TestListArchivedBranchesAPI(t *testing.T) {
	t.Parallel()
	const list = "/v1/orgs/acme/repos/website/archived-branches"
	cursor := strconv.FormatInt(now.Add(2*time.Hour).UnixMicro(), 10) + "." + archivedID(2).String()
	runOrgCases(t, []orgCase{
		{name: "the latest archived first", viewer: withArchived(olivia), method: "GET", path: fixed(list), wantStatus: 200,
			check: wantArchived("fix/three", "feature/two", "fix/one")},
		{name: "a repository with none", viewer: olivia, method: "GET", path: fixed(list), wantStatus: 200, check: wantArchived()},
		{name: "how many the repository has, whatever the query keeps", viewer: withArchived(olivia), method: "GET", path: fixed(list + "?name=two&limit=1"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ ArchivedCount int }](t, body).ArchivedCount; got != 3 {
					t.Errorf("archivedCount = %d, want 3: %s", got, body)
				}
			}},
		{name: "a page links the next, which keeps its query", viewer: withArchived(olivia), method: "GET", path: fixed(list + "?limit=2&name=%2F"),
			wantStatus: 200, check: wantArchived("fix/three", "feature/two"),
			wantHeader: http.Header{"Link": {`<?cursor=` + cursor + `&limit=2&name=%2F>; rel="next"`}}},
		{name: "the next page", viewer: withArchived(olivia), method: "GET", path: fixed(list + "?limit=2&cursor=" + cursor), wantStatus: 200,
			check: wantArchived("fix/one")},
		{name: "part of a name", viewer: withArchived(olivia), method: "GET", path: fixed(list + "?name=FIX"), wantStatus: 200,
			check: wantArchived("fix/three", "fix/one")},
		{name: "merged", viewer: withArchived(olivia), method: "GET", path: fixed(list + "?merged=true"), wantStatus: 200, check: wantArchived("feature/two")},
		{name: "unmerged", viewer: withArchived(olivia), method: "GET", path: fixed(list + "?merged=false"), wantStatus: 200,
			check: wantArchived("fix/three", "fix/one")},
		{name: "an issue's", viewer: withArchived(olivia), method: "GET", path: fixed(list + "?issue=7"), wantStatus: 200, check: wantArchived("feature/two")},
		{name: "a person's", viewer: withArchived(olivia), method: "GET", wantStatus: 200, check: wantArchived("feature/two", "fix/one"),
			path: func(f *orgFixture) string { return list + "?person=" + f.olivia.User.ID.String() }},
		{name: "between two times", viewer: withArchived(olivia), method: "GET", wantStatus: 200, check: wantArchived("feature/two"),
			path: fixed(list + "?since=" + now.Add(2*time.Hour).Format(time.RFC3339) + "&until=" + now.Add(3*time.Hour).Format(time.RFC3339))},
		{name: "a token with repo.read alone lists them", viewer: withArchived(oliviaToken("repo.read")), method: "GET", path: fixed(list), wantStatus: 200},
		{name: "a cursor no page named", viewer: olivia, method: "GET", path: fixed(list + "?cursor=soon"), wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "an issue numbered nothing", viewer: olivia, method: "GET", path: fixed(list + "?issue=0"), wantStatus: 400, wantCode: "issue.invalid"},
		{name: "a page too long", viewer: olivia, method: "GET", path: fixed(list + "?limit=101"), wantStatus: 400},
		{name: "until before since", viewer: olivia, method: "GET", wantStatus: 400, wantCode: "until.invalid",
			path: fixed(list + "?since=" + now.Add(time.Hour).Format(time.RFC3339) + "&until=" + now.Format(time.RFC3339))},
		{name: "a Member who doesn't read it finds no repository", viewer: withArchived(maxim), method: "GET", path: fixed(list),
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestGetArchivedBranchAPI(t *testing.T) {
	t.Parallel()
	one := "/v1/orgs/acme/repos/website/archived-branches/" + archivedID(1).String()
	two := "/v1/orgs/acme/repos/website/archived-branches/" + archivedID(2).String()
	runOrgCases(t, []orgCase{
		{name: "who archived it, why, and what it had", viewer: withArchived(olivia), method: "GET", path: fixed(one), wantStatus: 200,
			wantTag: `"` + shaOf("a") + "-",
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[ArchivedBranch](t, body)
				if got.Id != archivedID(1) || got.Name != "fix/one" || got.Head != shaOf("a") || !got.ArchivedAt.Equal(now.Add(time.Hour)) ||
					got.ArchivedBy == nil || got.ArchivedBy.Id != f.olivia.User.ID || got.Cause != ArchiveCauseRequest || got.Base == nil ||
					*got.Base != shaOf("c") || got.AheadCount == nil || *got.AheadCount != 2 || got.Merged || got.Merge != nil {
					t.Errorf("fix/one = %s", body)
				}
			}},
		{name: "one a push archived after its auto-merge merged it", viewer: withArchived(olivia), method: "GET", path: fixed(two), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[ArchivedBranch](t, body)
				if got.Cause != ArchiveCausePush || !got.Merged || got.Merge == nil || got.Merge.Head != shaOf("d") || got.ArchivedBy != nil {
					t.Errorf("feature/two = %s", body)
				}
				if e := got.AutoMergeEnded; e == nil || e.Reason != AutoMergeEndedReasonMerged || e.By == nil || e.Head == nil || *e.Head != shaOf("d") {
					t.Errorf("feature/two's autoMergeEnded = %s, want merged by its auto-merge, for Olivia", body)
				}
			}},
		{name: "the issue it worked on", viewer: withArchived(withIssues(withArchivedLink(olivia))), method: "GET", path: fixed(two), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[ArchivedBranch](t, body)
				if got.Issues == nil || len(*got.Issues) != 1 || (*got.Issues)[0].Identifier != "ACME-1" || (*got.Issues)[0].Verb != Fixes ||
					(*got.Issues)[0].LinkOrigin != LinkOriginName {
					t.Errorf("feature/two's issues = %s, want it fixing ACME-1, linked by its name", body)
				}
			}},
		{name: "a wait that sees neither it nor its issue change", viewer: withArchived(withIssues(withArchivedLink(olivia))), method: "GET",
			path: fixed(two + "?waitSeconds=1"), wantStatus: 304, wantTag: `"`,
			headerFor: held(withArchived(withIssues(withArchivedLink(olivia))), fixed(two))},
		{name: "no issue for a viewer who reads none", viewer: withArchived(withIssues(withArchivedLink(oliviaToken("repo.read")))), method: "GET",
			path: fixed(two), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[ArchivedBranch](t, body); got.Issues == nil || len(*got.Issues) != 0 {
					t.Errorf("feature/two's issues = %s, want none", body)
				}
			}},
		{name: "unchanged since the tag", viewer: withArchived(olivia), method: "GET", path: fixed(one), wantStatus: 304,
			headerFor: func(f *orgFixture) http.Header {
				return http.Header{"If-None-Match": {f.call(&f.olivia, "GET", one, "").Header().Get("Etag")}}
			}},
		{name: "a live branch's ID", viewer: withArchived(olivia), method: "GET", wantStatus: 404, wantCode: "branch.not_found",
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/repos/website/archived-branches/" + codetest.BranchID(f.website.ID, "feature").String()
			}},
		{name: "an ID that is none", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/archived-branches/one"), wantStatus: 400},
		{name: "a Member who doesn't read it finds no repository", viewer: withArchived(maxim), method: "GET", path: fixed(one),
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestGetNumberedBranchAPI(t *testing.T) {
	t.Parallel()
	const numbers = "/v1/orgs/acme/repos/website/branch-numbers/"
	want := func(want NumberedBranch) func(t *testing.T, f *orgFixture, body []byte) {
		return func(t *testing.T, _ *orgFixture, body []byte) {
			if got := decode[NumberedBranch](t, body); got != want {
				t.Errorf("answered %s, want %+v", body, want)
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "a live branch", viewer: withArchived(olivia), method: "GET", path: fixed(numbers + "2"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				want(NumberedBranch{Number: 2, Id: codetest.BranchID(f.website.ID, "feature"), Name: "feature"})(t, f, body)
			}},
		{name: "an archived branch", viewer: withArchived(olivia), method: "GET", path: fixed(numbers + "12"), wantStatus: 200,
			check: want(NumberedBranch{Number: 12, Id: archivedID(2), Name: "feature/two", Archived: true})},
		{name: "a number no branch has", viewer: withArchived(olivia), method: "GET", path: fixed(numbers + "99"), wantStatus: 404, wantCode: "branch.not_found"},
		{name: "no number", viewer: olivia, method: "GET", path: fixed(numbers + "feature"), wantStatus: 400},
		{name: "the number a live branch carries", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/feature"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[Branch](t, body); got.Number != 2 {
					t.Errorf("feature is #%d, want #2", got.Number)
				}
			}},
		{name: "the number an archived branch carries", viewer: withArchived(olivia), method: "GET", wantStatus: 200,
			path: fixed("/v1/orgs/acme/repos/website/archived-branches/" + archivedID(1).String()), check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[ArchivedBranch](t, body); got.Number != 11 {
					t.Errorf("fix/one is #%d, want #11", got.Number)
				}
			}},
	})
}

func TestDeleteArchivedBranchAPI(t *testing.T) {
	t.Parallel()
	one := "/v1/orgs/acme/repos/website/archived-branches/" + archivedID(1).String()
	// tagged is If-Match with the ETag Olivia reads fix/one by.
	tagged := func(f *orgFixture) http.Header {
		return ifMatchHeader(f.call(&f.olivia, "GET", one, "").Header().Get("Etag"))
	}
	// atWork is Olivia, with website's archived branches, while the agents Builder and Scribe work on fix/one, as tasks 3,
	// Fix the login, and 5, Write the docs.
	atWork := withArchived(func(f *orgFixture) *auth.Authentication {
		f.codeStore.AtWork[archivedID(1)] = []codetest.TaskAtWork{
			{AgentID: uuid.New(), Task: code.TaskAtWork{Number: 3, Title: "Fix the login", Agent: "Builder", State: "running"}},
			{AgentID: uuid.New(), Task: code.TaskAtWork{Number: 5, Title: "Write the docs", Agent: "Scribe", State: "queued"}}}
		return &f.olivia
	})
	// deleted checks that Olivia deleted fix/one for good, or that nobody did.
	deleted := func(want bool) func(t *testing.T, f *orgFixture, _ []byte) {
		return func(t *testing.T, f *orgFixture, _ []byte) {
			by, ok := f.codeStore.Deleted[archivedID(1)]
			if ok != want || ok && by != f.olivia.User.ID {
				t.Errorf("fix/one deleted by %v (%t), want deleted by Olivia %t", by, ok, want)
			}
		}
	}
	anyHead := ifMatchHeader("*")
	runOrgCases(t, []orgCase{
		{name: "at the ETag it was read by", viewer: withArchived(olivia), method: "DELETE", path: fixed(one), headerFor: tagged, wantStatus: 204,
			check: deleted(true)},
		{name: "at its head", viewer: withArchived(olivia), method: "DELETE", path: fixed(one), header: ifMatchHeader(`"` + shaOf("a") + `"`),
			wantStatus: 204, check: deleted(true)},
		{name: "whatever its head", viewer: withArchived(olivia), method: "DELETE", path: fixed(one), header: anyHead, wantStatus: 204,
			check: deleted(true)},
		{name: "without If-Match", viewer: withArchived(olivia), method: "DELETE", path: fixed(one), wantStatus: 428, wantCode: "precondition.required",
			check: deleted(false)},
		{name: "at another head", viewer: withArchived(olivia), method: "DELETE", path: fixed(one), header: ifMatchHeader(`"` + shaOf("b") + `"`),
			wantStatus: 412, wantCode: "precondition.failed", check: deleted(false)},
		{name: "a tag that names no commit", viewer: withArchived(olivia), method: "DELETE", path: fixed(one), header: ifMatchHeader(`"1-0a"`),
			wantStatus: 412, wantCode: "precondition.failed", check: deleted(false)},
		{name: "while agent tasks work on it", viewer: atWork, method: "DELETE", path: fixed(one), header: anyHead, wantStatus: 409,
			wantCode: code.DeleteTasksAtWork, check: func(t *testing.T, f *orgFixture, body []byte) {
				const want = "2 tasks are at work on fix/one: #3 Fix the login (Builder), #5 Write the docs (Scribe). Delete it once they end."
				if p := decode[Problem](t, body); p.Detail == nil || *p.Detail != want {
					t.Errorf("answered %s, want %q", body, want)
				}
				deleted(false)(t, f, body)
			}},
		{name: "a token without repo.manage may not", viewer: withArchived(oliviaToken("repo.read", "repo.push")), method: "DELETE", path: fixed(one),
			header: anyHead, wantStatus: 403, wantCode: "auth.forbidden", check: deleted(false)},
		{name: "a live branch's ID", viewer: withArchived(olivia), method: "DELETE", header: anyHead, wantStatus: 404, wantCode: "branch.not_found",
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/repos/website/archived-branches/" + codetest.BranchID(f.website.ID, "feature").String()
			}},
		{name: "an ID that is none", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme/repos/website/archived-branches/one"), header: anyHead,
			wantStatus: 400},
		{name: "a Member who doesn't read it finds no repository", viewer: withArchived(maxim), method: "DELETE", path: fixed(one), header: anyHead,
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestDeletedBranchAPI(t *testing.T) {
	t.Parallel()
	const old = "/v1/orgs/acme/repos/website/deleted-branches/fix%2Fone"
	runOrgCases(t, []orgCase{
		{name: "who archived it and when, deprecated for the archived branch", viewer: withArchived(olivia), method: "GET", path: fixed(old), wantStatus: 200,
			wantHeader: http.Header{"Deprecation": {deletedBranchDeprecation}, "Sunset": {deletedBranchSunset},
				"Link": {"</v1/orgs/acme/repos/website/archived-branches/" + archivedID(1).String() + `>; rel="successor-version"`}},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[DeletedBranch](t, body)
				if got.Name != "fix/one" || got.Head != shaOf("a") || !got.DeletedAt.Equal(now.Add(time.Hour)) || got.DeletedBy == nil ||
					got.DeletedBy.Id != f.olivia.User.ID || got.Merge != nil {
					t.Errorf("fix/one = %s", body)
				}
			}},
		{name: "a token with repo.read alone reads it", viewer: withArchived(oliviaToken("repo.read")), method: "GET", path: fixed(old), wantStatus: 200},
		{name: "a live branch's name", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/deleted-branches/feature"),
			wantStatus: 404, wantCode: "branch.not_found"},
		{name: "a Member who doesn't read it finds no repository", viewer: withArchived(maxim), method: "GET", path: fixed(old),
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

// restored checks that the Git server was asked for one restoring of website's archived branch numbered n as branch,
// at the head it was archived at, for Olivia, past merge requirements when bypass, and that the answer names the live
// branch.
func restored(n int, branch, head string, bypass bool) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, f *orgFixture, body []byte) {
		want := code.RestoreRequest{ID: archivedID(n), Branch: branch, Head: head, By: f.olivia.User.ID, Bypass: bypass}
		if len(f.objects.Restorings) != 1 || f.objects.Restorings[0] != want {
			t.Errorf("the Git server was asked for %+v, want %+v", f.objects.Restorings, want)
		}
		if got := decode[RestoredBranch](t, body); got.Id != archivedID(n) || got.Name != branch {
			t.Errorf("answered %s, want %s as %s", body, archivedID(n), branch)
		}
	}
}

func TestRestoreBranchAPI(t *testing.T) {
	t.Parallel()
	one := "/v1/orgs/acme/repos/website/archived-branches/" + archivedID(1).String() + "/restore"
	// failingFor is Olivia, with website's archived branches, once the Git server fails every restoring with err.
	failingFor := func(err error) func(f *orgFixture) *auth.Authentication {
		return withArchived(func(f *orgFixture) *auth.Authentication {
			f.objects.Fail = err
			return &f.olivia
		})
	}
	// located checks that the answer names the live branch at the path.
	located := func(path string) func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
		return func(t *testing.T, _ *orgFixture, rec *httptest.ResponseRecorder) {
			if got := rec.Header().Get("Location"); got != "/v1/orgs/acme/repos/website/branches/"+path {
				t.Errorf("Location = %q, want the branch at %q", got, path)
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "under the name it was archived with", viewer: withArchived(olivia), method: "POST", path: fixed(one), wantStatus: 201,
			check: restored(1, "fix/one", shaOf("a"), true), checkAnswer: located("fix%2Fone")},
		{name: "a body that names none", viewer: withArchived(olivia), method: "POST", path: fixed(one), body: `{}`, wantStatus: 201,
			check: restored(1, "fix/one", shaOf("a"), true)},
		{name: "without repo.bypass, within merge requirements", viewer: withArchived(oliviaToken("repo.read", "repo.push")), method: "POST",
			path: fixed(one), wantStatus: 201, check: restored(1, "fix/one", shaOf("a"), false)},
		{name: "under another name", viewer: withArchived(olivia), method: "POST", path: fixed(one), body: `{"name":"fix-one"}`, wantStatus: 201,
			check: restored(1, "fix-one", shaOf("a"), true), checkAnswer: located("fix-one")},
		{name: "a name a live branch has", viewer: failingFor(&code.RestoreError{Code: code.RestoreNameTaken, Message: "taken"}), method: "POST",
			path: fixed(one), wantStatus: 409, wantCode: code.RestoreNameTaken},
		{name: "a restoring the push refuses", viewer: failingFor(&code.RestoreError{Code: code.RestoreRefused, Message: "refused"}), method: "POST",
			path: fixed(one), wantStatus: 409, wantCode: code.RestoreRefused},
		{name: "a name that is no branch's", viewer: withArchived(olivia), method: "POST", path: fixed(one), body: `{"name":"fix one"}`,
			wantStatus: 400, wantCode: "name.invalid"},
		{name: "never as main", viewer: withArchived(olivia), method: "POST", path: fixed(one), body: `{"name":"main"}`,
			wantStatus: 400, wantCode: "name.default"},
		{name: "a body that is no JSON", viewer: withArchived(olivia), method: "POST", path: fixed(one), body: `name`, wantStatus: 400},
		{name: "a live branch's ID", viewer: withArchived(olivia), method: "POST", wantStatus: 404, wantCode: "branch.not_found",
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/repos/website/archived-branches/" + codetest.BranchID(f.website.ID, "feature").String() + "/restore"
			}},
		{name: "an ID that is none", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/repos/website/archived-branches/one/restore"),
			wantStatus: 400},
		{name: "a token without repo.push may not restore", viewer: withArchived(oliviaToken("repo.read", "repo.merge")), method: "POST",
			path: fixed(one), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a Member who doesn't read it finds no repository", viewer: withArchived(maxim), method: "POST", path: fixed(one),
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "an installation without a Git server", viewer: failingFor(code.ErrUnavailable), method: "POST", path: fixed(one),
			wantStatus: 503, wantCode: "git.unavailable"},
	})
}
