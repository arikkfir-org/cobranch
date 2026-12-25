package issues

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/orgs"
)

// Layout is how a view draws its issues: as a table, or as a board of cards.
type Layout string

// The layouts.
const (
	LayoutTable Layout = "table"
	LayoutBoard Layout = "board"
)

// GroupLayout is how a table draws its groups: each as a grid of its own under its header, or all as rows of one
// tree that open and close.
type GroupLayout string

// The group layouts.
const (
	GroupLayoutGrids GroupLayout = "grids"
	GroupLayoutTree  GroupLayout = "tree"
)

// ShownProperties lists what a view may show of each issue, beside its subject line: a table's columns, a board's
// cards.
var ShownProperties = []Property{PropertyIdentifier, PropertyStatus, PropertyPriority, PropertyEstimate, PropertyAssignee, PropertyCreator,
	PropertyLabels, PropertyRepository, PropertyEpic, PropertyProgress, PropertyBranches, PropertyBlockedBy, PropertyCreated, PropertyUpdated, PropertyClosed}

// Definition is what a view shows: its layout, which issues, how it groups and sorts them, and what of each it shows.
// A board's columns are its first grouping, and its swim-lanes its second.
type Definition struct {
	Layout     Layout
	Filter     Filter
	GroupBy    []Property
	Sort       []SortKey
	Properties []Property
	// GroupLayout is how a table draws its groups. A board has columns instead, and ignores it.
	GroupLayout GroupLayout
	// EmptyGroupsShown is whether a table shows the groups of its first grouping that hold no issue.
	EmptyGroupsShown bool
}

// View is a way to look at an organization's issues: one of the built-in views, or one that someone saved.
type View struct {
	// ID is a saved view's ID; uuid.Nil for a built-in one.
	ID uuid.UUID
	// BuiltIn names a built-in view: all, board, mine or epics; "" for a saved one.
	BuiltIn string
	Name    string
	// Shared is whether the view is the organization's. A personal view is its owner's alone.
	Shared bool
	// Owner is who saved the view; nil for a built-in view, and for a shared view whose owner was deleted.
	Owner      *Principal
	Definition Definition
	// Pinned is whether the viewer pinned the view.
	Pinned    bool
	CreatedAt time.Time
	UpdatedAt time.Time
	// Version counts a saved view's changes from 1: it is its ETag. A built-in view's is 0.
	Version int64
}

// Key is how the API names the view: a built-in view's name, or a saved view's ID.
func (v View) Key() string {
	if v.BuiltIn != "" {
		return v.BuiltIn
	}
	return v.ID.String()
}

// ViewInput is what saves a view.
type ViewInput struct {
	Name       string
	Shared     bool
	Definition Definition
}

// ViewPatch is a change to a saved view: each field it sets.
type ViewPatch struct {
	Name   *string
	Shared *bool
	// Layout, Filter, GroupBy, Sort, Properties, GroupLayout and EmptyGroupsShown each replace that part of the view's
	// definition.
	Layout           *Layout
	Filter           *Filter
	GroupBy          *[]Property
	Sort             *[]SortKey
	Properties       *[]Property
	GroupLayout      *GroupLayout
	EmptyGroupsShown *bool
}

// Patched is d with the parts p names replaced.
func (p ViewPatch) Patched(d Definition) Definition {
	if p.Layout != nil {
		d.Layout = *p.Layout
	}
	if p.Filter != nil {
		d.Filter = *p.Filter
	}
	if p.GroupBy != nil {
		d.GroupBy = *p.GroupBy
	}
	if p.Sort != nil {
		d.Sort = *p.Sort
	}
	if p.Properties != nil {
		d.Properties = *p.Properties
	}
	if p.GroupLayout != nil {
		d.GroupLayout = *p.GroupLayout
	}
	if p.EmptyGroupsShown != nil {
		d.EmptyGroupsShown = *p.EmptyGroupsShown
	}
	return d
}

// The limits of saved views.
const (
	// MaxViewName is the longest name a view takes, in characters.
	MaxViewName = 100
	// MaxViews is how many views one principal saves in one organization.
	MaxViews = 100
)

// The errors of saved views.
var (
	// ErrViewNotFound is a view that isn't there, or that the viewer doesn't read.
	ErrViewNotFound = errors.New("no such issue view")
	// ErrViewChanged is a view that changed since the version a change was made from.
	ErrViewChanged = errors.New("the issue view changed")
	// ErrTooManyViews is a view that would take its owner past MaxViews.
	ErrTooManyViews = errors.New("too many issue views")
	// ErrBuiltInView is a change to a built-in view, which nobody changes or pins.
	ErrBuiltInView = errors.New("a built-in issue view")
)

