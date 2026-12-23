package rest

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/jobs"
)

// archivedPath is the path beneath website's archived branch numbered n.
func archivedPath(n int, beneath string) string {
	return "/v1/orgs/acme/repos/website/archived-branches/" + archivedID(n).String() + beneath
}

// liveBranchPath is that path beneath the ID of website's live branch feature, which names no archived branch.
func liveBranchPath(beneath string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		return "/v1/orgs/acme/repos/website/archived-branches/" + codetest.BranchID(f.website.ID, "feature").String() + beneath
	}
}

func TestArchivedBranchDiffAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "one archived unmerged, against main's tip then", viewer: withArchived(olivia), method: "GET", path: fixed(archivedPath(1, "/diff")),
			wantStatus: 200, wantTag: `"`, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if d := decode[Diff](t, body); text(d.Base) != shaOf("c") || text(d.BaseTip) != shaOf("c") || d.Head != shaOf("a") || len(d.Files) == 0 {
					t.Errorf("diff = %s, want the change from c to a", body)
				}
			}},
		{name: "one held to a file", viewer: withArchived(olivia), method: "GET", path: fixed(archivedPath(1, "/diff?path=README.md")),
			wantStatus: 200, check: files(shaOf("c"), shaOf("c"), shaOf("a"), []string{"modified:README.md:+1-1"})},
		{name: "a path up from the root", viewer: withArchived(olivia), method: "GET", path: fixed(archivedPath(1, "/diff?path=../secret")),
			wantStatus: 400, wantCode: "path.invalid"},
		{name: "its counts", viewer: withArchived(olivia), method: "GET", path: fixed(archivedPath(1, "/diff-counts")), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if c := decode[DiffCounts](t, body); text(c.Base) != shaOf("c") || c.Head != shaOf("a") || c.FileCount == 0 {
					t.Errorf("counts = %s, want those of the change from c to a", body)
				}
			}},
		{name: "unchanged since the tag", viewer: withArchived(olivia), method: "GET", path: fixed(archivedPath(1, "/diff")), wantStatus: 304,
			headerFor: func(f *orgFixture) http.Header {
				return http.Header{"If-None-Match": {f.call(&f.olivia, "GET", archivedPath(1, "/diff"), "").Header().Get("Etag")}}
			}},
		{name: "one archived while the repository had no main", viewer: withArchived(olivia), method: "GET", path: fixed(archivedPath(3, "/diff")),
			wantStatus: 400, wantCode: "branch.no_base"},
		{name: "its counts are refused alike", viewer: withArchived(olivia), method: "GET", path: fixed(archivedPath(3, "/diff-counts")),
			wantStatus: 400, wantCode: "branch.no_base"},
		{name: "a live branch's ID", viewer: withArchived(olivia), method: "GET", path: liveBranchPath("/diff"), wantStatus: 404,
			wantCode: "branch.not_found"},
		{name: "a live branch's ID counts nothing", viewer: withArchived(olivia), method: "GET", path: liveBranchPath("/diff-counts"), wantStatus: 404,
			wantCode: "branch.not_found"},
		{name: "a Member who doesn't read it sees no diff", viewer: withArchived(maxim), method: "GET", path: fixed(archivedPath(1, "/diff")),
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "no one signed in, of a private repository", method: "GET", path: fixed(archivedPath(1, "/diff-counts")), wantStatus: 404,
			wantCode: "repository.not_found"},
	})
}

// withArchivedRecord is withArchived once fix/one, created at now and archived an hour later, has two runs and three
// deliveries, its teardown the last, and a branch of its name before it had a run and a delivery of its own.
func withArchivedRecord(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withArchived(func(f *orgFixture) *auth.Authentication {
		job := code.Principal{ID: uuid.New(), DisplayName: "ci/build"}
		for _, queuedAt := range []time.Time{now.Add(-time.Hour), now.Add(time.Minute), now.Add(2 * time.Minute)} {
			f.codeStore.AddRun(f.website.ID, code.Run{Job: job, Ref: "refs/heads/fix/one", SHA: shaOf("a"), State: jobs.StateSucceeded, QueuedAt: queuedAt,
				Definition: jobs.Job{Name: "ci/build", Script: "make test"}, Trigger: jobs.Event{Kind: jobs.EventPush, SHA: shaOf("a"), Ref: "refs/heads/fix/one"}})
		}
		f.codeStore.AddRun(f.website.ID, code.Run{Job: job, Ref: "refs/heads/main", SHA: shaOf("c"), State: jobs.StateSucceeded, QueuedAt: now.Add(time.Minute),
			Definition: jobs.Job{Name: "ci/build", Script: "make test"}, Trigger: jobs.Event{Kind: jobs.EventPush, SHA: shaOf("c"), Ref: "refs/heads/main"}})
		for i, d := range []code.Delivery{
			{Branch: "fix/one", Kind: code.DeliverCommit, SHA: shaOf("a"), QueuedAt: now.Add(-time.Hour)},
			{Branch: "fix/one", Kind: code.DeliverCommit, SHA: shaOf("a"), QueuedAt: now.Add(time.Minute)},
			{Branch: "main", Kind: code.DeliverCommit, SHA: shaOf("c"), QueuedAt: now.Add(time.Minute)},
			{Branch: "fix/one", Kind: code.Resync, SHA: shaOf("a"), QueuedAt: now.Add(2 * time.Minute)},
			{Branch: "fix/one", Kind: code.Teardown, QueuedAt: now.Add(time.Hour)},
		} {
			d.ID, d.Number, d.Target, d.State, d.Trigger = uuid.New(), int64(i+1), "previews", code.DeliverySucceeded, code.TriggeredByPush
			f.codeStore.DeliveryList[f.website.ID] = append(f.codeStore.DeliveryList[f.website.ID], d)
		}
		return viewer(f)
	})
}

