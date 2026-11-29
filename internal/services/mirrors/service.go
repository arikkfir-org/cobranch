package mirrors

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/mirrors")

// Service runs mirrors: every operation checks its viewer's permissions through the authorizer first.
type Service struct {
	store Store
	authz *auth.Authorizer
	newID func() uuid.UUID
	// checks starts the publication checks that mirrors on public remotes wait on; nil refuses public mirrors.
	checks Checks
	// notifier says when an organization's mirrors may have changed, for those who follow them; nil, which never says,
	// leaves them to read again once a minute.
	notifier live.Notifier
	// github reaches GitHub as the installation's App; while it reaches nothing, a GitHub remote is mirrored as plain
	// Git.
	github gitHubAccess
}

// NewService returns a Service over store, checking permissions with authz.
func NewService(store Store, authz *auth.Authorizer) *Service {
	return &Service{store: store, authz: authz, newID: newID}
}

// Checks starts the publication check of a repository that a mirror on a public remote waits on, or answers its
// unfinished one: publication.Service.
type Checks interface {
	Begin(ctx context.Context, actor, orgID, repoID uuid.UUID) (publication.Check, bool, error)
}

// WithChecks has the service start, through c, the publication check each mirror on a public remote waits on; without
// it, a mirror can't be on a public remote.
func (s *Service) WithChecks(c Checks) *Service {
	s.checks = c
	return s
}

// WithNotifier has the service's followers read the mirrors again as soon as n says their organization's changed;
// without it, they read them once a minute.
func (s *Service) WithNotifier(n live.Notifier) *Service {
	s.notifier = n
	return s
}

// WithGitHub has the service add mirrors on GitHub through the installation's GitHub App, which apps reads and opener
// opens, reaching GitHub through github; without it, a GitHub remote is mirrored as plain Git.
func (s *Service) WithGitHub(apps GitHubApps, opener Opener, github GitHub) *Service {
	s.github = gitHubAccess{apps: apps, opener: opener, github: github}
	return s
}

// newID is a new mirror's ID, or its principal's: a version 7 UUID, or a random one if the clock can't give one.
func newID() uuid.UUID {
	if id, err := uuid.NewV7(); err == nil {
		return id
	}
	return uuid.New()
}

// Viewer is who an operation runs for: a signed-in user, or an API key.
type Viewer = auth.User

// read answers what v holds on the repository, for one who reads it: ErrNotFound otherwise.
func (s *Service) read(ctx context.Context, v Viewer, repoID uuid.UUID) ([]string, error) {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeRepository, repoID)
	if err != nil {
		return nil, fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	if !slices.Contains(permissions, repos.PermRead) {
		return nil, ErrNotFound
	}
	return permissions, nil
}

// manage answers what v holds on the repository, for one who manages its mirrors: ErrNotFound when v can't read it,
// auth.ErrForbidden without repo.mirrors.manage.
func (s *Service) manage(ctx context.Context, v Viewer, repoID uuid.UUID) ([]string, error) {
	permissions, err := s.read(ctx, v, repoID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(permissions, PermManage) {
		return nil, fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, PermManage)
	}
	return permissions, nil
}

// granted says whether the mirror's principal may read its secret; a GitHub mirror, which uses the installation's App,
// always may.
func (s *Service) granted(ctx context.Context, m Mirror) (bool, error) {
	if m.Host == HostGitHub {
		return true, nil
	}
	return s.holds(ctx, m.PrincipalID, secrets.PermRead, auth.ScopeSecret, m.SecretID)
}

// holds says whether the principal holds the permission at the scope; nobody holds any on uuid.Nil.
func (s *Service) holds(ctx context.Context, principalID uuid.UUID, permission string, scope auth.Scope, scopeID uuid.UUID) (bool, error) {
	if scopeID == uuid.Nil {
		return false, nil
	}
	err := s.authz.Can(ctx, principalID, permission, scope, scopeID)
	switch {
	case errors.Is(err, auth.ErrForbidden):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("checking %s: %w", permission, err)
	}
	return true, nil
}

