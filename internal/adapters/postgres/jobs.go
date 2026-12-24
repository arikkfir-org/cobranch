package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
)

// recordSettings stores, in the push's transaction, the /cobranch.yaml at each branch tip the push moves and at each
// tag's commit, and names a tip's on its branch, which the jobs of that tip then read
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "/cobranch.yaml").
func recordSettings(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push) error {
	var files []queries.InsertSettingsFileParams
	branches := make([]queries.SetBranchSettingsParams, 0, len(push.Settings))
	for _, tip := range push.Settings {
		var blob *string
		if tip.Blob != "" {
			blob = &tip.Blob
			files = append(files, queries.InsertSettingsFileParams{RepoID: push.RepoID, Blob: tip.Blob, OrgID: orgID,
				Settings: tip.Settings, Error: tip.Error})
		}
		if tip.TagRef == "" {
			branches = append(branches, queries.SetBranchSettingsParams{Blob: blob, RepoID: push.RepoID, Name: tip.Branch})
		}
	}
	var firstErr error
	q.InsertSettingsFile(ctx, files).Exec(func(i int, err error) {
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("recording /%s %s: %w", git.SettingsFile, files[i].Blob, err)
		}
	})
	if firstErr != nil {
		return firstErr
	}
	q.SetBranchSettings(ctx, branches).Exec(func(i int, err error) {
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("naming the settings of branch %s: %w", branches[i].Name, err)
		}
	})
	return firstErr
}

// queuePushRuns queues the runs the claimed push triggers, in the push worker's transaction: for each branch it
// creates or moves, and each tag that names a commit, the jobs that match. It reads where any ref stands under the
// repository's run lock, which followPush took, so a later push that another push worker processed meanwhile is seen:
// a ref that moved on since this push queues nothing. Each branch it creates or moves also queues its deliveries, each
// tag those of the environments that deliver it, and each branch it deletes its environments' teardowns.
func queuePushRuns(ctx context.Context, q *queries.Queries, push queries.ClaimPushRow) error {
	var updates []refUpdateJSON
	if err := json.Unmarshal(push.RefUpdates, &updates); err != nil {
		return fmt.Errorf("reading the push's ref updates: %w", err)
	}
	var peeled, tagSettingsBlobs map[string]string
	if err := json.Unmarshal(push.Peeled, &peeled); err != nil {
		return fmt.Errorf("reading the push's tags: %w", err)
	}
	if err := json.Unmarshal(push.TagSettingsBlobs, &tagSettingsBlobs); err != nil {
		return fmt.Errorf("reading the settings of the push's tags: %w", err)
	}
	event := jobs.Event{RepoID: push.RepoID, PushID: push.ID}
	if push.PusherID != nil {
		event.ActorID = *push.PusherID
	}
	for _, u := range updates {
		if branch, isBranch := git.Branch(u.Name); isBranch && u.New == git.ZeroSHA {
			if err := tearDownBranch(ctx, q, push.RepoID, branch, push.ID); err != nil {
				return err
			}
			continue
		}
		e, ok, err := pushEvent(ctx, q, event, u, peeled[u.Name])
		switch {
		case err != nil:
			return err
		case !ok:
			continue
		}
		if _, err := queueRuns(ctx, q, e); err != nil {
			return err
		}
		if err := queueDeliveries(ctx, q, e); err != nil {
			return err
		}
		if err := queueTagDeliveries(ctx, q, e, tagSettingsBlobs[u.Name]); err != nil {
			return err
		}
	}
	return nil
}

// pushEvent is the event a push's update of a ref makes, peeled being the commit a tag names: a push to a branch it
// creates or moves, or a tag that names a commit and still names what the push set it to; none for a deleted ref, or
// a tag that moved on since. The later push that moved it, which another push worker may have processed first, makes
// that tag's event.
func pushEvent(ctx context.Context, q *queries.Queries, event jobs.Event, u refUpdateJSON, peeled string) (jobs.Event, bool, error) {
	e := event
	e.Ref = u.Name
	_, isBranch := git.Branch(u.Name)
	switch {
	case u.New == git.ZeroSHA:
		return e, false, nil
	case isBranch:
		e.Kind, e.SHA = jobs.EventPush, u.New
		return e, true, nil
	case peeled == "":
		return e, false, nil
	}
	current, err := q.RefSHA(ctx, e.RepoID, u.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, false, nil
	}
	if err != nil {
		return e, false, fmt.Errorf("reading tag %s: %w", u.Name, err)
	}
	e.Kind, e.SHA = jobs.EventTag, peeled
	return e, current == u.New, nil
}

