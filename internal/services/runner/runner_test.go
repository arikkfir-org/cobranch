package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
	"cobranch.dev/internal/services/secrets"
)

var now = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

// store is a runner.Store in memory, recording what the Service did to its runs.
type store struct {
	queued   []runner.Run
	running  []runner.Running
	webhooks []runner.Running
	standing map[uuid.UUID]runner.Standing
	orgs     []uuid.UUID
	tokens   map[uuid.UUID]time.Time
	events   []string
	fail     error
	// failedStarts are the failed starts the Service kept, in order.
	failedStarts []jobs.FailedStart
	// ended is a run a member cancels while its pod is made: MarkRunning finds it no longer queued.
	ended bool
	// scheduled are the repositories with scheduled jobs; QueueSlot fails for the jobs slotFails names.
	scheduled []runner.Scheduled
	slotFails map[string]bool
	// agents are the agents jobs name, by name, and agentRuns the runs of agents that run.
	agents    map[string]runner.JobAgent
	agentRuns []runner.AgentRun
	// taskEnded is a run's task that ended after AgentRuns read it, which CancelTask then finds ended.
	taskEnded bool
	// orphans are how many tasks of ended runs CancelOrphanTasks cancels.
	orphans int64
}

func (s *store) Claim(_ context.Context, leaseUntil time.Time) (runner.Run, bool, error) {
	if s.fail != nil || len(s.queued) == 0 {
		return runner.Run{}, false, s.fail
	}
	r := s.queued[0]
	s.queued = s.queued[1:]
	s.events = append(s.events, fmt.Sprintf("claimed #%d until %s", r.Number, leaseUntil.Format(time.TimeOnly)))
	return r, true, nil
}

func (s *store) Token(_ context.Context, runID uuid.UUID, hash []byte, hint string, expiresAt time.Time) error {
	if len(hash) == 0 || hint == "" {
		return errors.New("no token")
	}
	s.tokens[runID] = expiresAt
	return nil
}

func (s *store) Defer(_ context.Context, _ uuid.UUID, until time.Time, reason string) error {
	s.events = append(s.events, fmt.Sprintf("deferred until %s: %s", until.Format(time.TimeOnly), reason))
	return nil
}

func (s *store) FailStart(_ context.Context, _ uuid.UUID, failed jobs.FailedStart) error {
	s.failedStarts = append(s.failedStarts, failed)
	return nil
}

func (s *store) KeepPodWait(_ context.Context, _ uuid.UUID, failed *jobs.FailedStart) error {
	if failed == nil {
		s.events = append(s.events, "its pod no longer waits")
		return nil
	}
	s.events = append(s.events, fmt.Sprintf("its pod waits since %s, stalled %t: %s (%s)", failed.Since.Format("15:04"), failed.Stalled, failed.Reason, failed.Error))
	return nil
}

func (s *store) MarkRunning(context.Context, uuid.UUID) (bool, error) {
	if s.ended {
		return false, nil
	}
	s.events = append(s.events, "running")
	return true, nil
}

func (s *store) Finish(_ context.Context, _ uuid.UUID, state jobs.State, reason string) (bool, error) {
	s.events = append(s.events, fmt.Sprintf("%s: %s", state, reason))
	return true, nil
}

func (s *store) Running(context.Context) ([]runner.Running, error) { return s.running, s.fail }

func (s *store) RunningWebhooks(context.Context) ([]runner.Running, error) { return s.webhooks, s.fail }

func (s *store) Runs(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]runner.Standing, error) {
	out := map[uuid.UUID]runner.Standing{}
	for _, id := range ids {
		if st, ok := s.standing[id]; ok {
			out[id] = st
		}
	}
	return out, nil
}

func (s *store) Organizations(_ context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	return slices.DeleteFunc(slices.Clone(ids), func(id uuid.UUID) bool { return !slices.Contains(s.orgs, id) }), nil
}

func (s *store) DropTokens(context.Context) (int64, error) {
	s.events = append(s.events, "dropped dead tokens")
	return 2, nil
}

func (s *store) Scheduled(context.Context) ([]runner.Scheduled, error) {
	return s.scheduled, s.fail
}

func (s *store) QueueSlot(_ context.Context, repoID uuid.UUID, job string, slot time.Time) (bool, error) {
	key := fmt.Sprintf("%s/%s@%s", repoID.String()[:4], job, slot.Format("15:04"))
	if s.slotFails[job] {
		return false, errors.New("the database refused the slot")
	}
	if slices.Contains(s.events, "queued "+key) {
		return false, nil
	}
	s.events = append(s.events, "queued "+key)
	return true, nil
}

func (s *store) DropSlots(_ context.Context, before time.Time) (int64, error) {
	s.events = append(s.events, "dropped slots before "+before.Format(time.DateTime))
	return 1, nil
}

func (s *store) KeepStepsStart(_ context.Context, runID uuid.UUID, at time.Time) error {
	s.events = append(s.events, "kept "+runID.String()[:4]+"'s steps started at "+at.Format("15:04:05"))
	return nil
}

func (s *store) KeepSteps(_ context.Context, runID uuid.UUID, steps []jobs.Step) error {
	kept := make([]string, 0, len(steps))
	for _, step := range steps {
		k := step.Name + " " + string(step.State)
		if step.Reason != "" {
			k += " (" + step.Reason + ")"
		}
		if step.EndedAt != nil {
			k += " until " + step.EndedAt.Format("15:04")
		}
		kept = append(kept, k)
	}
	s.events = append(s.events, "kept "+runID.String()[:4]+"'s steps: "+strings.Join(kept, ", "))
	return nil
}

func (s *store) JobAgent(_ context.Context, _ uuid.UUID, name string) (runner.JobAgent, error) {
	a, ok := s.agents[name]
	if !ok {
		return runner.JobAgent{}, runner.ErrNoAgent
	}
	return a, nil
}

func (s *store) StartTask(_ context.Context, run runner.Run, t runner.RunTask) (bool, error) {
	if s.ended {
		return false, nil
	}
	s.events = append(s.events, fmt.Sprintf("running #%d as %s's task %q on %q: %s", run.Number, t.AgentID.String()[:4], t.Title, t.Branch, t.Instructions))
	return true, nil
}

func (s *store) AgentRuns(context.Context) ([]runner.AgentRun, error) { return s.agentRuns, s.fail }

