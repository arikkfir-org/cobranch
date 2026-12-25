package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// viewDefinition is a view's definition as column definition keeps it, in the shape the API takes it. A descending
// sort's property starts with "-". A view saved before group layouts has none, and draws separate grids.
type viewDefinition struct {
	Layout           string       `json:"layout"`
	Filter           storedFilter `json:"filter"`
	GroupBy          []string     `json:"groupBy"`
	Sort             []string     `json:"sort"`
	Properties       []string     `json:"properties"`
	GroupLayout      string       `json:"groupLayout,omitempty"`
	EmptyGroupsShown bool         `json:"emptyGroupsShown,omitempty"`
}

// definitionJSON is d as column definition keeps it.
func definitionJSON(d issues.Definition) ([]byte, error) {
	out := viewDefinition{Layout: string(d.Layout), Filter: storedFilterOf(d.Filter), GroupBy: []string{}, Sort: []string{}, Properties: []string{},
		GroupLayout: string(d.GroupLayout), EmptyGroupsShown: d.EmptyGroupsShown}
	for _, p := range d.GroupBy {
		out.GroupBy = append(out.GroupBy, string(p))
	}
	for _, k := range d.Sort {
		key := string(k.Property)
		if k.Descending {
			key = "-" + key
		}
		out.Sort = append(out.Sort, key)
	}
	for _, p := range d.Properties {
		out.Properties = append(out.Properties, string(p))
	}
	definition, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("encoding the view's definition: %w", err)
	}
	return definition, nil
}

// definitionOf is a definition as column definition keeps it, for the domain.
func definitionOf(raw []byte) (issues.Definition, error) {
	var in viewDefinition
	if err := json.Unmarshal(raw, &in); err != nil {
		return issues.Definition{}, fmt.Errorf("decoding the view's definition: %w", err)
	}
	d := issues.Definition{Layout: issues.Layout(in.Layout), Filter: issues.Filter{Match: issues.Match(in.Filter.Match)},
		GroupLayout: issues.GroupLayout(in.GroupLayout), EmptyGroupsShown: in.EmptyGroupsShown}
	if d.GroupLayout == "" {
		d.GroupLayout = issues.GroupLayoutGrids
	}
	for _, c := range in.Filter.Conditions {
		d.Filter.Conditions = append(d.Filter.Conditions, issues.Condition{Property: issues.Property(c.Property), Operator: issues.Operator(c.Operator),
			Values: c.Values})
	}
	for _, p := range in.GroupBy {
		d.GroupBy = append(d.GroupBy, issues.Property(p))
	}
	for _, key := range in.Sort {
		property, descending := strings.CutPrefix(key, "-")
		d.Sort = append(d.Sort, issues.SortKey{Property: issues.Property(property), Descending: descending})
	}
	for _, p := range in.Properties {
		d.Properties = append(d.Properties, issues.Property(p))
	}
	return d, nil
}

// viewOf is a saved view's row as the domain keeps it.
func viewOf(v queries.IssueView, ownerName, ownerUsername, ownerKind *string, pinned bool) (issues.View, error) {
	d, err := definitionOf(v.Definition)
	if err != nil {
		return issues.View{}, err
	}
	out := issues.View{ID: v.ID, Name: v.Name, Shared: v.Shared, Definition: d, Pinned: pinned, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
		Version: v.Version}
	if v.OwnerID != nil && ownerName != nil {
		out.Owner = &issues.Principal{ID: *v.OwnerID, DisplayName: *ownerName, Username: orEmpty(ownerUsername),
			IsAgent: ownerKind != nil && *ownerKind == string(auth.KindAgent)}
	}
	return out, nil
}

