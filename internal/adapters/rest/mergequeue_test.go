package rest

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/git"
)

const mergeQueuePath = "/v1/orgs/acme/repos/website/merge-queue"

// queued is viewer once website's main requires the merge queue, and feature is first in it, with candidate #3 under
// test, and its auto-merge held by Olivia.
func queued(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.codeStore.UpdateBranch(f.website.ID, "main", func(b *code.Branch) {
			b.Requirements = &git.Requirements{Branch: "main", Annotations: []string{"ci/build"}, MergeQueue: &git.MergeQueue{Timeout: time.Hour}}
		})
		olivia := code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}
		f.codeStore.AutoMerges[codetest.BranchID(f.website.ID, "feature")] = code.AutoMerge{Holder: olivia, Method: code.MethodMerge, Since: now,
			Version: 7, Queue: &code.QueuePlace{Position: 1, Candidate: &code.QueuedCandidate{Number: 3, Branch: "cobranch/queue/3", Commit: shaOf("c3"),
				Base: shaOf("b"), Since: now}}}
		f.codeStore.Versions = 7
		f.codeStore.Queues = map[uuid.UUID]*code.MergeQueue{f.website.ID: {
			Branches: []code.QueuedBranch{{Branch: "feature", Head: shaOf("f"), Holder: olivia, QueuedAt: now, Position: 1}},
			Candidate: &code.QueueCandidate{Number: 3, Branch: "cobranch/queue/3", Queued: "feature", Head: shaOf("f"), Commit: shaOf("c3"), Base: shaOf("b"),
				Since: now, TimeoutAt: now.Add(time.Hour), Annotations: []code.Annotation{{Name: "ci/build", Status: code.AnnotationInProgress}}},
		}}
		return viewer(f)
	}
}

func TestGetMergeQueueAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "the queue and its candidate", viewer: queued(olivia), method: "GET", path: fixed(mergeQueuePath), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[MergeQueue](t, body)
				if len(got.Branches) != 1 || got.Branches[0].Name != "feature" || got.Branches[0].Position != 1 || got.Branches[0].Holder.Id != f.olivia.User.ID {
					t.Errorf("branches = %s, want feature first, held by Olivia", body)
				}
				c := got.Candidate
				if c == nil || c.Number != 3 || c.Branch != "cobranch/queue/3" || c.Queued != "feature" || !c.TimeoutAt.Equal(now.Add(time.Hour)) ||
					len(c.Annotations) != 1 || c.Annotations[0].Name != "ci/build" {
					t.Errorf("candidate = %s, want #3 of feature with ci/build on it", body)
				}
			}},
		{name: "a queue main doesn't require", viewer: olivia, method: "GET", path: fixed(mergeQueuePath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if string(body) != "{\"branches\":[]}\n" {
					t.Errorf("queue = %s, want it empty", body)
				}
			}},
		{name: "a token with repo.read alone reads it", viewer: queued(oliviaToken("repo.read")), method: "GET", path: fixed(mergeQueuePath), wantStatus: 200},
		{name: "a Member who doesn't read it finds no repository", viewer: queued(maxim), method: "GET", path: fixed(mergeQueuePath), wantStatus: 404,
			wantCode: "repository.not_found"},
		{name: "a branch shows its place", viewer: queued(olivia), method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/feature"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[Branch](t, body)
				if q := got.AutoMerge.Queue; q == nil || q.Position != 1 || q.Candidate == nil || q.Candidate.Number != 3 || q.Candidate.Branch != "cobranch/queue/3" {
					t.Errorf("feature = %s, want it first with candidate #3", body)
				}
			}},
		{name: "main shows the queue it requires", viewer: queued(olivia), method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/main"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if r := decode[Branch](t, body).Requirements; r == nil || r.MergeQueue == nil || r.MergeQueue.TimeoutSeconds != 3600 {
					t.Errorf("main = %s, want it to require the merge queue, with a timeout of an hour", body)
				}
			}},
		{name: "a branch the queue ejected", viewer: func(f *orgFixture) *auth.Authentication {
			f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
				b.AutoMergeEnded = &code.AutoMergeEnded{Reason: code.AutoMergeEjected, At: now, Message: "ci/build failed on candidate #3",
					Candidate: &code.EndedCandidate{Number: 3, Commit: shaOf("c3")}, Annotation: "ci/build"}
			})
			return &f.olivia
		}, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/feature"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				e := decode[Branch](t, body).AutoMergeEnded
				if e == nil || e.Reason != AutoMergeEndedReasonEjected || e.Candidate == nil || e.Candidate.Number != 3 || e.Annotation == nil || *e.Annotation != "ci/build" {
					t.Errorf("feature = %s, want it ejected for ci/build on candidate #3", body)
				}
			}},
	})
}

func TestMergeQueueRefusalsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a merge while main requires the queue", viewer: queued(olivia), method: "POST", path: fixed("/v1/orgs/acme/repos/website/branches/feature/merge"),
			wantStatus: 409, wantCode: code.MergeQueueRequired},
		{name: "skipping the queue without repo.bypass", viewer: queued(oliviaToken("repo.read", "repo.merge")), method: "POST",
			path: fixed("/v1/orgs/acme/repos/website/branches/feature/merge"), body: `{"skipQueue":true}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a fast-forward auto-merge while main requires the queue", viewer: queued(olivia), method: "PUT", path: autoMergePath("feature"),
			header: http.Header{"If-Match": {`"7"`}}, body: `{"method":"fast_forward"}`, wantStatus: 400, wantCode: "method.invalid"},
	})
}
