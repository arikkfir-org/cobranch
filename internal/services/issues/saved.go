package issues

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// ViewStore is what the database keeps of saved views and of the views people pin. Each write is one transaction
// that acts for actor, so the audit log records who changed each row.
type ViewStore interface {
	// Views lists the organization's saved views that viewerID reads, the shared ones and its own, by name. Each says
	// whether viewerID pinned it.
	Views(ctx context.Context, orgID, viewerID uuid.UUID) ([]View, error)
	// View finds one of the organization's saved views, saying whether viewerID pinned it, or ErrViewNotFound.
	View(ctx context.Context, orgID, viewerID, viewID uuid.UUID) (View, error)
	// CreateView records view, owned by actor, and answers it as kept. It answers ErrTooManyViews when actor owns
	// MaxViews in the organization already.
	CreateView(ctx context.Context, actor, orgID uuid.UUID, view View) (View, error)
	// UpdateView writes view's name, sharing and definition over the one at version, and answers it as kept. A view
	// made personal leaves everyone's pins but its owner's. It answers ErrViewChanged when the view is at another
	// version now, and ErrViewNotFound when it is gone.
	UpdateView(ctx context.Context, actor, orgID uuid.UUID, view View, version int64) (View, error)
	// DeleteView deletes the view at version with its pins, or answers ErrViewChanged or ErrViewNotFound.
	DeleteView(ctx context.Context, actor, orgID, viewID uuid.UUID, version int64) error
	// Pin pins the view for actor. Pinning it again changes nothing.
	Pin(ctx context.Context, actor, orgID, viewID uuid.UUID) error
	// Unpin takes the view off actor's pins.
	Unpin(ctx context.Context, actor, orgID, viewID uuid.UUID) error
}

// visits reports whether v holds nothing of their own in the organization, as a visitor does: only what anyone may
// read there. A visitor reads the built-in views alone, and saves and pins none. Transports mark a visitor's request
// (auth.AsVisitor) only for the operations visitors take, so a change has to ask the grants.
func (s *Service) visits(ctx context.Context, v Viewer, orgID uuid.UUID) (bool, error) {
	if v.ID == auth.AnonymousID || auth.Visiting(ctx) {
		return true, nil
	}
	own, err := s.authz.Own(ctx, v.ID, auth.ScopeOrganization, orgID)
	if err != nil || len(own) > 0 {
		return false, wrap("reading the viewer's own permissions", err)
	}
	ids, err := s.authz.OwnRepositories(ctx, v.ID, orgID, repos.PermRead)
	return len(ids) == 0, wrap("listing the repositories the viewer reads by their own grants", err)
}

// refuseVisitors answers auth.ErrForbidden when v visits the organization, since a visitor saves and pins no views.
func (s *Service) refuseVisitors(ctx context.Context, v Viewer, orgID uuid.UUID) error {
	visitor, err := s.visits(ctx, v, orgID)
	if err != nil {
		return err
	}
	if visitor {
		return fmt.Errorf("%w: a visitor saves no issue views", auth.ErrForbidden)
	}
	return nil
}

// Views lists the views of the organization that v reads: the built-in views, then the saved views that are shared
// and v's own personal ones, by name. It takes issues.read, at the organization or on one of its repositories. A
// visitor reads the built-in views alone.
func (s *Service) Views(ctx context.Context, v Viewer, orgID uuid.UUID) ([]View, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Views")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()))
	if _, err := s.reaches(ctx, v, orgID); err != nil {
		return nil, recordFailure(span, "listing the issue views", err)
	}
	views := BuiltInViews()
	if visitor, err := s.visits(ctx, v, orgID); err != nil || visitor {
		return views, recordFailure(span, "listing the issue views", err)
	}
	saved, err := s.store.Views(ctx, orgID, v.ID)
	if err != nil {
		return nil, recordFailure(span, "listing the issue views", err)
	}
	return append(views, saved...), nil
}

// View finds one of the views of the organization that v reads, by the key the API names it by. It takes what Views
// takes, and answers ErrViewNotFound for a view v doesn't read.
func (s *Service) View(ctx context.Context, v Viewer, orgID uuid.UUID, key string) (View, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.View")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.String("cobranch.issue_view.key", key))
	if _, err := s.reaches(ctx, v, orgID); err != nil {
		return View{}, recordFailure(span, "reading the issue view", err)
	}
	view, err := s.view(ctx, v, orgID, key)
	return view, recordFailure(span, "reading the issue view", err)
}

