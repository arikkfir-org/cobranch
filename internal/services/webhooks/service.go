package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/webhooks")

// Service runs the webhooks' settings: every operation checks its viewer's permissions through the authorizer first,
// and seals headers and signing secrets with the installation's secrets key.
type Service struct {
	store  Store
	authz  *auth.Authorizer
	sealer auth.Sealer
	newID  func() uuid.UUID
	// restURL is the REST API's public URL, which a listed delivery's event names things under, as its post did;
	// empty for none.
	restURL string
	// notifier says when an organization's webhooks or deliveries may have changed, for those who follow them; nil,
	// which never says, leaves them to read again once a minute.
	notifier live.Notifier
	// now tells the time an events read answers its cursor at.
	now func() time.Time
}

// NewService returns a Service over store, checking permissions with authz and sealing with sealer: nil when the
// installation has no secrets key, which leaves webhooks listed but none added or changed.
func NewService(store Store, authz *auth.Authorizer, sealer auth.Sealer) *Service {
	return &Service{store: store, authz: authz, sealer: sealer, newID: newID, now: time.Now}
}

// WithRESTURL has the deliveries Deliveries lists name what their events name under restURL, the REST API's public
// URL, as the controller's posts do.
func (s *Service) WithRESTURL(restURL string) *Service {
	s.restURL = restURL
	return s
}

// WithNotifier has the service's followers read again as soon as n says their organization's webhooks or deliveries
// changed; without it, they read them once a minute.
func (s *Service) WithNotifier(n live.Notifier) *Service {
	s.notifier = n
	return s
}

// newID is a new webhook's ID: a version 7 UUID, or a random one if the clock can't give one.
func newID() uuid.UUID {
	if id, err := uuid.NewV7(); err == nil {
		return id
	}
	return uuid.New()
}

// Viewer is who an operation runs for: a signed-in user, or an API key.
type Viewer = auth.User

// place checks that v manages the webhooks where they live, the organization's (repoID uuid.Nil) or a repository's:
// ErrNotFound when v can't see it, auth.ErrForbidden without webhooks.manage there.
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

// issueKinds are the events that carry an issue: its changes, and the messages of its chat.
var issueKinds = []Kind{KindIssueChanged, KindMessagePosted}

// reads checks that v may read what a webhook's events carry, where it lives, so that a webhook posts nothing its
// manager may not read: every repository's, for an organization's webhook (repo.read at the organization; a
// repository's webhook took repo.read there already, in place), and issues, for the events that carry one (issues.read
// there). ErrEventsUnreadable otherwise.
func (s *Service) reads(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, events []Kind) error {
	scope, scopeID := auth.ScopeOrganization, orgID
	if repoID != uuid.Nil {
		scope, scopeID = auth.ScopeRepository, repoID
	}
	permissions, err := s.authz.Holds(ctx, v.ID, scope, scopeID)
	if err != nil {
		return fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	switch {
	case !slices.Contains(permissions, repos.PermRead):
		return fmt.Errorf("%w: %s at the %s", ErrEventsUnreadable, repos.PermRead, scope)
	case slices.ContainsFunc(events, func(k Kind) bool { return slices.Contains(issueKinds, k) }) && !slices.Contains(permissions, issues.PermRead):
		return fmt.Errorf("%w: %s at the %s", ErrEventsUnreadable, issues.PermRead, scope)
	}
	return nil
}

// managed finds one of the organization's webhooks for v, who manages the webhooks where it lives: ErrNotFound when v
// can't see that place, auth.ErrForbidden without webhooks.manage there.
func (s *Service) managed(ctx context.Context, v Viewer, orgID, id uuid.UUID) (Webhook, error) {
	w, err := s.store.Get(ctx, id)
	if err != nil {
		return Webhook{}, wrap("finding the webhook", err)
	}
	if w.OrgID != orgID {
		return Webhook{}, ErrNotFound
	}
	if err := s.place(ctx, v, orgID, w.RepoID); err != nil {
		return Webhook{}, err
	}
	return w, nil
}

// List lists the webhooks of the organization's own (repoID uuid.Nil) or of one of its repositories, oldest first;
// it takes webhooks.manage there.
func (s *Service) List(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ []Webhook, err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.List", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.place(ctx, v, orgID, repoID); err != nil {
		return nil, err
	}
	list, err := s.store.List(ctx, orgID, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the webhooks: %w", err)
	}
	return list, nil
}

// FollowList sends the webhooks List lists at once, then again each time they change, until ctx ends or a read fails,
// and then closes the channel. Settings · Webhooks follows them this way.
func (s *Service) FollowList(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) (_ <-chan []Webhook, err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.FollowList", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	lists, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Webhook, error) {
		return s.List(ctx, v, orgID, repoID)
	}, orgID)
	return lists, wrap("following the webhooks", err)
}

