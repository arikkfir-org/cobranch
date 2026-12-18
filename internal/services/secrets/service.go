package secrets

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

var tracer = otel.Tracer("cobranch.dev/internal/services/secrets")

// Service runs secrets: every operation checks its viewer's permissions through the authorizer first, and seals and
// opens values with the installation's secrets key.
type Service struct {
	store  Store
	authz  *auth.Authorizer
	sealer auth.Sealer
	newID  func() uuid.UUID
	// notifier says when an organization's secrets may have changed, for those who follow them; nil, which never says,
	// leaves them to read again once a minute.
	notifier live.Notifier
}

// NewService returns a Service over store, checking permissions with authz and sealing values with sealer: nil when
// the installation has no secrets key, which leaves secrets listed but none written or received.
func NewService(store Store, authz *auth.Authorizer, sealer auth.Sealer) *Service {
	return &Service{store: store, authz: authz, sealer: sealer, newID: newID}
}

// newID is a new secret's ID: a version 7 UUID, or a random one if the clock can't give one.
func newID() uuid.UUID {
	if id, err := uuid.NewV7(); err == nil {
		return id
	}
	return uuid.New()
}

// Viewer is who an operation runs for: a signed-in user, or an API key.
type Viewer = auth.User

// place checks that v manages the secrets where they live, the organization's (repoID uuid.Nil) or a repository's:
// ErrNotFound when v can't see it, auth.ErrForbidden without secrets.manage there.
func (s *Service) place(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) error {
	scope, scopeID, readPermission := auth.ScopeOrganization, orgID, orgs.PermRead
	if repoID != uuid.Nil {
		scope, scopeID, readPermission = auth.ScopeRepository, repoID, repos.PermRead
	}
	permissions, err := s.authz.Holds(ctx, v.ID, scope, scopeID)
	if err != nil {
		return fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	switch {
	case !slices.Contains(permissions, readPermission):
		return ErrNotFound
	case !slices.Contains(permissions, PermManage):
		return fmt.Errorf("%w: %s at the %s", auth.ErrForbidden, PermManage, scope)
	}
	return nil
}

// secret finds one of the organization's secrets for v, who sees where it lives, with what v holds on it:
// ErrNotFound otherwise.
func (s *Service) secret(ctx context.Context, v Viewer, orgID, id uuid.UUID) (Secret, []string, error) {
	secret, err := s.store.Get(ctx, id)
	if err != nil {
		return Secret{}, nil, wrap("finding the secret", err)
	}
	if secret.OrgID != orgID {
		return Secret{}, nil, ErrNotFound
	}
	scope, scopeID, readPermission := auth.ScopeOrganization, orgID, orgs.PermRead
	if secret.RepoID != uuid.Nil {
		scope, scopeID, readPermission = auth.ScopeRepository, secret.RepoID, repos.PermRead
	}
	if err := s.authz.Can(ctx, v.ID, readPermission, scope, scopeID); err != nil {
		if errors.Is(err, auth.ErrForbidden) {
			return Secret{}, nil, ErrNotFound
		}
		return Secret{}, nil, fmt.Errorf("checking the viewer's permissions: %w", err)
	}
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeSecret, id)
	if err != nil {
		return Secret{}, nil, fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	return secret, permissions, nil
}

// managed finds one of the organization's secrets for v holding secrets.manage on it.
func (s *Service) managed(ctx context.Context, v Viewer, orgID, id uuid.UUID) (Secret, error) {
	secret, permissions, err := s.secret(ctx, v, orgID, id)
	if err != nil {
		return Secret{}, err
	}
	if !slices.Contains(permissions, PermManage) {
		return Secret{}, fmt.Errorf("%w: %s on the secret", auth.ErrForbidden, PermManage)
	}
	return secret, nil
}

// List lists the secrets of the organization (repoID uuid.Nil) or of one of its repositories, by name, without
// their values; it takes secrets.manage there.
func (s *Service) List(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ []Secret, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.List", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.place(ctx, v, orgID, repoID); err != nil {
		return nil, err
	}
	list, err := s.store.List(ctx, orgID, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the secrets: %w", err)
	}
	return list, nil
}

// WithNotifier has the service's followers read the secrets again as soon as n says their organization's changed;
// without it, they read them once a minute.
func (s *Service) WithNotifier(n live.Notifier) *Service {
	s.notifier = n
	return s
}