func (s *store) CancelTask(_ context.Context, runID uuid.UUID, reason string) (bool, error) {
	if s.taskEnded {
		return false, nil
	}
	s.events = append(s.events, fmt.Sprintf("cancelled %s's task: %s", runID.String()[:4], reason))
	return true, nil
}

func (s *store) CancelOrphanTasks(context.Context) (int64, error) {
	if s.orphans > 0 {
		s.events = append(s.events, fmt.Sprintf("cancelled %d orphan tasks", s.orphans))
	}
	return s.orphans, nil
}

// authz is a runner.Authorizer that lets every principal do anything, but those it names nothing.
type authz struct {
	denied []uuid.UUID
}

func (a authz) Can(_ context.Context, principalID uuid.UUID, permission string, _ auth.Scope, _ uuid.UUID) error {
	if slices.Contains(a.denied, principalID) {
		return fmt.Errorf("%w: %s", auth.ErrForbidden, permission)
	}
	return nil
}

// cluster is a runner.Cluster in memory: each organization's runs' pods, and what the Service asked of it.
type cluster struct {
	pods     map[uuid.UUID]map[uuid.UUID]runner.Pod
	started  []runner.Launch
	startErr error
	// prepareErr fails Prepare.
	prepareErr error
	podsErr    map[uuid.UUID]error
	events     []string
}

func (c *cluster) Prepare(_ context.Context, orgID uuid.UUID) error {
	c.events = append(c.events, "prepared "+orgID.String()[:4])
	return c.prepareErr
}

func (c *cluster) Start(_ context.Context, l runner.Launch) error {
	if c.startErr != nil {
		return c.startErr
	}
	c.started = append(c.started, l)
	return nil
}

func (c *cluster) Pods(_ context.Context, orgID uuid.UUID) (map[uuid.UUID]runner.Pod, error) {
	return c.pods[orgID], c.podsErr[orgID]
}

func (c *cluster) Logs(_ context.Context, _, runID uuid.UUID, limit int64) (map[string][]byte, error) {
	return map[string][]byte{"main": []byte(fmt.Sprintf("log of %s, at most %d", runID.String()[:4], limit))}, nil
}

func (c *cluster) Remove(_ context.Context, _, runID uuid.UUID) error {
	c.events = append(c.events, "removed "+runID.String()[:4])
	return nil
}

func (c *cluster) Namespaces(context.Context) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for id := range c.pods {
		out = append(out, id)
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out, nil
}

func (c *cluster) Drop(_ context.Context, orgID uuid.UUID) error {
	c.events = append(c.events, "dropped "+orgID.String()[:4])
	return nil
}

// vault is a runner.Secrets that hands over values by ID, refusing refused, labelled by label, or answering it missing.
type vault struct {
	values  map[uuid.UUID][]byte
	refused uuid.UUID
	label   secrets.Label
	missing bool
	err     error
}

func (v vault) Receive(_ context.Context, _ uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]secrets.Received, error) {
	if v.err != nil {
		return nil, v.err
	}
	out := map[uuid.UUID]secrets.Received{}
	for _, id := range ids {
		if id == v.refused {
			v.label.ID = id
			return nil, &secrets.RefusedError{Label: v.label, Missing: v.missing}
		}
		out[id] = secrets.Received{Label: secrets.Label{ID: id, Name: "s"}, Value: v.values[id]}
	}
	return out, nil
}

// poster is a runner.Poster that answers err, recording what it posted.
type poster struct {
	err   error
	posts []post
}

// post is what a poster posted.
type post struct {
	url     string
	body    []byte
	headers map[string]string
}

func (p *poster) Post(_ context.Context, url string, body []byte, headers map[string]string) error {
	p.posts = append(p.posts, post{url: url, body: body, headers: headers})
	return p.err
}

// archive is a runner.Archive in memory.
type archive map[string]string

func (a archive) Put(_ context.Context, _, runID uuid.UUID, container string, log []byte) error {
	a[runID.String()[:4]+"/"+container] = string(log)
	return nil
}

var settings = runner.Settings{RunsPods: true, Lease: 2 * time.Minute, RoomRetry: 30 * time.Second, DefaultTimeout: time.Hour,
	MaxTimeout: 6 * time.Hour, ScriptImage: "bash:5", RESTURL: "https://api.example.com", GitURL: "https://git.example.com",
	LogLimit: 1024, VanishGrace: time.Minute, ArtifactSize: 1 << 30, MaxArtifactSize: 10 << 30}

// id is a UUID that starts with prefix, a 4-character hex string, so the events name it.
func id(prefix string) uuid.UUID {
	return uuid.MustParse(prefix + "0000-0000-7000-8000-000000000000")
}

func scriptRun(change func(*jobs.Job)) runner.Run {
	job := jobs.Job{Name: "ci/build", Script: "make", Permissions: jobs.DefaultPermissions, Checkout: true,
		Secrets: map[string]uuid.UUID{"API_TOKEN": id("5ec1")}}
	if change != nil {
		change(&job)
	}
	return runner.Run{ID: id("aaaa"), OrgID: id("0001"), RepoID: id("0002"), JobID: id("70b0"), Number: 7, JobName: job.Name,
		OrgSlug: "acme", RepoSlug: "api", SHA: "abc123", Ref: "refs/heads/main", Event: json.RawMessage(`{"kind":"push"}`),
		Definition: job}
}