// Get answers one of the organization's webhooks; it takes webhooks.manage where it lives.
func (s *Service) Get(ctx context.Context, v Viewer, orgID, id uuid.UUID) (_ Webhook, err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.Get", trace.WithAttributes(orgAttr(orgID), webhookAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	return s.managed(ctx, v, orgID, id)
}

// Create adds a webhook to the organization's settings (repoID uuid.Nil) or to one of its repositories', with a
// signing secret of its own, which it answers this once; it takes webhooks.manage there, and reading what its events
// carry (reads). A header it copies from another webhook takes webhooks.manage where that webhook lives too
// (copyHeaders).
func (s *Service) Create(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, in Input) (_ Signed, err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.Create", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if err := s.place(ctx, v, orgID, repoID); err != nil {
		return Signed{}, err
	}
	in, err = Validate(in, nil)
	if err != nil {
		return Signed{}, err
	}
	if err := s.reads(ctx, v, orgID, repoID, in.Events); err != nil {
		return Signed{}, err
	}
	if s.sealer == nil {
		return Signed{}, ErrNoSecretsKey
	}
	if in.Headers, err = s.copyHeaders(ctx, v, in.Headers); err != nil {
		return Signed{}, err
	}
	id := s.newID()
	names, sealedHeaders, err := s.sealHeaders(id, in.Headers, nil)
	if err != nil {
		return Signed{}, err
	}
	secret, sealedSecret, err := s.newSigningSecret(id)
	if err != nil {
		return Signed{}, err
	}
	w, err := s.store.Create(ctx, v.ID, Webhook{ID: id, OrgID: orgID, RepoID: repoID, URL: in.URL, Events: in.Events, Branches: in.Branches,
		Issues: in.Issues, BodyFormat: in.BodyFormat, HeaderNames: names, SigningSecretHint: auth.Hint(secret)}, sealedHeaders, sealedSecret, MaxWebhooks)
	if err != nil {
		return Signed{}, wrap("creating the webhook", err)
	}
	return Signed{Webhook: w, SigningSecret: secret}, nil
}

// Replace replaces what a manager sets of a webhook, if it is still at version (any with AnyVersion): a change names
// its body format, which only an addition may leave out, and a header left without a value keeps the one it has; it
// takes webhooks.manage where the webhook lives, and reading what its events carry (reads). A header it copies from
// another webhook takes webhooks.manage where that webhook lives too (copyHeaders). Branches or issues it leaves nil
// stay as the webhook watches them.
func (s *Service) Replace(ctx context.Context, v Viewer, orgID, id uuid.UUID, version int64, in Input) (_ Webhook, err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.Replace", trace.WithAttributes(orgAttr(orgID), webhookAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	current, err := s.managed(ctx, v, orgID, id)
	if err != nil {
		return Webhook{}, err
	}
	if in.BodyFormat == "" {
		return Webhook{}, &auth.ValidationError{Field: "bodyFormat", Code: "webhook.body_format_invalid", Message: "a webhook's change names its body format, event or text"}
	}
	if in.Branches == nil {
		in.Branches = current.Branches
	}
	if in.Issues == nil {
		in.Issues = current.Issues
	}
	keptNames, sealedKept, err := s.store.SealedHeaders(ctx, id)
	if err != nil {
		return Webhook{}, wrap("reading the webhook's headers", err)
	}
	in, err = Validate(in, keptNames)
	if err != nil {
		return Webhook{}, err
	}
	if err := s.reads(ctx, v, orgID, current.RepoID, in.Events); err != nil {
		return Webhook{}, err
	}
	if s.sealer == nil {
		return Webhook{}, ErrNoSecretsKey
	}
	kept, err := OpenHeaders(s.sealer, id, sealedKept)
	if err != nil {
		return Webhook{}, err
	}
	if in.Headers, err = s.copyHeaders(ctx, v, in.Headers); err != nil {
		return Webhook{}, err
	}
	names, sealedHeaders, err := s.sealHeaders(id, in.Headers, kept)
	if err != nil {
		return Webhook{}, err
	}
	w, err := s.store.Replace(ctx, v.ID, id, version, Webhook{URL: in.URL, Events: in.Events, Branches: in.Branches, Issues: in.Issues,
		BodyFormat: in.BodyFormat, HeaderNames: names}, sealedHeaders)
	return w, wrap("replacing the webhook", err)
}