// queueRuns queues, in the transaction of the change that caused e, a run of each job whose triggers match it, by
// name, each with its job's annotation set on e's commit: Pending, or Failed with the reason when it can't run, and
// answers the numbers of the runs it queued. Jobs come from e's branch's head for events on a branch, which must still
// be e's commit, and from the default branch's head for tags, posted events and schedules, read under the
// repository's run lock, so a change queued meanwhile is seen. The branches at e's commit get their status worked out
// again, unless they wait for the push worker, which then does. An organization being deleted gets no run.
func queueRuns(ctx context.Context, q *queries.Queries, e jobs.Event) ([]int64, error) {
	if err := withCandidate(ctx, q, &e); err != nil {
		return nil, err
	}
	orgID, err := q.CommitOrg(ctx, e.RepoID, e.SHA)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("finding commit %s: %w", e.SHA, err)
	}
	if live, err := liveRepository(ctx, q, e.RepoID); err != nil || !live {
		return nil, err
	}
	if err := q.LockRunQueue(ctx, e.RepoID); err != nil {
		return nil, fmt.Errorf("locking the repository's runs: %w", err)
	}
	defined, err := definitionsFor(ctx, q, e)
	if err != nil || len(defined) == 0 {
		return nil, err
	}
	wait, err := waits(ctx, q, e)
	if err != nil {
		return nil, err
	}
	main, err := mainSettings(ctx, q, e.RepoID)
	if err != nil {
		return nil, err
	}
	var queuedRunNumbers []int64
	for _, job := range defined {
		if !job.Matches(e) {
			continue
		}
		number, err := queueRun(ctx, q, newRun{orgID: orgID, event: e, job: job, wait: wait, ceiling: main.Repository.Ceiling})
		if err != nil {
			return nil, err
		}
		if number != 0 {
			queuedRunNumbers = append(queuedRunNumbers, number)
		}
	}
	if len(queuedRunNumbers) == 0 {
		return nil, nil
	}
	return queuedRunNumbers, restatusAt(ctx, q, e.RepoID, e.SHA)
}

// queueBranchRuns queues, in the transaction of the change that caused e, the runs e triggers on each live branch
// whose head is e's commit: an annotation that reached a status there, or a review submitted on it.
func queueBranchRuns(ctx context.Context, q *queries.Queries, e jobs.Event) error {
	names, err := q.LiveBranchesAt(ctx, e.RepoID, e.SHA)
	if err != nil {
		return fmt.Errorf("finding the branches at commit %s: %w", e.SHA, err)
	}
	for _, name := range names {
		e.Ref = "refs/heads/" + name
		if _, err := queueRuns(ctx, q, e); err != nil {
			return err
		}
	}
	return nil
}

// lockForTriggers takes the repository's run queue when a job of a live branch whose head is the commit follows
// events of kind, a review's, and answers whether it did: a change on the commit that may queue runs, and locks no
// annotation or run otherwise, calls it first, before it locks anything else, and one that it answers false for queues
// none. Most reviews then don't wait for each other, or for pushes, on the queue.
func lockForTriggers(ctx context.Context, q *queries.Queries, repoID uuid.UUID, sha string, kind jobs.EventKind) (bool, error) {
	names, err := q.LiveBranchesAt(ctx, repoID, sha)
	if err != nil {
		return false, fmt.Errorf("finding the branches at commit %s: %w", sha, err)
	}
	for _, name := range names {
		head, settings, err := settingsOf(ctx, q, repoID, name)
		if err != nil {
			return false, err
		}
		if settings == nil || head != sha || !slices.ContainsFunc(settings.Jobs, func(j jobs.Job) bool { return j.Follows(kind) }) {
			continue
		}
		if err := q.LockRunQueue(ctx, repoID); err != nil {
			return false, fmt.Errorf("locking the repository's runs: %w", err)
		}
		return true, nil
	}
	return false, nil
}