func TestDispatch(t *testing.T) {
	tests := []struct {
		name       string
		queued     []runner.Run
		settings   func(*runner.Settings)
		vault      vault
		startErr   error
		ended      bool
		wantOK     bool
		wantErr    string
		wantEvents []string
		wantImage  string
		wantRemove bool
	}{
		{name: "nothing queued", wantEvents: nil},
		{name: "a script", queued: []runner.Run{scriptRun(nil)}, wantOK: true, wantImage: "bash:5",
			wantEvents: []string{"claimed #7 until 09:02:00", "running"}},
		{name: "a script in its own image", queued: []runner.Run{scriptRun(func(j *jobs.Job) { j.Image = "golang:1.27" })}, wantOK: true,
			wantImage: "golang:1.27", wantEvents: []string{"claimed #7 until 09:02:00", "running"}},
		{name: "an installation that runs no pods", queued: []runner.Run{scriptRun(nil)}, settings: func(s *runner.Settings) { s.RunsPods = false },
			wantOK: true, wantEvents: []string{"claimed #7 until 09:02:00", "failed: this installation runs no pods"}},
		{name: "a pod jobs may not use", queued: []runner.Run{scriptRun(func(j *jobs.Job) {
			j.Script, j.Pod = "", json.RawMessage(`{"hostNetwork":true,"containers":[{"name":"a","image":"b"}]}`)
		})}, wantOK: true, wantEvents: []string{"claimed #7 until 09:02:00", "failed: its pod: a job's pod may not set hostNetwork"}},
		{name: "a checkout without Git over HTTPS", queued: []runner.Run{scriptRun(nil)}, settings: func(s *runner.Settings) { s.GitURL = "" },
			wantOK: true, wantEvents: []string{"claimed #7 until 09:02:00", "failed: this installation serves no Git over HTTPS to check its commit out from"}},
		{name: "a cloud without a REST API", queued: []runner.Run{scriptRun(func(j *jobs.Job) { j.Cloud = &jobs.Cloud{Google: &jobs.GoogleCloud{Provider: "p"}} })},
			settings: func(s *runner.Settings) { s.RESTURL = "" }, wantOK: true, wantEvents: []string{"claimed #7 until 09:02:00",
				"failed: this installation serves no REST API to ask for the ID tokens it signs in to a cloud with"}},
		{name: "no secrets key", queued: []runner.Run{scriptRun(nil)}, vault: vault{err: secrets.ErrNoSecretsKey}, wantOK: true,
			wantEvents: []string{"claimed #7 until 09:02:00", "failed: this installation has no secrets key to open its secrets with"}},
		{name: "no room", queued: []runner.Run{scriptRun(nil)}, startErr: fmt.Errorf("pod: %w", runner.ErrNoRoom), wantOK: true,
			wantEvents: []string{"claimed #7 until 09:02:00", "deferred until 09:00:30: waits for room in the organization's quota"}},
		{name: "a pod the cluster refuses", queued: []runner.Run{scriptRun(nil)}, startErr: fmt.Errorf("%w: image is empty", runner.ErrRefused),
			wantOK: true, wantEvents: []string{"claimed #7 until 09:02:00", "failed: the cluster refused the run's pod: image is empty"}},
		{name: "a cluster that fails", queued: []runner.Run{scriptRun(nil)}, startErr: errors.New("connection refused"), wantOK: true,
			wantErr: "starting run aaaa0000-0000-7000-8000-000000000000's pod: connection refused", wantEvents: []string{"claimed #7 until 09:02:00"}},
		{name: "a run cancelled while its pod was made", queued: []runner.Run{scriptRun(nil)}, ended: true, wantOK: true,
			wantEvents: []string{"claimed #7 until 09:02:00"}, wantRemove: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{queued: tt.queued, tokens: map[uuid.UUID]time.Time{}, ended: tt.ended}
			c := &cluster{startErr: tt.startErr}
			set := settings
			if tt.settings != nil {
				tt.settings(&set)
			}
			if tt.vault.values == nil {
				tt.vault.values = map[uuid.UUID][]byte{id("5ec1"): []byte("s3cret")}
			}
			svc := runner.NewService(s, c, tt.vault, archive{}, &poster{}, authz{}, set)
			svc.SetClock(func() time.Time { return now })
			ok, err := svc.Dispatch(context.Background())
			if ok != tt.wantOK || (err == nil) != (tt.wantErr == "") || (err != nil && err.Error() != tt.wantErr) {
				t.Fatalf("Dispatch() = %t, %v, want %t, %q", ok, err, tt.wantOK, tt.wantErr)
			}
			checkDispatched(t, s, c, tt.wantEvents, tt.wantImage, tt.wantRemove)
		})
	}
}

// TestDispatchFailedStart keeps a start that failed on the way on its run, which stays queued: what members read names
// the step and never the error, which operators read; it is tried again later each time, and is stalled once it has
// failed for ten minutes. A run that starts, fails for its own reasons or waits for room keeps none.
func TestDispatchFailedStart(t *testing.T) {
	forbidden := errors.New(`namespaces "cobranch-jobs-0001" is forbidden: admission webhook "pss.internal.example" denied the request`)
	ago := func(d time.Duration) *time.Time { at := now.Add(-d); return &at }
	failing := func(since *time.Time, attemptCount int) runner.Run {
		r := scriptRun(nil)
		r.StartFailedAt, r.StartAttemptCount = since, attemptCount
		return r
	}
	problem := func(reason string, since time.Time, attemptCount int, retryIn time.Duration, stalled bool) *jobs.StartProblem {
		return &jobs.StartProblem{Reason: reason, Since: since, AttemptCount: attemptCount, RetryAt: now.Add(retryIn), Stalled: stalled}
	}
	tests := []struct {
		name       string
		run        runner.Run
		prepareErr error
		startErr   error
		vault      vault
		cancelled  bool
		want       *jobs.StartProblem
		wantError  string
	}{
		{name: "a run that starts", run: failing(ago(time.Minute), 3)},
		{name: "no room", run: failing(ago(time.Minute), 3), startErr: runner.ErrNoRoom},
		{name: "a pod the cluster refuses", run: scriptRun(nil), startErr: runner.ErrRefused},
		{name: "a namespace the cluster won't prepare", run: scriptRun(nil), prepareErr: forbidden,
			want:      problem(jobs.CouldNotPrepareNamespace, now, 1, 15*time.Second, false),
			wantError: "preparing run aaaa0000-0000-7000-8000-000000000000's namespace: " + forbidden.Error()},
		{name: "a pod the cluster fails to create", run: scriptRun(nil), startErr: errors.New("connection refused"),
			want:      problem(jobs.CouldNotCreatePod, now, 1, 15*time.Second, false),
			wantError: "starting run aaaa0000-0000-7000-8000-000000000000's pod: connection refused"},
		{name: "secrets that can't be read", run: scriptRun(nil), vault: vault{err: errors.New("vault sealed")},
			want:      problem(jobs.CouldNotStart, now, 1, 15*time.Second, false),
			wantError: "receiving run aaaa0000-0000-7000-8000-000000000000's secrets: vault sealed"},
		{name: "a fourth failure waits two minutes", run: failing(ago(105*time.Second), 3), prepareErr: forbidden,
			want: problem(jobs.CouldNotPrepareNamespace, now.Add(-105*time.Second), 4, 2*time.Minute, false)},
		{name: "ten minutes of failures stall it", run: failing(ago(10*time.Minute), 6), prepareErr: forbidden,
			want: problem(jobs.CouldNotPrepareNamespace, now.Add(-10*time.Minute), 7, 16*time.Minute, true)},
		{name: "a controller that is stopping failed nothing", run: scriptRun(nil), prepareErr: context.Canceled, cancelled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{queued: []runner.Run{tt.run}, tokens: map[uuid.UUID]time.Time{}}
			if tt.vault.err == nil {
				tt.vault.values = map[uuid.UUID][]byte{id("5ec1"): []byte("s3cret")}
			}
			svc := runner.NewService(s, &cluster{prepareErr: tt.prepareErr, startErr: tt.startErr}, tt.vault, archive{}, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancelled {
				cancel()
			}
			_, err := svc.Dispatch(ctx)
			checkFailedStarts(t, s.failedStarts, err, tt.want, tt.wantError)
		})
	}
}

