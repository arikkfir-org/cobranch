package rest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/issues"
)

// IssueViews is what the API needs of the issues' service for the views of the organization's issues.
type IssueViews interface {
	Views(ctx context.Context, v issues.Viewer, orgID uuid.UUID) ([]issues.View, error)
	View(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string) (issues.View, error)
	CreateView(ctx context.Context, v issues.Viewer, orgID uuid.UUID, in issues.ViewInput) (issues.View, error)
	UpdateView(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string, p issues.ViewPatch, version int64) (issues.View, error)
	DeleteView(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string, version int64) error
	Pin(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string) (issues.View, error)
	Unpin(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string) error
}

// issueViewOf is view as the API shows it.
func issueViewOf(view issues.View) IssueView {
	out := IssueView{Id: view.Key(), Name: view.Name, Shared: view.Shared, BuiltIn: view.BuiltIn != "", Pinned: view.Pinned,
		Definition: definitionOf(view.Definition), Version: view.Version}
	if p := view.Owner; p != nil {
		out.Owner = &Principal{Id: p.ID, DisplayName: p.DisplayName, Username: optional(p.Username)}
	}
	if !view.CreatedAt.IsZero() {
		createdAt, updatedAt := view.CreatedAt.UTC(), view.UpdatedAt.UTC()
		out.CreatedAt, out.UpdatedAt = &createdAt, &updatedAt
	}
	return out
}

// definitionOf is d as the API shows it.
func definitionOf(d issues.Definition) IssueViewDefinition {
	layout := IssueViewDefinitionLayout(d.Layout)
	filter := issueFilter(d.Filter)
	groupBy := []IssueGroupProperty{}
	for _, p := range d.GroupBy {
		groupBy = append(groupBy, IssueGroupProperty(p))
	}
	sort := sortNames(d.Sort)
	properties := []IssueViewDefinitionProperties{}
	for _, p := range d.Properties {
		properties = append(properties, IssueViewDefinitionProperties(p))
	}
	groupLayout := IssueViewDefinitionGroupLayout(d.GroupLayout)
	return IssueViewDefinition{Layout: &layout, Filter: &filter, GroupBy: &groupBy, Sort: &sort, Properties: &properties, GroupLayout: &groupLayout,
		EmptyGroupsShown: &d.EmptyGroupsShown}
}

// patchOf is the parts of a definition the API names, for the domain; it fills p's.
func patchOf(d IssueViewDefinition, p *issues.ViewPatch) {
	if d.Layout != nil {
		layout := issues.Layout(*d.Layout)
		p.Layout = &layout
	}
	if d.Filter != nil {
		filter := filterOf(*d.Filter)
		p.Filter = &filter
	}
	if d.GroupBy != nil {
		groupBy := []issues.Property{}
		for _, g := range *d.GroupBy {
			groupBy = append(groupBy, issues.Property(g))
		}
		p.GroupBy = &groupBy
	}
	if d.Sort != nil {
		sort := sortOf(*d.Sort)
		p.Sort = &sort
	}
	if d.Properties != nil {
		properties := []issues.Property{}
		for _, each := range *d.Properties {
			properties = append(properties, issues.Property(each))
		}
		p.Properties = &properties
	}
	if d.GroupLayout != nil {
		groupLayout := issues.GroupLayout(*d.GroupLayout)
		p.GroupLayout = &groupLayout
	}
	p.EmptyGroupsShown = d.EmptyGroupsShown
}

// issueViewTag is a view's ETag: its version, and whether the viewer pinned it, quoted, since a pin changes what
// the viewer reads but not the view's version.
func issueViewTag(view issues.View) string {
	tag := strconv.FormatInt(view.Version, 10)
	if view.BuiltIn != "" {
		tag += "-" + view.BuiltIn
	}
	if view.Pinned {
		tag += "-pinned"
	}
	return `"` + tag + `"`
}

// issueViewMatch is the version of a view that If-Match names, by the version its ETag starts with: 428 without one,
// 412 for one that names none. A change made from before a pin still applies: a pin doesn't change the view. A
// built-in view's ETag names version 0, which the service takes as any version, so it answers -1, which no view is at.
func issueViewMatch(header *string) (int64, error) {
	if header == nil || strings.TrimSpace(*header) == "" {
		return 0, refuse(http.StatusPreconditionRequired, "precondition.required", "Name the view's ETag in If-Match.")
	}
	tag := strings.TrimSpace(*header)
	if tag == "*" {
		return 0, nil
	}
	number, _, _ := strings.Cut(strings.Trim(tag, `"`), "-")
	version, err := strconv.ParseInt(number, 10, 64)
	if err != nil || version < 0 {
		return 0, refuse(http.StatusPreconditionFailed, "precondition.failed", "If-Match names no version of the view.")
	}
	if version == 0 {
		return -1, nil
	}
	return version, nil
}

