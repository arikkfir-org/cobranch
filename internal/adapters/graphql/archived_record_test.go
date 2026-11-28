package graphql

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// ofArchivedRecord is ofArchived once fix/one, created at nine and archived an hour later, has two runs and three
// deliveries, its teardown the last, and a branch of its name before it had a run and a delivery of its own.
func ofArchivedRecord(fields string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		job := code.Principal{ID: uuid.New(), DisplayName: "ci/build"}
		created := archivedAt(0)
		for _, queuedAt := range []time.Time{created.Add(-time.Hour), created.Add(time.Minute), created.Add(2 * time.Minute)} {
			f.codeStore.AddRun(f.website.ID, code.Run{Job: job, Ref: "refs/heads/fix/one", SHA: shaOf("a"), State: jobs.StateSucceeded, QueuedAt: queuedAt,
				Definition: jobs.Job{Name: "ci/build", Script: "make test"}, Trigger: jobs.Event{Kind: jobs.EventPush, SHA: shaOf("a"), Ref: "refs/heads/fix/one"}})
		}
		for i, d := range []code.Delivery{
			{Branch: "fix/one", Kind: code.DeliverCommit, SHA: shaOf("a"), QueuedAt: created.Add(-time.Hour)},
			{Branch: "fix/one", Kind: code.DeliverCommit, SHA: shaOf("a"), QueuedAt: created.Add(time.Minute)},
			{Branch: "main", Kind: code.DeliverCommit, SHA: shaOf("c"), QueuedAt: created.Add(time.Minute)},
			{Branch: "fix/one", Kind: code.Resync, SHA: shaOf("a"), QueuedAt: created.Add(2 * time.Minute)},
			{Branch: "fix/one", Kind: code.Teardown, QueuedAt: archivedAt(1)},
		} {
			d.ID, d.Number, d.Target, d.State, d.Trigger = uuid.New(), int64(i+1), "previews", code.DeliverySucceeded, code.TriggeredByPush
			f.codeStore.DeliveryList[f.website.ID] = append(f.codeStore.DeliveryList[f.website.ID], d)
		}
		return ofArchived(func(*orgFixture) string { return fields })(f)
	}
}

func TestArchivedBranchDiffQuery(t *testing.T) {
	diffOf := func(n int) func(*orgFixture) string {
		id := archivedID(n).String()
		return ofArchived(func(*orgFixture) string {
			return `archivedBranchDiff(id: "` + id + `") { base head } archivedBranchDiffCounts(id: "` + id + `") { base head }`
		})
	}
	both := `{"base":"` + shaOf("c") + `","head":"` + shaOf("a") + `"}`
	runOrgCases(t, []orgCase{
		{name: "one archived unmerged, against main's tip then", viewer: olivia, document: diffOf(1),
			want: []string{`"archivedBranchDiff":` + both, `"archivedBranchDiffCounts":` + both}},
		{name: "one archived while the repository had no main", viewer: olivia, document: diffOf(3), wantCode: badUserInput, wantReason: "branch.no_base"},
		{name: "an ID no archived branch has is null", viewer: olivia, document: diffOf(9),
			want: []string{`"archivedBranchDiff":null`, `"archivedBranchDiffCounts":null`}},
		{name: "an ID that is none is null", viewer: olivia,
			document: ofArchived(func(*orgFixture) string {
				return `archivedBranchDiff(id: "one") { head } archivedBranchDiffCounts(id: "one") { head }`
			}),
			want: []string{`"archivedBranchDiff":null`, `"archivedBranchDiffCounts":null`}},
	})
}

func TestArchivedBranchDeliveriesQuery(t *testing.T) {
	list := func(n int, args string) func(*orgFixture) string {
		return ofArchivedRecord(`archivedBranchDeliveries(id: "` + archivedID(n).String() + `"` + args + `) { deliveries { number } nextCursor }`)
	}
	runOrgCases(t, []orgCase{
		{name: "those of its life, newest first, its teardown among them", viewer: olivia, document: list(1, ""),
			want: []string{`"archivedBranchDeliveries":{"deliveries":[{"number":5},{"number":4},{"number":2}],"nextCursor":null}`}},
		{name: "of a kind", viewer: olivia, document: list(1, ", kinds: [TEARDOWN]"),
			want: []string{`"archivedBranchDeliveries":{"deliveries":[{"number":5}],"nextCursor":null}`}},
		{name: "a page and where the next starts", viewer: olivia, document: list(1, ", first: 2"),
			want: []string{`"archivedBranchDeliveries":{"deliveries":[{"number":5},{"number":4}],"nextCursor":"4"}`}},
		{name: "the next page", viewer: olivia, document: list(1, `, after: "4"`),
			want: []string{`"archivedBranchDeliveries":{"deliveries":[{"number":2}],"nextCursor":null}`}},
		{name: "one that had none", viewer: olivia, document: list(3, ""), want: []string{`"archivedBranchDeliveries":{"deliveries":[],"nextCursor":null}`}},
		{name: "an ID no archived branch has is null", viewer: olivia, document: list(9, ""), want: []string{`"archivedBranchDeliveries":null`}},
		{name: "a cursor no page named", viewer: olivia, document: list(1, `, after: "soon"`), wantCode: badUserInput, wantReason: "cursor.invalid"},
		{name: "a page too long", viewer: olivia, document: list(1, ", first: 101"), wantCode: badUserInput, wantReason: "limit.invalid"},
	})
}

func TestRunsOfABranchByIDQuery(t *testing.T) {
	list := func(id string) func(*orgFixture) string {
		return ofArchivedRecord(`runs(branchID: "` + id + `") { runs { number } total }`)
	}
	runOrgCases(t, []orgCase{
		{name: "an archived branch's, without those of its name before it", viewer: olivia, document: list(archivedID(1).String()),
			want: []string{`"runs":{"runs":[{"number":3},{"number":2}],"total":2}`}},
		{name: "a branch that is none has none", viewer: olivia, document: list(archivedID(9).String()), want: []string{`"runs":{"runs":[],"total":0}`}},
		{name: "the zero ID is no branch's", viewer: olivia, document: list(uuid.Nil.String()), want: []string{`"runs":{"runs":[],"total":0}`}},
		{name: "an ID that is none", viewer: olivia, document: list("one"), wantCode: notFound, wantReason: "branch.not_found"},
	})
}