// checkFailedStarts checks that a Dispatch that answered err kept the failed start want, none for nil: what members
// read without the cluster's own words, and err itself, wantError when it names one, for operators.
func checkFailedStarts(t *testing.T, kept []jobs.FailedStart, err error, want *jobs.StartProblem, wantError string) {
	t.Helper()
	if want == nil {
		if len(kept) != 0 {
			t.Fatalf("kept failed starts %+v, want none", kept)
		}
		return
	}
	if len(kept) != 1 || kept[0].StartProblem != *want {
		t.Fatalf("kept failed starts %+v, want %+v", kept, *want)
	}
	if err == nil || kept[0].Error != err.Error() || (wantError != "" && kept[0].Error != wantError) {
		t.Errorf("operators read %q, Dispatch() = %v, want both %q", kept[0].Error, err, wantError)
	}
	if strings.Contains(kept[0].Reason, "forbidden") || strings.Contains(kept[0].Reason, "example") {
		t.Errorf("members read the cluster's own error: %q", kept[0].Reason)
	}
}

// TestDispatchCloud gives a run's launch its job's clouds, and none to a run whose job names none.
func TestDispatchCloud(t *testing.T) {
	google := &jobs.Cloud{Google: &jobs.GoogleCloud{Provider: "projects/1/locations/global/workloadIdentityPools/pool/providers/cobranch"}}
	for _, tt := range []struct {
		name  string
		cloud *jobs.Cloud
	}{{name: "none"}, {name: "Google Cloud", cloud: google}} {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{queued: []runner.Run{scriptRun(func(j *jobs.Job) { j.Cloud = tt.cloud })}, tokens: map[uuid.UUID]time.Time{}}
			c := &cluster{}
			svc := runner.NewService(s, c, vault{values: map[uuid.UUID][]byte{id("5ec1"): []byte("s3cret")}}, archive{}, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			if _, err := svc.Dispatch(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(c.started) != 1 || c.started[0].Cloud != tt.cloud {
				t.Errorf("started = %+v, want one launch with cloud %+v", c.started, tt.cloud)
			}
		})
	}
}