// annotationRuns queues the runs that annotation name reaching status on a commit triggers, set by actor; when actor
// is a job with a run at the commit that hasn't ended, that run is the new runs' cause, so a chain never runs a job
// twice.
func annotationRuns(ctx context.Context, q *queries.Queries, actor, repoID uuid.UUID, sha, name string, status code.AnnotationStatus) error {
	e := jobs.Event{Kind: jobs.EventAnnotation, RepoID: repoID, SHA: sha, Name: name, State: string(status), ActorID: actor}
	cause, err := q.LiveRunAt(ctx, actor, sha)
	switch {
	case err == nil:
		e.CauseRunID = cause
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("finding the run that set annotation %s: %w", name, err)
	}
	return queueBranchRuns(ctx, q, e)
}

// definitionsFor reads the jobs that may answer e: none when its branch moved on from its commit, or when the file
// there doesn't parse or doesn't exist.
func definitionsFor(ctx context.Context, q *queries.Queries, e jobs.Event) ([]jobs.Job, error) {
	branch, onBranch := git.Branch(e.Ref)
	switch e.Kind {
	case jobs.EventTag, jobs.EventPosted, jobs.EventSchedule:
		branch, onBranch = git.DefaultBranch, false
	}
	head, settings, err := settingsOf(ctx, q, e.RepoID, branch)
	if err != nil || settings == nil || (onBranch && head != e.SHA) {
		return nil, err
	}
	return settings.Jobs, nil
}

// mainSettings reads what the default branch's /cobranch.yaml says; the defaults without one, or without the branch.
func mainSettings(ctx context.Context, q *queries.Queries, repoID uuid.UUID) (code.Settings, error) {
	_, settings, err := settingsOf(ctx, q, repoID, git.DefaultBranch)
	if err != nil {
		return code.Settings{}, err
	}
	if settings == nil {
		return code.Settings{Repository: jobs.DefaultRepositorySettings}, nil
	}
	return *settings, nil
}

// settingsOf reads a live branch's head and what the /cobranch.yaml there says: nil without the branch or the file,
// or when the file doesn't parse.
func settingsOf(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branch string) (string, *code.Settings, error) {
	row, err := q.BranchSettings(ctx, repoID, branch)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("reading the settings of branch %s: %w", branch, err)
	}
	if row.Settings == nil {
		return row.Head, nil, nil
	}
	var settings code.Settings
	if err := json.Unmarshal(row.Settings, &settings); err != nil {
		return "", nil, fmt.Errorf("decoding the settings of branch %s: %w", branch, err)
	}
	return row.Head, &settings, nil
}

// waits reports whether e's runs wait for a member: those whose definitions come from a tip pushed from outside the
// organization, a push's, an annotation's or a review's. A tip no push brought, such as a merge Cobranch made, is
// inside.
func waits(ctx context.Context, q *queries.Queries, e jobs.Event) (bool, error) {
	switch e.Kind {
	case jobs.EventPush:
		return waitsForMember(ctx, q, e.RepoID, e.ActorID)
	case jobs.EventAnnotation, jobs.EventReview:
		return headWaits(ctx, q, e.RepoID, e.Ref, e.SHA)
	}
	return false, nil
}

// headWaits reports whether work on ref's head, sha, waits for a member: when whoever pushed it there is outside the
// organization, as waitsForMember tells. A head no push brought, such as a merge Cobranch made, is inside.
func headWaits(ctx context.Context, q *queries.Queries, repoID uuid.UUID, ref, sha string) (bool, error) {
	main, err := mainSettings(ctx, q, repoID)
	if err != nil || main.Repository.OutsidePushes == jobs.OutsideRun {
		return false, err
	}
	return headPushedFromOutside(ctx, q, repoID, ref, sha)
}