// RotateSigningSecret gives a webhook a new signing secret, which it answers this once, in place of the one it has,
// which signs no post after; it takes webhooks.manage where the webhook lives.
func (s *Service) RotateSigningSecret(ctx context.Context, v Viewer, orgID, id uuid.UUID) (_ Signed, err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.RotateSigningSecret", trace.WithAttributes(orgAttr(orgID), webhookAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.managed(ctx, v, orgID, id); err != nil {
		return Signed{}, err
	}
	if s.sealer == nil {
		return Signed{}, ErrNoSecretsKey
	}
	secret, sealed, err := s.newSigningSecret(id)
	if err != nil {
		return Signed{}, err
	}
	w, err := s.store.ReplaceSigningSecret(ctx, v.ID, id, sealed, auth.Hint(secret))
	if err != nil {
		return Signed{}, wrap("replacing the webhook's signing secret", err)
	}
	return Signed{Webhook: w, SigningSecret: secret}, nil
}

// Delete deletes a webhook and its deliveries, if it is still at version (any with AnyVersion); it takes
// webhooks.manage where the webhook lives. Deliveries not yet posted are never posted.
func (s *Service) Delete(ctx context.Context, v Viewer, orgID, id uuid.UUID, version int64) (err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.Delete", trace.WithAttributes(orgAttr(orgID), webhookAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.managed(ctx, v, orgID, id); err != nil {
		return err
	}
	return wrap("deleting the webhook", s.store.Delete(ctx, v.ID, id, version))
}

// Deliveries reads a page of a webhook's deliveries, newest first, after before (the newest when zero), of at most
// limit (DefaultPageSize when 0), each event as its post carried it; it takes webhooks.manage where the webhook lives,
// and reading what its events carry, those it gets now and those of the page, which it may have got before a change
// (ErrEventsUnreadable).
func (s *Service) Deliveries(ctx context.Context, v Viewer, orgID, id uuid.UUID, before Cursor, limit int) (_ DeliveryPage, err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.Deliveries", trace.WithAttributes(orgAttr(orgID), webhookAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	w, err := s.managed(ctx, v, orgID, id)
	if err != nil {
		return DeliveryPage{}, err
	}
	switch {
	case limit == 0:
		limit = DefaultPageSize
	case limit < 0 || limit > MaxPageSize:
		return DeliveryPage{}, &auth.ValidationError{Field: "limit", Code: "limit.invalid", Message: fmt.Sprintf("a page holds 1 to %d deliveries", MaxPageSize)}
	}
	page, err := s.store.Deliveries(ctx, id, before, limit)
	if err != nil {
		return DeliveryPage{}, fmt.Errorf("listing the webhook's deliveries: %w", err)
	}
	kinds := slices.Clone(w.Events)
	for _, d := range page.Deliveries {
		kinds = append(kinds, d.EventKind)
	}
	if err := s.reads(ctx, v, orgID, w.RepoID, kinds); err != nil {
		return DeliveryPage{}, err
	}
	for i, d := range page.Deliveries {
		if page.Deliveries[i].Event, err = WithURLs(d.Event, s.restURL); err != nil {
			return DeliveryPage{}, fmt.Errorf("reading delivery %s: %w", d.ID, err)
		}
	}
	return page, nil
}

// FollowDeliveries sends the page Deliveries reads at once, then again each time the organization's deliveries change,
// until ctx ends or a read fails (the webhook deleted among them), and then closes the channel.
func (s *Service) FollowDeliveries(ctx context.Context, v Viewer, orgID, id uuid.UUID, before Cursor, limit int) (_ <-chan DeliveryPage, err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.FollowDeliveries", trace.WithAttributes(orgAttr(orgID), webhookAttr(id)))
	defer span.End()
	defer func() { record(span, err) }()
	pages, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) (DeliveryPage, error) {
		page, err := s.Deliveries(ctx, v, orgID, id, before, limit)
		if errors.Is(err, ErrNotFound) {
			return DeliveryPage{}, fmt.Errorf("%w: %w", live.ErrGone, err)
		}
		return page, err
	}, orgID)
	return pages, wrap("following the webhook's deliveries", err)
}

// newSigningSecret is a new signing secret for the webhook id, and the secret sealed for it.
func (s *Service) newSigningSecret(id uuid.UUID) (string, []byte, error) {
	secret := auth.NewSecret(auth.PrefixWebhookSecret)
	sealed, err := s.sealer.Seal([]byte(secret), SigningSecretAbout(id))
	if err != nil {
		return "", nil, fmt.Errorf("sealing the signing secret: %w", err)
	}
	return secret, sealed, nil
}