// TestDispatchArtifacts gives a run's launch its job's artifacts, each with its volume's size, and its artifacts'
// container alone their list; a run whose job asks for more than the installation allows fails.
func TestDispatchArtifacts(t *testing.T) {
	claimed := "claimed #7 until 09:02:00"
	tests := []struct {
		name       string
		artifacts  []jobs.Artifact
		want       []jobs.Artifact
		wantEvents []string
	}{
		{name: "none", wantEvents: []string{claimed, "running"}},
		{name: "the installation's size, and its own", wantEvents: []string{claimed, "running"},
			artifacts: []jobs.Artifact{{Name: "dist", Source: "/dist", Required: true}, {Name: "site", Source: "/site", Size: 2 << 30}},
			want:      []jobs.Artifact{{Name: "dist", Source: "/dist", Size: 1 << 30, Required: true}, {Name: "site", Source: "/site", Size: 2 << 30}}},
		{name: "more than the installation allows", artifacts: []jobs.Artifact{{Name: "dist", Source: "/dist", Size: 11 << 30}},
			wantEvents: []string{claimed, "failed: artifact dist asks for 11811160064 bytes, and this installation allows 10737418240"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{queued: []runner.Run{scriptRun(func(j *jobs.Job) { j.Artifacts = tt.artifacts })}, tokens: map[uuid.UUID]time.Time{}}
			c := &cluster{}
			svc := runner.NewService(s, c, vault{values: map[uuid.UUID][]byte{id("5ec1"): []byte("s3cret")}}, archive{}, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			if _, err := svc.Dispatch(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(s.events, tt.wantEvents) {
				t.Fatalf("events = %q, want %q", s.events, tt.wantEvents)
			}
			if len(c.started) == 0 {
				return
			}
			l := c.started[0]
			listed, _ := json.Marshal(tt.want)
			if tt.want == nil {
				listed = nil
			}
			if got := l.ContainerEnv[runner.ArtifactsContainer][runner.ArtifactsVariable]; !slices.Equal(l.Artifacts, tt.want) || got != string(listed) ||
				l.ContainerEnv[runner.ArtifactsCheckContainer][runner.ArtifactsVariable] != got {
				t.Errorf("launch keeps %+v, its container %s, want %+v", l.Artifacts, got, tt.want)
			}
		})
	}
}

// TestDispatchSecrets fails a run whose job may not read a secret it names, naming the secret, what the job takes it
// as and where a grant reaches it, or the ID of one that is gone.
func TestDispatchSecrets(t *testing.T) {
	claimed := "claimed #7 until 09:02:00"
	tests := []struct {
		name  string
		vault vault
		want  string
	}{
		{name: "a repository's secret", vault: vault{refused: id("5ec1"), label: secrets.Label{Name: "npm", Repo: "api"}},
			want: `failed: job ci/build may not read repository api's secret "npm", which it takes as API_TOKEN: grant it Secret reader on the secret or on repository api`},
		{name: "an organization's secret", vault: vault{refused: id("5ec1"), label: secrets.Label{Name: "npm"}},
			want: `failed: job ci/build may not read the organization's secret "npm", which it takes as API_TOKEN: grant it Secret reader on the secret`},
		{name: "a secret that is gone", vault: vault{refused: id("5ec1"), missing: true},
			want: "failed: secret 5ec10000-0000-7000-8000-000000000000, which job ci/build takes as API_TOKEN, isn't there"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{queued: []runner.Run{scriptRun(nil)}, tokens: map[uuid.UUID]time.Time{}}
			c := &cluster{}
			svc := runner.NewService(s, c, tt.vault, archive{}, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			if ok, err := svc.Dispatch(context.Background()); !ok || err != nil {
				t.Fatalf("Dispatch() = %t, %v, want true, nil", ok, err)
			}
			checkDispatched(t, s, c, []string{claimed, tt.want}, "", false)
		})
	}
}

// checkDispatched checks what Dispatch did to the store's runs, the run it started in image, if any, and whether it
// removed that run's pod.
func checkDispatched(t *testing.T, s *store, c *cluster, events []string, image string, remove bool) {
	t.Helper()
	if !slices.Equal(s.events, events) {
		t.Errorf("events = %q, want %q", s.events, events)
	}
	if image != "" {
		checkLaunch(t, c, s, image)
	}
	if removed := slices.Contains(c.events, "removed aaaa"); removed != remove {
		t.Errorf("removed the pod: %t, want %t", removed, remove)
	}
}

// checkLaunch checks the one run c started: its image, Cobranch's variables and the job's secret, the values its logs
// mask, and its token, which lasts the run's timeout and a while to start in.
func checkLaunch(t *testing.T, c *cluster, s *store, image string) {
	t.Helper()
	if len(c.started) != 1 {
		t.Fatalf("started %d runs, want 1", len(c.started))
	}
	l := c.started[0]
	token := l.Env["COBRANCH_TOKEN"]
	want := map[string]string{"COBRANCH_URL": "https://api.example.com", "COBRANCH_GIT_URL": "https://git.example.com/acme/api.git",
		"COBRANCH_ORG": "acme", "COBRANCH_REPO": "api", "COBRANCH_SHA": "abc123", "COBRANCH_REF": "refs/heads/main", "COBRANCH_JOB": "ci/build",
		"COBRANCH_RUN": "7", "COBRANCH_EVENT": "push", "COBRANCH_TOKEN": token, "API_TOKEN": "s3cret",
		"COBRANCH_ID_TOKEN_URL": "https://api.example.com/v1/orgs/acme/repos/api/runs/7/id-token"}
	if l.Image != image || !strings.HasPrefix(token, auth.PrefixRunToken) || !mapsEqual(l.Env, want) {
		t.Errorf("launch = %+v, want image %s and env %v", l, image, want)
	}
	if !slices.Equal(l.MaskedValues, []string{token, "s3cret"}) || l.Timeout != time.Hour || !l.Checkout || l.Script != "make" {
		t.Errorf("launch masks %q, times out after %s, checks out %t, runs %q", l.MaskedValues, l.Timeout, l.Checkout, l.Script)
	}
	if got := s.tokens[l.Run.ID]; !got.Equal(now.Add(time.Hour + 15*time.Minute)) {
		t.Errorf("token expires at %s", got)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestTimeouts(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
		want    time.Duration
	}{
		{name: "the installation's default", want: time.Hour},
		{name: "its own", timeout: 10 * time.Minute, want: 10 * time.Minute},
		{name: "beyond the installation's most", timeout: 12 * time.Hour, want: 6 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{queued: []runner.Run{scriptRun(func(j *jobs.Job) { j.Timeout = jobs.Duration(tt.timeout) })}, tokens: map[uuid.UUID]time.Time{}}
			c := &cluster{}
			svc := runner.NewService(s, c, vault{values: map[uuid.UUID][]byte{}}, archive{}, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			if _, err := svc.Dispatch(context.Background()); err != nil || len(c.started) != 1 || c.started[0].Timeout != tt.want {
				t.Errorf("Dispatch() = %v, started %+v, want a timeout of %s", err, c.started, tt.want)
			}
		})
	}
}

func TestFollow(t *testing.T) {
	org, other := id("0001"), id("0003")
	started := now.Add(-10 * time.Minute)
	running := func(prefix string, orgID uuid.UUID, since time.Time, timeout time.Duration) runner.Running {
		return runner.Running{ID: id(prefix), OrgID: orgID, RepoID: id("0002"), StartedAt: since, Timeout: timeout}
	}
	tests := []struct {
		name        string
		running     []runner.Running
		pods        map[uuid.UUID]map[uuid.UUID]runner.Pod
		podsErr     map[uuid.UUID]error
		wantEvents  []string
		wantCluster []string
		wantLogs    []string
		wantErr     string
	}{
		{name: "a pod that runs", running: []runner.Running{running("aaaa", org, started, 0)},
			pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): {Outcome: runner.Pending}}}},
		{name: "a pod that succeeded", running: []runner.Running{running("aaaa", org, started, 0)},
			pods:       map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): {Outcome: runner.Succeeded}}},
			wantEvents: []string{"succeeded: succeeded"}, wantCluster: []string{"removed aaaa"}, wantLogs: []string{"aaaa/main"}},
		{name: "a pod that failed, its steps kept", running: []runner.Running{running("aaaa", org, started, 0)},
			pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): {Outcome: runner.Failed, Reason: "container main exited 2",
				Steps: []jobs.Step{{Name: "cobranch-checkout", State: jobs.StepSucceeded}, {Name: "main", State: jobs.StepFailed, ExitCode: 2}}}}},
			wantEvents:  []string{"kept aaaa's steps: cobranch-checkout succeeded, main failed", "failed: container main exited 2"},
			wantCluster: []string{"removed aaaa"}, wantLogs: []string{"aaaa/main"}},
		{name: "a pod not there yet", running: []runner.Running{running("aaaa", org, now.Add(-time.Second), 0)}},
		{name: "a pod that vanished", running: []runner.Running{running("aaaa", org, started, 0)},
			wantEvents: []string{"failed: its pod vanished"}, wantCluster: []string{"removed aaaa"}, wantLogs: []string{"aaaa/main"}},
		{name: "a pod that never ran past its timeout", running: []runner.Running{running("aaaa", org, now.Add(-16*time.Minute), 10*time.Minute)},
			pods:       map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): {Outcome: runner.Pending}}},
			wantEvents: []string{"failed: timed out after 10m0s without its pod running"}, wantCluster: []string{"removed aaaa"}, wantLogs: []string{"aaaa/main"}},
		{name: "a pod still running past its timeout, its running step stopped", running: []runner.Running{running("aaaa", org, now.Add(-16*time.Minute), 10*time.Minute)},
			pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): {Outcome: runner.Pending,
				Steps: []jobs.Step{{Name: "cobranch-checkout", State: jobs.StepSucceeded}, {Name: "main", State: jobs.StepRunning, StartedAt: &started}}}}},
			wantEvents: []string{"kept aaaa's steps: cobranch-checkout succeeded, main failed (Stopped when its run ended) until 09:00",
				"failed: timed out after 10m0s without its pod running"}, wantCluster: []string{"removed aaaa"}, wantLogs: []string{"aaaa/main"}},
		{name: "a pod within its timeout's slack", running: []runner.Running{running("aaaa", org, now.Add(-14*time.Minute), 10*time.Minute)},
			pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): {Outcome: runner.Pending}}}},
		{name: "an organization whose pods can't be listed", running: []runner.Running{running("aaaa", org, started, 0), running("bbbb", other, started, 0)},
			pods:    map[uuid.UUID]map[uuid.UUID]runner.Pod{other: {id("bbbb"): {Outcome: runner.Succeeded}}},
			podsErr: map[uuid.UUID]error{org: errors.New("forbidden")}, wantEvents: []string{"succeeded: succeeded"},
			wantCluster: []string{"removed bbbb"}, wantLogs: []string{"bbbb/main"},
			wantErr: "listing organization 00010000-0000-7000-8000-000000000000's pods: forbidden"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{running: tt.running}
			c := &cluster{pods: tt.pods, podsErr: tt.podsErr}
			a := archive{}
			svc := runner.NewService(s, c, vault{}, a, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			err := svc.Follow(context.Background())
			if (err == nil) != (tt.wantErr == "") || (err != nil && err.Error() != tt.wantErr) {
				t.Fatalf("Follow() = %v, want %q", err, tt.wantErr)
			}
			checkSwept(t, s, c, a, tt.wantEvents, tt.wantCluster, tt.wantLogs)
		})
	}
}