// defaultProperties are what a view shows when it names nothing.
var defaultProperties = []Property{PropertyIdentifier, PropertyStatus, PropertyPriority, PropertyEstimate, PropertyAssignee, PropertyLabels,
	PropertyRepository, PropertyUpdated}

// builtInViews are the views every organization has. A visitor reads them too, and they can't be changed or pinned.
var builtInViews = []View{
	{BuiltIn: "all", Name: "All issues", Shared: true, Definition: Definition{Layout: LayoutTable, GroupBy: []Property{PropertyStatus},
		Properties: defaultProperties, GroupLayout: GroupLayoutGrids}},
	{BuiltIn: "board", Name: "Board", Shared: true, Definition: Definition{Layout: LayoutBoard, GroupBy: []Property{PropertyStatus},
		Properties: []Property{PropertyIdentifier, PropertyPriority, PropertyAssignee, PropertyEstimate, PropertyLabels}, GroupLayout: GroupLayoutGrids}},
	{BuiltIn: "mine", Name: "My issues", Shared: true, Definition: Definition{Layout: LayoutTable, GroupBy: []Property{PropertyStatus},
		Filter:     Filter{Match: MatchAll, Conditions: []Condition{{Property: PropertyAssignee, Operator: OperatorIs, Values: []string{ValueMe}}}},
		Properties: defaultProperties, GroupLayout: GroupLayoutGrids}},
	{BuiltIn: "epics", Name: "Epics", Shared: true, Definition: Definition{Layout: LayoutTable,
		Filter: Filter{Match: MatchAll, Conditions: []Condition{{Property: PropertyKind, Operator: OperatorIs, Values: []string{string(KindEpic)}}}},
		Sort:   []SortKey{{Property: PropertyPriority, Descending: true}},
		Properties: []Property{PropertyIdentifier, PropertyStatus, PropertyProgress, PropertyPriority, PropertyAssignee, PropertyLabels,
			PropertyUpdated}, GroupLayout: GroupLayoutGrids}},
}

// BuiltInViews lists the views every organization has.
func BuiltInViews() []View {
	return slices.Clone(builtInViews)
}

// builtInView finds a built-in view by its name.
func builtInView(name string) (View, bool) {
	i := slices.IndexFunc(builtInViews, func(v View) bool { return v.BuiltIn == name })
	if i < 0 {
		return View{}, false
	}
	return builtInViews[i], true
}

// ValidateDefinition refuses a definition that can't be drawn, and answers it with its defaults: a table for no
// layout, the default properties for none, separate grids for no group layout, and a board's columns by status for no
// grouping. A board's columns don't come from the creator.
func ValidateDefinition(d Definition) (Definition, error) {
	switch d.Layout {
	case "":
		d.Layout = LayoutTable
	case LayoutTable, LayoutBoard:
	default:
		return Definition{}, &orgs.ValidationError{Field: "layout", Code: "layout.invalid", Message: "table or board"}
	}
	switch d.GroupLayout {
	case "":
		d.GroupLayout = GroupLayoutGrids
	case GroupLayoutGrids, GroupLayoutTree:
	default:
		return Definition{}, &orgs.ValidationError{Field: "groupLayout", Code: "group_layout.invalid", Message: "grids or tree"}
	}
	if err := errors.Join(ValidateFilter(d.Filter), ValidateGrouping(d.GroupBy), ValidateSort(d.Sort)); err != nil {
		return Definition{}, err
	}
	if d.Layout == LayoutBoard {
		if len(d.GroupBy) == 0 {
			d.GroupBy = []Property{PropertyStatus}
		}
		if d.GroupBy[0] == PropertyCreator {
			return Definition{}, &orgs.ValidationError{Field: "groupBy", Code: "group_by.invalid", Message: "a board's columns don't come from the creator"}
		}
	}
	if len(d.Properties) == 0 {
		d.Properties = defaultProperties
	}
	for n, p := range d.Properties {
		if !slices.Contains(ShownProperties, p) || slices.Contains(d.Properties[:n], p) {
			return Definition{}, &orgs.ValidationError{Field: "properties", Code: "properties.invalid",
				Message: "show some of identifier, status, priority, estimate, assignee, creator, labels, repository, epic, progress, branches, blocked_by, created, updated and closed, each once"}
		}
	}
	if d.Filter.Match == "" {
		d.Filter.Match = MatchAll
	}
	return d, nil
}

// ValidateViewName refuses a view's name that is empty or longer than MaxViewName, after trimming.
func ValidateViewName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxViewName || strings.ContainsAny(name, "\r\n") {
		return "", &orgs.ValidationError{Field: "name", Code: "name.invalid", Message: "one line of 1 to 100 characters"}
	}
	return name, nil
}
