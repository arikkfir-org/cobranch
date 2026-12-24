package rest

import (
	"bytes"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// withRuns adds three runs of ci/build to website before the viewer's setup: #1 at b, succeeded; #2 at c, waiting for
// a member; #3 at c, queued.
func withRuns(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		job := code.Principal{ID: uuid.New(), DisplayName: "ci/build"}
		def := jobs.Job{Name: "ci/build", Script: "make test", Permissions: jobs.DefaultPermissions,
			Artifacts: []jobs.Artifact{{Name: "report", Source: "/report", Size: 3 << 30, SaveOnFailures: true}},
			Takes:     []jobs.TakenArtifact{{Name: "image", Job: "ci/image", Target: "/in", Required: true}},
			Cloud:     &jobs.Cloud{Google: &jobs.GoogleCloud{Provider: "projects/1/locations/global/workloadIdentityPools/pool/providers/cobranch"}}}
		at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.FixedZone("IST", 2*3600))
		for _, r := range []code.Run{
			{SHA: shaOf("b"), State: jobs.StateSucceeded},
			{SHA: shaOf("c"), State: jobs.StateWaiting, Reason: "waits for a member to start it",
				CausedBy: &code.Actor{ID: uuid.New(), DisplayName: "ci/test", Kind: "job"}},
			{SHA: shaOf("c"), State: jobs.StateQueued, Reason: jobs.CouldNotPrepareNamespace,
				StartProblem: &jobs.StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: time.Date(2026, 11, 1, 6, 50, 0, 0, time.UTC), AttemptCount: 7,
					RetryAt: time.Date(2026, 11, 1, 7, 16, 0, 0, time.UTC), Stalled: true}},
		} {
			r.Job, r.Ref, r.Definition, r.QueuedAt = job, "refs/heads/main", def, at
			r.Trigger = jobs.Event{Kind: jobs.EventPush, SHA: r.SHA, Ref: r.Ref}
			f.codeStore.AddRun(f.website.ID, r)
		}
		if viewer == nil {
			return nil
		}
		return viewer(f)
	}
}

// withAgentRun adds, after withRuns' runs, #4 of ai/check, which names agent checker, at c, running as task 12.
func withAgentRun(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withRuns(func(f *orgFixture) *auth.Authentication {
		def := jobs.Job{Name: "ai/check", Permissions: jobs.DefaultPermissions, Agent: &jobs.Agent{Name: "checker", Instructions: "Check the links."}}
		f.codeStore.AddRun(f.website.ID, code.Run{SHA: shaOf("c"), Ref: "refs/heads/main", Definition: def, State: jobs.StateRunning, TaskNumber: 12,
			Job: code.Principal{ID: uuid.New(), DisplayName: def.Name}, Trigger: jobs.Event{Kind: jobs.EventPush, SHA: shaOf("c"), Ref: "refs/heads/main"},
			QueuedAt: time.Now()})
		return viewer(f)
	})
}

// withWebhookRun adds, after withRuns' runs, #4 of notify, a webhook's run in queue notify that a principal's push
// caused.
func withWebhookRun(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withRuns(func(f *orgFixture) *auth.Authentication {
		def := jobs.Job{Name: "notify", Permissions: jobs.DefaultPermissions,
			Webhook: &jobs.Webhook{URL: "https://hooks.example.com/notify", SigningSecretID: webhookSecretID}, Queue: "notify"}
		f.codeStore.AddRun(f.website.ID, code.Run{SHA: shaOf("c"), Ref: "refs/heads/main", Definition: def, State: jobs.StateQueued,
			Job: code.Principal{ID: uuid.New(), DisplayName: def.Name}, QueuedAt: time.Now(),
			Trigger: jobs.Event{Kind: jobs.EventPush, SHA: shaOf("c"), Ref: "refs/heads/main", ActorID: webhookActorID}})
		return viewer(f)
	})
}

var webhookSecretID, webhookActorID = uuid.New(), uuid.New()

