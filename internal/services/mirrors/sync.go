package mirrors

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/secrets"
)

// Claimed is a mirror a worker holds to sync, with what its claim knows.
type Claimed struct {
	Mirror
	// Generation is the generation its repository was at when it was claimed, which its sync carries.
	Generation int64
	// SyncedGeneration is the generation its last sync carried; 0 for a mirror that never synced onto its remote.
	SyncedGeneration int64
	// Attempts counts its syncs that failed since the last that succeeded.
	Attempts int
	// LeaseUntil is when the claim ends, and names the claim to Finish.
	LeaseUntil time.Time
	// ConfirmedPlanID names the plan someone confirmed for it; empty when nobody did.
	ConfirmedPlanID string
	// Trigger is what made it due.
	Trigger Trigger
	// RemoteRefs is what its last listing found on its remote, by ref: what the last sync left there. Nil for a
	// remote no sync has left anything on yet.
	RemoteRefs map[string]string
	// OrgSlug and RepoSlug name its repository in the Console's paths, which a GitHub mirror's description points to.
	OrgSlug, RepoSlug string
	// RepoDeleting is whether its repository is being deleted, by itself or with its organization: a GitHub mirror
	// being deleted then archives its repository, rather than only let it go.
	RepoDeleting bool
}

// Trigger is what made a mirror due its sync.
type Trigger string

// The triggers of a sync: a change to the repository's refs, the reconciler's schedule, a person's Sync now, and a
// change to the mirror itself, its creation included.
const (
	TriggerPush      Trigger = "push"
	TriggerReconcile Trigger = "reconcile"
	TriggerRequest   Trigger = "request"
	TriggerChange    Trigger = "change"
)

// Drift is a ref of a remote that someone else wrote: Expected is the SHA the mirror's last sync left it at and
// Found the one it holds now, git.ZeroSHA for a ref the sync left absent or found deleted.
type Drift struct {
	Ref      string
	Expected string
	Found    string
}

// Outcome is how a sync ended.
type Outcome struct {
	// Synced is whether the remote holds what the repository held at the claim's generation.
	Synced bool
	// Checked is whether the sync listed the remote, whatever came of it.
	Checked bool
	// Reason says why a sync failed; empty for one that didn't.
	Reason string
	// DueAt is when the mirror is due again: a failed sync's next attempt, or the reconciler's next check of one in
	// sync; zero leaves the mirror until someone changes it.
	DueAt time.Time
	// Waiting is whether the sync left the mirror waiting for someone to confirm Plan, which it didn't carry out.
	Waiting bool
	Plan    []Command
	// Paused is whether the sync paused the mirror, for Reason, until someone resumes it.
	Paused bool
	// StartedAt is when the sync began.
	StartedAt time.Time
	// Pushed is the commands the sync ran on the remote.
	Pushed []Command
	// Drift is what the sync found that someone else wrote to the remote since the last one.
	Drift []Drift
	// RemoteRefs is what the sync knows the remote to hold now, by ref, when that is news: nil keeps what the mirror
	// has.
	RemoteRefs map[string]string
	// Protection is what the host's adapter found of the remote's protection, with the reason it is Broken; empty for
	// a sync that didn't inspect it, which keeps the mirror's.
	Protection       Protection
	ProtectionReason string
	// Removed is whether a mirror being deleted may go now, its remote let go: with Reason empty once the host's
	// adapter undid its protection, and otherwise saying why the remote keeps it.
	Removed bool
}

// Result is how a sync ended, as the mirror's history keeps it.
type Result string

// The results of a sync: the remote holds what the repository held, the sync failed, or it left the mirror waiting
// for someone to confirm its plan.
const (
	ResultSynced  Result = "synced"
	ResultFailed  Result = "failed"
	ResultWaiting Result = "waiting"
)

// Result is how the sync ended.
func (o Outcome) Result() Result {
	switch {
	case o.Synced:
		return ResultSynced
	case o.Waiting:
		return ResultWaiting
	}
	return ResultFailed
}

