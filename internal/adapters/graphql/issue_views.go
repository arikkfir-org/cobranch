package graphql

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/issues"
)

// viewFilter is f as the schema shows it.
func viewFilter(f issues.Filter) *IssueViewFilter {
	out := &IssueViewFilter{Match: IssueFilterMatchAll, Conditions: []*IssueViewCondition{}}
	if f.Match == issues.MatchAny {
		out.Match = IssueFilterMatchAny
	}
	for _, c := range f.Conditions {
		condition := &IssueViewCondition{Property: IssueFilterProperty(strings.ToUpper(string(c.Property))),
			Operator: IssueFilterOperator(strings.ToUpper(string(c.Operator))), Values: []string{}}
		for _, value := range c.Values {
			if _, err := uuid.Parse(value); err != nil && slices.Contains(namedValues, c.Property) {
				value = strings.ToUpper(value)
			}
			condition.Values = append(condition.Values, value)
		}
		out.Conditions = append(out.Conditions, condition)
	}
	return out
}

// issueViewOf is view as the schema shows it.
func issueViewOf(view issues.View) *IssueView {
	d := view.Definition
	definition := &IssueViewDefinition{Layout: IssueViewLayout(strings.ToUpper(string(d.Layout))), Filter: viewFilter(d.Filter),
		GroupBy: groupByNames(d.GroupBy), Sort: []*IssueViewSortKey{}, Properties: []IssueViewProperty{},
		GroupLayout: IssueViewGroupLayout(strings.ToUpper(string(d.GroupLayout))), EmptyGroupsShown: d.EmptyGroupsShown}
	for _, k := range d.Sort {
		definition.Sort = append(definition.Sort, &IssueViewSortKey{Property: IssueSortProperty(strings.ToUpper(string(k.Property))), Descending: k.Descending})
	}
	for _, p := range d.Properties {
		definition.Properties = append(definition.Properties, IssueViewProperty(strings.ToUpper(string(p))))
	}
	out := &IssueView{ID: view.Key(), Name: view.Name, Shared: view.Shared, BuiltIn: view.BuiltIn != "", Owner: issuePrincipal(view.Owner),
		Definition: definition, Pinned: view.Pinned, Version: int(view.Version)}
	if !view.CreatedAt.IsZero() {
		createdAt, updatedAt := view.CreatedAt.UTC(), view.UpdatedAt.UTC()
		out.CreatedAt, out.UpdatedAt = &createdAt, &updatedAt
	}
	return out
}

// viewPatchOf is the parts of a definition the schema names, for the domain; it fills p's.
func viewPatchOf(d *IssueViewDefinitionInput, p *issues.ViewPatch) {
	if d == nil {
		return
	}
	if d.Layout != nil {
		layout := issues.Layout(strings.ToLower(string(*d.Layout)))
		p.Layout = &layout
	}
	if d.Filter != nil {
		filter := filterOf(d.Filter)
		p.Filter = &filter
	}
	if d.GroupBy != nil {
		groupBy := groupByOf(d.GroupBy)
		p.GroupBy = &groupBy
	}
	if d.Sort != nil {
		sort := sortOf(d.Sort)
		p.Sort = &sort
	}
	if d.Properties != nil {
		properties := []issues.Property{}
		for _, each := range d.Properties {
			properties = append(properties, issues.Property(strings.ToLower(string(each))))
		}
		p.Properties = &properties
	}
	if d.GroupLayout != nil {
		groupLayout := issues.GroupLayout(strings.ToLower(string(*d.GroupLayout)))
		p.GroupLayout = &groupLayout
	}
	p.EmptyGroupsShown = d.EmptyGroupsShown
}

// viewVersion is the version expectedVersion names, 0 for any.
func viewVersion(ctx context.Context, expectedVersion *int) (int64, error) {
	if expectedVersion == nil {
		return 0, nil
	}
	if *expectedVersion < 1 {
		return 0, refuse(ctx, badUserInput, "version.invalid", "a version of the view, from 1")
	}
	return int64(*expectedVersion), nil
}

// viewFail is issueFail for views: NOT_FOUND for a view that isn't there, CONFLICT for one that changed, for a
// principal's views past the limit and for a change to a built-in view.
func viewFail(ctx context.Context, err error, what string) error {
	switch {
	case errors.Is(err, issues.ErrViewNotFound):
		return refuse(ctx, notFound, "issue_view.not_found", "there is no such view, or you may not see it")
	case errors.Is(err, issues.ErrViewChanged):
		return refuse(ctx, conflict, "precondition.failed", "the view changed since you read it: read it again")
	case errors.Is(err, issues.ErrTooManyViews):
		return refuse(ctx, conflict, "issue_view.too_many", "you saved the most views one principal saves in this organization: delete one first")
	case errors.Is(err, issues.ErrBuiltInView):
		return refuse(ctx, conflict, "issue_view.built_in", "a built-in view can't be changed, deleted or pinned: save a view of your own")
	}
	return issueFail(ctx, err, what)
}