// FollowList sends the secrets List lists at once, then again each time they change, until ctx ends or a read fails,
// and then closes the channel. Settings · Secrets follows them this way, so a secret added, renamed or deleted
// elsewhere shows.
func (s *Service) FollowList(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ <-chan []Secret, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.FollowList", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	lists, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Secret, error) {
		return s.List(ctx, v, orgID, repoID)
	}, orgID)
	return lists, wrap("following the secrets", err)
}

// FollowAccess sends who holds a grant on the secret, as Access lists them, at once, then again each time they change
// (a grant made or revoked), until ctx ends or a read fails (the secret deleted among them), and then closes the
// channel. Settings · Secrets follows each secret's this way, so a grant on one alone shows.
func (s *Service) FollowAccess(ctx context.Context, v Viewer, orgID, id uuid.UUID) (_ <-chan []Principal, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.FollowAccess", trace.WithAttributes(orgAttr(orgID), secretAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	lists, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Principal, error) {
		list, err := s.Access(ctx, v, orgID, id)
		if errors.Is(err, ErrNotFound) {
			return nil, fmt.Errorf("%w: %w", live.ErrGone, err)
		}
		return list, err
	}, orgID)
	return lists, wrap("following who receives the secret", err)
}

// Jobs lists the repository's jobs, the principals its secrets are granted to, by name: each job that has queued a
// run, which made it a principal. It takes repo.read on the repository.
func (s *Service) Jobs(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ []Principal, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Jobs", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.authz.Can(ctx, v.ID, repos.PermRead, auth.ScopeRepository, repoID); err != nil {
		if errors.Is(err, auth.ErrForbidden) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("checking the viewer's permissions: %w", err)
	}
	list, err := s.store.Jobs(ctx, orgID, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the jobs: %w", err)
	}
	return list, nil
}

// Get answers one of the organization's secrets, without its value; it takes secrets.manage on it.
func (s *Service) Get(ctx context.Context, v Viewer, orgID, id uuid.UUID) (_ Secret, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Get", trace.WithAttributes(orgAttr(orgID), secretAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	return s.managed(ctx, v, orgID, id)
}

// seal seals value for the secret id.
func (s *Service) seal(id uuid.UUID, value string) ([]byte, error) {
	if s.sealer == nil {
		return nil, ErrNoSecretsKey
	}
	sealed, err := s.sealer.Seal([]byte(value), About(id))
	if err != nil {
		return nil, fmt.Errorf("sealing the value: %w", err)
	}
	return sealed, nil
}

// Create adds a secret to the organization's settings (repoID uuid.Nil) or to one of its repositories'; it takes
// secrets.manage there.
func (s *Service) Create(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, in Input) (_ Secret, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Create", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.place(ctx, v, orgID, repoID); err != nil {
		return Secret{}, err
	}
	in, err = Validate(in, false)
	if err != nil {
		return Secret{}, err
	}
	id := s.newID()
	sealed, err := s.seal(id, in.Value)
	if err != nil {
		return Secret{}, err
	}
	secret, err := s.store.Create(ctx, v.ID, Secret{ID: id, OrgID: orgID, RepoID: repoID, Name: in.Name}, sealed)
	return secret, wrap("creating the secret", err)
}

// Replace renames the secret and, unless in leaves the value empty, replaces its value, if it is still at version
// (any with AnyVersion); it takes secrets.manage on it.
func (s *Service) Replace(ctx context.Context, v Viewer, orgID, id uuid.UUID, version int64, in Input) (_ Secret, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Replace", trace.WithAttributes(orgAttr(orgID), secretAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.managed(ctx, v, orgID, id); err != nil {
		return Secret{}, err
	}
	in, err = Validate(in, true)
	if err != nil {
		return Secret{}, err
	}
	var sealed []byte
	if in.Value != "" {
		if sealed, err = s.seal(id, in.Value); err != nil {
			return Secret{}, err
		}
	}
	replaced, err := s.store.Replace(ctx, v.ID, id, version, in.Name, sealed)
	return replaced, wrap("replacing the secret", err)
}

