package mirrors

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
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
	// ConfirmedPlanID names the plan someone confirmed for its first sync; empty when nobody did.
	ConfirmedPlanID string
}

// Outcome is how a sync ended.
type Outcome struct {
	// Synced is whether the remote holds what the repository held at the claim's generation.
	Synced bool
	// Checked is whether the sync listed the remote, whatever came of it.
	Checked bool
	// Reason says why a sync failed; empty for one that didn't.
	Reason string
	// RetryAt is when a failed sync is due again; zero leaves the mirror until someone changes it.
	RetryAt time.Time
	// Waiting is whether the sync left the mirror waiting for someone to confirm Plan, which it didn't carry out.
	Waiting bool
	Plan    []Command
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
}

// Remotes reaches the remotes: it lists the refs one holds, and pushes a repository's objects with the commands that
// move its refs. Both fail with a *RemoteError for what the remote, or the way to it, refuses.
type Remotes interface {
	// List lists every ref the remote holds.
	List(ctx context.Context, t Target) ([]git.Ref, error)
	// Push runs commands on the remote, all or none where the remote can, from the repository's snapshot: each moves
	// a ref only if it is still where its command found it.
	Push(ctx context.Context, t Target, repoID uuid.UUID, snapshot git.Snapshot, commands []Command) error
}

// RemoteError is a sync the remote, or the way to it, refused: its message is for whoever manages the mirror.
type RemoteError struct {
	Message string
	// Moved is whether the remote's refs moved between their listing and the push, which the next sync takes up at
	// once.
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

// overwrites reports whether commands change anything a remote already holds: a move or a delete.
func overwrites(commands []Command) bool {
	return slices.ContainsFunc(commands, func(c Command) bool { return c.Old != git.ZeroSHA })
}

// PlanID names what of a remote commands overwrite: the refs they move or delete, each at what the remote holds. A
// confirmation of a plan names it, so it stands while the remote holds the same there, whatever the repository gains
// meanwhile, and falls once the remote, or what the plan would take from it, changes.
func PlanID(commands []Command) string {
	hash := sha256.New()
	for _, c := range commands {
		if c.Old != git.ZeroSHA {
			_, _ = fmt.Fprintf(hash, "%s %s\n", c.Ref, c.Old) // a hash's Write never fails
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// The reasons a sync fails for before it reaches its remote.
const (
	reasonNoSecret   = "The mirror's secret was deleted: give it another."
	reasonNotGranted = "The mirror may not read its secret: someone who may grant secrets grants it Secret reader on it."
	reasonNotEmpty   = "The remote already holds branches or tags that the first sync would move or delete: confirm its plan, or aim the mirror at an empty repository."
	reasonNotEqual   = "The remote doesn't hold what was pushed to it."
)

// SyncSettings is how the mirror worker syncs.
type SyncSettings struct {
	// Lease is how long a worker holds a mirror: longer than a sync may take, so no other worker syncs it meanwhile.
	Lease time.Duration
	// RetryMin and RetryMax bound the wait before a failed sync's next attempt, which doubles with each failure.
	RetryMin, RetryMax time.Duration
}

// Syncer syncs the mirrors that are due, one at a time: the mirror worker's domain.
type Syncer struct {
	store       SyncStore
	snapshots   Snapshots
	credentials Credentials
	remotes     Remotes
	settings    SyncSettings
	now         func() time.Time
}

// NewSyncer returns a Syncer over store, reading repositories from snapshots and credentials as each mirror's own
// principal, and reaching the remotes through remotes.
func NewSyncer(store SyncStore, snapshots Snapshots, credentials Credentials, remotes Remotes, settings SyncSettings) *Syncer {
	return &Syncer{store: store, snapshots: snapshots, credentials: credentials, remotes: remotes, settings: settings, now: time.Now}
}

// Process syncs the mirror that has been due longest, and reports whether one was due. A sync that fails is the
// mirror's own, recorded on it for whoever manages it; Process fails only when the database does.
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
	outcome := s.sync(ctx, claimed)
	span.SetAttributes(attribute.Bool("cobranch.mirror.synced", outcome.Synced))
	held, err := s.store.Finish(ctx, claimed, outcome)
	if err != nil {
		return true, fmt.Errorf("recording the sync of mirror %s: %w", claimed.ID, err)
	}
	if !held {
		trace.SpanFromContext(ctx).AddEvent("the mirror changed while it synced")
	}
	return true, nil
}

// sync syncs one claimed mirror and says how it ended.
func (s *Syncer) sync(ctx context.Context, c Claimed) Outcome {
	target, reason, err := s.target(ctx, c)
	if err != nil {
		return s.failed(ctx, c, false, err)
	}
	if reason != "" {
		return Outcome{Reason: reason, RetryAt: s.now().Add(s.settings.RetryMax)}
	}
	snapshot, err := s.snapshots.Snapshot(ctx, c.RepoID)
	if err != nil {
		return s.failed(ctx, c, false, fmt.Errorf("reading the repository: %w", err))
	}
	remote, err := s.remotes.List(ctx, target)
	if err != nil {
		return s.failed(ctx, c, false, err)
	}
	commands := Plan(snapshot.Refs, remote, c.Host.ReservedNamespaces())
	if c.SyncedGeneration == 0 && c.SyncedAt.IsZero() && overwrites(commands) && PlanID(commands) != c.ConfirmedPlanID {
		return Outcome{Checked: true, Waiting: true, Plan: commands, Reason: reasonNotEmpty}
	}
	if len(commands) > 0 {
		if err := s.remotes.Push(ctx, target, c.RepoID, snapshot, commands); err != nil {
			return s.failed(ctx, c, true, err)
		}
		if remote, err = s.remotes.List(ctx, target); err != nil {
			return s.failed(ctx, c, true, err)
		}
		if left := Plan(snapshot.Refs, remote, c.Host.ReservedNamespaces()); len(left) > 0 {
			return s.failed(ctx, c, true, &RemoteError{Message: reasonNotEqual, Moved: true})
		}
	}
	return Outcome{Synced: true, Checked: true}
}

// target is where c pushes, with its credential as its own principal receives it; or the reason it can't sync yet,
// which waits for a person.
func (s *Syncer) target(ctx context.Context, c Claimed) (Target, string, error) {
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
		CACertificate: c.CACertificate}, "", nil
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
	o.RetryAt = s.now().Add(wait)
	return o
}
