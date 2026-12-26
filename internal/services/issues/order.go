package issues

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/orgs"
)

// Place is where an issue goes in its epic's order: right before another of the epic's issues, or right after it.
// Naming a neighbour, not a position, places an issue right for a viewer who doesn't read every issue of the epic.
type Place struct {
	// BeforeNumber and AfterNumber are the numbers of the neighbour. One is set, and the other is 0.
	BeforeNumber int
	AfterNumber  int
}

// neighbour is the number of the issue that p names, and the field that names it, or a *orgs.ValidationError.
func (p Place) neighbour() (number int, field string, err error) {
	switch {
	case (p.BeforeNumber == 0) == (p.AfterNumber == 0):
		return 0, "", &orgs.ValidationError{Field: "beforeNumber", Code: "place.invalid", Message: "either beforeNumber or afterNumber"}
	case p.BeforeNumber != 0:
		return p.BeforeNumber, "beforeNumber", nil
	}
	return p.AfterNumber, "afterNumber", nil
}

// Place places one of an epic's issues in the epic's order, next to another of its issues, for v. It takes
// issues.write, and v must read the epic and both issues. The order is the epic's: everyone who lists its issues
// without a sort sees it. Of two people who place issues at once, both get what they asked for.
func (s *Service) Place(ctx context.Context, v Viewer, orgID uuid.UUID, epicNumber, number int, place Place) error {
	ctx, span := tracer.Start(ctx, "issues.Service.Place")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.epic", epicNumber),
		attribute.Int("cobranch.issue.number", number))
	epic, issue, neighbour, err := s.placing(ctx, v, orgID, epicNumber, number, place)
	if err != nil {
		return recordFailure(span, "placing the issue", err)
	}
	err = s.store.Transact(ctx, v.ID, func(ctx context.Context) error {
		order, err := s.store.EpicOrder(ctx, epic.ID)
		if err != nil {
			return wrap("reading the epic's order", err)
		}
		next := placed(order, issue.ID, neighbour.ID, place.AfterNumber != 0)
		if slices.Equal(next, order) {
			return nil
		}
		return wrap("saving the epic's order", s.store.SaveEpicOrder(ctx, v.ID, orgID, epic.ID, next))
	})
	return recordFailure(span, "placing the issue", err)
}

// placing finds the epic, the issue and the neighbour that Place names, for v, who must hold issues.write and read
// all three. An issue or a neighbour outside the epic is a *orgs.ValidationError.
func (s *Service) placing(ctx context.Context, v Viewer, orgID uuid.UUID, epicNumber, number int, place Place) (epic, issue, neighbour Issue, err error) {
	if err := s.require(ctx, v, orgID, PermWrite); err != nil {
		return Issue{}, Issue{}, Issue{}, err
	}
	other, field, err := place.neighbour()
	if err != nil {
		return Issue{}, Issue{}, Issue{}, err
	}
	r, err := s.reaches(ctx, v, orgID)
	if err != nil {
		return Issue{}, Issue{}, Issue{}, err
	}
	found := make([]Issue, 0, 3)
	for _, n := range []int{epicNumber, number, other} {
		i, err := s.store.Get(ctx, orgID, n)
		if err != nil {
			return Issue{}, Issue{}, Issue{}, wrap("finding the issue", err)
		}
		if !r.covers(i) {
			return Issue{}, Issue{}, Issue{}, ErrNotFound
		}
		found = append(found, i)
	}
	epic, issue, neighbour = found[0], found[1], found[2]
	switch {
	case epic.Kind != KindEpic:
		return Issue{}, Issue{}, Issue{}, ErrInvalidEpic
	case !issue.in(epic):
		return Issue{}, Issue{}, Issue{}, &orgs.ValidationError{Field: "other", Code: "place.outside_epic", Message: "not an issue of this epic"}
	case !neighbour.in(epic):
		return Issue{}, Issue{}, Issue{}, &orgs.ValidationError{Field: field, Code: "place.outside_epic", Message: "not an issue of this epic"}
	}
	return epic, issue, neighbour, nil
}

// in reports whether i is one of epic's issues.
func (i Issue) in(epic Issue) bool {
	return i.Epic != nil && i.Epic.ID == epic.ID
}

// placed is order with id right before neighbourID, or right after it. An issue next to itself stays where it is. One
// that isn't in order joins it, and next to a neighbour that isn't, it goes last: each left the epic, or joined it,
// since Place read it.
func placed(order []uuid.UUID, id, neighbourID uuid.UUID, after bool) []uuid.UUID {
	if id == neighbourID {
		return order
	}
	out := slices.DeleteFunc(slices.Clone(order), func(other uuid.UUID) bool { return other == id })
	n := slices.Index(out, neighbourID)
	switch {
	case n < 0:
		n = len(out)
	case after:
		n++
	}
	return slices.Insert(out, n, id)
}