// Delete deletes the secret and every grant on it, if it is still at version (any with AnyVersion); it takes
// secrets.manage on it.
func (s *Service) Delete(ctx context.Context, v Viewer, orgID, id uuid.UUID, version int64) (err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Delete", trace.WithAttributes(orgAttr(orgID), secretAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.managed(ctx, v, orgID, id); err != nil {
		return err
	}
	return wrap("deleting the secret", s.store.Delete(ctx, v.ID, id, version))
}

// Access lists who holds a grant on the secret, by display name; it takes secrets.manage on it, or
// org.grants.manage.
func (s *Service) Access(ctx context.Context, v Viewer, orgID, id uuid.UUID) (_ []Principal, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Access", trace.WithAttributes(orgAttr(orgID), secretAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	_, permissions, err := s.secret(ctx, v, orgID, id)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(permissions, PermManage) {
		if err := s.authz.Can(ctx, v.ID, orgs.PermGrantsManage, auth.ScopeOrganization, orgID); err != nil {
			return nil, fmt.Errorf("checking the viewer's permissions: %w", err)
		}
	}
	access, err := s.store.Access(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("listing who receives the secret: %w", err)
	}
	return access, nil
}

// grantable finds the secret and checks the principal a grant or a revocation names, for a viewer with
// org.grants.manage who holds secrets.read on the secret, as granting a role takes every permission it gives.
func (s *Service) grantable(ctx context.Context, v Viewer, orgID, id, principalID uuid.UUID) (Secret, error) {
	secret, permissions, err := s.secret(ctx, v, orgID, id)
	if err != nil {
		return Secret{}, err
	}
	if err := s.authz.Can(ctx, v.ID, orgs.PermGrantsManage, auth.ScopeOrganization, orgID); err != nil {
		return Secret{}, fmt.Errorf("checking the viewer's permissions: %w", err)
	}
	if !slices.Contains(permissions, PermRead) {
		return Secret{}, fmt.Errorf("%w: granting Secret reader takes %s on the secret", auth.ErrForbidden, PermRead)
	}
	if _, err := s.store.Principal(ctx, orgID, principalID); err != nil {
		return Secret{}, wrap("finding the principal", err)
	}
	return secret, nil
}

// Grant lets one of the organization's principals receive the secret, granting it Secret reader on it; it takes
// org.grants.manage and secrets.read on the secret.
func (s *Service) Grant(ctx context.Context, v Viewer, orgID, id, principalID uuid.UUID) (err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Grant", trace.WithAttributes(orgAttr(orgID), secretAttr(id), principalAttr(principalID)))
	defer span.End()
	defer func() { record(span, err) }()
	secret, err := s.grantable(ctx, v, orgID, id, principalID)
	if err != nil {
		return err
	}
	return wrap("granting Secret reader", s.store.Grant(ctx, v.ID, secret, principalID))
}

// Revoke takes Secret reader on the secret from the principal; it takes org.grants.manage and secrets.read on the
// secret. Grants on the repository or the organization still reach it.
func (s *Service) Revoke(ctx context.Context, v Viewer, orgID, id, principalID uuid.UUID) (err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Revoke", trace.WithAttributes(orgAttr(orgID), secretAttr(id), principalAttr(principalID)))
	defer span.End()
	defer func() { record(span, err) }()
	secret, err := s.grantable(ctx, v, orgID, id, principalID)
	if err != nil {
		return err
	}
	return wrap("revoking Secret reader", s.store.Revoke(ctx, v.ID, secret, principalID))
}

// Receive opens the values of the secrets ids names for principalID, a job's or an agent's, if it holds
// secrets.read on every one: all of them, labelled, or a RefusedError naming the first it may not have. Its callers put the
// values where only the run or the task reads them, and never log them.
func (s *Service) Receive(ctx context.Context, principalID uuid.UUID, ids []uuid.UUID) (_ map[uuid.UUID]Received, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Receive", trace.WithAttributes(principalAttr(principalID), attribute.Int("cobranch.secrets.count", len(ids))))
	defer span.End()
	defer func() { record(span, err) }()
	ids = slices.Compact(slices.SortedFunc(slices.Values(ids), func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) }))
	if len(ids) == 0 {
		return map[uuid.UUID]Received{}, nil
	}
	sealed, err := s.store.Sealed(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("reading the secrets: %w", err)
	}
	for _, id := range ids {
		if _, ok := sealed[id]; !ok {
			return nil, &RefusedError{Label: Label{ID: id}, Missing: true}
		}
		if err := s.authz.Can(ctx, principalID, PermRead, auth.ScopeSecret, id); err != nil {
			if errors.Is(err, auth.ErrForbidden) {
				return nil, &RefusedError{Label: sealed[id].Label}
			}
			return nil, fmt.Errorf("checking the principal's permissions: %w", err)
		}
	}
	if s.sealer == nil {
		return nil, ErrNoSecretsKey
	}
	values := make(map[uuid.UUID]Received, len(ids))
	for _, id := range ids {
		value, err := s.sealer.Open(sealed[id].Value, About(id))
		if err != nil {
			return nil, fmt.Errorf("opening secret %s: %w", id, err)
		}
		values[id] = Received{Label: sealed[id].Label, Value: value}
	}
	return values, nil
}