// grants says whether v may let a mirror receive the secret, as granting Secret reader on it takes: org.grants.manage
// and secrets.read on the secret.
func (s *Service) grants(ctx context.Context, v Viewer, orgID, secretID uuid.UUID) (bool, error) {
	manages, err := s.holds(ctx, v.ID, orgs.PermGrantsManage, auth.ScopeOrganization, orgID)
	if err != nil || !manages {
		return false, err
	}
	return s.holds(ctx, v.ID, secrets.PermRead, auth.ScopeSecret, secretID)
}

// credential checks that the secret is one the repository's mirror may name: the organization's own, or the
// repository's.
func (s *Service) credential(ctx context.Context, orgID, repoID, secretID uuid.UUID) error {
	if secretID == uuid.Nil {
		return invalid("secretID", "mirror.secret_required", "a mirror names the secret that holds its token or its private key")
	}
	credential, err := s.store.Credential(ctx, orgID, secretID)
	switch {
	case errors.Is(err, ErrNotFound), err == nil && credential.RepoID != uuid.Nil && credential.RepoID != repoID:
		return invalid("secretID", "mirror.secret_invalid", "not a secret of this organization's or of this repository's")
	case err != nil:
		return fmt.Errorf("finding the secret: %w", err)
	}
	return nil
}

// publishes refuses a public remote to one without repo.manage: it publishes the repository, as making it public does.
func publishes(m Mirror, permissions []string) error {
	if m.Visibility == VisibilityPublic && !slices.Contains(permissions, repos.PermManage) {
		return fmt.Errorf("%w: a mirror on a public remote publishes the repository, which takes %s", auth.ErrForbidden, repos.PermManage)
	}
	return nil
}

// saved writes m through write and, when it puts m on a public remote (publishing), starts the publication check of
// its repository that m then waits on, unless one is unfinished, in one transaction: a write the store refuses starts
// no check, which would hold the repository's other public mirrors, and a check that can't start leaves no public
// mirror without one. The mirror publishes the repository, so it syncs only while the newest check is clean, and one
// newly public needs a check of the history as it is now. Its caller checked that v may publish the repository.
func (s *Service) saved(ctx context.Context, v Viewer, m Mirror, publishing bool, write func(ctx context.Context) (Mirror, error)) (Mirror, error) {
	switch {
	case !publishing || m.Visibility != VisibilityPublic:
		return write(ctx)
	case s.checks == nil:
		return Mirror{}, errors.New("this server starts no publication checks, which a mirror on a public remote waits on")
	}
	var out Mirror
	var writeErr error
	err := s.store.Transact(ctx, v.ID, func(ctx context.Context) error {
		if out, writeErr = write(ctx); writeErr != nil {
			return writeErr
		}
		if _, _, err := s.checks.Begin(ctx, v.ID, m.OrgID, m.RepoID); err != nil {
			return fmt.Errorf("starting the repository's publication check: %w", err)
		}
		return nil
	})
	switch {
	case writeErr != nil:
		return Mirror{}, writeErr
	case err != nil:
		return Mirror{}, fmt.Errorf("saving the mirror with its repository's publication check: %w", err)
	}
	// The check it started, or joined, is unfinished: the repository's newest, which the mirror waits for.
	out.PublicationCleared = false
	return out, nil
}

// StartPublicationChecks starts a publication check of each repository, in every organization, whose public mirror
// waits for one that nothing started, and answers how many it started. Adding a mirror on a public remote starts its
// check, but a server from before the checks doesn't, and while they roll out it may add one that then waits for a
// check nobody started: maintenance sweeps for them.
func (s *Service) StartPublicationChecks(ctx context.Context) (_ int64, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.StartPublicationChecks")
	defer span.End()
	defer func() { record(span, err) }()
	startedCount, err := s.store.StartPublicationChecks(ctx)
	if err != nil {
		return 0, fmt.Errorf("starting the publication checks public mirrors wait for: %w", err)
	}
	span.SetAttributes(attribute.Int64("cobranch.publication_check.started_count", startedCount))
	return startedCount, nil
}

