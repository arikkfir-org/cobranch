package issues

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/orgs"
)

// ListRequest is what a list of issues asks for. It names a view, or none. Its own filter, grouping and sort, each
// when set, replace the view's: an empty one replaces it with none. RepositoryID keeps the list to one repository, as
// a repository's Issues tab does. EpicNumber keeps it to one epic, as the epic's page does: without a sort it is then
// in the order people gave the epic's issues. Group keeps it to one group, by its value at each level of the grouping.
// Cursor and Limit say which page.
type ListRequest struct {
	// View is a built-in view's name or a saved view's ID; "" for none, which shows every issue.
	View         string
	Filter       *Filter
	GroupBy      *[]Property
	Sort         *[]SortKey
	Group        []string
	RepositoryID *uuid.UUID
	// EpicNumber is the number of the epic whose issues are listed; nil for no epic in particular. A number that
	// is no epic's that the viewer reads lists nothing, 0 too.
	EpicNumber *int
	// Cursor is where the page starts: a page's Next; "" for the first. It counts the rows before the page, one for
	// each group an issue is listed under, so when the list changes between two pages, the next page can repeat an
	// issue or skip one.
	Cursor string
	// Limit is the page's size: DefaultPageSize for 0, at most MaxPageSize.
	Limit int
}

// The sizes of a list's pages.
const (
	DefaultPageSize = 50
	MaxPageSize     = 100
)

// Page is a page of a list, and the cursor of the next; "" after the last. A grouped list sets each issue's Group.
type Page struct {
	Issues []Issue
	Next   string
}

// Groups is how many issues a list holds, and how many each of its groups holds. Only groups that hold issues come.
type Groups struct {
	// GroupBy is what the list groups by: the view's grouping or the request's.
	GroupBy []Property
	// Count counts every issue the list holds, each once.
	Count  int
	Groups []Group
}

// Group is one group of a list: its value, how many issues it holds and, for a grouping by two properties, its
// groups by the second. Value is a name (a status, a priority, an estimate), an ID (a principal, a label, a
// repository), an epic's number, or ValueNone for issues where the property isn't set. A group of people, labels,
// repositories or an epic says what its value names.
type Group struct {
	Value      string
	Count      int
	Principal  *Principal
	Label      *IssueLabel
	Repository *Repository
	Epic       *RelatedIssue
	Groups     []Group
}

// Query is a ListRequest as the store runs it, for one viewer. Its filter is resolved for the viewer. ReadableIDs
// are the repositories the viewer reads, which the filter, the groups and the sort go by. RepositoryIDs, unless nil,
// keeps only the issues attached to one of them: those whose issues the viewer reads, when it reads no others.
// EpicsListed is whether epics come beside the issues. EpicID keeps only the issues in one epic, and OrderedByHand
// lists them in the order people gave them, in place of a sort.
// Offset is where the page starts.
type Query struct {
	Filter        Filter
	GroupBy       []Property
	Group         []string
	Sort          []SortKey
	RepositoryID  *uuid.UUID
	RepositoryIDs []uuid.UUID
	EpicsListed   bool
	EpicID        *uuid.UUID
	OrderedByHand bool
	ReadableIDs   []uuid.UUID
	Offset        int
	Limit         int
}

// List lists a page of the organization's issues that req asks for, grouped and sorted as it says, newest first
// within that. An epic's issues without a sort come in the order Place gave them. It takes issues.read. With it held on some of the organization's repositories alone, it lists only the
// issues attached to those. A filter on what v doesn't read matches nothing.
func (s *Service) List(ctx context.Context, v Viewer, orgID uuid.UUID, req ListRequest) (Page, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.List")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.String("cobranch.issue_view.key", req.View))
	q, r, empty, err := s.query(ctx, v, orgID, req)
	if err != nil || empty {
		return Page{}, recordFailure(span, "listing the issues", err)
	}
	list, more, err := s.store.List(ctx, orgID, q)
	if err != nil {
		return Page{}, recordFailure(span, "listing the issues", err)
	}
	page := Page{Issues: make([]Issue, 0, len(list))}
	for _, i := range list {
		page.Issues = append(page.Issues, shown(marked(i, r), q.ReadableIDs))
	}
	if more {
		page.Next = cursor(q.Offset + len(list))
	}
	return page, nil
}

// Groups counts the organization's issues that req asks for, in all and in each of the groups it asks for, as List
// lists them. It ignores req's group, cursor and limit. It takes what List takes, and counts only what List lists.
func (s *Service) Groups(ctx context.Context, v Viewer, orgID uuid.UUID, req ListRequest) (Groups, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Groups")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.String("cobranch.issue_view.key", req.View))
	req.Group, req.Cursor, req.Limit = nil, "", 0
	q, _, empty, err := s.query(ctx, v, orgID, req)
	if err != nil {
		return Groups{}, recordFailure(span, "counting the issues", err)
	}
	if empty {
		return Groups{GroupBy: q.GroupBy, Groups: []Group{}}, nil
	}
	groups, err := s.store.Groups(ctx, orgID, q)
	if err != nil {
		return Groups{}, recordFailure(span, "counting the issues", err)
	}
	groups.GroupBy = q.GroupBy
	return groups, nil
}