// Open opens the value of the secret id for Cobranch's own use, which hands it to nobody: the key of an
// organization's provider, with which the Git servers ask its default model to pick a repository's icon. It checks no
// permission, as no principal receives the value, and its callers never log it. ErrNotFound when the secret isn't
// there.
func (s *Service) Open(ctx context.Context, id uuid.UUID) (_ []byte, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Open", trace.WithAttributes(secretAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	sealed, err := s.store.Sealed(ctx, []uuid.UUID{id})
	switch {
	case err != nil:
		return nil, fmt.Errorf("reading the secret: %w", err)
	case len(sealed) == 0:
		return nil, ErrNotFound
	case s.sealer == nil:
		return nil, ErrNoSecretsKey
	}
	value, err := s.sealer.Open(sealed[id].Value, About(id))
	if err != nil {
		return nil, fmt.Errorf("opening secret %s: %w", id, err)
	}
	return value, nil
}

// Values opens the value of every secret of the organization, its repositories' included, for the publication check,
// which searches what a repository would publish for each of them and names one it finds by its label alone. Receive
// hands a principal only the secrets it may read; nothing but the check reads them all. An organization without
// secrets has none to open, with a secrets key or without one. One whose secrets are more than maxCount, or hold more
// than maxSize bytes as the store keeps them, gets a *TooManyError, none of its values read: the check bounds what it
// holds in memory so.
func (s *Service) Values(ctx context.Context, orgID uuid.UUID, maxCount int, maxSize int64) (_ []Received, err error) {
	ctx, span := tracer.Start(ctx, "secrets.Service.Values", trace.WithAttributes(orgAttr(orgID)))
	defer span.End()
	defer func() { record(span, err) }()
	sealed, err := s.store.SealedIn(ctx, orgID, maxCount, maxSize)
	switch {
	case err != nil:
		return nil, fmt.Errorf("reading the secrets: %w", err)
	case len(sealed) == 0:
		return nil, nil
	case s.sealer == nil:
		return nil, ErrNoSecretsKey
	}
	values := make([]Received, 0, len(sealed))
	for _, secret := range sealed {
		value, err := s.sealer.Open(secret.Value, About(secret.ID))
		if err != nil {
			return nil, fmt.Errorf("opening secret %s: %w", secret.ID, err)
		}
		values = append(values, Received{Label: secret.Label, Value: value})
	}
	span.SetAttributes(attribute.Int("cobranch.secrets.count", len(values)))
	return values, nil
}

// wrap keeps the domain's own errors as they are and gives any other what's context.
func wrap(what string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrNameTaken), errors.Is(err, ErrChanged), errors.Is(err, ErrGranted):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}

// record records err on span unless it is one of the domain's answers to the request.
func record(span trace.Span, err error) {
	var verr *orgs.ValidationError
	var refused *RefusedError
	var tooMany *TooManyError
	switch {
	case err == nil, errors.Is(err, ErrNotFound), errors.Is(err, ErrNameTaken), errors.Is(err, ErrChanged), errors.Is(err, ErrGranted),
		errors.Is(err, ErrNoSecretsKey), errors.Is(err, auth.ErrForbidden), errors.As(err, &verr), errors.As(err, &refused), errors.As(err, &tooMany):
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
func secretAttr(id uuid.UUID) attribute.KeyValue {
	return attribute.String("cobranch.secret.id", id.String())
}
func principalAttr(id uuid.UUID) attribute.KeyValue {
	return attribute.String("cobranch.principal.id", id.String())
}