// Counts counts the refs the sync created, moved and deleted on the remote.
func (o Outcome) Counts() (createdCount, movedCount, deletedCount int) {
	for _, c := range o.Pushed {
		switch {
		case c.Old == git.ZeroSHA:
			createdCount++
		case c.New == git.ZeroSHA:
			deletedCount++
		default:
			movedCount++
		}
	}
	return createdCount, movedCount, deletedCount
}

// HistoryTTL is how long a mirror's history keeps a sync.
const HistoryTTL = 30 * 24 * time.Hour

// SyncCursor is a point in a mirror's history, which a page starts before: a sync's end and its ID, which orders those
// that ended together. The zero cursor is after the newest.
type SyncCursor struct {
	FinishedAt time.Time
	ID         uuid.UUID
}

// SyncPage is a page of a mirror's history, newest first, and where its next page starts; the zero cursor after the
// last.
type SyncPage struct {
	Syncs []PastSync
	Next  SyncCursor
}

// DefaultSyncPage and MaxSyncPage are how many syncs a page of a mirror's history holds unasked, and at most.
const (
	DefaultSyncPage = 30
	MaxSyncPage     = 100
)

// PastSync is a sync in a mirror's history: one that pushed, found drift, failed or left the mirror waiting.
type PastSync struct {
	ID      uuid.UUID
	Trigger Trigger
	// Generation is the generation of the repository the sync carried.
	Generation            int64
	StartedAt, FinishedAt time.Time
	// CreatedCount, MovedCount and DeletedCount count the refs it created, moved and deleted on the remote.
	CreatedCount, MovedCount, DeletedCount int
	// Drift is what it found that someone else wrote to the remote.
	Drift  []Drift
	Result Result
	// Reason says why it failed or waits; empty for one that synced.
	Reason string
}

// Recorded reports whether the sync is one the mirror's history keeps: any but a check that found the remote as it
// should be.
func (o Outcome) Recorded() bool {
	return !o.Synced || len(o.Pushed) > 0 || len(o.Drift) > 0
}

// SyncStore is what the database keeps for the mirror worker.
type SyncStore interface {
	// Claim claims the active mirror that has been due longest and that no worker holds, for lease, and reports
	// whether there was one.
	Claim(ctx context.Context, lease time.Duration) (Claimed, bool, error)
	// Finish records how the sync of a claimed mirror ended, and reports whether the claim still held: a mirror
	// re-aimed, paused or deleted meanwhile, or claimed again once its lease ended, keeps what it has.
	Finish(ctx context.Context, c Claimed, o Outcome) (bool, error)
}

// Snapshots reads a repository's refs and packs at one moment: git.Service.
type Snapshots interface {
	Snapshot(ctx context.Context, repoID uuid.UUID) (git.Snapshot, error)
}

// Credentials hands a principal the secrets it may read: secrets.Service.
type Credentials interface {
	Receive(ctx context.Context, principalID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]secrets.Received, error)
}

// Target is where a sync pushes, and what it signs in with and trusts the remote by.
type Target struct {
	// URL is the remote, over HTTPS or SSH, without credentials.
	URL      string
	Username string
	// Credential is the token of an HTTPS remote's user, or the private key of an SSH remote's.
	Credential []byte
	// SSHHostKey is the public key an SSH remote must present.
	SSHHostKey string
	// CACertificate is the PEM certificates an HTTPS remote's own is checked against, besides the system's.
	CACertificate string
	// Limits are what the remote's host takes, which the push keeps within.
	Limits Limits
}