// query is req as the store runs it for v, with what v reaches, or a *orgs.ValidationError, ErrViewNotFound, or what
// reaches answers. It is empty when the list holds nothing whatever the store keeps: a repository or an epic v doesn't read.
func (s *Service) query(ctx context.Context, v Viewer, orgID uuid.UUID, req ListRequest) (q Query, r reach, empty bool, err error) {
	if r, err = s.reaches(ctx, v, orgID); err != nil {
		return Query{}, reach{}, false, err
	}
	d, err := s.definition(ctx, v, orgID, req)
	if err != nil {
		return Query{}, reach{}, false, err
	}
	q = Query{Filter: resolved(d.Filter, v.ID), EpicsListed: listsEpics(d.Filter), GroupBy: d.GroupBy, Sort: d.Sort, RepositoryID: req.RepositoryID}
	if q.Group, err = groupValues(req.Group, q.GroupBy, v.ID); err != nil {
		return Query{}, reach{}, false, err
	}
	if q.Offset, q.Limit, err = window(req.Cursor, req.Limit); err != nil {
		return Query{}, reach{}, false, err
	}
	if q.ReadableIDs, err = s.readable(ctx, v, orgID); err != nil {
		return Query{}, reach{}, false, err
	}
	if q.ReadableIDs == nil {
		q.ReadableIDs = []uuid.UUID{}
	}
	if !r.everyIssue {
		q.RepositoryIDs = r.repoIDs
	}
	if id := q.RepositoryID; id != nil && (!slices.Contains(q.ReadableIDs, *id) || (!r.everyIssue && !slices.Contains(r.repoIDs, *id))) {
		return q, r, true, nil
	}
	if req.EpicNumber == nil {
		return q, r, false, nil
	}
	epic, err := s.epicOf(ctx, orgID, KindIssue, *req.EpicNumber, r)
	if errors.Is(err, ErrInvalidEpic) || (err == nil && epic == nil) {
		return q, r, true, nil
	}
	if err != nil {
		return Query{}, reach{}, false, err
	}
	q.EpicID, q.OrderedByHand = &epic.ID, len(q.Sort) == 0
	return q, r, false, nil
}

// definition is the view req names, with req's own filter, grouping and sort in place of the view's, all checked.
func (s *Service) definition(ctx context.Context, v Viewer, orgID uuid.UUID, req ListRequest) (Definition, error) {
	var d Definition
	if req.View != "" {
		view, err := s.view(ctx, v, orgID, req.View)
		if err != nil {
			return Definition{}, err
		}
		d = view.Definition
	}
	if req.Filter != nil {
		d.Filter = *req.Filter
	}
	if req.GroupBy != nil {
		d.GroupBy = *req.GroupBy
	}
	if req.Sort != nil {
		d.Sort = *req.Sort
	}
	if err := ValidateFilter(d.Filter); err != nil {
		return Definition{}, err
	}
	if err := ValidateGrouping(d.GroupBy); err != nil {
		return Definition{}, err
	}
	return d, ValidateSort(d.Sort)
}

// groupValues is the values of the group a list keeps to, as the store compares them, for the viewer viewerID: one for
// each level of groupBy at most, each a value that a filter's condition on that level's property takes.
func groupValues(values []string, groupBy []Property, viewerID uuid.UUID) ([]string, error) {
	if len(values) > len(groupBy) {
		return nil, &orgs.ValidationError{Field: "group", Code: "group.invalid", Message: "a value for each level of the grouping, at most"}
	}
	var out []string
	for n, value := range values {
		rule := filterRules[groupBy[n]]
		if err := validateValue(groupBy[n], rule, value); err != nil {
			return nil, &orgs.ValidationError{Field: "group", Code: "group.invalid", Message: err.Error()}
		}
		out = append(out, resolvedValue(rule.kind, value, viewerID))
	}
	return out, nil
}

// window is the offset a cursor starts at and the page's size, or a *orgs.ValidationError.
func window(c string, limit int) (offset, size int, err error) {
	switch {
	case limit == 0:
		limit = DefaultPageSize
	case limit < 0 || limit > MaxPageSize:
		return 0, 0, &orgs.ValidationError{Field: "limit", Code: "limit.invalid", Message: "a page holds 1 to 100 issues"}
	}
	offset, err = decodeCursor(c)
	return offset, limit, err
}

// cursor encodes where a page starts, opaquely.
func cursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o" + strconv.Itoa(offset)))
}

// decodeCursor is where a cursor's page starts, or a *orgs.ValidationError; 0 for "".
func decodeCursor(c string) (int, error) {
	if c == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err == nil && len(raw) > 1 && raw[0] == 'o' {
		if n, err := strconv.Atoi(string(raw[1:])); err == nil && n > 0 {
			return n, nil
		}
	}
	return 0, &orgs.ValidationError{Field: "cursor", Code: "cursor.invalid", Message: "not a page of this list"}
}