// copyHeaders gives each of the headers that copies its value from another webhook the value that webhook's header of
// the same name has. That webhook may be any organization's, and v manages the webhooks where it lives. The value
// never leaves Cobranch: it is sealed again for the webhook it is copied to. A header whose webhook v can't see, or
// which has no header of that name, is refused, and so is one whose webhook v sees but doesn't manage.
func (s *Service) copyHeaders(ctx context.Context, v Viewer, headers []Header) ([]Header, error) {
	opened := map[uuid.UUID]map[string]string{}
	out := slices.Clone(headers)
	for i, h := range out {
		if h.FromWebhookID == uuid.Nil {
			continue
		}
		values, ok := opened[h.FromWebhookID]
		if !ok {
			var err error
			if values, err = s.headersOf(ctx, v, h.FromWebhookID); err != nil {
				return nil, err
			}
			opened[h.FromWebhookID] = values
		}
		value, found := "", false
		for name, headerValue := range values {
			if strings.EqualFold(name, h.Name) {
				value, found = headerValue, true
			}
		}
		if !found {
			return nil, &auth.ValidationError{Field: "headers", Code: "webhook.header_copy_invalid",
				Message: fmt.Sprintf("header %s copies from webhook %s, which has no header %s", h.Name, h.FromWebhookID, h.Name)}
		}
		out[i] = Header{Name: h.Name, Value: value}
	}
	return out, nil
}

// headersOf opens the headers of the webhook id, by name, for v, who manages the webhooks where it lives: a
// validation error when v can't see it, auth.ErrForbidden when v sees it but doesn't manage it.
func (s *Service) headersOf(ctx context.Context, v Viewer, id uuid.UUID) (map[string]string, error) {
	missing := &auth.ValidationError{Field: "headers", Code: "webhook.header_copy_invalid",
		Message: fmt.Sprintf("a header copies from webhook %s, which isn't one you can see", id)}
	source, err := s.store.Get(ctx, id)
	if err == nil {
		err = s.place(ctx, v, source.OrgID, source.RepoID)
	}
	var sealed []byte
	if err == nil {
		_, sealed, err = s.store.SealedHeaders(ctx, id)
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, missing
	case err != nil:
		return nil, fmt.Errorf("copying a header from webhook %s: %w", id, err)
	}
	return OpenHeaders(s.sealer, id, sealed)
}

// sealHeaders seals headers for the webhook id, each without a value taking the one kept has under its name, and
// answers their names in order; nil sealed without headers.
func (s *Service) sealHeaders(id uuid.UUID, headers []Header, kept map[string]string) ([]string, []byte, error) {
	names := make([]string, 0, len(headers))
	if len(headers) == 0 {
		return names, nil, nil
	}
	values := make(map[string]string, len(headers))
	for _, h := range headers {
		value := h.Value
		if value == "" {
			for name, v := range kept {
				if strings.EqualFold(name, h.Name) {
					value = v
				}
			}
		}
		names = append(names, h.Name)
		values[h.Name] = value
	}
	plain, err := json.Marshal(values)
	if err != nil {
		return nil, nil, fmt.Errorf("writing the headers: %w", err)
	}
	sealed, err := s.sealer.Seal(plain, HeadersAbout(id))
	if err != nil {
		return nil, nil, fmt.Errorf("sealing the headers: %w", err)
	}
	return names, sealed, nil
}

// OpenHeaders opens the headers of the webhook id, sealed together with sealer, by name; none for nil.
func OpenHeaders(sealer auth.Sealer, id uuid.UUID, sealed []byte) (map[string]string, error) {
	if len(sealed) == 0 {
		return map[string]string{}, nil
	}
	if sealer == nil {
		return nil, ErrNoSecretsKey
	}
	plain, err := sealer.Open(sealed, HeadersAbout(id))
	if err != nil {
		return nil, fmt.Errorf("opening webhook %s's headers: %w", id, err)
	}
	var values map[string]string
	if err := json.Unmarshal(plain, &values); err != nil {
		return nil, fmt.Errorf("reading webhook %s's headers: %w", id, err)
	}
	return values, nil
}

// wrap keeps the domain's own errors as they are and gives any other what's context.
func wrap(what string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrChanged), errors.Is(err, ErrTooMany):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}

// record records err on span unless it is one of the domain's answers to the request.
func record(span trace.Span, err error) {
	var verr *auth.ValidationError
	switch {
	case err == nil, errors.Is(err, ErrNotFound), errors.Is(err, ErrChanged), errors.Is(err, ErrTooMany), errors.Is(err, ErrNoSecretsKey),
		errors.Is(err, auth.ErrForbidden), errors.As(err, &verr):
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
func webhookAttr(id uuid.UUID) attribute.KeyValue {
	return attribute.String("cobranch.webhook.id", id.String())
}
