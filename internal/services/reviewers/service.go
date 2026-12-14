package reviewers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/reviewers")

// Store keeps the organizations' reviewers and reads what a repository's reviewers need.
type Store interface {
	// List lists the organization's reviewers, oldest first.
	List(ctx context.Context, orgID uuid.UUID) ([]Reviewer, error)
	// Get finds one of the organization's reviewers, or ErrNotFound.
	Get(ctx context.Context, orgID, id uuid.UUID) (Reviewer, error)
	// Create writes a reviewer of the organization's, of the organization's own agent in.Agent names in any case, and
	// records the event: ErrNoSuchAgent without one.
	Create(ctx context.Context, actor, orgID, id uuid.UUID, in Input) (Reviewer, error)
	// Update replaces what in sets of one of the organization's reviewers if it is still at version (any with
	// AnyVersion), and records the event: ErrChanged otherwise, ErrNotFound when it's gone, ErrNoSuchAgent as Create.
	Update(ctx context.Context, actor, orgID, id uuid.UUID, version int64, in Input) (Reviewer, error)
	// Delete deletes one of the organization's reviewers if it is still at version (any with AnyVersion), and records
	// the event: ErrChanged otherwise, ErrNotFound when it's gone.
	Delete(ctx context.Context, actor, orgID, id uuid.UUID, version int64) error
	// RepositorySlugs lists the slugs of those of ids that are the organization's live repositories, in order.
	RepositorySlugs(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) ([]string, error)
	// Repository reads the slug of the organization's live repository and the reviewers its main /cobranch.yaml
	// declares, in the file's order: ErrNotFound when it isn't one.
	Repository(ctx context.Context, orgID, repoID uuid.UUID) (string, []Declared, error)
	// AgentsNamed finds the agents of names, by lower-case name: for each, the repository's own of that name unless it
	// is retired, and otherwise the organization's own. A name no agent has is missing.
	AgentsNamed(ctx context.Context, repoID uuid.UUID, names []string) (map[string]agents.Principal, error)
}

// Service runs the reviewers' settings: every operation checks its viewer's permissions through the authorizer first.
// An organization's reviewers are its members' to read (org.read of their own) and its managers' to change
// (org.manage); a repository's are its readers' (repo.read of their own). A visitor, who reads only what anyone may,
// reads none: a reviewer names an agent, and agents are closed to visitors.
type Service struct {
	store Store
	authz *auth.Authorizer
	newID func() uuid.UUID
	// notifier says when an organization's reviewers may have changed, for those who follow them; nil, which never
	// says, leaves them to read again once a minute.
	notifier live.Notifier
}

// NewService returns a Service over store, checking permissions with authz.
func NewService(store Store, authz *auth.Authorizer) *Service {
	return &Service{store: store, authz: authz, newID: newID}
}

// WithNotifier has the service's followers read again as soon as n says their organization's reviewers changed;
// without it, they read them once a minute.
func (s *Service) WithNotifier(n live.Notifier) *Service {
	s.notifier = n
	return s
}

// newID is a new reviewer's ID: a version 7 UUID, or a random one if the clock can't give one.
func newID() uuid.UUID {
	if id, err := uuid.NewV7(); err == nil {
		return id
	}
	return uuid.New()
}

// Viewer is who an operation runs for: a signed-in user, or the user or API key a credential acts as.
type Viewer = auth.User

// member checks that v reads the organization of its own and holds permission there: ErrNotFound when v doesn't, a
// visitor among them, auth.ErrForbidden without permission.
func (s *Service) member(ctx context.Context, v Viewer, orgID uuid.UUID, permission string) error {
	own, err := s.authz.Own(ctx, v.ID, auth.ScopeOrganization, orgID)
	switch {
	case err != nil:
		return fmt.Errorf("reading the viewer's own permissions: %w", err)
	case !slices.Contains(own, orgs.PermRead):
		return ErrNotFound
	case !slices.Contains(own, permission):
		return fmt.Errorf("%w: %s at the organization", auth.ErrForbidden, permission)
	}
	return nil
}

// takes sets each of list's Takes: the slugs of the organization's live repositories its repositories take, of those
// v reads.
func (s *Service) takes(ctx context.Context, v Viewer, orgID uuid.UUID, list []Reviewer) error {
	ids, err := s.authz.OwnRepositories(ctx, v.ID, orgID, repos.PermRead)
	if err != nil {
		return fmt.Errorf("listing the repositories the viewer reads: %w", err)
	}
	slugs := []string{}
	if len(ids) > 0 {
		if slugs, err = s.store.RepositorySlugs(ctx, orgID, ids); err != nil {
			return fmt.Errorf("listing the repositories' slugs: %w", err)
		}
	}
	for i := range list {
		list[i].Takes = []string{}
		for _, slug := range slugs {
			if list[i].TakesRepository(slug) {
				list[i].Takes = append(list[i].Takes, slug)
			}
		}
	}
	return nil
}