// withGrants returns list with whether each mirror's principal may read its secret.
func (s *Service) withGrants(ctx context.Context, list []Mirror) ([]Mirror, error) {
	for i := range list {
		granted, err := s.granted(ctx, list[i])
		if err != nil {
			return nil, err
		}
		list[i].CredentialGranted = granted
	}
	return list, nil
}

// List lists the mirrors of the organization's repository, oldest first, never with their credentials; it takes
// repo.read.
func (s *Service) List(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ []Mirror, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.List", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.read(ctx, v, repoID); err != nil {
		return nil, err
	}
	list, err := s.store.List(ctx, orgID, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the mirrors: %w", err)
	}
	return s.withGrants(ctx, list)
}

// FollowList sends the mirrors List lists at once, then again each time they change, until ctx ends or a read fails,
// and then closes the channel: a mirror added, changed, synced or deleted shows to whoever follows them.
func (s *Service) FollowList(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ <-chan []Mirror, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.FollowList", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	lists, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Mirror, error) {
		return s.List(ctx, v, orgID, repoID)
	}, orgID)
	return lists, wrap("following the mirrors", err)
}

// mirror finds one of the repository's mirrors: ErrNotFound when it is another's.
func (s *Service) mirror(ctx context.Context, orgID, repoID, id uuid.UUID) (Mirror, error) {
	m, err := s.store.Get(ctx, id)
	if err != nil {
		return Mirror{}, wrap("finding the mirror", err)
	}
	if m.OrgID != orgID || m.RepoID != repoID {
		return Mirror{}, ErrNotFound
	}
	m.CredentialGranted, err = s.granted(ctx, m)
	return m, err
}

// Get answers one of the repository's mirrors; it takes repo.read.
func (s *Service) Get(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID) (_ Mirror, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.Get", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), mirrorAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.read(ctx, v, repoID); err != nil {
		return Mirror{}, err
	}
	return s.mirror(ctx, orgID, repoID, id)
}

// Plan answers what the mirror's first sync waits to do on its remote, empty for a mirror that waits for none; it
// takes repo.read.
func (s *Service) Plan(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID) (_ AwaitedPlan, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.Plan", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), mirrorAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.read(ctx, v, repoID); err != nil {
		return AwaitedPlan{}, err
	}
	if _, err := s.mirror(ctx, orgID, repoID, id); err != nil {
		return AwaitedPlan{}, err
	}
	plan, err := s.store.Plan(ctx, id)
	return plan, wrap("reading the mirror's plan", err)
}

// Syncs answers a page of the mirror's history, newest first, from before (the zero cursor for the newest): the syncs
// that pushed, found drift, failed or left it waiting, for the last 30 days. It takes repo.read; limit 0 asks for
// DefaultSyncPage.
func (s *Service) Syncs(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID, before SyncCursor, limit int) (_ SyncPage, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.Syncs", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), mirrorAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.read(ctx, v, repoID); err != nil {
		return SyncPage{}, err
	}
	if _, err := s.mirror(ctx, orgID, repoID, id); err != nil {
		return SyncPage{}, err
	}
	if limit < 0 || limit > MaxSyncPage {
		return SyncPage{}, invalid("limit", "limit.invalid", fmt.Sprintf("at most %d syncs a page", MaxSyncPage))
	}
	if limit == 0 {
		limit = DefaultSyncPage
	}
	list, err := s.store.Syncs(ctx, id, before, limit+1)
	if err != nil {
		return SyncPage{}, wrap("listing the mirror's syncs", err)
	}
	page := SyncPage{Syncs: list}
	if len(list) > limit {
		page.Syncs = list[:limit]
		page.Next = SyncCursor{FinishedAt: list[limit-1].FinishedAt, ID: list[limit-1].ID}
	}
	return page, nil
}

