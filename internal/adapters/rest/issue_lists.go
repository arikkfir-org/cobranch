package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/issues"
)

// listParams are the parameters listIssues and listIssueGroups share.
type listParams struct {
	view       *string
	filter     *IssueFilter
	groupBy    *string
	sort       *string
	repository *uuid.UUID
	epicNumber *int
}

// listRequest is the request a list's parameters make, with the group, cursor and limit of a page of it.
func listRequest(p listParams, group, cursor *string, limit *int) issues.ListRequest {
	req := issues.ListRequest{RepositoryID: p.repository}
	if p.epicNumber != nil {
		req.EpicNumber = *p.epicNumber
	}
	if p.view != nil {
		req.View = *p.view
	}
	if p.filter != nil {
		f := filterOf(*p.filter)
		req.Filter = &f
	}
	if p.groupBy != nil {
		groupBy := []issues.Property{}
		for _, name := range commaSeparated(*p.groupBy) {
			groupBy = append(groupBy, issues.Property(name))
		}
		req.GroupBy = &groupBy
	}
	if p.sort != nil {
		sort := sortOf(commaSeparated(*p.sort))
		req.Sort = &sort
	}
	if group != nil {
		req.Group = commaSeparated(*group)
	}
	if cursor != nil {
		req.Cursor = *cursor
	}
	if limit != nil {
		req.Limit = *limit
	}
	return req
}

