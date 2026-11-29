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
// publish the repository alone: repo.manage.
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

// publishes checks that v may publish the repository: ErrNotFound when v can't read it, auth.ErrForbidden without
// repo.manage.
func (s *Service) publishes(ctx context.Context, v Viewer, repoID uuid.UUID) error {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeRepository, repoID)
	switch {
	case err != nil:
		return fmt.Errorf("reading the viewer's permissions: %w", err)
	case !slices.Contains(permissions, repos.PermRead):
		return ErrNotFound
	case !slices.Contains(permissions, repos.PermManage):
		return fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermManage)
	}
	return nil
}

// Start starts a check of everything the repository would publish, its whole Git history and RepositorySources' rows,
// due at once, and reports whether it did: a repository with an unfinished check answers that one instead. It takes
// repo.manage.
func (s *Service) Start(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ Check, started bool, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.Start", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.publishes(ctx, v, repoID); err != nil {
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
	c, started, err := s.store.Create(ctx, actor, Check{ID: s.newID(), OrgID: orgID, RepoID: repoID, State: StatePending,
		Sources: slices.Clone(RepositorySources)})
	return c, started, wrap("starting the check", err)
}

// List answers a page of the repository's checks, newest first, from before (the zero cursor for the newest), without
// their findings. It takes repo.manage; limit 0 asks for DefaultPage.
func (s *Service) List(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, before Cursor, limit int) (_ Page, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.List", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.publishes(ctx, v, repoID); err != nil {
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

// check finds one of the repository's checks: ErrNotFound when it is another's.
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

// Get answers one of the repository's checks with its findings; it takes repo.manage.
func (s *Service) Get(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID) (_ Report, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.Get", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), checkAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.publishes(ctx, v, repoID); err != nil {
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

// Decide records what v decided of one of the check's findings, fixed or dismissed, or takes the decision back with
// DecisionOpen, if the finding is still at version (any with AnyVersion); it takes repo.manage.
func (s *Service) Decide(ctx context.Context, v Viewer, orgID, repoID, checkID, id uuid.UUID, version int64, d Decision) (_ Finding, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.Decide", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID), checkAttr(checkID),
		attribute.String("cobranch.publication.decision", string(d))))
	defer span.End()
	defer func() { record(span, err) }()
	if d != DecisionOpen && d != DecisionFixed && d != DecisionDismissed {
		return Finding{}, &orgs.ValidationError{Field: "decision", Code: "finding.decision_invalid", Message: "a finding is fixed or dismissed, or open again"}
	}
	if err := s.publishes(ctx, v, repoID); err != nil {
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
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrChanged):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}

// record records err on span unless it is one of the domain's answers to the request.
func record(span trace.Span, err error) {
	var verr *orgs.ValidationError
	switch {
	case err == nil, errors.Is(err, ErrNotFound), errors.Is(err, ErrChanged), errors.Is(err, auth.ErrForbidden), errors.As(err, &verr):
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