// wantNumbers checks that the answer lists, under key, the runs or deliveries of those numbers, in order.
func wantNumbers(key string, numbers ...int64) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		var got []int64
		var items []struct{ Number int64 }
		if err := json.Unmarshal(decode[map[string]json.RawMessage](t, body)[key], &items); err != nil {
			t.Fatalf("%s of %s: %v", key, body, err)
		}
		for _, item := range items {
			got = append(got, item.Number)
		}
		if !slices.Equal(got, numbers) {
			t.Errorf("listed %v, want %v: %s", got, numbers, body)
		}
	}
}

func TestArchivedBranchDeliveriesAPI(t *testing.T) {
	t.Parallel()
	list := archivedPath(1, "/deliveries")
	runOrgCases(t, []orgCase{
		{name: "those of its life, newest first, its teardown among them", viewer: withArchivedRecord(olivia), method: "GET", path: fixed(list),
			wantStatus: 200, wantTag: `"`, check: wantNumbers("deliveries", 5, 4, 2)},
		{name: "of a kind", viewer: withArchivedRecord(olivia), method: "GET", path: fixed(list + "?kind=teardown"), wantStatus: 200,
			check: wantNumbers("deliveries", 5)},
		{name: "a page links the next, which keeps its query", viewer: withArchivedRecord(olivia), method: "GET",
			path: fixed(list + "?limit=1&kind=deliver&kind=resync"), wantStatus: 200, check: wantNumbers("deliveries", 4),
			wantHeader: http.Header{"Link": {`<?cursor=4&kind=deliver&kind=resync&limit=1>; rel="next"`}}},
		{name: "the next page", viewer: withArchivedRecord(olivia), method: "GET", path: fixed(list + "?cursor=4"), wantStatus: 200,
			check: wantNumbers("deliveries", 2)},
		{name: "unchanged since the tag", viewer: withArchivedRecord(olivia), method: "GET", path: fixed(list), wantStatus: 304,
			headerFor: func(f *orgFixture) http.Header {
				return http.Header{"If-None-Match": {f.call(&f.olivia, "GET", list, "").Header().Get("Etag")}}
			}},
		{name: "one that had none", viewer: withArchivedRecord(olivia), method: "GET", path: fixed(archivedPath(3, "/deliveries")), wantStatus: 200,
			check: wantNumbers("deliveries")},
		{name: "a cursor no page named", viewer: withArchivedRecord(olivia), method: "GET", path: fixed(list + "?cursor=soon"), wantStatus: 400,
			wantCode: "cursor.invalid"},
		{name: "a live branch's ID", viewer: withArchivedRecord(olivia), method: "GET", path: liveBranchPath("/deliveries"), wantStatus: 404,
			wantCode: "branch.not_found"},
		{name: "a Member who doesn't read it finds no repository", viewer: withArchivedRecord(maxim), method: "GET", path: fixed(list),
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestListRunsOfABranchByIDAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "an archived branch's, without those of its name before it", viewer: withArchivedRecord(olivia), method: "GET",
			path: fixed(runsPath + "?branchID=" + archivedID(1).String()), wantStatus: 200, check: wantNumbers("runs", 3, 2)},
		{name: "a page links the next, which keeps the branch", viewer: withArchivedRecord(olivia), method: "GET",
			path: fixed(runsPath + "?limit=1&branchID=" + archivedID(1).String()), wantStatus: 200, check: wantNumbers("runs", 3),
			wantHeader: http.Header{"Link": {`<?branchID=` + archivedID(1).String() + `&cursor=3&limit=1>; rel="next"`}}},
		{name: "a branch that is none has none", viewer: withArchivedRecord(olivia), method: "GET",
			path: fixed(runsPath + "?branchID=" + archivedID(9).String()), wantStatus: 200, check: wantNumbers("runs")},
		{name: "the zero ID is no branch's", viewer: withArchivedRecord(olivia), method: "GET",
			path: fixed(runsPath + "?branchID=" + uuid.Nil.String()), wantStatus: 200, check: wantNumbers("runs")},
		{name: "an ID that is none", viewer: withArchivedRecord(olivia), method: "GET", path: fixed(runsPath + "?branchID=one"), wantStatus: 400},
	})
}