// commaSeparated is a parameter's comma-separated values, trimmed; none for an empty one.
func commaSeparated(value string) []string {
	out := []string{}
	for v := range strings.SplitSeq(value, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// sortOf is a sort as the API names it: each property from the smallest, or from the largest with - before it.
func sortOf(keys []string) []issues.SortKey {
	out := []issues.SortKey{}
	for _, key := range keys {
		property, descending := strings.CutPrefix(key, "-")
		out = append(out, issues.SortKey{Property: issues.Property(property), Descending: descending})
	}
	return out
}

// sortNames is a sort as the API names it.
func sortNames(sort []issues.SortKey) []string {
	out := []string{}
	for _, k := range sort {
		name := string(k.Property)
		if k.Descending {
			name = "-" + name
		}
		out = append(out, name)
	}
	return out
}

// filterOf is a filter the API takes, for the domain.
func filterOf(f IssueFilter) issues.Filter {
	out := issues.Filter{}
	if f.Match != nil {
		out.Match = issues.Match(*f.Match)
	}
	if f.Conditions != nil {
		for _, c := range *f.Conditions {
			condition := issues.Condition{Property: issues.Property(c.Property), Operator: issues.Operator(c.Operator)}
			if c.Values != nil {
				condition.Values = *c.Values
			}
			out.Conditions = append(out.Conditions, condition)
		}
	}
	return out
}

// issueFilter is f as the API shows it.
func issueFilter(f issues.Filter) IssueFilter {
	match := IssueFilterMatch(f.Match)
	if match == "" {
		match = IssueFilterMatchAll
	}
	conditions := []IssueCondition{}
	for _, c := range f.Conditions {
		values := c.Values
		if values == nil {
			values = []string{}
		}
		conditions = append(conditions, IssueCondition{Property: IssueConditionProperty(c.Property), Operator: IssueConditionOperator(c.Operator), Values: &values})
	}
	return IssueFilter{Match: &match, Conditions: &conditions}
}

// ListIssues lists a page of the organization's issues, and links the next, or 304 while the caller holds that page,
// after waiting for it to change as wait asks.
func (a api) ListIssues(ctx context.Context, req ListIssuesRequestObject) (ListIssuesResponseObject, error) {
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	p := req.Params
	if p.Limit != nil && *p.Limit == 0 {
		return nil, refuse(http.StatusBadRequest, "limit.invalid", "A page holds 1 to 100 issues.")
	}
	list := listRequest(listParams{view: p.View, filter: p.Filter, groupBy: p.GroupBy, sort: p.Sort, repository: p.Repository, epicNumber: p.EpicNumber}, p.Group, p.Cursor, p.Limit)
	return readList(ctx, waits, func(ctx context.Context) (issues.Page, error) {
		page, err := a.issues.List(ctx, v, org.ID, list)
		return page, failView(err)
	}, func(ctx context.Context) (<-chan issues.Page, error) {
		pages, err := a.issues.FollowList(ctx, v, org.ID, list)
		return pages, failView(err)
	}, func(page issues.Page) (ListIssuesResponseObject, bool, error) {
		out := ListIssues200JSONResponse{}
		out.Body.Issues = mapAll(page.Issues, issueOf)
		if page.Next != "" {
			next, err := nextIssues(p, page.Next)
			if err != nil {
				return nil, false, err
			}
			link := `<?` + next.Encode() + `>; rel="next"`
			out.Headers.Link = &link
		}
		etag, err := bodyTag("issues", out.Body, out.Headers.Link)
		if err != nil {
			return nil, false, err
		}
		if matches(p.IfNoneMatch, etag) {
			return ListIssues304Response{Headers: ListIssues304ResponseHeaders{ETag: etag}}, true, nil
		}
		out.Headers.ETag = etag
		return out, false, nil
	})
}

// nextIssues is the query of the page after the one p asked for, which starts at cursor.
func nextIssues(p ListIssuesParams, cursor string) (url.Values, error) {
	next := url.Values{"cursor": {cursor}}
	if p.Filter != nil {
		filter, err := json.Marshal(p.Filter)
		if err != nil {
			return nil, fmt.Errorf("encoding the filter: %w", err)
		}
		next.Set("filter", string(filter))
	}
	for name, value := range map[string]*string{"view": p.View, "groupBy": p.GroupBy, "sort": p.Sort, "group": p.Group} {
		if value != nil {
			next.Set(name, *value)
		}
	}
	if p.Repository != nil {
		next.Set("repository", p.Repository.String())
	}
	if p.EpicNumber != nil {
		next.Set("epicNumber", strconv.Itoa(*p.EpicNumber))
	}
	if p.Limit != nil {
		next.Set("limit", strconv.Itoa(*p.Limit))
	}
	return next, nil
}

// ListIssueGroups counts the issues of a list in all and in each of its groups, or answers 304 while the caller
// holds those counts, after waiting for them to change as wait asks.
func (a api) ListIssueGroups(ctx context.Context, req ListIssueGroupsRequestObject) (ListIssueGroupsResponseObject, error) {
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	p := req.Params
	list := listRequest(listParams{view: p.View, filter: p.Filter, groupBy: p.GroupBy, repository: p.Repository, epicNumber: p.EpicNumber}, nil, nil, nil)
	return readList(ctx, waits, func(ctx context.Context) (issues.Groups, error) {
		groups, err := a.issues.Groups(ctx, v, org.ID, list)
		return groups, failView(err)
	}, func(ctx context.Context) (<-chan issues.Groups, error) {
		groups, err := a.issues.FollowGroups(ctx, v, org.ID, list)
		return groups, failView(err)
	}, func(groups issues.Groups) (ListIssueGroupsResponseObject, bool, error) {
		body := IssueGroups{Count: groups.Count, GroupBy: []IssueGroupProperty{}, Groups: mapAll(groups.Groups, issueGroupOf)}
		for _, p := range groups.GroupBy {
			body.GroupBy = append(body.GroupBy, IssueGroupProperty(p))
		}
		etag, err := bodyTag("issue groups", body, nil)
		if err != nil {
			return nil, false, err
		}
		if matches(p.IfNoneMatch, etag) {
			return ListIssueGroups304Response{Headers: ListIssueGroups304ResponseHeaders{ETag: etag}}, true, nil
		}
		return ListIssueGroups200JSONResponse{Body: body, Headers: ListIssueGroups200ResponseHeaders{ETag: etag}}, false, nil
	})
}

// issueGroupOf is g as the API shows it.
func issueGroupOf(g issues.Group) IssueGroup {
	out := IssueGroup{Value: g.Value, Count: g.Count, Epic: issueEpic(g.Epic)}
	if p := g.Principal; p != nil {
		out.Principal = &Principal{Id: p.ID, DisplayName: p.DisplayName, Username: optional(p.Username)}
	}
	if l := g.Label; l != nil {
		label := issueLabel(*l)
		out.Label = &label
	}
	if r := g.Repository; r != nil {
		out.Repository = &IssueRepository{Id: r.ID, Slug: r.Slug, Name: r.Name}
	}
	if len(g.Groups) > 0 {
		groups := mapAll(g.Groups, issueSubgroupOf)
		out.Groups = &groups
	}
	return out
}

// issueSubgroupOf is g, a group's group, as the API shows it.
func issueSubgroupOf(g issues.Group) IssueSubgroup {
	group := issueGroupOf(g)
	return IssueSubgroup{Value: group.Value, Count: group.Count, Principal: group.Principal, Label: group.Label, Repository: group.Repository, Epic: group.Epic}
}
