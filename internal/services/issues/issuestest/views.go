package issuestest

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/issues"
)

// views keeps the saved views, by ID, each with its organization in orgOf, and who pinned which: an issues.ViewStore
// in memory.
type views struct {
	saved map[uuid.UUID]issues.View
	orgOf map[uuid.UUID]uuid.UUID
	pins  map[[2]uuid.UUID]bool
}

// Views lists the organization's views that viewerID reads, by name.
func (s *Store) Views(_ context.Context, orgID, viewerID uuid.UUID) ([]issues.View, error) {
	var out []issues.View
	for id, v := range s.saved {
		if s.orgOf[id] == orgID && (v.Shared || (v.Owner != nil && v.Owner.ID == viewerID)) {
			out = append(out, s.pinned(v, viewerID))
		}
	}
	slices.SortFunc(out, func(a, b issues.View) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID.String(), b.ID.String()))
	})
	return out, nil
}

// View finds one of the organization's views.
func (s *Store) View(_ context.Context, orgID, viewerID, viewID uuid.UUID) (issues.View, error) {
	v, ok := s.saved[viewID]
	if !ok || s.orgOf[viewID] != orgID {
		return issues.View{}, issues.ErrViewNotFound
	}
	return s.pinned(v, viewerID), nil
}

// pinned is v, saying whether viewerID pinned it, with its owner's name.
func (s *Store) pinned(v issues.View, viewerID uuid.UUID) issues.View {
	v.Pinned = s.pins[[2]uuid.UUID{viewerID, v.ID}]
	if v.Owner != nil {
		v.Owner = &issues.Principal{ID: v.Owner.ID, DisplayName: s.Orgs.Names[v.Owner.ID], IsAgent: s.Agents[v.Owner.ID] != uuid.Nil}
	}
	return v
}

// CreateView keeps the view, or answers issues.ErrTooManyViews past issues.MaxViews of its owner's.
func (s *Store) CreateView(_ context.Context, actor, orgID uuid.UUID, view issues.View) (issues.View, error) {
	if s.Fail != nil {
		return issues.View{}, s.Fail
	}
	owned := 0
	for id, v := range s.saved {
		if s.orgOf[id] == orgID && v.Owner != nil && v.Owner.ID == actor {
			owned++
		}
	}
	if owned >= issues.MaxViews {
		return issues.View{}, issues.ErrTooManyViews
	}
	s.saved[view.ID], s.orgOf[view.ID] = view, orgID
	return s.pinned(view, actor), nil
}

// UpdateView writes the view over the one at version, and takes a personal one off everyone's pins but its owner's.
func (s *Store) UpdateView(_ context.Context, actor, orgID uuid.UUID, view issues.View, version int64) (issues.View, error) {
	if s.Fail != nil {
		return issues.View{}, s.Fail
	}
	kept, ok := s.saved[view.ID]
	switch {
	case !ok || s.orgOf[view.ID] != orgID:
		return issues.View{}, issues.ErrViewNotFound
	case kept.Version != version:
		return issues.View{}, issues.ErrViewChanged
	}
	view.Version = version + 1
	s.saved[view.ID] = view
	if !view.Shared {
		for pin := range s.pins {
			if pin[1] == view.ID && (view.Owner == nil || pin[0] != view.Owner.ID) {
				delete(s.pins, pin)
			}
		}
	}
	return s.pinned(view, actor), nil
}

// DeleteView deletes the view at version, with its pins.
func (s *Store) DeleteView(_ context.Context, _, orgID, viewID uuid.UUID, version int64) error {
	if s.Fail != nil {
		return s.Fail
	}
	kept, ok := s.saved[viewID]
	switch {
	case !ok || s.orgOf[viewID] != orgID:
		return issues.ErrViewNotFound
	case kept.Version != version:
		return issues.ErrViewChanged
	}
	delete(s.saved, viewID)
	for pin := range s.pins {
		if pin[1] == viewID {
			delete(s.pins, pin)
		}
	}
	return nil
}

// Pin pins the view for actor.
func (s *Store) Pin(_ context.Context, actor, _, viewID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	s.pins[[2]uuid.UUID{actor, viewID}] = true
	return nil
}

// Unpin takes the view off actor's pins.
func (s *Store) Unpin(_ context.Context, actor, _, viewID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	delete(s.pins, [2]uuid.UUID{actor, viewID})
	return nil
}