// TestFollowStepsStart keeps when a running run's first step started, once: the run waited until then.
func TestFollowStepsStart(t *testing.T) {
	org := id("0001")
	started := now.Add(-10 * time.Minute)
	stepsStarted := started.Add(90 * time.Second)
	tests := []struct {
		name           string
		stepsStartedAt *time.Time
		steps          []jobs.Step
		wantEvents     []string
	}{
		{name: "a pod whose first step started keeps when",
			steps:      []jobs.Step{{Name: "cobranch-checkout", State: jobs.StepRunning, StartedAt: &stepsStarted}, {Name: "main", State: jobs.StepWaiting}},
			wantEvents: []string{"kept aaaa's steps started at 08:51:30"}},
		{name: "a pod whose steps started keeps it once", stepsStartedAt: &stepsStarted,
			steps: []jobs.Step{{Name: "cobranch-checkout", State: jobs.StepSucceeded, StartedAt: &stepsStarted}, {Name: "main", State: jobs.StepRunning, StartedAt: &started}}},
		{name: "a pod whose steps wait keeps nothing", steps: []jobs.Step{{Name: "cobranch-checkout", State: jobs.StepWaiting}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{running: []runner.Running{{ID: id("aaaa"), OrgID: org, RepoID: id("0002"), StartedAt: started, StepsStartedAt: tt.stepsStartedAt}}}
			c := &cluster{pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): {Outcome: runner.Pending, Steps: tt.steps}}}}
			a := archive{}
			svc := runner.NewService(s, c, vault{}, a, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			if err := svc.Follow(context.Background()); err != nil {
				t.Fatalf("Follow() = %v", err)
			}
			checkSwept(t, s, c, a, tt.wantEvents, nil, nil)
		})
	}
}

// TestFollowPodWaits keeps what a running run's pod waits for when it changes: first seen, stalled, and gone.
func TestFollowPodWaits(t *testing.T) {
	org := id("0001")
	running := func(startedAgo time.Duration) runner.Running {
		return runner.Running{ID: id("aaaa"), OrgID: org, RepoID: id("0002"), StartedAt: now.Add(-startedAgo)}
	}
	unscheduled := jobs.PodWait{Reason: jobs.PodUnscheduled, Message: "0/3 nodes are available"}
	waiting := func(r runner.Running, ago time.Duration, stalled bool) runner.Running {
		r.PodWait = &jobs.StartProblem{Reason: jobs.PodUnscheduled, Since: now.Add(-ago), Stalled: stalled}
		return r
	}
	tests := []struct {
		name       string
		running    runner.Running
		pod        runner.Pod
		wantEvents []string
	}{
		{name: "a pod the cluster can't schedule says so", running: running(time.Minute), pod: runner.Pod{Outcome: runner.Pending, Wait: &unscheduled},
			wantEvents: []string{"its pod waits since " + now.Format("15:04") + ", stalled false: The cluster has no node for its pod (0/3 nodes are available)"}},
		{name: "a pod that still waits says nothing more", running: waiting(running(2*time.Minute), time.Minute, false), pod: runner.Pod{Outcome: runner.Pending, Wait: &unscheduled}},
		{name: "a pod that waited ten minutes is stalled", running: waiting(running(11*time.Minute), 10*time.Minute, false), pod: runner.Pod{Outcome: runner.Pending, Wait: &unscheduled},
			wantEvents: []string{"its pod waits since " + now.Add(-10*time.Minute).Format("15:04") +
				", stalled true: The cluster has no node for its pod (0/3 nodes are available)"}},
		{name: "a pod that starts after it waited forgets it", running: waiting(running(11*time.Minute), 10*time.Minute, true), pod: runner.Pod{Outcome: runner.Pending},
			wantEvents: []string{"its pod no longer waits"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{running: []runner.Running{tt.running}}
			c := &cluster{pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): tt.pod}}}
			svc := runner.NewService(s, c, vault{}, archive{}, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			if err := svc.Follow(context.Background()); err != nil {
				t.Fatalf("Follow() = %v", err)
			}
			if !slices.Equal(s.events, tt.wantEvents) || len(c.events) != 0 {
				t.Errorf("store events = %q, cluster events = %q, want %q and none", s.events, c.events, tt.wantEvents)
			}
		})
	}
}

// checkSwept checks what the store and the cluster were asked, and which logs the archive kept.
func checkSwept(t *testing.T, s *store, c *cluster, a archive, events, clusterEvents, logs []string) {
	t.Helper()
	if !slices.Equal(s.events, events) {
		t.Errorf("store events = %q, want %q", s.events, events)
	}
	if !slices.Equal(c.events, clusterEvents) {
		t.Errorf("cluster events = %q, want %q", c.events, clusterEvents)
	}
	var kept []string
	for k := range a {
		kept = append(kept, k)
	}
	slices.Sort(kept)
	if !slices.Equal(kept, logs) {
		t.Errorf("kept logs %q, want %q", kept, logs)
	}
}