// view finds a view v reads by its key: a built-in view, a shared one or v's own. v reaches the organization's
// issues already.
func (s *Service) view(ctx context.Context, v Viewer, orgID uuid.UUID, key string) (View, error) {
	if view, ok := builtInView(key); ok {
		return view, nil
	}
	id, err := uuid.Parse(key)
	if err != nil {
		return View{}, ErrViewNotFound
	}
	visitor, err := s.visits(ctx, v, orgID)
	if err != nil {
		return View{}, err
	}
	if visitor {
		return View{}, ErrViewNotFound
	}
	view, err := s.store.View(ctx, orgID, v.ID, id)
	if err != nil {
		return View{}, wrapView("finding the issue view", err)
	}
	if !view.Shared && (view.Owner == nil || view.Owner.ID != v.ID) {
		return View{}, ErrViewNotFound
	}
	return view, nil
}

// CreateView saves a view of the organization's issues, owned by v. A personal view takes issues.read, and a shared
// one issues.write at the organization. A visitor saves none.
func (s *Service) CreateView(ctx context.Context, v Viewer, orgID uuid.UUID, in ViewInput) (View, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.CreateView")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()))
	if err := s.maySave(ctx, v, orgID, in.Shared); err != nil {
		return View{}, recordFailure(span, "saving the issue view", err)
	}
	name, err := ValidateViewName(in.Name)
	if err != nil {
		return View{}, err
	}
	definition, err := ValidateDefinition(in.Definition)
	if err != nil {
		return View{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return View{}, fmt.Errorf("making an ID: %w", err)
	}
	now := s.now()
	view := View{ID: id, Name: name, Shared: in.Shared, Owner: &Principal{ID: v.ID}, Definition: definition, CreatedAt: now, UpdatedAt: now,
		Version: 1}
	view, err = s.store.CreateView(ctx, v.ID, orgID, view)
	if err != nil {
		return View{}, recordFailure(span, "saving the issue view", wrapView("saving the issue view", err))
	}
	span.SetAttributes(attribute.String("cobranch.issue_view.key", view.Key()))
	return view, nil
}

// maySave checks that v may save a view of the organization's issues: one that reaches them, and is no visitor. A
// shared view also takes issues.write at the organization.
func (s *Service) maySave(ctx context.Context, v Viewer, orgID uuid.UUID, shared bool) error {
	if _, err := s.reaches(ctx, v, orgID); err != nil {
		return err
	}
	if err := s.refuseVisitors(ctx, v, orgID); err != nil {
		return err
	}
	if shared {
		return s.require(ctx, v, orgID, PermWrite)
	}
	return nil
}

// UpdateView changes one of the organization's saved views, made from version, or from any version for 0. A
// personal view is its owner's alone to change. A shared view takes issues.write for its owner and issues.manage for
// anyone else. Sharing a personal view takes issues.write. A view made personal stays its owner's, and leaves
// everyone else's pins. A view whose owner was deleted stays shared, since nobody could read it as a personal one.
func (s *Service) UpdateView(ctx context.Context, v Viewer, orgID uuid.UUID, key string, p ViewPatch, version int64) (View, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.UpdateView")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.String("cobranch.issue_view.key", key))
	view, err := s.changeable(ctx, v, orgID, key)
	if err != nil {
		return View{}, recordFailure(span, "changing the issue view", err)
	}
	if version < 0 || Stale(version, view.Version) {
		return View{}, recordFailure(span, "changing the issue view", ErrViewChanged)
	}
	if view, err = s.patched(ctx, v, orgID, view, p); err != nil {
		return View{}, recordFailure(span, "changing the issue view", err)
	}
	view, err = s.store.UpdateView(ctx, v.ID, orgID, view, view.Version)
	return view, recordFailure(span, "changing the issue view", wrapView("changing the issue view", err))
}

// patched is view with p's changes, each checked.
func (s *Service) patched(ctx context.Context, v Viewer, orgID uuid.UUID, view View, p ViewPatch) (View, error) {
	var err error
	if p.Name != nil {
		if view.Name, err = ValidateViewName(*p.Name); err != nil {
			return View{}, err
		}
	}
	if view.Definition, err = ValidateDefinition(p.Patched(view.Definition)); err != nil {
		return View{}, err
	}
	if p.Shared != nil && *p.Shared && !view.Shared {
		if err := s.require(ctx, v, orgID, PermWrite); err != nil {
			return View{}, err
		}
	}
	if p.Shared != nil {
		view.Shared = *p.Shared
	}
	if !view.Shared && view.Owner == nil {
		return View{}, &orgs.ValidationError{Field: "shared", Code: "shared.invalid", Message: "a view whose owner was deleted stays shared"}
	}
	return view, nil
}

// DeleteView deletes one of the organization's saved views, at the version it was read at, or at any for 0, with
// everyone's pins of it. It takes what UpdateView takes.
func (s *Service) DeleteView(ctx context.Context, v Viewer, orgID uuid.UUID, key string, version int64) error {
	ctx, span := tracer.Start(ctx, "issues.Service.DeleteView")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.String("cobranch.issue_view.key", key))
	view, err := s.changeable(ctx, v, orgID, key)
	if err != nil {
		return recordFailure(span, "deleting the issue view", err)
	}
	if version < 0 || Stale(version, view.Version) {
		return recordFailure(span, "deleting the issue view", ErrViewChanged)
	}
	err = s.store.DeleteView(ctx, v.ID, orgID, view.ID, view.Version)
	return recordFailure(span, "deleting the issue view", wrapView("deleting the issue view", err))
}

