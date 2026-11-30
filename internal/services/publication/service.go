package publication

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
	"cobranch.dev/internal/services/repos"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/publication")

// Service runs the checks people start and read, and their decisions: every operation checks its viewer's permissions
// through the authorizer first. A check names where secrets sit in a repository's history, so it is for those who may
// publish the repository alone, repo.manage, and a check of an organization's own content for those who may publish
// the organization, org.manage. Every operation takes a repository's ID, or the zero ID for the organization's own
// checks.
type Service struct {
	store Store
	authz *auth.Authorizer
	newID func() uuid.UUID
	// notifier says when an organization's checks may have changed, for those who follow one; nil, which never says,
	// leaves them to read again once a minute.
	notifier live.Notifier
}

// NewService returns a Service over store, checking permissions with authz.
func NewService(store Store, authz *auth.Authorizer) *Service {
	return &Service{store: store, authz: authz, newID: newID}
}

// WithNotifier has the service's followers read a check again as soon as n says its organization's changed; without
// it, they read it once a minute.
func (s *Service) WithNotifier(n live.Notifier) *Service {
	s.notifier = n
	return s
}

// newID is a new check's ID: a version 7 UUID, or a random one if the clock can't give one.
func newID() uuid.UUID {
	if id, err := uuid.NewV7(); err == nil {
		return id
	}
	return uuid.New()
}

// Viewer is who an operation runs for: a signed-in user, or an API key.
type Viewer = auth.User

// publishes checks that v may publish the repository, or the organization with the zero repoID: ErrNotFound when v
// can't read it, auth.ErrForbidden without repo.manage, or org.manage.
func (s *Service) publishes(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) error {
	scope, scopeID, read, manage := auth.ScopeRepository, repoID, repos.PermRead, repos.PermManage
	if repoID == uuid.Nil {
		scope, scopeID, read, manage = auth.ScopeOrganization, orgID, orgs.PermRead, orgs.PermManage
	}
	permissions, err := s.authz.Holds(ctx, v.ID, scope, scopeID)
	switch {
	case err != nil:
		return fmt.Errorf("reading the viewer's permissions: %w", err)
	case !slices.Contains(permissions, read):
		return ErrNotFound
	case !slices.Contains(permissions, manage):
		return fmt.Errorf("%w: %s on the %s", auth.ErrForbidden, manage, scope)
	}
	return nil
}

// Start starts a check of everything the repository would publish, its whole Git history and RepositorySources' rows,
// or of the organization's own content with the zero repoID, due at once, and reports whether it did: a repository or
// an organization with an unfinished check answers that one instead. It takes repo.manage, or org.manage.
func (s *Service) Start(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ Check, started bool, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.Start", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.publishes(ctx, v, orgID, repoID); err != nil {
		return Check{}, false, err
	}
	return s.Begin(ctx, v.ID, orgID, repoID)
}

// Begin starts a check of everything the repository would publish for actor, as Start does, without asking whether
// actor may: for a service that checked a permission of its own that publishing takes, such as a mirror's on a public
// remote.
func (s *Service) Begin(ctx context.Context, actor, orgID, repoID uuid.UUID) (_ Check, started bool, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.Begin", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	sources := RepositorySources
	if repoID == uuid.Nil {
		sources = OrganizationSources
	}
	c, started, err := s.store.Create(ctx, actor, Check{ID: s.newID(), OrgID: orgID, RepoID: repoID, State: StatePending,
		Sources: slices.Clone(sources)})
	return c, started, wrap("starting the check", err)
}

// Cleared answers nil when the repository's newest check, or the organization's own with the zero repoID, lets it be
// made public: clean and current (Check.Cleared). Otherwise it answers ErrNotCleared, saying why. It asks for no
// permission, for a service that checked those that making it public takes: the organizations' and the repositories'.
func (s *Service) Cleared(ctx context.Context, orgID, repoID uuid.UUID) (err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.Cleared", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	newest, err := s.store.List(ctx, orgID, repoID, Cursor{}, 1)
	if err != nil {
		return fmt.Errorf("reading the newest check: %w", err)
	}
	if len(newest) == 0 {
		return fmt.Errorf("%w: nothing was checked yet", ErrNotCleared)
	}
	return clearance(newest[0])
}

// clearance answers nil when c lets the publication go ahead, or ErrNotCleared saying why not.
func clearance(c Check) error {
	switch {
	case !c.Finished():
		return fmt.Errorf("%w: the newest check is still running", ErrNotCleared)
	case c.State == StateFailed:
		return fmt.Errorf("%w: the newest check failed", ErrNotCleared)
	case c.Truncated:
		return fmt.Errorf("%w: the newest check found more than the %d findings it records", ErrNotCleared, MaxFindings)
	case c.OpenFindingCount > 0:
		return fmt.Errorf("%w: %d of the newest check's findings are neither fixed nor dismissed", ErrNotCleared, c.OpenFindingCount)
	case c.ScannedAt.IsZero() || !c.Complete():
		return fmt.Errorf("%w: the newest check read only part of what would be published", ErrNotCleared)
	case c.Stale:
		return fmt.Errorf("%w: what the newest check read changed after it read it", ErrNotCleared)
	}
	return nil
}