const runsPath = "/v1/orgs/acme/repos/website/runs"

// checkCantStart checks that r is withRuns' queued run, with the failed start it keeps.
func checkCantStart(t *testing.T, r Run) {
	t.Helper()
	want := StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: time.Date(2026, 11, 1, 6, 50, 0, 0, time.UTC), AttemptCount: 7,
		RetryAt: time.Date(2026, 11, 1, 7, 16, 0, 0, time.UTC), Stalled: true}
	if p := r.StartProblem; p == nil || *p != want || r.State != RunStateQueued {
		t.Errorf("the run that can't start = %+v with %+v, want it queued with %+v", r, p, want)
	}
}

func TestListRunsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a Reader lists them, newest first", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Runs []Run }](t, body)
				if len(got.Runs) != 3 || got.Runs[0].Number != 3 || got.Runs[2].Number != 1 {
					t.Fatalf("runs = %s", body)
				}
				r := got.Runs[1]
				if r.State != RunStateWaiting || r.Reason != "waits for a member to start it" || r.Job.DisplayName != "ci/build" ||
					r.Definition.Kind != "script" || r.Definition.Script == nil || *r.Definition.Script != "make test" || r.Definition.Queue != nil ||
					r.Trigger.Kind != "push" || r.Trigger.Ref != "refs/heads/main" ||
					r.QueuedAt.Location() != time.UTC || r.Version != 1 || r.StartProblem != nil {
					t.Errorf("run = %+v", r)
				}
				checkCantStart(t, got.Runs[0])
			}},
		{name: "at a commit", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?sha=" + shaOf("b")), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Runs []Run }](t, body); len(got.Runs) != 1 || got.Runs[0].Number != 1 {
					t.Errorf("runs = %s", body)
				}
			}},
		{name: "a page links the next", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?limit=2"), wantStatus: 200,
			wantHeader: http.Header{"Link": {`<?cursor=2&limit=2>; rel="next"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Runs []Run }](t, body); len(got.Runs) != 2 || got.Runs[1].Number != 2 {
					t.Errorf("runs = %s", body)
				}
			}},
		{name: "the next page", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?limit=2&cursor=2"), wantStatus: 200,
			wantHeader: http.Header{"Link": {""}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Runs []Run }](t, body); len(got.Runs) != 1 || got.Runs[0].Number != 1 {
					t.Errorf("runs = %s", body)
				}
			}},
		{name: "in either of two states, counted", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?state=waiting&state=queued"),
			wantStatus: 200, check: listed([]int64{3, 2}, 2)},
		{name: "a job's on a branch", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?job=ci%2Fbuild&branch=main"),
			wantStatus: 200, check: listed([]int64{3, 2, 1}, 3)},
		{name: "on a branch that has none", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?branch=feature"),
			wantStatus: 200, check: listed(nil, 0)},
		{name: "a query its job's name holds, ignoring case", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?q=BUILD"),
			wantStatus: 200, check: listed([]int64{3, 2, 1}, 3)},
		{name: "a query its commit starts with", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?q=" + shaOf("b")[:7]),
			wantStatus: 200, check: listed([]int64{1}, 1)},
		{name: "a filtered page links the next with its filters, which counts none", viewer: withRuns(maxReading), method: http.MethodGet,
			path: fixed(runsPath + "?state=waiting&state=queued&q=ci&limit=1"), wantStatus: 200,
			wantHeader: http.Header{"Link": {`<?cursor=3&limit=1&q=ci&state=waiting&state=queued>; rel="next"`}}, check: listed([]int64{3}, 2)},
		{name: "the next filtered page", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?cursor=3&limit=1&q=ci&state=waiting&state=queued"),
			wantStatus: 200, check: listed([]int64{2}, -1)},
		{name: "a state no run is in", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?state=done"), wantStatus: 400},
		{name: "a query over two lines", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?q=a%0Ab"), wantStatus: 400, wantCode: "q.invalid"},
		{name: "a cursor of nothing", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?cursor=next"), wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "a commit that isn't one", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?sha=main"), wantStatus: 400},
		{name: "too many a page", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "?limit=101"), wantStatus: 400},
		{name: "someone who can't read it", viewer: withRuns(nia), method: http.MethodGet, path: fixed(runsPath), wantStatus: 404},
		{name: "anonymous, who visits a private repository", viewer: withRuns(nil), method: http.MethodGet, path: fixed(runsPath), wantStatus: 404, wantCode: "repository.not_found"},
	})
}

// listed checks that a page lists the runs numbered want, in order, and counts total, or none for -1.
func listed(want []int64, total int) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		got := decode[struct {
			Runs  []Run
			Total *int
		}](t, body)
		var numbers []int64
		for _, r := range got.Runs {
			numbers = append(numbers, r.Number)
		}
		if !slices.Equal(numbers, want) || (total < 0) != (got.Total == nil) || (got.Total != nil && *got.Total != total) {
			t.Errorf("runs = %s, want %v of %d", body, want, total)
		}
	}
}

// containsAll reports whether body holds each of parts.
func containsAll(body []byte, parts ...string) bool {
	return !slices.ContainsFunc(parts, func(part string) bool { return !bytes.Contains(body, []byte(part)) })
}

func TestRunAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "an agent's run, with its task", viewer: withAgentRun(maxReading), method: http.MethodGet, path: fixed(runsPath + "/4"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				r := decode[Run](t, body)
				if r.TaskNumber == nil || *r.TaskNumber != 12 || r.Definition.Kind != "agent" || r.Definition.Agent == nil || r.Definition.Agent.Name != "checker" ||
					r.Definition.Agent.Instructions == nil || *r.Definition.Agent.Instructions != "Check the links." {
					t.Errorf("run = %s, want ai/check's, task 12", body)
				}
			}},
		{name: "a webhook's run, with its signing secret, its queue and who caused it", viewer: withWebhookRun(maxReading), method: http.MethodGet,
			path: fixed(runsPath + "/4"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				r := decode[Run](t, body)
				if w := r.Definition.Webhook; r.Definition.Kind != "webhook" || w == nil || w.Url != "https://hooks.example.com/notify" ||
					w.SigningSecretID != webhookSecretID || r.Definition.Queue == nil || *r.Definition.Queue != "notify" ||
					r.Trigger.ActorID == nil || *r.Trigger.ActorID != webhookActorID || r.Definition.Cloud != nil {
					t.Errorf("run = %s, want notify's webhook, signed with %s, in queue notify, caused by %s, and no cloud", body, webhookSecretID, webhookActorID)
				}
			}},
		{name: "a script's run names no task", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				r := decode[Run](t, body)
				if r.TaskNumber != nil || r.Definition.Agent != nil {
					t.Errorf("run = %s, want no task and no agent", body)
				}
				if !containsAll(body, `"artifacts":[{"name":"report","required":false,"saveOnFailures":true,"sizeBytes":3221225472,"source":"/report"}]`,
					`"takes":[{"job":"ci/image","name":"image","required":true,"target":"/in"}]`,
					`"cloud":{"google":{"provider":"projects/1/locations/global/workloadIdentityPools/pool/providers/cobranch"}}`) {
					t.Errorf("run = %s, want the artifact its job keeps, the one it takes and its cloud", body)
				}
			}},
		{name: "one by number", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "/2"), wantStatus: 200,
			wantHeader: http.Header{"Etag": {`"1"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if r := decode[Run](t, body); r.Number != 2 || r.State != RunStateWaiting || r.CausedBy == nil || r.CausedBy.Kind != "job" {
					t.Errorf("run = %s, want #2, waiting, caused by a job", body)
				}
			}},
		{name: "one the caller holds", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "/2"),
			header: http.Header{"If-None-Match": {`"1"`}}, wantStatus: 304, wantHeader: http.Header{"Etag": {`"1"`}}},
		{name: "one the caller holds an older version of", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "/2"),
			header: http.Header{"If-None-Match": {`"0"`}}, wantStatus: 200, wantHeader: http.Header{"Etag": {`"1"`}}},
		{name: "one that isn't there", viewer: withRuns(maxReading), method: http.MethodGet, path: fixed(runsPath + "/9"), wantStatus: 404},
		{name: "a Developer cancels one", viewer: withRuns(maxDeveloping), method: http.MethodPost, path: fixed(runsPath + "/3/cancel"), wantStatus: 200,
			wantHeader: http.Header{"Etag": {`"2"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if r := decode[Run](t, body); r.State != RunStateCancelled || r.Reason != "cancelled by Max" || r.EndedAt == nil {
					t.Errorf("run = %s", body)
				}
			}},
		{name: "one that has ended", viewer: withRuns(maxDeveloping), method: http.MethodPost, path: fixed(runsPath + "/1/cancel"), wantStatus: 409, wantCode: "run.ended"},
		{name: "a Reader may not cancel", viewer: withRuns(maxReading), method: http.MethodPost, path: fixed(runsPath + "/3/cancel"), wantStatus: 403},
		{name: "a Developer starts a waiting one", viewer: withRuns(maxDeveloping), method: http.MethodPost, path: fixed(runsPath + "/2/start"), wantStatus: 202,
			wantHeader: http.Header{"Location": {runsPath + "/2"}, "Etag": {`"2"`}}, check: func(t *testing.T, f *orgFixture, body []byte) {
				if r := decode[Run](t, body); r.State != RunStateQueued || r.StartedBy == nil || r.StartedBy.Id != f.max.User.ID || r.StartedBy.DisplayName != "Max" {
					t.Errorf("run = %s", body)
				}
			}},
		{name: "one that doesn't wait", viewer: withRuns(maxDeveloping), method: http.MethodPost, path: fixed(runsPath + "/3/start"), wantStatus: 409, wantCode: "run.not_waiting"},
		{name: "a Reader may not start", viewer: withRuns(maxReading), method: http.MethodPost, path: fixed(runsPath + "/2/start"), wantStatus: 403},
		{name: "starting one that isn't there", viewer: withRuns(maxDeveloping), method: http.MethodPost, path: fixed(runsPath + "/9/start"), wantStatus: 404},
	})
}

// withJobs gives website a main at c whose /cobranch.yaml declares deploy, which members start by hand or by event
// deploy/requested, and ci/build, on pushes, before the viewer's setup, with withRuns' runs.
func withJobs(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withRuns(func(f *orgFixture) *auth.Authentication {
		f.codeStore.BranchList[f.website.ID] = append(f.codeStore.BranchList[f.website.ID], code.Branch{Name: "main", Head: shaOf("c")})
		f.codeStore.Defined[f.website.ID] = map[string][]jobs.Job{"main": {
			{Name: "deploy", Script: "make deploy", On: jobs.Triggers{Manual: &jobs.ManualTrigger{}, Event: &jobs.EventTrigger{Names: []string{"deploy/requested"}}}},
			{Name: "ci/build", Script: "make test", On: jobs.Triggers{Push: &jobs.PushTrigger{}}},
		}}
		return viewer(f)
	})
}

func TestRunTriggersAPI(t *testing.T) {
	t.Parallel()
	const repoPath = "/v1/orgs/acme/repos/website"
	runOrgCases(t, []orgCase{
		{name: "a Developer re-runs an ended run", viewer: withRuns(maxDeveloping), method: http.MethodPost, path: fixed(runsPath + "/1/rerun"),
			wantStatus: 201, wantHeader: http.Header{"Location": {runsPath + "/4"}, "Etag": {`"1"`}}, check: func(t *testing.T, f *orgFixture, body []byte) {
				r := decode[Run](t, body)
				if r.Number != 4 || r.Attempt != 2 || r.RerunOf == nil || *r.RerunOf != 1 || r.State != RunStateQueued || r.StartedBy == nil || r.StartedBy.Id != f.max.User.ID {
					t.Errorf("run = %s", body)
				}
			}},
		{name: "re-running one that hasn't ended", viewer: withRuns(maxDeveloping), method: http.MethodPost, path: fixed(runsPath + "/3/rerun"),
			wantStatus: 409, wantCode: "run.active"},
		{name: "a Reader may not re-run", viewer: withRuns(maxReading), method: http.MethodPost, path: fixed(runsPath + "/1/rerun"), wantStatus: 403},
		{name: "a Developer starts a manual job", viewer: withJobs(maxDeveloping), method: http.MethodPost, path: fixed(repoPath + "/branches/main/jobs/deploy/runs"),
			wantStatus: 201, wantHeader: http.Header{"Location": {runsPath + "/4"}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				r := decode[Run](t, body)
				if r.Trigger.Kind != RunTriggerKindManual || r.Trigger.Name == nil || *r.Trigger.Name != "deploy" || r.Sha != shaOf("c") || r.Attempt != 1 {
					t.Errorf("run = %s", body)
				}
			}},
		{name: "a job with a slash in its name", viewer: withJobs(maxDeveloping), method: http.MethodPost, path: fixed(repoPath + "/branches/main/jobs/ci%2Fbuild/runs"),
			wantStatus: 409, wantCode: "job.not_manual"},
		{name: "a job nobody declares", viewer: withJobs(maxDeveloping), method: http.MethodPost, path: fixed(repoPath + "/branches/main/jobs/nope/runs"), wantStatus: 404},
		{name: "a Reader may not start a job", viewer: withJobs(maxReading), method: http.MethodPost, path: fixed(repoPath + "/branches/main/jobs/deploy/runs"), wantStatus: 403},
		{name: "a Developer posts an event", viewer: withJobs(maxDeveloping), method: http.MethodPost, path: fixed(repoPath + "/events"),
			body: `{"name":"deploy/requested","data":{"env":"production"}}`, wantStatus: 202,
			wantHeader: http.Header{"Location": {runsPath + "?sha=" + shaOf("c")}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				e := decode[PostedEvent](t, body)
				if len(e.Runs) != 1 || e.Runs[0].Definition.Name != "deploy" || e.Runs[0].Trigger.Data == nil {
					t.Errorf("event = %s", body)
				}
			}},
		{name: "an event no job follows", viewer: withJobs(maxDeveloping), method: http.MethodPost, path: fixed(repoPath + "/events"),
			body: `{"name":"other"}`, wantStatus: 202, wantHeader: http.Header{"Location": {runsPath}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if e := decode[PostedEvent](t, body); len(e.Runs) != 0 {
					t.Errorf("event = %s", body)
				}
			}},
		{name: "an event on a branch that isn't there", viewer: withJobs(maxDeveloping), method: http.MethodPost, path: fixed(repoPath + "/events"),
			body: `{"name":"deploy/requested","branch":"gone"}`, wantStatus: 400, wantCode: "branch.unknown"},
		{name: "an event's name", viewer: withJobs(maxDeveloping), method: http.MethodPost, path: fixed(repoPath + "/events"),
			body: `{"name":"Deploy!"}`, wantStatus: 400, wantCode: "name.invalid"},
		{name: "too much data", viewer: withJobs(maxDeveloping), method: http.MethodPost, path: fixed(repoPath + "/events"),
			body: `{"name":"deploy/requested","data":"` + strings.Repeat("x", 64<<10) + `"}`, wantStatus: 400, wantCode: "data.invalid"},
		{name: "a Reader may not post", viewer: withJobs(maxReading), method: http.MethodPost, path: fixed(repoPath + "/events"),
			body: `{"name":"deploy/requested"}`, wantStatus: 403},
	})
}