func TestSweep(t *testing.T) {
	org, gone := id("0001"), id("0009")
	pods := func() map[uuid.UUID]map[uuid.UUID]runner.Pod {
		return map[uuid.UUID]map[uuid.UUID]runner.Pod{
			org: {id("aaaa"): {Outcome: runner.Pending}, id("bbbb"): {Outcome: runner.Pending, Steps: []jobs.Step{{Name: "main", State: jobs.StepRunning}}},
				id("cccc"): {}, id("dddd"): {}},
			gone: {id("eeee"): {}},
		}
	}
	standing := map[uuid.UUID]runner.Standing{
		id("aaaa"): {RepoID: id("0002"), State: jobs.StateRunning},
		id("bbbb"): {RepoID: id("0002"), State: jobs.StateCancelled},
		id("cccc"): {RepoID: id("0002"), State: jobs.StateQueued},
	}
	s := &store{standing: standing, orgs: []uuid.UUID{org}}
	c := &cluster{pods: pods()}
	a := archive{}
	svc := runner.NewService(s, c, vault{}, a, &poster{}, authz{}, settings)
	svc.SetClock(func() time.Time { return now })
	if err := svc.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep() = %v", err)
	}
	// A cancelled run's pod goes, its steps and logs kept; a pod with no run goes; a running and a queued run's stay; the
	// gone organization's namespace goes.
	wantCluster := []string{"removed bbbb", "removed dddd", "dropped 0009"}
	slices.Sort(c.events)
	slices.Sort(wantCluster)
	checkSwept(t, s, c, a, []string{"dropped dead tokens", "dropped slots before 2026-11-01 09:00:00", "kept bbbb's steps: main failed (Stopped when its run ended) until 09:00"}, wantCluster,
		[]string{"bbbb/main"})
}

// loggedArchive is a runner.Archive that records each log it keeps among the store's events, so a test sees when.
type loggedArchive struct{ s *store }

func (a loggedArchive) Put(_ context.Context, _, runID uuid.UUID, container string, _ []byte) error {
	a.s.events = append(a.s.events, "archived "+runID.String()[:4]+"/"+container)
	return nil
}

// TestKeepsLogsBeforeSteps checks that a run's logs are in the archive before its steps are kept, whether the run ends
// with its pod or ended otherwise: keeping the steps makes the repository's publication check stale, so a check that
// begins after it finds the logs where it reads them.
func TestKeepsLogsBeforeSteps(t *testing.T) {
	org := id("0001")
	steps := []jobs.Step{{Name: "main", State: jobs.StepFailed, ExitCode: 2}}
	for _, tt := range []struct {
		name  string
		store *store
		pod   runner.Pod
		keep  func(*runner.Service) error
		want  []string
	}{
		{name: "a run that ends with its pod", store: &store{running: []runner.Running{{ID: id("aaaa"), OrgID: org, RepoID: id("0002"), StartedAt: now.Add(-time.Minute)}}},
			pod:  runner.Pod{Outcome: runner.Failed, Reason: "container main exited 2", Steps: steps},
			keep: func(svc *runner.Service) error { return svc.Follow(context.Background()) },
			want: []string{"archived aaaa/main", "kept aaaa's steps: main failed", "failed: container main exited 2"}},
		{name: "a run cancelled while its pod ran", store: &store{standing: map[uuid.UUID]runner.Standing{id("aaaa"): {RepoID: id("0002"), State: jobs.StateCancelled}},
			orgs: []uuid.UUID{org}}, pod: runner.Pod{Outcome: runner.Failed, Steps: steps},
			keep: func(svc *runner.Service) error { return svc.Sweep(context.Background()) },
			want: []string{"dropped dead tokens", "dropped slots before 2026-11-01 09:00:00", "archived aaaa/main", "kept aaaa's steps: main failed"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &cluster{pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): tt.pod}}}
			svc := runner.NewService(tt.store, c, vault{}, loggedArchive{tt.store}, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			if err := tt.keep(svc); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(tt.store.events, tt.want) {
				t.Errorf("events = %q, want %q", tt.store.events, tt.want)
			}
		})
	}
}

// loggedScanner is a runner.LogScanner that records each run whose logs it searches among the store's events, and
// fails with err.
type loggedScanner struct {
	s   *store
	err error
}

func (l loggedScanner) Scan(_ context.Context, _, _, runID uuid.UUID, logs map[string][]byte) error {
	l.s.events = append(l.s.events, "searched "+runID.String()[:4]+"'s "+strings.Join(slices.Sorted(maps.Keys(logs)), ", "))
	return l.err
}

// TestSearchesKeptLogs checks that the logs a run's pod leaves are searched once they are kept, before its steps, and
// that a search that fails neither keeps them from the archive nor changes how the run ends.
func TestSearchesKeptLogs(t *testing.T) {
	org := id("0001")
	for _, tt := range []struct {
		name string
		err  error
	}{
		{name: "a search"},
		{name: "a search that fails", err: errors.New("the database is down")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{running: []runner.Running{{ID: id("aaaa"), OrgID: org, RepoID: id("0002"), StartedAt: now.Add(-time.Minute)}}}
			c := &cluster{pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {id("aaaa"): {Outcome: runner.Succeeded}}}}
			svc := runner.NewService(s, c, vault{}, loggedArchive{s}, &poster{}, authz{}, settings).WithLogScanner(loggedScanner{s: s, err: tt.err})
			svc.SetClock(func() time.Time { return now })
			if err := svc.Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			want := []string{"archived aaaa/main", "searched aaaa's main", "succeeded: succeeded"}
			if !slices.Equal(s.events, want) {
				t.Errorf("events = %q, want %q", s.events, want)
			}
		})
	}
}

