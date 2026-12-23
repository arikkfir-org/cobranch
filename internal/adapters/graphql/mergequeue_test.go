package graphql

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/git"
)

// queued is viewer once website's main requires the merge queue, and feature is first in it, with candidate #3 under
// test, and its auto-merge held by Olivia.
func queued(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.codeStore.UpdateBranch(f.website.ID, "main", func(b *code.Branch) {
			b.Requirements = &git.Requirements{Branch: "main", MergeQueue: &git.MergeQueue{Timeout: time.Hour}}
		})
		olivia := code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}
		since := archivedAt(0)
		f.codeStore.AutoMerges[codetest.BranchID(f.website.ID, "feature")] = code.AutoMerge{Holder: olivia, Method: code.MethodMerge, Since: since,
			Version: 7, Queue: &code.QueuePlace{Position: 1, Candidate: &code.QueuedCandidate{Number: 3, Branch: "cobranch/queue/3", Commit: "c3", Base: "b",
				Since: since}}}
		f.codeStore.Versions = 7
		f.codeStore.Queues = map[uuid.UUID]*code.MergeQueue{f.website.ID: {
			Branches: []code.QueuedBranch{{Branch: "feature", Head: "f", Holder: olivia, QueuedAt: since, Position: 1}},
			Candidate: &code.QueueCandidate{Number: 3, Branch: "cobranch/queue/3", Queued: "feature", Head: "f", Commit: "c3", Base: "b", Since: since,
				TimeoutAt: since.Add(time.Hour), Annotations: []code.Annotation{{Name: "ci/build", Status: code.AnnotationInProgress}}},
		}}
		return viewer(f)
	}
}

func TestMergeQueueQuery(t *testing.T) {
	repository := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	queue := repository(`mergeQueue { branches { name position holder { displayName } } candidate { number branch queued timeoutAt annotations { name } } }`)
	runOrgCases(t, []orgCase{
		{name: "the queue and its candidate", viewer: queued(olivia), document: queue,
			want: []string{`"branches":[{"name":"feature","position":1,"holder":{"displayName":"Olivia"}}]`,
				`"candidate":{"number":3,"branch":"cobranch/queue/3","queued":"feature","timeoutAt":"2026-11-02T10:00:00Z","annotations":[{"name":"ci/build"}]}`}},
		{name: "a queue main doesn't require", viewer: olivia, document: queue, want: []string{`"mergeQueue":{"branches":[],"candidate":null}`}},
		{name: "a branch's place", viewer: queued(olivia), document: repository(`branch(name: "feature") { autoMerge { queue { position candidate { number branch } } } }`),
			want: []string{`"queue":{"position":1,"candidate":{"number":3,"branch":"cobranch/queue/3"}}`}},
		{name: "main's requirement", viewer: queued(olivia), document: repository(`branch(name: "main") { requirements { mergeQueue { timeoutSeconds } } }`),
			want: []string{`"mergeQueue":{"timeoutSeconds":3600}`}},
		{name: "a branch the queue ejected", viewer: func(f *orgFixture) *auth.Authentication {
			f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
				b.AutoMergeEnded = &code.AutoMergeEnded{Reason: code.AutoMergeEjected, At: archivedAt(0), Message: "ci/build failed on candidate #3",
					Candidate: &code.EndedCandidate{Number: 3, Commit: "c3"}, Annotation: "ci/build"}
			})
			return &f.olivia
		}, document: repository(`branch(name: "feature") { autoMergeEnded { reason candidate { number commit } annotation } }`),
			want: []string{`"autoMergeEnded":{"reason":"EJECTED","candidate":{"number":3,"commit":"c3"},"annotation":"ci/build"}`}},
	})
}

func TestMergeQueueRefusal(t *testing.T) {
	merge := func(input string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { mergeBranch(repositoryID: "` + f.website.ID.String() + `", branch: "feature"` + input + `) { commitSHA } }`
		}
	}
	runOrgCases(t, []orgCase{
		{name: "a merge while main requires the queue", viewer: queued(olivia), document: merge(""), wantCode: conflict, wantReason: code.MergeQueueRequired},
		{name: "skipping the queue without repo.bypass", viewer: queued(maxHolding(auth.RoleDeveloper)), document: merge(`, input: {skipQueue: true}`),
			wantCode: forbidden},
	})
}