// headPushedFromOutside reports whether whoever pushed ref to sha is outside the repository's organization, as
// pushedFromOutside tells. A tip no push brought, such as a merge Cobranch made, is inside.
func headPushedFromOutside(ctx context.Context, q *queries.Queries, repoID uuid.UUID, ref, sha string) (bool, error) {
	pusher, err := q.HeadPusher(ctx, repoID, ref, sha)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("finding who pushed %s: %w", ref, err)
	}
	var id uuid.UUID
	if pusher != nil {
		id = *pusher
	}
	return pushedFromOutside(ctx, q, repoID, id)
}

// waitsForMember reports whether work that follows a push by pusherID into the repository waits for a member to
// start it: when the default branch's /cobranch.yaml leaves repository.outsidePushes at wait, and the pusher is
// outside the organization, as pushedFromOutside tells
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "The outside-push gate").
func waitsForMember(ctx context.Context, q *queries.Queries, repoID, pusherID uuid.UUID) (bool, error) {
	main, err := mainSettings(ctx, q, repoID)
	if err != nil || main.Repository.OutsidePushes == jobs.OutsideRun {
		return false, err
	}
	return pushedFromOutside(ctx, q, repoID, pusherID)
}

// pushedFromOutside reports whether a push by pusherID into the repository came from outside its organization: when
// the pusher is Anonymous, a user who isn't a member of the organization, or gone. Members, API keys, agents and jobs
// push from inside.
func pushedFromOutside(ctx context.Context, q *queries.Queries, repoID, pusherID uuid.UUID) (bool, error) {
	repo, err := q.RepositoryByID(ctx, repoID)
	if err != nil {
		return false, fmt.Errorf("reading the repository: %w", err)
	}
	standing, err := q.PrincipalStanding(ctx, repo.OrgID, pusherID)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading who pushed: %w", err)
	}
	return standing.Kind == "anonymous" || (standing.Kind == "user" && !standing.Member), nil
}

// newRun is a run queueRun queues: of job, for event, at its commit in the organization; waiting for a member when
// wait is true; within the permissions of the repository role ceiling names. A re-run also names the run its attempts
// started from, its attempt, and who re-ran it.
type newRun struct {
	orgID   uuid.UUID
	event   jobs.Event
	job     jobs.Job
	wait    bool
	ceiling string
	attempt int32
	rerunOf *uuid.UUID
	by      *uuid.UUID
}

// queueRun queues one run of a job and answers its number, unless one of its runs that hasn't ended is at the same
// commit already, whose file, and so whose job, is the same: one waiting for a member gives way to one that doesn't.
// Nor does it queue a run of a job that ran in the chain of runs that caused it. It supersedes the job's runs that
// haven't ended on the same ref, but for those queued or running in a queue, which wait their turn, and records the run
// (recordRun).
func queueRun(ctx context.Context, q *queries.Queries, r newRun) (int64, error) {
	jobID, err := jobPrincipal(ctx, q, r.orgID, r.event.RepoID, r.job.Name)
	if err != nil {
		return 0, err
	}
	if looped, err := inChain(ctx, q, r.event.CauseRunID, jobID); err != nil || looped {
		return 0, err
	}
	active, err := q.ActiveRunAt(ctx, jobID, r.event.SHA)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return 0, fmt.Errorf("finding job %s's runs at %s: %w", r.job.Name, r.event.SHA, err)
	case jobs.State(active.State) != jobs.StateWaiting || r.wait:
		return 0, nil
	}
	number, err := q.NextRunNumber(ctx, r.event.RepoID)
	if err != nil {
		return 0, fmt.Errorf("numbering the run: %w", err)
	}
	if active.ID != uuid.Nil {
		if err := q.EndRun(ctx, string(jobs.StateCancelled), fmt.Sprintf("superseded by #%d", number), active.ID); err != nil {
			return 0, fmt.Errorf("superseding a waiting run of job %s: %w", r.job.Name, err)
		}
	}
	if err := supersede(ctx, q, r, jobID, number); err != nil {
		return 0, err
	}
	return number, recordRun(ctx, q, r, jobID, number)
}

