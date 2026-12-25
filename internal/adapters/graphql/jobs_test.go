package graphql

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/jobs"
)

// withRuns adds three runs to website before next's setup: #1 of ci/build at b, succeeded; #2 of ci/build at c,
// waiting for a member; #3 of deploy, a pod in queue deploy, at c, queued.
func withRuns(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		build := jobs.Job{Name: "ci/build", Script: "make test", Permissions: jobs.DefaultPermissions,
			On: jobs.Triggers{Push: &jobs.PushTrigger{Branches: []string{"main"}}}, Timeout: jobs.Duration(30 * time.Minute),
			Artifacts: []jobs.Artifact{{Name: "dist", Source: "/app/dist", Required: true}, {Name: "report", Source: "/report", Size: 3 << 30, SaveOnFailures: true}},
			Takes:     []jobs.TakenArtifact{{Name: "image", Job: "ci/image", Target: "/in", Required: true}},
			Cloud:     &jobs.Cloud{Google: &jobs.GoogleCloud{Provider: "projects/1/locations/global/workloadIdentityPools/pool/providers/cobranch"}}}
		deploy := jobs.Job{Name: "deploy", Pod: json.RawMessage(`{"containers":[{"name":"main","image":"alpine"}]}`),
			Permissions: jobs.DefaultPermissions, Secrets: map[string]uuid.UUID{"TOKEN": uuid.MustParse("6f1d5c1e-8a8b-4f6e-9a57-1d6e0b9c2f10")}, Queue: "deploy"}
		actor := f.max.User.ID
		for _, r := range []code.Run{
			{SHA: shaOf("b"), Definition: build, State: jobs.StateSucceeded},
			{SHA: shaOf("c"), Definition: build, State: jobs.StateWaiting, Reason: "waits for a member to start it"},
			{SHA: shaOf("c"), Definition: deploy, State: jobs.StateQueued, Reason: jobs.CouldNotPrepareNamespace,
				StartProblem: &jobs.StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: time.Date(2026, 11, 1, 6, 50, 0, 0, time.UTC), AttemptCount: 7,
					RetryAt: time.Date(2026, 11, 1, 7, 16, 0, 0, time.UTC), Stalled: true}},
		} {
			r.Job, r.Ref = code.Principal{ID: uuid.New(), DisplayName: r.Definition.Name}, "refs/heads/main"
			r.QueuedAt = time.Date(2026, 11, 1, 9, 0, 0, 0, time.FixedZone("IST", 2*3600))
			r.Trigger = jobs.Event{Kind: jobs.EventPush, SHA: r.SHA, Ref: r.Ref, ActorID: actor}
			r.CausedBy = &code.Actor{ID: actor, DisplayName: "Max", Kind: "user"}
			f.codeStore.AddRun(f.website.ID, r)
		}
		return next(f)
	}
}

// withIDTokens has run #3 issued two ID tokens, for sts.example and iam.example, before next's setup.
func withIDTokens(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		r := &f.codeStore.RunList[f.website.ID][2]
		r.IDTokensIssued = 2
		f.codeStore.IDTokens = map[uuid.UUID][]codetest.IssuedIDToken{r.ID: {{Audience: "sts.example"}, {Audience: "iam.example"}}}
		return next(f)
	}
}

// withAgentRun adds a run of ai/check, which names agent checker, to website before next's setup: #1 at b, running as
// task 12.
func withAgentRun(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		def := jobs.Job{Name: "ai/check", Permissions: jobs.DefaultPermissions, On: jobs.Triggers{Push: &jobs.PushTrigger{}},
			Agent: &jobs.Agent{Name: "checker", Instructions: "Check the links."}}
		f.codeStore.AddRun(f.website.ID, code.Run{SHA: shaOf("b"), Ref: "refs/heads/main", Definition: def, State: jobs.StateRunning, TaskNumber: 12,
			Job: code.Principal{ID: uuid.New(), DisplayName: def.Name}, Trigger: jobs.Event{Kind: jobs.EventPush, SHA: shaOf("b"), Ref: "refs/heads/main"}})
		return next(f)
	}
}

func TestAgentRunQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "an agent's run names its task and its agent", viewer: withAgentRun(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 1) { taskNumber definition { kind agent agentInstructions script webhookURL } logs { container } steps { name } }`),
			want: []string{`"taskNumber":12`, `"definition":{"kind":"agent","agent":"checker","agentInstructions":"Check the links.","script":null,"webhookURL":null}`,
				`"logs":[]`, `"steps":[]`}},
		{name: "a script's run names no task", viewer: withRuns(maxHolding(auth.RoleReader)), document: repo(`run(number: 1) { taskNumber definition { agent } }`),
			want: []string{`"taskNumber":null`, `"definition":{"agent":null}`}},
	})
}

// TestRunStartProblemQuery reads the failed start a queued run keeps, and none of a run that keeps none.
func TestRunStartProblemQuery(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "one that can't start, and one that can", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 3) { state reason startProblem { reason since attemptCount retryAt stalled } } waits: run(number: 2) { startProblem { reason } }`),
			want: []string{`"run":{"state":"QUEUED","reason":"Cobranch couldn't prepare this organization's job namespace","startProblem":{` +
				`"reason":"Cobranch couldn't prepare this organization's job namespace","since":"2026-11-01T06:50:00Z","attemptCount":7,` +
				`"retryAt":"2026-11-01T07:16:00Z","stalled":true}}`, `"waits":{"startProblem":null}`}},
	})
}

// did is how a job or a target did: it succeeded this many times over 7, 30 and 90 days and failed twice over each,
// its successes waiting 40 seconds and running 250.
func did(successCounts ...int) []code.Performance {
	spans := make([]code.Performance, len(successCounts))
	for i, n := range successCounts {
		spans[i] = code.Performance{Days: code.PerformanceDays[i], SuccessCount: n, FailureCount: 2, Wait: 40 * time.Second, Run: 250 * time.Second}
	}
	return spans
}

// TestRunPerformanceQuery reads what a queued run is estimated from and how its job did, and no estimate of a run
// that ended.
func TestRunPerformanceQuery(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	deployDid := func(f *orgFixture) *auth.Authentication {
		f.codeStore.Performance = map[uuid.UUID][]code.Performance{f.codeStore.RunList[f.website.ID][2].Job.ID: did(1, 6, 40)}
		return maxHolding(auth.RoleReader)(f)
	}
	runOrgCases(t, []orgCase{
		{name: "a queued one, and one that ended", viewer: withRuns(deployDid),
			document: repo(`run(number: 3) { estimate { days successCount failureCount waitSeconds runSeconds } performance { days successCount } } ` +
				`ended: run(number: 1) { estimate { days } performance { days successCount failureCount waitSeconds runSeconds } }`),
			want: []string{`"run":{"estimate":{"days":30,"successCount":6,"failureCount":2,"waitSeconds":40,"runSeconds":250},` +
				`"performance":[{"days":7,"successCount":1},{"days":30,"successCount":6},{"days":90,"successCount":40}]}`,
				`"ended":{"estimate":null,"performance":[{"days":7,"successCount":0,"failureCount":0,"waitSeconds":null,"runSeconds":null},`}},
		{name: "a list of them: the queued one's estimate, and not how their jobs did", viewer: withRuns(deployDid),
			document: repo(`runs { runs { number estimate { days } performance { days } } }`),
			want:     []string{`{"number":3,"estimate":{"days":30},"performance":null}`, `{"number":1,"estimate":null,"performance":null}`}},
	})
}

func TestRunQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "a Reader lists them, newest first", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`runs { runs { number state job { displayName } } nextCursor }`),
			want: []string{`"runs":[{"number":3,"state":"QUEUED","job":{"displayName":"deploy"}},{"number":2,"state":"WAITING","job":{"displayName":"ci/build"}},` +
				`{"number":1,"state":"SUCCEEDED","job":{"displayName":"ci/build"}}],"nextCursor":null`}},
		{name: "a page and the next", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`first: runs(first: 2) { runs { number } nextCursor } next: runs(first: 2, after: "2") { runs { number } nextCursor }`),
			want:     []string{`"first":{"runs":[{"number":3},{"number":2}],"nextCursor":"2"}`, `"next":{"runs":[{"number":1}],"nextCursor":null}`}},
		{name: "at a commit", viewer: withRuns(maxHolding(auth.RoleReader)), document: repo(`runs(sha: "` + shaOf("b") + `") { runs { number } }`),
			want: []string{`"runs":[{"number":1}]`}},
		{name: "by job, branch and state, counted, with who caused them", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`runs(job: "ci/build", branch: "main", states: [WAITING, QUEUED]) { total runs { number causedBy { displayName kind } } }`),
			want:     []string{`"runs":{"total":1,"runs":[{"number":2,"causedBy":{"displayName":"Max","kind":"user"}}]}`}},
		{name: "a query a job's name holds, ignoring case", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`runs(query: "DEP") { total runs { number } }`), want: []string{`"runs":{"total":1,"runs":[{"number":3}]}`}},
		{name: "a query's later page, uncounted", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`runs(query: "ci", first: 1, after: "2") { total runs { number } nextCursor }`),
			want:     []string{`"runs":{"total":null,"runs":[{"number":1}],"nextCursor":null}`}},
		{name: "a branch nothing ran on", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`runs(branch: "feature") { total runs { number } }`), want: []string{`"runs":{"total":0,"runs":[]}`}},
		{name: "a branch over two lines", viewer: withRuns(maxHolding(auth.RoleReader)), document: repo(`runs(branch: "a\\nb") { total }`),
			wantCode: badUserInput, wantReason: "branch.invalid"},
		{name: "a script's definition and trigger", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 2) { reason queuedAt trigger { kind ref name state } definition { name kind on script pod timeout permissions checkout queue } }`),
			want: []string{`"reason":"waits for a member to start it","queuedAt":"2026-11-01T07:00:00Z"`,
				`"trigger":{"kind":"push","ref":"refs/heads/main","name":"","state":""}`,
				`"definition":{"name":"ci/build","kind":"script","on":{"push":{"branches":["main"]}},"script":"make test","pod":null,"timeout":"30m0s","permissions":["annotations.write","repo.read"],"checkout":false,"queue":null}`}},
		{name: "a pod's", viewer: withRuns(maxHolding(auth.RoleReader)), document: repo(`run(number: 3) { definition { kind pod secrets script queue artifacts { name } } }`),
			want: []string{`"definition":{"kind":"pod","pod":{"containers":[{"image":"alpine","name":"main"}]},"secrets":{"TOKEN":"6f1d5c1e-8a8b-4f6e-9a57-1d6e0b9c2f10"},"script":null,"queue":"deploy","artifacts":[]}`}},
		{name: "the artifacts a job keeps", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 2) { definition { artifacts { name source sizeBytes saveOnFailures required } } }`),
			want: []string{`"artifacts":[{"name":"dist","source":"/app/dist","sizeBytes":null,"saveOnFailures":false,"required":true},` +
				`{"name":"report","source":"/report","sizeBytes":3221225472,"saveOnFailures":true,"required":false}]`}},
		{name: "the artifacts a job takes", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 2) { definition { takes { name job target required } } } other: run(number: 3) { definition { takes { name } } }`),
			want:     []string{`"takes":[{"name":"image","job":"ci/image","target":"/in","required":true}]`, `"other":{"definition":{"takes":[]}}`}},
		{name: "the cloud a job signs in to", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 2) { definition { cloud { google { provider serviceAccount } } } } other: run(number: 3) { definition { cloud { google { provider } } } }`),
			want: []string{`"cloud":{"google":{"provider":"projects/1/locations/global/workloadIdentityPools/pool/providers/cobranch","serviceAccount":null}}`,
				`"other":{"definition":{"cloud":null}}`}},
		{name: "the ID tokens one was issued, and for whom", viewer: withRuns(withIDTokens(maxHolding(auth.RoleReader))),
			document: repo(`run(number: 3) { idTokensIssued idTokenAudiences } runs(first: 1) { runs { idTokensIssued idTokenAudiences } }`),
			want: []string{`"run":{"idTokensIssued":2,"idTokenAudiences":["iam.example","sts.example"]}`,
				`"runs":{"runs":[{"idTokensIssued":2,"idTokenAudiences":null}]}`}},
		{name: "one issued none", viewer: withRuns(maxHolding(auth.RoleReader)), document: repo(`run(number: 1) { idTokensIssued idTokenAudiences }`),
			want: []string{`"run":{"idTokensIssued":0,"idTokenAudiences":null}`}},
		{name: "one that isn't there", viewer: withRuns(maxHolding(auth.RoleReader)), document: repo(`run(number: 9) { number }`), want: []string{`"run":null`}},
		{name: "a cursor of nothing", viewer: withRuns(maxHolding(auth.RoleReader)), document: repo(`runs(after: "next") { nextCursor }`),
			wantCode: badUserInput, wantReason: "cursor.invalid"},
		{name: "too many a page", viewer: withRuns(maxHolding(auth.RoleReader)), document: repo(`runs(first: 101) { nextCursor }`),
			wantCode: badUserInput, wantReason: "limit.invalid"},
		{name: "too few a page", viewer: withRuns(maxHolding(auth.RoleReader)), document: repo(`runs(first: 0) { nextCursor }`),
			wantCode: badUserInput, wantReason: "limit.invalid"},
	})
}