// Remotes reaches the remotes: it lists the refs one holds, and pushes a repository's objects with the commands that
// move its refs. Both fail with a *RemoteError for what the remote, or the way to it, refuses.
type Remotes interface {
	// List lists every ref the remote holds.
	List(ctx context.Context, t Target) ([]git.Ref, error)
	// Push runs commands on the remote, all or none where the remote can, from the repository's snapshot: each moves
	// a ref only if it is still where its command found it. remoteRefs are the refs the remote held when the commands
	// were planned, whose history it needn't be sent. It keeps within the target's limits: a file larger than the host
	// takes fails it before anything is sent, and more than the host takes in one push goes in steps first.
	Push(ctx context.Context, t Target, repoID uuid.UUID, snapshot git.Snapshot, commands []Command, remoteRefs map[string]string) error
}

// RemoteError is a sync the remote, or the way to it, refused: its message is for whoever manages the mirror.
type RemoteError struct {
	Message string
	// Moved is whether the remote's refs moved between their listing and the push, or the push's own steps did before
	// it stopped, which the next sync takes up at once.
	Moved bool
}

func (e *RemoteError) Error() string { return e.Message }

// Command moves one ref of a remote from Old to New: git.ZeroSHA as Old creates it, as New deletes it.
type Command struct {
	Ref      string
	Old, New string
}

// reserved reports whether ref is in one of the namespaces a remote's host keeps for itself, which a mirror leaves alone.
func reserved(ref string, namespaces []string) bool {
	return slices.ContainsFunc(namespaces, func(prefix string) bool { return strings.HasPrefix(ref, prefix) })
}

// Plan lists the commands that leave the remote holding wanted and nothing else: a create or a move for each ref it
// lacks or holds elsewhere, a delete for each it holds and the repository doesn't, by ref. Every ref of the remote is
// the mirror's but those in reservedNamespaces, which its host keeps for itself (Host.ReservedNamespaces).
func Plan(wanted, remote []git.Ref, reservedNamespaces []string) []Command {
	held := map[string]string{}
	for _, r := range remote {
		if !reserved(r.Name, reservedNamespaces) {
			held[r.Name] = r.SHA
		}
	}
	var commands []Command
	for _, r := range wanted {
		if reserved(r.Name, reservedNamespaces) {
			continue
		}
		old, found := held[r.Name]
		delete(held, r.Name)
		switch {
		case !found:
			commands = append(commands, Command{Ref: r.Name, Old: git.ZeroSHA, New: r.SHA})
		case old != r.SHA:
			commands = append(commands, Command{Ref: r.Name, Old: old, New: r.SHA})
		}
	}
	for ref, old := range held {
		commands = append(commands, Command{Ref: ref, Old: old, New: git.ZeroSHA})
	}
	slices.SortFunc(commands, func(a, b Command) int { return strings.Compare(a.Ref, b.Ref) })
	return commands
}

// held is refs by name, without those in reservedNamespaces.
func held(refs []git.Ref, reservedNamespaces []string) map[string]string {
	out := make(map[string]string, len(refs))
	for _, r := range refs {
		if !reserved(r.Name, reservedNamespaces) {
			out[r.Name] = r.SHA
		}
	}
	return out
}

// FindDrift lists what someone else wrote to a remote: each ref that remote holds elsewhere than left, what the
// mirror's last sync left there, unless it is where wanted has it, which nobody needs to repair and a sync whose
// result was lost leaves too. Sorted by ref; nil for a remote no sync has left anything on.
func FindDrift(left, remote, wanted map[string]string) []Drift {
	if left == nil {
		return nil
	}
	var drift []Drift
	for ref, found := range remote {
		if expected, known := left[ref]; ref != StepRef && found != wanted[ref] && (!known || expected != found) {
			drift = append(drift, Drift{Ref: ref, Expected: cmp.Or(expected, git.ZeroSHA), Found: found})
		}
	}
	for ref, expected := range left {
		if _, found := remote[ref]; !found && wanted[ref] != "" {
			drift = append(drift, Drift{Ref: ref, Expected: expected, Found: git.ZeroSHA})
		}
	}
	slices.SortFunc(drift, func(a, b Drift) int { return strings.Compare(a.Ref, b.Ref) })
	return drift
}