// Sync makes the mirror due at once; it takes repo.mirrors.manage. A waiting mirror syncs only with planID, the plan
// v confirms: it then carries that plan out, unless its remote changed what the plan would overwrite, which leaves it
// waiting again. A paused mirror stays paused: ErrPaused; one being deleted syncs no more: ErrDeleting.
func (s *Service) Sync(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID, planID string) (_ Mirror, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.Sync", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), mirrorAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.manage(ctx, v, repoID); err != nil {
		return Mirror{}, err
	}
	target, err := s.mirror(ctx, orgID, repoID, id)
	switch {
	case err != nil:
		return Mirror{}, err
	case target.State == StatePaused:
		return Mirror{}, ErrPaused
	case target.State == StateDeleting:
		return Mirror{}, ErrDeleting
	case target.State == StateWaiting && planID == "":
		return Mirror{}, ErrUnconfirmed
	}
	if err := s.running(ctx); err != nil {
		return Mirror{}, err
	}
	synced, err := s.store.Sync(ctx, v.ID, id, planID)
	if err != nil {
		return Mirror{}, wrap("making the mirror due", err)
	}
	synced.CredentialGranted, err = s.granted(ctx, synced)
	return synced, err
}

// Create adds a mirror to the repository, due its first sync at once; it takes repo.mirrors.manage, and repo.manage
// too for a public remote, which waits for a clean publication check of the repository before that sync. Its
// principal receives its secret when v may grant it, org.grants.manage and secrets.read on the secret; otherwise the
// mirror waits, saying so, until someone who may grants its principal Secret reader.
func (s *Service) Create(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, in Input) (_ Mirror, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.Create", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	permissions, err := s.manage(ctx, v, repoID)
	if err != nil {
		return Mirror{}, err
	}
	switch in.Host {
	case HostGitHub:
		return s.createOnGitHub(ctx, v, permissions, orgID, repoID, in)
	case "", HostGit:
	default:
		return Mirror{}, invalid("host", "mirror.host_invalid", "a mirror's host is git or github")
	}
	m, err := Validate(Mirror{ID: s.newID(), OrgID: orgID, RepoID: repoID, PrincipalID: s.newID(), URL: in.URL, Host: HostGit, Username: in.Username,
		SecretID: in.SecretID, SSHHostKey: in.SSHHostKey, CACertificate: in.CACertificate, Visibility: in.Visibility, OnDrift: in.OnDrift})
	if err != nil {
		return Mirror{}, err
	}
	if err := publishes(m, permissions); err != nil {
		return Mirror{}, err
	}
	policy, err := s.admitted(ctx, m.URL)
	if err != nil {
		return Mirror{}, err
	}
	if err := s.credential(ctx, orgID, repoID, m.SecretID); err != nil {
		return Mirror{}, err
	}
	granted, err := s.grants(ctx, v, orgID, m.SecretID)
	if err != nil {
		return Mirror{}, err
	}
	created, err := s.saved(ctx, v, m, true, func(ctx context.Context) (Mirror, error) {
		return s.store.Create(ctx, v.ID, m, granted, policy.Limit())
	})
	if err != nil {
		return Mirror{}, wrap("creating the mirror", err)
	}
	created.CredentialGranted = granted
	return created, nil
}

// admitted reads the installation's policy and answers it once it allows a mirror on remoteURL: ErrForbidden when
// the installation forbids mirrors, ErrHostRefused for a host it doesn't allow.
func (s *Service) admitted(ctx context.Context, remoteURL string) (Policy, error) {
	policy, err := s.store.Policy(ctx)
	if err != nil {
		return Policy{}, fmt.Errorf("reading what the installation allows of mirrors: %w", err)
	}
	return policy, policy.Admit(remoteURL)
}