// List lists the organization's reviewers, oldest first; it takes org.read of the viewer's own.
func (s *Service) List(ctx context.Context, v Viewer, orgID uuid.UUID) (_ []Reviewer, err error) {
	ctx, span := tracer.Start(ctx, "reviewers.Service.List", trace.WithAttributes(orgAttr(orgID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.member(ctx, v, orgID, orgs.PermRead); err != nil {
		return nil, err
	}
	list, err := s.store.List(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the reviewers: %w", err)
	}
	if err := s.takes(ctx, v, orgID, list); err != nil {
		return nil, err
	}
	return list, nil
}

// FollowList sends the reviewers List lists at once, then again each time they change, until ctx ends or a read
// fails, and then closes the channel. Settings · Reviewers follows them this way.
func (s *Service) FollowList(ctx context.Context, v Viewer, orgID uuid.UUID) (_ <-chan []Reviewer, err error) {
	ctx, span := tracer.Start(ctx, "reviewers.Service.FollowList", trace.WithAttributes(orgAttr(orgID)))
	defer span.End()
	defer func() { record(span, err) }()
	lists, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Reviewer, error) {
		return s.List(ctx, v, orgID)
	}, orgID)
	return lists, wrap("following the reviewers", err)
}

// Get answers one of the organization's reviewers; it takes org.read of the viewer's own.
func (s *Service) Get(ctx context.Context, v Viewer, orgID, id uuid.UUID) (_ Reviewer, err error) {
	ctx, span := tracer.Start(ctx, "reviewers.Service.Get", trace.WithAttributes(orgAttr(orgID), reviewerAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.member(ctx, v, orgID, orgs.PermRead); err != nil {
		return Reviewer{}, err
	}
	r, err := s.store.Get(ctx, orgID, id)
	return s.answer(ctx, v, orgID, r, wrap("reading the reviewer", err))
}

// Create adds a reviewer to the organization's settings, of the organization's own agent in names; it takes
// org.manage.
func (s *Service) Create(ctx context.Context, v Viewer, orgID uuid.UUID, in Input) (_ Reviewer, err error) {
	ctx, span := tracer.Start(ctx, "reviewers.Service.Create", trace.WithAttributes(orgAttr(orgID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.member(ctx, v, orgID, orgs.PermManage); err != nil {
		return Reviewer{}, err
	}
	if in, err = Validate(LevelOrganization, in); err != nil {
		return Reviewer{}, err
	}
	r, err := s.store.Create(ctx, v.ID, orgID, s.newID(), in)
	return s.answer(ctx, v, orgID, r, agentError(in.Agent, wrap("creating the reviewer", err)))
}

// Update changes one of the organization's reviewers as p says, if it is still at version (any with AnyVersion); it
// takes org.manage.
func (s *Service) Update(ctx context.Context, v Viewer, orgID, id uuid.UUID, version int64, p Patch) (_ Reviewer, err error) {
	ctx, span := tracer.Start(ctx, "reviewers.Service.Update", trace.WithAttributes(orgAttr(orgID), reviewerAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.member(ctx, v, orgID, orgs.PermManage); err != nil {
		return Reviewer{}, err
	}
	current, err := s.store.Get(ctx, orgID, id)
	if err != nil {
		return Reviewer{}, wrap("reading the reviewer", err)
	}
	if version != AnyVersion && current.Version != version {
		return Reviewer{}, ErrChanged
	}
	in, err := Validate(LevelOrganization, p.Apply(current))
	if err != nil {
		return Reviewer{}, err
	}
	r, err := s.store.Update(ctx, v.ID, orgID, id, version, in)
	return s.answer(ctx, v, orgID, r, agentError(in.Agent, wrap("changing the reviewer", err)))
}

// Delete removes one of the organization's reviewers, if it is still at version (any with AnyVersion); it takes
// org.manage. Its agent stays, and its open review tasks run on.
func (s *Service) Delete(ctx context.Context, v Viewer, orgID, id uuid.UUID, version int64) (err error) {
	ctx, span := tracer.Start(ctx, "reviewers.Service.Delete", trace.WithAttributes(orgAttr(orgID), reviewerAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.member(ctx, v, orgID, orgs.PermManage); err != nil {
		return err
	}
	return wrap("deleting the reviewer", s.store.Delete(ctx, v.ID, orgID, id, version))
}

// OfRepository lists every reviewer of the repository's pushes: the organization's whose repositories take it, oldest
// first, then those its main /cobranch.yaml declares, in the file's order, each with the agent its name finds. It takes
// repo.read of the viewer's own: a visitor gets auth.ErrForbidden, and someone who can't see the repository
// repos.ErrNotFound.
func (s *Service) OfRepository(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ []RepositoryReviewer, err error) {
	ctx, span := tracer.Start(ctx, "reviewers.Service.OfRepository", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	own, err := s.authz.Own(ctx, v.ID, auth.ScopeRepository, repoID)
	if err != nil {
		return nil, fmt.Errorf("reading the viewer's own permissions: %w", err)
	}
	if !slices.Contains(own, repos.PermRead) {
		err := s.authz.Can(ctx, v.ID, repos.PermRead, auth.ScopeRepository, repoID)
		if errors.Is(err, auth.ErrForbidden) {
			return nil, repos.ErrNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("checking the viewer may read the repository: %w", err)
		}
		return nil, fmt.Errorf("%w: a repository's reviewers are its readers' of their own", auth.ErrForbidden)
	}
	slug, declared, err := s.store.Repository(ctx, orgID, repoID)
	if errors.Is(err, ErrNotFound) {
		return nil, repos.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("reading the repository's reviewers: %w", err)
	}
	orgList, err := s.store.List(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the organization's reviewers: %w", err)
	}
	return s.repositoryReviewers(ctx, repoID, slug, orgList, declared)
}

// FollowRepository sends the reviewers OfRepository lists at once, then again each time they change, until ctx ends or
// a read fails (the repository deleted among them), and then closes the channel. A repository's settings follow them
// this way.
func (s *Service) FollowRepository(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ <-chan []RepositoryReviewer, err error) {
	ctx, span := tracer.Start(ctx, "reviewers.Service.FollowRepository", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	lists, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]RepositoryReviewer, error) {
		list, err := s.OfRepository(ctx, v, orgID, repoID)
		if errors.Is(err, repos.ErrNotFound) {
			return nil, fmt.Errorf("%w: %w", live.ErrGone, err)
		}
		return list, err
	}, orgID, repoID)
	return lists, wrap("following the repository's reviewers", err)
}

// repositoryReviewers is the reviewers of the repository of slug: those of orgList whose repositories take it, then
// declared, each declared one with the agent its name finds.
func (s *Service) repositoryReviewers(ctx context.Context, repoID uuid.UUID, slug string, orgList []Reviewer, declared []Declared) ([]RepositoryReviewer, error) {
	out := make([]RepositoryReviewer, 0, len(orgList)+len(declared))
	for _, r := range orgList {
		if r.TakesRepository(slug) {
			agent := r.Agent
			out = append(out, RepositoryReviewer{Level: LevelOrganization, AgentName: r.Agent.DisplayName, Agent: &agent, Required: r.Required,
				ReviewerID: r.ID, Rules: r.Rules})
		}
	}
	if len(declared) == 0 {
		return out, nil
	}
	names := make([]string, 0, len(declared))
	for _, d := range declared {
		names = append(names, strings.ToLower(d.Agent))
	}
	found, err := s.store.AgentsNamed(ctx, repoID, slices.Compact(slices.Sorted(slices.Values(names))))
	if err != nil {
		return nil, fmt.Errorf("finding the reviewers' agents: %w", err)
	}
	for _, d := range declared {
		entry := RepositoryReviewer{Level: LevelRepository, AgentName: d.Agent, Line: d.Line, Rules: d.Rules}
		if agent, ok := found[strings.ToLower(d.Agent)]; ok {
			entry.Agent = &agent
		}
		out = append(out, entry)
	}
	return out, nil
}

// answer is r with its Takes, or err.
func (s *Service) answer(ctx context.Context, v Viewer, orgID uuid.UUID, r Reviewer, err error) (Reviewer, error) {
	if err != nil {
		return Reviewer{}, err
	}
	list := []Reviewer{r}
	if err := s.takes(ctx, v, orgID, list); err != nil {
		return Reviewer{}, err
	}
	return list[0], nil
}

// agentError is err, with ErrNoSuchAgent as the validation error of field agent that names name.
func agentError(name string, err error) error {
	if errors.Is(err, ErrNoSuchAgent) {
		return invalid("agent", fmt.Sprintf("the organization has no agent of its own named %q", name))
	}
	return err
}

// wrap keeps the domain's own errors as they are and gives any other what's context.
func wrap(what string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrChanged), errors.Is(err, ErrNoSuchAgent):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}

// record records err on span unless it is one of the domain's answers to the request.
func record(span trace.Span, err error) {
	var verr *auth.ValidationError
	switch {
	case err == nil, errors.Is(err, ErrNotFound), errors.Is(err, repos.ErrNotFound), errors.Is(err, ErrChanged), errors.Is(err, auth.ErrForbidden),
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
func reviewerAttr(id uuid.UUID) attribute.KeyValue {
	return attribute.String("cobranch.reviewer.id", id.String())
}