// taken is what a remote that held before holds once it took the commands among attempted that after, its listing
// since, shows it at: what a push that failed left there of the mirror's own, without what anyone else wrote
// meanwhile.
func taken(before, after map[string]string, attempted []Command) map[string]string {
	out := maps.Clone(before)
	for _, c := range attempted {
		switch sha, found := after[c.Ref]; {
		case c.New == git.ZeroSHA && !found:
			delete(out, c.Ref)
		case c.New != git.ZeroSHA && sha == c.New:
			out[c.Ref] = c.New
		}
	}
	return out
}

// overwrites reports whether commands change anything a remote already holds: a move or a delete, but of the step
// ref, which is the mirror's own.
func overwrites(commands []Command) bool {
	return slices.ContainsFunc(commands, func(c Command) bool { return c.Old != git.ZeroSHA && c.Ref != StepRef })
}

// PlanID names what of a remote commands overwrite: the refs they move or delete, each at what the remote holds, but
// the step ref. A confirmation of a plan names it, so it stands while the remote holds the same there, whatever the
// repository gains meanwhile, and falls once the remote, or what the plan would take from it, changes.
func PlanID(commands []Command) string {
	hash := sha256.New()
	for _, c := range commands {
		if c.Old != git.ZeroSHA && c.Ref != StepRef {
			_, _ = fmt.Fprintf(hash, "%s %s\n", c.Ref, c.Old) // a hash's Write never fails
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// The reasons a sync fails for before it reaches its remote.
const (
	reasonNoSecret   = "The mirror's secret was deleted: give it another."
	reasonNotGranted = "The mirror may not read its secret: someone who may grant secrets grants it Secret reader on it."
	reasonNotEmpty   = "The remote already holds refs that the first sync would move or delete: confirm its plan, or aim the mirror at an empty repository."
	reasonNotEqual   = "The remote doesn't hold what was pushed to it."
	reasonOutlasted  = "The push takes longer than one sync: the next sync carries on from what this one sent."
	reasonDrifted    = "Someone else wrote to the remote, and the mirror pauses on drift: confirm its plan to put the remote back."
	reasonNoApp      = "The installation has no GitHub App to push with: its operator sets one in the Back-office."
	reasonNotOnApp   = "The installation's GitHub App is no longer installed on this repository, or was suspended: install it again on GitHub."
	reasonMadePublic = "Someone made the repository public on GitHub, where this private mirror would publish what it pushes: Cobranch paused " +
		"the mirror before its next push and made the repository private again. Check what it showed while public, then resume the mirror."
	reasonStillPublic = "Someone made the repository public on GitHub, where this private mirror would publish what it pushes: Cobranch paused " +
		"the mirror before its next push, and couldn't make the repository private again. Make it private on GitHub, or the mirror public, then resume it."
	reasonMaybePublic = "Someone made the repository public on GitHub, where this private mirror would publish what it pushes: Cobranch paused " +
		"the mirror before its next push and asked GitHub to make the repository private again, but GitHub couldn't say whether it is. Make sure " +
		"it is private on GitHub, or make the mirror public, then resume it."
)

// SyncSettings is how the mirror worker syncs.
type SyncSettings struct {
	// Lease is how long a worker holds a mirror. A sync stops before it ends, so no other worker syncs the mirror
	// meanwhile: one that takes longer, as a push in steps of a large history may, carries on in the next.
	Lease time.Duration
	// RetryMin and RetryMax bound the wait before a failed sync's next attempt, which doubles with each failure.
	RetryMin, RetryMax time.Duration
	// ReconcileInterval is how long a mirror in sync waits for its next check, a tenth more or less so that mirrors
	// don't sync at once.
	ReconcileInterval time.Duration
	// ConsoleURL is where the Console serves, whose page of a repository its GitHub mirrors' descriptions and
	// homepages point to; empty names the repository by its path alone.
	ConsoleURL string
}

// Syncer syncs the mirrors that are due, one at a time: the mirror worker's domain.
type Syncer struct {
	store       SyncStore
	snapshots   Snapshots
	credentials Credentials
	remotes     Remotes
	settings    SyncSettings
	now         func() time.Time
	// spread picks where in [0, 1) a mirror's next check falls within the tenth around the interval.
	spread func() float64
	// github reaches GitHub as the installation's App, for its mirrors' tokens.
	github gitHubAccess
}

// NewSyncer returns a Syncer over store, reading repositories from snapshots and credentials as each mirror's own
// principal, and reaching the remotes through remotes.
func NewSyncer(store SyncStore, snapshots Snapshots, credentials Credentials, remotes Remotes, settings SyncSettings) *Syncer {
	return &Syncer{store: store, snapshots: snapshots, credentials: credentials, remotes: remotes, settings: settings, now: time.Now,
		spread: rand.Float64}
}

// WithGitHub has the syncer push to GitHub mirrors with tokens of the installation's GitHub App, which apps reads and
// opener opens, minted through github; without it, a GitHub mirror fails, waiting for an App.
func (s *Syncer) WithGitHub(apps GitHubApps, opener Opener, github GitHub) *Syncer {
	s.github = gitHubAccess{apps: apps, opener: opener, github: github}
	return s
}

// Process syncs the mirror that has been due longest, or lets the remote of one being deleted go, and reports whether
// one was due. A sync that fails is the mirror's own, recorded on it for whoever manages it; Process fails only when
// the database does.
func (s *Syncer) Process(ctx context.Context) (processed bool, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Syncer.Process")
	defer span.End()
	defer func() { record(span, err) }()
	claimed, found, err := s.store.Claim(ctx, s.settings.Lease)
	if err != nil {
		return false, fmt.Errorf("claiming a mirror: %w", err)
	}
	if !found {
		return false, nil
	}
	span.SetAttributes(orgAttr(claimed.OrgID), repoAttr(claimed.RepoID), mirrorAttr(claimed.ID))
	startedAt := s.now()
	syncCtx, cancel := context.WithTimeout(ctx, s.settings.Lease-s.settings.Lease/10)
	outcome := s.sync(syncCtx, claimed)
	cancel()
	outcome.StartedAt = startedAt
	span.SetAttributes(attribute.Bool("cobranch.mirror.synced", outcome.Synced), attribute.Bool("cobranch.mirror.removed", outcome.Removed))
	held, err := s.store.Finish(ctx, claimed, outcome)
	if err != nil {
		return true, fmt.Errorf("recording the sync of mirror %s: %w", claimed.ID, err)
	}
	if !held {
		trace.SpanFromContext(ctx).AddEvent("the mirror changed while it synced")
	}
	return true, nil
}

// sync syncs one claimed mirror, or lets the remote of one being deleted go, and says how it ended.
func (s *Syncer) sync(ctx context.Context, c Claimed) Outcome {
	if c.State == StateDeleting {
		return s.remove(ctx, c)
	}
	target, reason, err := s.target(ctx, c)
	if err != nil {
		return s.failed(ctx, c, false, err)
	}
	if reason != "" {
		return Outcome{Reason: reason, DueAt: s.now().Add(s.settings.RetryMax)}
	}
	snapshot, err := s.snapshots.Snapshot(ctx, c.RepoID)
	if err != nil {
		return s.failed(ctx, c, false, fmt.Errorf("reading the repository: %w", err))
	}
	snapshot.Refs = mirrored(snapshot.Refs)
	listed, err := s.remotes.List(ctx, target)
	if err != nil {
		return s.failed(ctx, c, false, err)
	}
	reservedNamespaces := c.Host.ReservedNamespaces()
	remote, wanted := held(listed, reservedNamespaces), held(snapshot.Refs, reservedNamespaces)
	if c.Host == HostGitHub && c.Visibility == VisibilityPrivate {
		if o, private := s.stillPrivate(ctx, c, wanted); !private {
			return o
		}
	}
	commands := Plan(snapshot.Refs, listed, reservedNamespaces)
	drift := FindDrift(c.RemoteRefs, remote, wanted)
	confirmed := PlanID(commands) == c.ConfirmedPlanID
	switch {
	case c.SyncedGeneration == 0 && c.SyncedAt.IsZero() && overwrites(commands) && !confirmed:
		return Outcome{Checked: true, Waiting: true, Plan: commands, Reason: reasonNotEmpty}
	case len(drift) > 0 && c.OnDrift == OnDriftPause && !confirmed:
		// The mirror keeps what its last sync left, not what the remote holds now: whatever makes it active again
		// short of confirming this plan, a resume or a new credential, then finds the same drift and waits again.
		return Outcome{Checked: true, Waiting: true, Plan: commands, Reason: reasonDrifted, Drift: drift}
	}
	if len(commands) > 0 {
		if o, ok := s.push(ctx, c, target, snapshot, commands, remote, drift); !ok {
			return o
		}
	}
	o := Outcome{Synced: true, Checked: true, Pushed: commands, Drift: drift, DueAt: s.nextCheck(), RemoteRefs: news(wanted, c)}
	if inspects(c) {
		o.Protection, o.ProtectionReason = s.protect(ctx, c, wanted)
	}
	return o
}

// mirrored is refs without the hidden branches, such as a merge queue's candidates, which a mirror never copies.
func mirrored(refs []git.Ref) []git.Ref {
	return slices.DeleteFunc(slices.Clone(refs), func(r git.Ref) bool {
		name, isBranch := git.Branch(r.Name)
		return isBranch && git.Hidden(name)
	})
}

// news is refs when it isn't what c already knows its remote to hold, and nil when it is.
func news(refs map[string]string, c Claimed) map[string]string {
	if c.RemoteRefs != nil && maps.Equal(refs, c.RemoteRefs) {
		return nil
	}
	return refs
}

// push runs commands on c's remote, which held remote, and checks the remote then holds the snapshot's refs. It
// reports whether it does, and otherwise how the sync failed: with the drift found before the push, and what of the
// push the remote took all the same, so that the next sync tells it from what someone else wrote.
func (s *Syncer) push(ctx context.Context, c Claimed, target Target, snapshot git.Snapshot, commands []Command, remote map[string]string, drift []Drift) (Outcome, bool) {
	reservedNamespaces := c.Host.ReservedNamespaces()
	pushErr := s.remotes.Push(ctx, target, c.RepoID, snapshot, commands, remote)
	if pushErr != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// The sync ran out of its lease: the steps it sent stay on the remote, and the next sync carries on from them.
		pushErr = &RemoteError{Message: reasonOutlasted, Moved: true}
	}
	listed, listErr := s.remotes.List(ctx, target)
	if pushErr == nil && listErr == nil && len(Plan(snapshot.Refs, listed, reservedNamespaces)) == 0 {
		return Outcome{}, true
	}
	err := pushErr
	if err == nil {
		err = listErr
	}
	if err == nil {
		err = &RemoteError{Message: reasonNotEqual, Moved: true}
	}
	o := s.failed(ctx, c, true, err)
	o.Drift = drift
	if listErr == nil {
		remote = taken(remote, held(listed, reservedNamespaces), commands)
	}
	if listErr == nil || len(drift) > 0 {
		o.RemoteRefs = news(remote, c)
	}
	return o, false
}

// nextCheck is when a mirror found in sync now is due its next check: the reconcile interval on, a tenth more or less.
func (s *Syncer) nextCheck() time.Time {
	interval := s.settings.ReconcileInterval
	return s.now().Add(interval - interval/10 + time.Duration(s.spread()*float64(interval/5)))
}

// target is where c pushes, with its credential as its own principal receives it, or a GitHub mirror's installation
// mints it; or the reason it can't sync yet, which waits for a person.
func (s *Syncer) target(ctx context.Context, c Claimed) (Target, string, error) {
	if c.Host == HostGitHub {
		return s.gitHubTarget(ctx, c)
	}
	if c.SecretID == uuid.Nil {
		return Target{}, reasonNoSecret, nil
	}
	received, err := s.credentials.Receive(ctx, c.PrincipalID, []uuid.UUID{c.SecretID})
	var refused *secrets.RefusedError
	switch {
	case errors.As(err, &refused) && refused.Missing:
		return Target{}, reasonNoSecret, nil
	case errors.As(err, &refused):
		return Target{}, reasonNotGranted, nil
	case err != nil:
		return Target{}, "", fmt.Errorf("receiving the mirror's secret: %w", err)
	}
	return Target{URL: c.URL, Username: c.Username, Credential: received[c.SecretID].Value, SSHHostKey: c.SSHHostKey,
		CACertificate: c.CACertificate, Limits: c.Host.Limits()}, "", nil
}

// gitHubTarget is the GitHub repository c pushes to, with a token of the App's installation for it alone; or the reason
// it can't sync, which waits for its operator or the repository's owner on GitHub.
func (s *Syncer) gitHubTarget(ctx context.Context, c Claimed) (Target, string, error) {
	app, err := s.github.app(ctx)
	switch {
	case errors.Is(err, ErrNoGitHubApp):
		return Target{}, reasonNoApp, nil
	case err != nil:
		return Target{}, "", err
	}
	token, err := s.github.github.Token(ctx, app, c.GitHubInstallationID, c.GitHubRepositoryID)
	var refused *GitHubError
	switch {
	case errors.Is(err, ErrGitHubNotInstalled):
		return Target{}, reasonNotOnApp, nil
	case errors.As(err, &refused):
		return Target{}, "", &RemoteError{Message: refused.Message}
	case err != nil:
		return Target{}, "", fmt.Errorf("minting the GitHub App's token: %w", err)
	}
	return Target{URL: c.URL, Username: c.Username, Credential: []byte(token), Limits: c.Host.Limits()}, "", nil
}

// failed is the outcome of a sync that err ended: the remote's own refusal is the mirror's reason, anything else is
// logged and named no further; either way it tries again, later after each failure, or at once when the remote moved
// under it.
func (s *Syncer) failed(ctx context.Context, c Claimed, checked bool, err error) Outcome {
	o := Outcome{Checked: checked, Reason: "The sync failed inside Cobranch; its operator's logs say why."}
	wait := min(s.settings.RetryMin<<min(c.Attempts, 16), s.settings.RetryMax)
	var remote *RemoteError
	if errors.As(err, &remote) {
		o.Reason = remote.Message
		if remote.Moved {
			wait = 0
		}
	} else {
		slog.ErrorContext(ctx, "Syncing a mirror failed", "error", err, "mirror", c.ID)
	}
	o.DueAt = s.now().Add(wait)
	return o
}

// Standing is where a mirror stands for whoever operates the installation: a waiting, paused or deleting one by its
// state, a public one that waits for its repository's publication check as checking, any other active one by its sync.
type Standing string

// The standings of a mirror.
const (
	StandingInSync   Standing = "in_sync"
	StandingPending  Standing = "pending"
	StandingSyncing  Standing = "syncing"
	StandingFailed   Standing = "failed"
	StandingWaiting  Standing = "waiting"
	StandingPaused   Standing = "paused"
	StandingDeleting Standing = "deleting"
	// StandingChecking is an active mirror on a public remote whose repository's newest publication check isn't clean,
	// which it waits for.
	StandingChecking Standing = "checking"
)

// Standings is the installation's mirrors, counted by where they stand and, but those being deleted, by their remotes'
// protection, and how long the active one furthest behind its repository has been: zero when none is behind.
type Standings struct {
	MirrorCounts     map[Standing]int64
	ProtectionCounts map[Protection]int64
	Lag              time.Duration
}