// TestSweepStopsSteps keeps the steps of a run cancelled while its pod ran as they ended: one still running fails when
// the run ended, or when it started if that was later, or now when the run keeps no end; the rest stay as they were.
func TestSweepStopsSteps(t *testing.T) {
	org, run := id("0001"), id("bbbb")
	at := func(hour, minute int) *time.Time {
		at := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, time.UTC)
		return &at
	}
	tests := []struct {
		name  string
		ended *time.Time
		steps []jobs.Step
		want  string
	}{
		{name: "a step still running ends when its run did", ended: at(8, 55),
			steps: []jobs.Step{{Name: "cobranch-checkout", State: jobs.StepSucceeded, EndedAt: at(8, 51)},
				{Name: "main", State: jobs.StepRunning, StartedAt: at(8, 51)}, {Name: "after", State: jobs.StepWaiting}},
			want: "cobranch-checkout succeeded until 08:51, main failed (Stopped when its run ended) until 08:55, after waiting"},
		{name: "a step that started after its run ended ends as it started", ended: at(8, 55),
			steps: []jobs.Step{{Name: "main", State: jobs.StepRunning, StartedAt: at(8, 57)}},
			want:  "main failed (Stopped when its run ended) until 08:57"},
		{name: "a run that keeps no end stops its steps now",
			steps: []jobs.Step{{Name: "main", State: jobs.StepRunning, StartedAt: at(8, 51)}},
			want:  "main failed (Stopped when its run ended) until 09:00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{standing: map[uuid.UUID]runner.Standing{run: {RepoID: id("0002"), State: jobs.StateCancelled, EndedAt: tt.ended}}, orgs: []uuid.UUID{org}}
			c := &cluster{pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{org: {run: {Outcome: runner.Pending, Steps: tt.steps}}}}
			a := archive{}
			svc := runner.NewService(s, c, vault{}, a, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return now })
			if err := svc.Sweep(context.Background()); err != nil {
				t.Fatalf("Sweep() = %v", err)
			}
			checkSwept(t, s, c, a, []string{"dropped dead tokens", "dropped slots before 2026-11-01 09:00:00", "kept bbbb's steps: " + tt.want},
				[]string{"removed bbbb"}, []string{"bbbb/main"})
		})
	}
}

func TestSchedule(t *testing.T) {
	repo, other := id("0002"), id("0003")
	nightly := jobs.Job{Name: "nightly", On: jobs.Triggers{Schedule: []jobs.Schedule{{Cron: "55 8 * * *"}}}}
	hourly := jobs.Job{Name: "hourly", On: jobs.Triggers{Schedule: []jobs.Schedule{{Cron: "0 * * * *"}}}}
	weekly := jobs.Job{Name: "weekly", On: jobs.Triggers{Schedule: []jobs.Schedule{{Cron: "0 9 * * 0"}}}}
	broken := jobs.Job{Name: "broken", On: jobs.Triggers{Schedule: []jobs.Schedule{{Cron: "0 * * * *"}}}}
	tests := []struct {
		name    string
		at      time.Time
		passes  int
		fails   map[string]bool
		want    []string
		wantErr bool
	}{
		{name: "the slots due, each once over passes", at: now, passes: 2,
			want: []string{"queued 0002/nightly@08:55", "queued 0002/hourly@09:00", "queued 0003/hourly@09:00"}},
		{name: "a slot past the window", at: now.Add(11 * time.Minute), passes: 1, want: nil},
		{name: "a slot that fails doesn't hold the rest", at: now, passes: 1, fails: map[string]bool{"broken": true},
			want: []string{"queued 0002/nightly@08:55", "queued 0002/hourly@09:00", "queued 0003/hourly@09:00"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheduled := []runner.Scheduled{{RepoID: repo, Jobs: []jobs.Job{nightly, hourly, weekly}}, {RepoID: other, Jobs: []jobs.Job{hourly}}}
			if tt.fails != nil {
				scheduled = append(scheduled, runner.Scheduled{RepoID: id("0004"), Jobs: []jobs.Job{broken}})
			}
			s := &store{scheduled: scheduled, slotFails: tt.fails}
			svc := runner.NewService(s, &cluster{}, vault{}, archive{}, &poster{}, authz{}, settings)
			svc.SetClock(func() time.Time { return tt.at })
			var err error
			for range tt.passes {
				err = errors.Join(err, svc.Schedule(context.Background()))
			}
			if (err != nil) != tt.wantErr || !slices.Equal(s.events, tt.want) {
				t.Errorf("Schedule() = %v, %q, want error %v, %q", err, s.events, tt.wantErr, tt.want)
			}
		})
	}
}

// TestNoPods runs an installation without pods: its controller fails a queued run of a script, still delivers a
// webhook, fails a run left running when pods went off once its pod counts as vanished, and sweeps without a cluster.
func TestNoPods(t *testing.T) {
	off := settings
	off.RunsPods = false
	tests := []struct {
		name       string
		store      *store
		step       func(*runner.Service) error
		wantEvents []string
	}{
		{name: "a queued script", store: &store{queued: []runner.Run{scriptRun(nil)}, tokens: map[uuid.UUID]time.Time{}},
			step: func(svc *runner.Service) error {
				_, err := svc.Dispatch(context.Background())
				return err //nolint:wrapcheck // the error under test
			},
			wantEvents: []string{"claimed #7 until 09:02:00", "failed: this installation runs no pods"}},
		{name: "a queued webhook", store: &store{queued: []runner.Run{webhookRun(0)}, tokens: map[uuid.UUID]time.Time{}},
			step: func(svc *runner.Service) error {
				_, err := svc.Dispatch(context.Background())
				return err //nolint:wrapcheck // the error under test
			},
			wantEvents: []string{"claimed #7 until 09:02:00", "running"}},
		{name: "a run still running", store: &store{running: []runner.Running{{ID: id("aaaa"), OrgID: id("0001"), RepoID: id("0002"),
			StartedAt: now.Add(-10 * time.Minute)}}},
			step:       func(svc *runner.Service) error { return svc.Follow(context.Background()) },
			wantEvents: []string{"failed: its pod vanished"}},
		{name: "a sweep", store: &store{}, step: func(svc *runner.Service) error { return svc.Sweep(context.Background()) },
			wantEvents: []string{"dropped dead tokens", "dropped slots before 2026-11-01 09:00:00"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := runner.NewService(tt.store, runner.NoPods{}, vault{values: map[uuid.UUID][]byte{id("5160"): []byte("signing-key")}}, archive{}, &poster{}, authz{}, off)
			svc.SetClock(func() time.Time { return now })
			if err := tt.step(svc); err != nil {
				t.Fatalf("step = %v", err)
			}
			if !slices.Equal(tt.store.events, tt.wantEvents) {
				t.Errorf("events = %q, want %q", tt.store.events, tt.wantEvents)
			}
		})
	}
}