// Views lists the organization's saved views that viewerID reads, by name (issues.ViewStore).
func (s *IssueStore) Views(ctx context.Context, orgID, viewerID uuid.UUID) ([]issues.View, error) {
	rows, err := s.db.In(orgID).ListIssueViews(ctx, viewerID, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the issue views: %w", err)
	}
	out := make([]issues.View, 0, len(rows))
	for _, r := range rows {
		v, err := viewOf(r.IssueView, r.OwnerName, r.OwnerUsername, r.OwnerKind, r.Pinned)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// View finds one of the organization's saved views, or issues.ErrViewNotFound (issues.ViewStore).
func (s *IssueStore) View(ctx context.Context, orgID, viewerID, viewID uuid.UUID) (issues.View, error) {
	return view(ctx, s.db.In(orgID).Queries, orgID, viewerID, viewID)
}

// view reads one of the organization's saved views through q.
func view(ctx context.Context, q *queries.Queries, orgID, viewerID, viewID uuid.UUID) (issues.View, error) {
	r, err := q.IssueViewByID(ctx, viewerID, orgID, viewID)
	if errors.Is(err, pgx.ErrNoRows) {
		return issues.View{}, issues.ErrViewNotFound
	}
	if err != nil {
		return issues.View{}, fmt.Errorf("finding the issue view: %w", err)
	}
	return viewOf(r.IssueView, r.OwnerName, r.OwnerUsername, r.OwnerKind, r.Pinned)
}

// CreateView records the view, owned by actor, unless actor owns issues.MaxViews in the organization already
// (issues.ViewStore).
func (s *IssueStore) CreateView(ctx context.Context, actor, orgID uuid.UUID, v issues.View) (issues.View, error) {
	definition, err := definitionJSON(v.Definition)
	if err != nil {
		return issues.View{}, err
	}
	var out issues.View
	err = s.db.In(orgID).Transact(ctx, "saving the issue view", actor, func(ctx context.Context, q *queries.Queries) error {
		owned, err := q.CountIssueViews(ctx, orgID, &actor)
		if err != nil {
			return fmt.Errorf("counting the owner's views: %w", err)
		}
		if owned >= issues.MaxViews {
			return issues.ErrTooManyViews
		}
		if err := q.InsertIssueView(ctx, queries.InsertIssueViewParams{ID: v.ID, OrgID: orgID, OwnerID: &actor, Shared: v.Shared, Name: v.Name,
			Definition: definition, CreatedAt: v.CreatedAt}); err != nil {
			return fmt.Errorf("inserting the issue view: %w", err)
		}
		out, err = view(ctx, q, orgID, actor, v.ID)
		return err
	})
	return out, err
}

// UpdateView writes the view over the one at version, and takes a view made personal off everyone's pins but its
// owner's (issues.ViewStore).
func (s *IssueStore) UpdateView(ctx context.Context, actor, orgID uuid.UUID, v issues.View, version int64) (issues.View, error) {
	definition, err := definitionJSON(v.Definition)
	if err != nil {
		return issues.View{}, err
	}
	var out issues.View
	err = s.db.In(orgID).Transact(ctx, "changing the issue view", actor, func(ctx context.Context, q *queries.Queries) error {
		_, err := q.UpdateIssueView(ctx, queries.UpdateIssueViewParams{ID: v.ID, Version: version, Name: v.Name, Shared: v.Shared, Definition: definition})
		if errors.Is(err, pgx.ErrNoRows) {
			return viewGone(ctx, q, orgID, actor, v.ID)
		}
		if err != nil {
			return fmt.Errorf("changing the issue view: %w", err)
		}
		if !v.Shared {
			var ownerID *uuid.UUID
			if v.Owner != nil {
				ownerID = &v.Owner.ID
			}
			if err := q.UnpinOthers(ctx, v.ID, ownerID); err != nil {
				return fmt.Errorf("unpinning the personal view: %w", err)
			}
		}
		out, err = view(ctx, q, orgID, actor, v.ID)
		return err
	})
	return out, err
}

// viewGone is why a change found no view at its version: issues.ErrViewNotFound when the view is gone, and
// issues.ErrViewChanged when it is at another version.
func viewGone(ctx context.Context, q *queries.Queries, orgID, viewerID, viewID uuid.UUID) error {
	if _, err := view(ctx, q, orgID, viewerID, viewID); err != nil {
		return err
	}
	return issues.ErrViewChanged
}

// DeleteView deletes the view at version, with its pins (issues.ViewStore).
func (s *IssueStore) DeleteView(ctx context.Context, actor, orgID, viewID uuid.UUID, version int64) error {
	return s.db.In(orgID).Transact(ctx, "deleting the issue view", actor, func(ctx context.Context, q *queries.Queries) error {
		deletedCount, err := q.DeleteIssueView(ctx, viewID, version)
		if err != nil {
			return fmt.Errorf("deleting the issue view: %w", err)
		}
		if deletedCount == 0 {
			return viewGone(ctx, q, orgID, actor, viewID)
		}
		return nil
	})
}

// Pin pins the view for actor (issues.ViewStore).
func (s *IssueStore) Pin(ctx context.Context, actor, orgID, viewID uuid.UUID) error {
	return s.db.In(orgID).Transact(ctx, "pinning the issue view", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.PinIssueView(ctx, actor, viewID, orgID); err != nil {
			return fmt.Errorf("pinning the issue view: %w", err)
		}
		return nil
	})
}

// Unpin takes the view off actor's pins (issues.ViewStore).
func (s *IssueStore) Unpin(ctx context.Context, actor, orgID, viewID uuid.UUID) error {
	return s.db.In(orgID).Transact(ctx, "unpinning the issue view", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.UnpinIssueView(ctx, actor, viewID); err != nil {
			return fmt.Errorf("unpinning the issue view: %w", err)
		}
		return nil
	})
}