// running answers ErrForbidden while the installation forbids mirrors, for a mirror asked to sync or resumed. Its host
// isn't asked: a mirror already on a host the installation no longer lists keeps syncing, as the mirror worker syncs it.
func (s *Service) running(ctx context.Context) error {
	policy, err := s.store.Policy(ctx)
	if err != nil {
		return fmt.Errorf("reading what the installation allows of mirrors: %w", err)
	}
	if policy.Forbidden {
		return ErrForbidden
	}
	return nil
}

// patched is m with what p sets, signing in as the user a new remote names when p names none.
func patched(m Mirror, p Patch) Mirror {
	set(&m.URL, p.URL)
	set(&m.Username, p.Username)
	set(&m.SecretID, p.SecretID)
	set(&m.SSHHostKey, p.SSHHostKey)
	set(&m.CACertificate, p.CACertificate)
	set(&m.Visibility, p.Visibility)
	set(&m.OnDrift, p.OnDrift)
	set(&m.State, p.State)
	if p.URL != nil && p.Username == nil {
		if _, named, err := Remote(*p.URL); err == nil && named != "" {
			m.Username = named
		}
	}
	return m
}

func set[T any](to *T, from *T) {
	if from != nil {
		*to = *from
	}
}

// changeAttempts is how often Change makes a change that names no version before it gives up: each attempt starts
// from the mirror as it then is, and every push to its repository changes it.
const changeAttempts = 3

// Change changes what p sets of the mirror, if it is still at version (any with AnyVersion); it takes
// repo.mirrors.manage, and repo.manage too to turn its remote public, which then waits for a clean publication check
// of the repository before it syncs again. A change of where its credential goes (its remote, its user, its secret,
// or what the remote is trusted by) is a new aim: the mirror syncs again from nothing, and its principal keeps its
// secret only when v may grant it, as in Create; otherwise it loses it and waits. What becomes of the secret is
// decided from the mirror as it was read, so a change that names no version is made again from a mirror that changed
// meanwhile, rather than over it. A mirror being deleted changes no more: ErrDeleting.
func (s *Service) Change(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID, version int64, p Patch) (_ Mirror, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.Change", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), mirrorAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	permissions, err := s.manage(ctx, v, repoID)
	if err != nil {
		return Mirror{}, err
	}
	var changed Mirror
	for attempt := 1; ; attempt++ {
		changed, err = s.change(ctx, v, permissions, Mirror{ID: id, OrgID: orgID, RepoID: repoID}, version, p)
		if !errors.Is(err, ErrChanged) || version != AnyVersion || attempt == changeAttempts {
			break
		}
	}
	if err != nil {
		return Mirror{}, err
	}
	changed.CredentialGranted, err = s.granted(ctx, changed)
	return changed, err
}

// change reads the mirror that target names and writes what p sets of it, from version or, with AnyVersion, from the
// version it read: ErrChanged when the mirror is at another by then.
func (s *Service) change(ctx context.Context, v Viewer, permissions []string, target Mirror, version int64, p Patch) (Mirror, error) {
	before, err := s.mirror(ctx, target.OrgID, target.RepoID, target.ID)
	switch {
	case err != nil:
		return Mirror{}, err
	case before.State == StateDeleting:
		return Mirror{}, ErrDeleting
	}
	if version == AnyVersion {
		version = before.Version
	}
	after, err := Validate(patched(before, p))
	switch {
	case err != nil:
		return Mirror{}, err
	case before.Host == HostGitHub && !Aimed(before, after):
		return Mirror{}, ErrGitHubFixed
	case p.State != nil && *p.State == StateWaiting:
		return Mirror{}, invalid("state", "mirror.state_invalid", "a mirror is set active or paused")
	case before.State == StateWaiting && after.State == StateActive && Aimed(before, after):
		return Mirror{}, ErrUnconfirmed
	}
	publishing := after.Visibility != before.Visibility
	if publishing {
		if err := publishes(after, permissions); err != nil {
			return Mirror{}, err
		}
	}
	switch {
	case after.URL != before.URL:
		if _, err := s.admitted(ctx, after.URL); err != nil {
			return Mirror{}, err
		}
	case before.State == StatePaused && after.State == StateActive:
		if err := s.running(ctx); err != nil {
			return Mirror{}, err
		}
	}
	grant := GrantKept
	if !Aimed(before, after) {
		if grant, err = s.aim(ctx, v, before, after); err != nil {
			return Mirror{}, err
		}
	}
	changed, err := s.saved(ctx, v, after, publishing, func(ctx context.Context) (Mirror, error) {
		return s.store.Change(ctx, v.ID, version, after, grant)
	})
	return changed, wrap("changing the mirror", err)
}