// List answers a page of the repository's checks, or the organization's own, newest first, from before (the zero
// cursor for the newest), without their findings. It takes repo.manage, or org.manage; limit 0 asks for DefaultPage.
func (s *Service) List(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, before Cursor, limit int) (_ Page, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.List", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.publishes(ctx, v, orgID, repoID); err != nil {
		return Page{}, err
	}
	if limit < 0 || limit > MaxPage {
		return Page{}, &orgs.ValidationError{Field: "limit", Code: "limit.invalid", Message: fmt.Sprintf("at most %d checks a page", MaxPage)}
	}
	if limit == 0 {
		limit = DefaultPage
	}
	list, err := s.store.List(ctx, orgID, repoID, before, limit+1)
	if err != nil {
		return Page{}, wrap("listing the checks", err)
	}
	page := Page{Checks: list}
	if len(list) > limit {
		page.Checks = list[:limit]
		page.Next = Cursor{CreatedAt: list[limit-1].CreatedAt, ID: list[limit-1].ID}
	}
	return page, nil
}

// check finds one of the repository's checks, or the organization's own: ErrNotFound when it is another's.
func (s *Service) check(ctx context.Context, orgID, repoID, id uuid.UUID) (Check, error) {
	c, err := s.store.Get(ctx, id)
	if err != nil {
		return Check{}, wrap("finding the check", err)
	}
	if c.OrgID != orgID || c.RepoID != repoID {
		return Check{}, ErrNotFound
	}
	return c, nil
}

// Get answers one of the repository's checks with its findings, or the organization's own; it takes repo.manage, or
// org.manage.
func (s *Service) Get(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID) (_ Report, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.Get", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), checkAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.publishes(ctx, v, orgID, repoID); err != nil {
		return Report{}, err
	}
	return s.report(ctx, orgID, repoID, id)
}

// report reads one of the repository's checks with its findings.
func (s *Service) report(ctx context.Context, orgID, repoID, id uuid.UUID) (Report, error) {
	c, err := s.check(ctx, orgID, repoID, id)
	if err != nil {
		return Report{}, err
	}
	findings, err := s.store.Findings(ctx, id)
	if err != nil {
		return Report{}, wrap("listing the check's findings", err)
	}
	return Report{Check: c, Findings: findings}, nil
}

// Follow sends the check Get answers at once, then again each time it changes, until ctx ends or a read fails, and
// then closes the channel: a scan ending and each decision show to whoever follows it.
func (s *Service) Follow(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID) (_ <-chan Report, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.Follow", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), checkAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	reports, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) (Report, error) {
		r, err := s.Get(ctx, v, orgID, repoID, id)
		if errors.Is(err, ErrNotFound) || errors.Is(err, auth.ErrForbidden) {
			return Report{}, fmt.Errorf("%w: %w", live.ErrGone, err)
		}
		return r, err
	}, orgID)
	return reports, wrap("following the check", err)
}

// FollowList follows a page of the scope's checks as List reads it, sending it at once and again each time it changes
// while ctx lasts: a check started, its scan's end, a decision, or what it read changing since. A viewer who may no
// longer read the checks ends it. The Console follows the newest check this way, in a report and a Make public dialog.
func (s *Service) FollowList(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, before Cursor, limit int) (_ <-chan Page, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.FollowList", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	pages, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) (Page, error) {
		page, err := s.List(ctx, v, orgID, repoID, before, limit)
		if errors.Is(err, ErrNotFound) || errors.Is(err, auth.ErrForbidden) {
			return Page{}, fmt.Errorf("%w: %w", live.ErrGone, err)
		}
		return page, err
	}, orgID)
	return pages, wrap("following the checks", err)
}

// Decide records what v decided of one of the check's findings, fixed or dismissed, or takes the decision back with
// DecisionOpen, if the finding is still at version (any with AnyVersion); it takes repo.manage, or org.manage.
func (s *Service) Decide(ctx context.Context, v Viewer, orgID, repoID, checkID, id uuid.UUID, version int64, d Decision) (_ Finding, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.Decide", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), checkAttr(checkID),
		attribute.String("cobranch.publication.decision", string(d))))
	defer span.End()
	defer func() { record(span, err) }()
	if d != DecisionOpen && d != DecisionFixed && d != DecisionDismissed {
		return Finding{}, &orgs.ValidationError{Field: "decision", Code: "finding.decision_invalid", Message: "a finding is fixed or dismissed, or open again"}
	}
	if err := s.publishes(ctx, v, orgID, repoID); err != nil {
		return Finding{}, err
	}
	if _, err := s.check(ctx, orgID, repoID, checkID); err != nil {
		return Finding{}, err
	}
	f, err := s.store.Finding(ctx, id)
	switch {
	case err != nil:
		return Finding{}, wrap("finding the finding", err)
	case f.CheckID != checkID:
		return Finding{}, ErrNotFound
	}
	decided, err := s.store.Decide(ctx, v.ID, id, version, d)
	return decided, wrap("deciding the finding", err)
}

// wrap keeps the domain's own errors as they are and gives any other what's context.
func wrap(what string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrChanged), errors.Is(err, ErrNotCleared):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}

// record records err on span unless it is one of the domain's answers to the request.
func record(span trace.Span, err error) {
	var verr *orgs.ValidationError
	switch {
	case err == nil, errors.Is(err, ErrNotFound), errors.Is(err, ErrChanged), errors.Is(err, ErrNotCleared), errors.Is(err, auth.ErrForbidden),
		errors.As(err, &verr):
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
func checkAttr(id uuid.UUID) attribute.KeyValue {
	return attribute.String("cobranch.publication_check.id", id.String())
}