// inChain reports whether the job ran in the chain of runs that ends with cause: the run whose annotation triggered
// this one, the run that triggered that, and so on back. A job never runs twice in one chain, so a cycle stops where it
// would repeat.
func inChain(ctx context.Context, q *queries.Queries, cause, jobID uuid.UUID) (bool, error) {
	if cause == uuid.Nil {
		return false, nil
	}
	looped, err := q.RunChainHasJob(ctx, jobID, cause)
	return looped, wrapIf(err, "following the chain of runs")
}

// recordRun records the run of the job its principal names, numbered number, with the job's annotation set on its
// commit: Waiting, Queued, waiting its turn in its queue, or Failed when the job lists more than its ceiling or another
// principal holds its annotation there.
func recordRun(ctx context.Context, q *queries.Queries, r newRun, jobID uuid.UUID, number int64) error {
	state, reason, err := initialState(ctx, q, r)
	if err != nil {
		return err
	}
	annotation, err := runAnnotation(ctx, q, r.event.RepoID, r.job.Queue, state, reason)
	if err != nil {
		return err
	}
	takenBy, err := setJobAnnotation(ctx, q, r.orgID, jobID, r.event.RepoID, r.event.SHA, r.job.Name, annotation)
	switch {
	case err != nil:
		return err
	case takenBy != "":
		state, reason = jobs.StateFailed, "another principal, "+takenBy+", holds annotation "+r.job.Name+" on this commit"
	}
	return insertRun(ctx, q, r, jobID, number, state, reason)
}

// initialState is the state a run starts in: Failed when its job lists permissions beyond its ceiling, Waiting when
// it waits for a member, and Queued otherwise; with the reason.
func initialState(ctx context.Context, q *queries.Queries, r newRun) (jobs.State, string, error) {
	allowedPermissions, err := q.RepositoryRolePermissions(ctx, r.ceiling)
	if errors.Is(err, pgx.ErrNoRows) {
		return jobs.StateFailed, "repository.jobs.ceiling names no repository role: " + r.ceiling, nil
	}
	if err != nil {
		return "", "", fmt.Errorf("reading the jobs' ceiling: %w", err)
	}
	for _, p := range r.job.Permissions {
		if !slices.Contains(allowedPermissions, p) {
			return jobs.StateFailed, fmt.Sprintf("the job lists %s, beyond its ceiling, %s", p, r.ceiling), nil
		}
	}
	if r.wait {
		return jobs.StateWaiting, reasonWaiting, nil
	}
	return jobs.StateQueued, "", nil
}

// reasonWaiting is why a run of a tip pushed from outside the organization waits.
const reasonWaiting = "waits for a member to start it"

// runAnnotation is what a run's job's annotation says of a run that is about to reach state, for reason, before it
// does: annotationOfState's, unless it joins queue, which holds runs already, so it waits its turn there.
func runAnnotation(ctx context.Context, q *queries.Queries, repoID uuid.UUID, queue string, state jobs.State, reason string) (code.AnnotationInput, error) {
	if state != jobs.StateQueued || queue == "" {
		return annotationOfState(state, reason), nil
	}
	held, err := q.QueueHoldsRuns(ctx, repoID, queue)
	if err != nil {
		return code.AnnotationInput{}, fmt.Errorf("reading queue %s: %w", queue, err)
	}
	if !held {
		return annotationOfState(state, reason), nil
	}
	return code.AnnotationInput{Status: code.AnnotationPending, Summary: "Waits its turn in queue " + queue}, nil
}

// annotationOfState is what a run's job's annotation says of a run that just reached state, for reason.
func annotationOfState(state jobs.State, reason string) code.AnnotationInput {
	switch state {
	case jobs.StateQueued:
		return code.AnnotationInput{Status: code.AnnotationPending, Summary: "Queued"}
	case jobs.StateWaiting:
		return code.AnnotationInput{Status: code.AnnotationPending, Summary: capitalize(reason)}
	case jobs.StateRunning:
		return code.AnnotationInput{Status: code.AnnotationInProgress, Summary: "Running"}
	case jobs.StateSucceeded:
		return code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: capitalize(reason)}
	}
	return code.AnnotationInput{Status: code.AnnotationFailed, Summary: capitalize(reason)}
}

// capitalize starts s with a capital letter, as an annotation's summary does.
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