// failView maps the views' answers, then failIssue's.
func failView(err error) error {
	switch {
	case errors.Is(err, issues.ErrViewNotFound):
		return refuse(http.StatusNotFound, "issue_view.not_found", "There is no such view, or you may not see it.")
	case errors.Is(err, issues.ErrViewChanged):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "The view changed since you read it: read it again.")
	case errors.Is(err, issues.ErrTooManyViews):
		return refuse(http.StatusConflict, "issue_view.too_many",
			"You saved "+strconv.Itoa(issues.MaxViews)+" views in this organization, the most one principal saves: delete one first.")
	case errors.Is(err, issues.ErrBuiltInView):
		return refuse(http.StatusConflict, "issue_view.built_in", "A built-in view can't be changed, deleted or pinned: save a view of your own.")
	}
	return failIssue(err)
}

// ListIssueViews lists the views of the organization's issues that the viewer reads.
func (a api) ListIssueViews(ctx context.Context, req ListIssueViewsRequestObject) (ListIssueViewsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	views, err := a.issues.Views(ctx, v, org.ID)
	if err != nil {
		return nil, failView(err)
	}
	return ListIssueViews200JSONResponse{Views: mapAll(views, issueViewOf)}, nil
}

// CreateIssueView saves a view of the organization's issues, owned by the viewer.
func (a api) CreateIssueView(ctx context.Context, req CreateIssueViewRequestObject) (CreateIssueViewResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	in := issues.ViewInput{Name: req.Body.Name}
	if req.Body.Shared != nil {
		in.Shared = *req.Body.Shared
	}
	if req.Body.Definition != nil {
		var p issues.ViewPatch
		patchOf(*req.Body.Definition, &p)
		in.Definition = p.Patched(issues.Definition{})
	}
	view, err := a.issues.CreateView(ctx, v, org.ID, in)
	if err != nil {
		return nil, failView(err)
	}
	location := BaseURL + "/orgs/" + url.PathEscape(org.Slug) + "/issue-views/" + view.Key()
	return CreateIssueView201JSONResponse{Body: issueViewOf(view), Headers: CreateIssueView201ResponseHeaders{ETag: issueViewTag(view), Location: location}}, nil
}

// GetIssueView answers one of the views of the organization's issues, or 304 while the caller holds it.
func (a api) GetIssueView(ctx context.Context, req GetIssueViewRequestObject) (GetIssueViewResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	view, err := a.issues.View(ctx, v, org.ID, req.View)
	if err != nil {
		return nil, failView(err)
	}
	tag := issueViewTag(view)
	if matches(req.Params.IfNoneMatch, tag) {
		return GetIssueView304Response{Headers: GetIssueView304ResponseHeaders{ETag: tag}}, nil
	}
	return GetIssueView200JSONResponse{Body: issueViewOf(view), Headers: GetIssueView200ResponseHeaders{ETag: tag}}, nil
}

// UpdateIssueView changes the fields the merge patch names, and the parts of the definition it names.
func (a api) UpdateIssueView(ctx context.Context, req UpdateIssueViewRequestObject) (UpdateIssueViewResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	version, err := issueViewMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	p := issues.ViewPatch{Name: req.Body.Name, Shared: req.Body.Shared}
	if req.Body.Definition != nil {
		patchOf(*req.Body.Definition, &p)
	}
	view, err := a.issues.UpdateView(ctx, v, org.ID, req.View, p, version)
	if err != nil {
		return nil, failView(err)
	}
	return UpdateIssueView200JSONResponse{Body: issueViewOf(view), Headers: UpdateIssueView200ResponseHeaders{ETag: issueViewTag(view)}}, nil
}

// DeleteIssueView deletes one of the organization's saved views.
func (a api) DeleteIssueView(ctx context.Context, req DeleteIssueViewRequestObject) (DeleteIssueViewResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	version, err := issueViewMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if err := a.issues.DeleteView(ctx, v, org.ID, req.View, version); err != nil {
		return nil, failView(err)
	}
	return DeleteIssueView204Response{}, nil
}

// PinIssueView pins one of the organization's saved views for the viewer.
func (a api) PinIssueView(ctx context.Context, req PinIssueViewRequestObject) (PinIssueViewResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	view, err := a.issues.Pin(ctx, v, org.ID, req.View)
	if err != nil {
		return nil, failView(err)
	}
	return PinIssueView200JSONResponse{Body: issueViewOf(view), Headers: PinIssueView200ResponseHeaders{ETag: issueViewTag(view)}}, nil
}

// UnpinIssueView takes one of the organization's saved views off the viewer's pins.
func (a api) UnpinIssueView(ctx context.Context, req UnpinIssueViewRequestObject) (UnpinIssueViewResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.issues.Unpin(ctx, v, org.ID, req.View); err != nil {
		return nil, failView(err)
	}
	return UnpinIssueView204Response{}, nil
}