// changeable finds a saved view that v reads and may change or delete. A built-in view is ErrBuiltInView.
func (s *Service) changeable(ctx context.Context, v Viewer, orgID uuid.UUID, key string) (View, error) {
	view, err := s.saved(ctx, v, orgID, key)
	if err != nil {
		return View{}, err
	}
	own := view.Owner != nil && view.Owner.ID == v.ID
	if !view.Shared {
		return view, nil
	}
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeOrganization, orgID)
	if err != nil {
		return View{}, fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	if slices.Contains(permissions, PermManage) || (own && slices.Contains(permissions, PermWrite)) {
		return view, nil
	}
	return View{}, fmt.Errorf("%w: %s on a shared view of your own, or %s at the organization", auth.ErrForbidden, PermWrite, PermManage)
}

// saved finds a saved view that v reads, and no visitor: a built-in view is ErrBuiltInView.
func (s *Service) saved(ctx context.Context, v Viewer, orgID uuid.UUID, key string) (View, error) {
	if _, err := s.reaches(ctx, v, orgID); err != nil {
		return View{}, err
	}
	if err := s.refuseVisitors(ctx, v, orgID); err != nil {
		return View{}, err
	}
	view, err := s.view(ctx, v, orgID, key)
	if err != nil {
		return View{}, err
	}
	if view.BuiltIn != "" {
		return View{}, ErrBuiltInView
	}
	return view, nil
}

// Pin pins one of the organization's saved views for v, which the Console shows under Issues in the sidebar. It takes
// a saved view v reads, and no visitor. A built-in view always shows there, so it is ErrBuiltInView.
func (s *Service) Pin(ctx context.Context, v Viewer, orgID uuid.UUID, key string) (View, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Pin")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.String("cobranch.issue_view.key", key))
	view, err := s.saved(ctx, v, orgID, key)
	if err != nil {
		return View{}, recordFailure(span, "pinning the issue view", err)
	}
	if err := s.store.Pin(ctx, v.ID, orgID, view.ID); err != nil {
		return View{}, recordFailure(span, "pinning the issue view", wrapView("pinning the issue view", err))
	}
	view.Pinned = true
	return view, nil
}

// Unpin takes one of the organization's saved views off v's pins. It takes what Pin takes.
func (s *Service) Unpin(ctx context.Context, v Viewer, orgID uuid.UUID, key string) error {
	ctx, span := tracer.Start(ctx, "issues.Service.Unpin")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.String("cobranch.issue_view.key", key))
	view, err := s.saved(ctx, v, orgID, key)
	if err != nil {
		return recordFailure(span, "unpinning the issue view", err)
	}
	return recordFailure(span, "unpinning the issue view", wrapView("unpinning the issue view", s.store.Unpin(ctx, v.ID, orgID, view.ID)))
}

// wrapView adds what failed to err, unless it is one of the views' answers.
func wrapView(what string, err error) error {
	if err == nil || errors.Is(err, ErrViewNotFound) || errors.Is(err, ErrViewChanged) || errors.Is(err, ErrTooManyViews) {
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}