// aim checks the secret of a mirror aimed anew, when it names another, and says what becomes of its principal's
// grants: Secret reader on its secret when v may grant it, none otherwise.
func (s *Service) aim(ctx context.Context, v Viewer, before, after Mirror) (Grant, error) {
	if after.SecretID != before.SecretID {
		if err := s.credential(ctx, after.OrgID, after.RepoID, after.SecretID); err != nil {
			return GrantKept, err
		}
	}
	granted, err := s.grants(ctx, v, after.OrgID, after.SecretID)
	switch {
	case err != nil:
		return GrantKept, err
	case granted:
		return GrantMade, nil
	}
	return GrantRevoked, nil
}

// Delete deletes the mirror, its principal and the grants it holds, if it is still at version (any with AnyVersion);
// it takes repo.mirrors.manage. A plain remote keeps what it holds, and the mirror goes at once. A mirror whose host's
// adapter protects its remote turns deleting instead, and syncs no more: the mirror worker has the adapter undo the
// protection, so that the remote's owner may write there again, and then deletes it. Deleting a mirror being deleted
// already does nothing more.
func (s *Service) Delete(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID, version int64) (err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.Delete", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), mirrorAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.manage(ctx, v, repoID); err != nil {
		return err
	}
	target, err := s.mirror(ctx, orgID, repoID, id)
	switch {
	case err != nil:
		return err
	case target.State == StateDeleting:
		return nil
	case target.Host.Protects():
		return wrap("marking the mirror deleting", s.store.MarkDeleting(ctx, v.ID, id, version))
	}
	return wrap("deleting the mirror", s.store.Delete(ctx, v.ID, id, version))
}

// wrap keeps the domain's own errors as they are and gives any other what's context.
func wrap(what string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrURLTaken), errors.Is(err, ErrTooMany), errors.Is(err, ErrChanged), errors.Is(err, ErrPaused),
		errors.Is(err, ErrDeleting), errors.Is(err, ErrForbidden), errors.Is(err, ErrHostRefused),
		errors.Is(err, ErrUnconfirmed), errors.Is(err, ErrPlanChanged), gitHubRefusal(err):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}

// record records err on span unless it is one of the domain's answers to the request.
func record(span trace.Span, err error) {
	var verr *orgs.ValidationError
	switch {
	case err == nil, errors.Is(err, ErrNotFound), errors.Is(err, ErrURLTaken), errors.Is(err, ErrTooMany), errors.Is(err, ErrChanged),
		errors.Is(err, ErrDeleting), errors.Is(err, auth.ErrForbidden), errors.As(err, &verr), gitHubRefusal(err):
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}

func orgAttr(id uuid.UUID) attribute.KeyValue {
	return attribute.String("cobranch.organization.id", id.String())
}
func repoAttr(id uuid.UUID) attribute.KeyValue {
	return attribute.String("cobranch.repository.id", id.String())
}
func mirrorAttr(id uuid.UUID) attribute.KeyValue {
	return attribute.String("cobranch.mirror.id", id.String())
}