func TestRunMutations(t *testing.T) {
	change := func(mutation string, number string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { ` + mutation + `(repositoryID: "` + f.website.ID.String() + `", number: ` + number + `) { number state reason startedBy { displayName } version } }`
		}
	}
	runOrgCases(t, []orgCase{
		{name: "a Developer cancels one", viewer: withRuns(maxHolding(auth.RoleDeveloper)), document: change("cancelRun", "3"),
			want: []string{`"cancelRun":{"number":3,"state":"CANCELLED","reason":"cancelled by Max","startedBy":null,"version":2}`}},
		{name: "one that has ended", viewer: withRuns(maxHolding(auth.RoleDeveloper)), document: change("cancelRun", "1"), wantCode: conflict, wantReason: "run.ended"},
		{name: "a Reader may not cancel", viewer: withRuns(maxHolding(auth.RoleReader)), document: change("cancelRun", "3"), wantCode: forbidden},
		{name: "a Developer starts a waiting one", viewer: withRuns(maxHolding(auth.RoleDeveloper)), document: change("startRun", "2"),
			want: []string{`"startRun":{"number":2,"state":"QUEUED","reason":"","startedBy":{"displayName":"Max"},"version":2}`}},
		{name: "one that doesn't wait", viewer: withRuns(maxHolding(auth.RoleDeveloper)), document: change("startRun", "3"), wantCode: conflict, wantReason: "run.not_waiting"},
		{name: "a Reader may not start", viewer: withRuns(maxHolding(auth.RoleReader)), document: change("startRun", "2"), wantCode: forbidden},
		{name: "one that isn't there", viewer: withRuns(maxHolding(auth.RoleDeveloper)), document: change("startRun", "9"), wantCode: notFound, wantReason: "run.not_found"},
		{name: "a Member who doesn't read it finds nothing", viewer: withRuns(maxim), document: change("cancelRun", "3"), wantCode: notFound, wantReason: "run.not_found"},
	})
}

// withJobs gives website a main at c whose /cobranch.yaml declares release, which members start by hand or by event
// release/requested, and ci/build, on pushes, before next's setup, with withRuns' runs.
func withJobs(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withRuns(func(f *orgFixture) *auth.Authentication {
		f.codeStore.BranchList[f.website.ID] = append(f.codeStore.BranchList[f.website.ID], code.Branch{Name: "main", Head: shaOf("c")})
		f.codeStore.Defined[f.website.ID] = map[string][]jobs.Job{"main": {
			{Name: "release", Script: "make release", On: jobs.Triggers{Manual: &jobs.ManualTrigger{}, Event: &jobs.EventTrigger{Names: []string{"release/requested"}}}},
			{Name: "ci/build", Script: "make test", On: jobs.Triggers{Push: &jobs.PushTrigger{}}},
		}}
		return next(f)
	})
}

func TestRunTriggerMutations(t *testing.T) {
	on := func(document string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return strings.ReplaceAll(document, "REPO", f.website.ID.String())
		}
	}
	runOrgCases(t, []orgCase{
		{name: "a Developer re-runs an ended run", viewer: withRuns(maxHolding(auth.RoleDeveloper)),
			document: on(`mutation { rerunRun(repositoryID: "REPO", number: 1) { number attempt rerunOf state startedBy { displayName } } }`),
			want:     []string{`"rerunRun":{"number":4,"attempt":2,"rerunOf":1,"state":"QUEUED","startedBy":{"displayName":"Max"}}`}},
		{name: "re-running one that hasn't ended", viewer: withRuns(maxHolding(auth.RoleDeveloper)),
			document: on(`mutation { rerunRun(repositoryID: "REPO", number: 3) { number } }`), wantCode: conflict, wantReason: "run.active"},
		{name: "a Reader may not re-run", viewer: withRuns(maxHolding(auth.RoleReader)),
			document: on(`mutation { rerunRun(repositoryID: "REPO", number: 1) { number } }`), wantCode: forbidden},
		{name: "a Developer starts a manual job", viewer: withJobs(maxHolding(auth.RoleDeveloper)),
			document: on(`mutation { runJob(repositoryID: "REPO", branch: "main", job: "release") { number attempt trigger { kind name } } }`),
			want:     []string{`"runJob":{"number":4,"attempt":1,"trigger":{"kind":"manual","name":"release"}}`}},
		{name: "a job without a manual trigger", viewer: withJobs(maxHolding(auth.RoleDeveloper)),
			document: on(`mutation { runJob(repositoryID: "REPO", branch: "main", job: "ci/build") { number } }`), wantCode: conflict, wantReason: "job.not_manual"},
		{name: "a Developer posts an event", viewer: withJobs(maxHolding(auth.RoleDeveloper)),
			document: on(`mutation { postEvent(repositoryID: "REPO", name: "release/requested", data: {env: "production"}) { number trigger { kind name data } } }`),
			want:     []string{`"postEvent":[{"number":4,"trigger":{"kind":"event","name":"release/requested","data":{"env":"production"}}}]`}},
		{name: "an event on a branch that isn't there", viewer: withJobs(maxHolding(auth.RoleDeveloper)),
			document: on(`mutation { postEvent(repositoryID: "REPO", name: "release/requested", branch: "gone") { number } }`),
			wantCode: badUserInput, wantReason: "branch.unknown"},
		{name: "a Reader may not post", viewer: withJobs(maxHolding(auth.RoleReader)),
			document: on(`mutation { postEvent(repositoryID: "REPO", name: "release/requested") { number } }`), wantCode: forbidden},
	})
}

// logArchive is code.ArchivedLogs over a map of runs' logs, by run ID.
type logArchive map[uuid.UUID]map[string][]byte

func (a logArchive) Read(_ context.Context, _, runID uuid.UUID) (map[string][]byte, error) {
	return a[runID], nil
}

// withLogs keeps the steps and logs of #1, which withRuns adds, as it ended: its checkout's, its line with its time,
// and its script's, kept without them, which isn't UTF-8.
func withLogs(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withRuns(func(f *orgFixture) *auth.Authentication {
		first := &f.codeStore.RunList[f.website.ID][0]
		started := first.QueuedAt
		first.StartedAt = &started
		f.codeStore.Steps[first.ID] = []jobs.Step{{Name: "cobranch-checkout", State: jobs.StepSucceeded, StartedAt: &started},
			{Name: "main", State: jobs.StepFailed, ExitCode: 2, Reason: "OOMKilled"}}
		f.code.WithRunLogs(logArchive{first.ID: {"main": []byte("go build\nbuilt \xff"), "cobranch-checkout": []byte("2026-11-01T07:00:03.5Z checked out")}}, nil, 0)
		return next(f)
	})
}

func TestRunLogs(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "a Reader reads an ended run's, the checkout's first", viewer: withLogs(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 1) { logs { container text times live } }`),
			want: []string{`"logs":[{"container":"cobranch-checkout","text":"checked out","times":["2026-11-01T07:00:03.5Z"],"live":false},` +
				`{"container":"main","text":"go build\nbuilt �","times":null,"live":false}]`}},
		{name: "each log's last line", viewer: withLogs(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 1) { logs(lineCount: 1) { container text times } }`),
			want: []string{`"logs":[{"container":"cobranch-checkout","text":"checked out","times":["2026-11-01T07:00:03.5Z"]},` +
				`{"container":"main","text":"built �","times":null}]`}},
		{name: "each log's lines from the first", viewer: withLogs(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 1) { logs(fromLine: 1, lineCount: 1) { container text } }`),
			want:     []string{`"logs":[{"container":"cobranch-checkout","text":"checked out"},{"container":"main","text":"go build\n"}]`}},
		{name: "no lines", viewer: withLogs(maxHolding(auth.RoleReader)), document: repo(`run(number: 1) { logs(lineCount: 0) { container } }`),
			wantCode: "BAD_USER_INPUT", wantReason: "lines.invalid"},
		{name: "a Reader reads an ended run's steps, as they were kept", viewer: withLogs(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 1) { steps { name state exitCode reason endedAt } }`),
			want: []string{`"steps":[{"name":"cobranch-checkout","state":"SUCCEEDED","exitCode":0,"reason":"","endedAt":null},` +
				`{"name":"main","state":"FAILED","exitCode":2,"reason":"OOMKilled","endedAt":null}]`}},
		{name: "no steps of a run that hasn't started", viewer: withLogs(maxHolding(auth.RoleReader)),
			document: repo(`run(number: 3) { steps { name } }`), want: []string{`"steps":[]`}},
		{name: "none of a run that hasn't started", viewer: withLogs(maxHolding(auth.RoleReader)),
			document: repo(`runs { runs { number logs { container } } }`),
			want:     []string{`{"number":3,"logs":[]},{"number":2,"logs":[]},{"number":1,"logs":[{"container":"cobranch-checkout"},{"container":"main"}]}`}},
	})
}

func TestRunLogSubscription(t *testing.T) {
	reader := withRuns(maxHolding(auth.RoleReader))
	tests := []struct {
		name   string
		viewer func(*orgFixture) *auth.Authentication
		number int
		after  string
		// noStreams holds every caller to no streams at all.
		noStreams bool
		// want are the messages the server sends, each its type and a part of its payload.
		want []string
	}{
		{name: "an ended run's state, then its end", viewer: reader, number: 1,
			want: []string{`next {"data":{"runLog":{"kind":"STATE","cursor":null,"run":{"number":1,"state":"SUCCEEDED"}`,
				`next {"data":{"runLog":{"kind":"END","cursor":null,"run":{"number":1,"state":"SUCCEEDED"}`, "complete"}},
		{name: "after the lines a client has", viewer: reader, number: 1, after: "cobranch-checkout:1,main:2",
			want: []string{`next {"data":{"runLog":{"kind":"STATE"`, `next {"data":{"runLog":{"kind":"END"`, "complete"}},
		{name: "after a cursor the stream never sends", viewer: reader, number: 1, after: "main", want: []string{`"reason":"cursor.invalid"`}},
		{name: "past the caller's limit of streams", viewer: reader, number: 1, noStreams: true, want: []string{`"code":"RATE_LIMITED","reason":"log_stream.limit"`}},
		{name: "a run that isn't there", viewer: reader, number: 9, want: []string{`"code":"NOT_FOUND"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOrgFixture()
			c := openSubscription(t, f, tt.viewer(f), tt.noStreams)
			c.subscribe(`subscription { runLog(repositoryID: "` + f.website.ID.String() + `", number: ` + strconv.Itoa(tt.number) + afterCursor(tt.after) +
				`) { kind cursor run { number state } steps { name } lines { container fromLine lines } } }`)
			c.expect(tt.want)
		})
	}
}

// openSubscription connects a WebSocket client to the GraphQL handler of f, as viewer. With noStreams, every caller
// may hold no streams at all. The test closes the connection once it ends.
func openSubscription(t *testing.T, f *orgFixture, viewer *auth.Authentication, noStreams bool) *wsClient {
	t.Helper()
	handler := NewHandler("v1", "https://console.example.com", nil, f.service, f.repos, f.code, f.issues, f.chats, f.agents, f.secrets,
		f.mirrors, f.publication, f.artifacts, f.overview)
	if noStreams {
		handler = server.LimitStreams(server.NewStreamLimits(0), handler)
	}
	srv := httptest.NewServer(as(viewer, handler))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	conn, err := dialWS(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), "https://console.example.com")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() }) // the test is done with it
	return &wsClient{t: t, ctx: ctx, conn: conn}
}

// afterCursor is the argument that subscribes after cursor, or none for no cursor.
func afterCursor(cursor string) string {
	if cursor == "" {
		return ""
	}
	return `, after: "` + cursor + `"`
}

// expect reads one message for each of want and fails the test unless its type and payload hold that part.
func (c *wsClient) expect(want []string) {
	c.t.Helper()
	for _, w := range want {
		m := c.read()
		if got := strings.TrimSpace(m.Type + " " + string(m.Payload)); !strings.Contains(got, w) {
			c.t.Fatalf("message = %s, want %s", got, w)
		}
	}
}
