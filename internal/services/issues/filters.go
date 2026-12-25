package issues

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/orgs"
)

// Property is something of an issue that a filter's condition, a grouping, a sort or a view's shown properties name.
type Property string

// The properties. Each part of a view takes some of them: filterRules, GroupProperties and SortProperties say which.
const (
	PropertyIdentifier Property = "identifier"
	PropertyTitle      Property = "title"
	PropertyStatus     Property = "status"
	PropertyPriority   Property = "priority"
	PropertyEstimate   Property = "estimate"
	PropertyAssignee   Property = "assignee"
	PropertyCreator    Property = "creator"
	PropertyLabels     Property = "labels"
	PropertyRepository Property = "repository"
	PropertyBranches   Property = "branches"
	PropertyRelations  Property = "relations"
	PropertyBlockedBy  Property = "blocked_by"
	PropertyKind       Property = "kind"
	PropertyEpic       Property = "epic"
	PropertyProgress   Property = "progress"
	PropertyCreated    Property = "created"
	PropertyUpdated    Property = "updated"
	PropertyClosed     Property = "closed"
	PropertyText       Property = "text"
)

// Operator is how a condition compares a property with its values.
type Operator string

// The operators. A property takes some of them, as filterRules says.
const (
	OperatorIs       Operator = "is"
	OperatorIsNot    Operator = "is_not"
	OperatorAnyOf    Operator = "any_of"
	OperatorNoneOf   Operator = "none_of"
	OperatorIsSet    Operator = "is_set"
	OperatorIsNotSet Operator = "is_not_set"
	OperatorBefore   Operator = "before"
	OperatorAfter    Operator = "after"
	OperatorContains Operator = "contains"
)

// Match is how a filter joins its conditions: an issue meets all of them, or any of them.
type Match string

// The two ways. A filter without one matches all.
const (
	MatchAll Match = "all"
	MatchAny Match = "any"
)

// The values that a condition names besides IDs and names.
const (
	// ValueNone stands for a property that isn't set: no priority, no estimate, nobody assigned, no labels.
	ValueNone = "none"
	// ValueMe stands for the viewer, in a condition on the assignee or the creator. A shared view that says it shows
	// each viewer their own issues.
	ValueMe = "me"
)

// The limits of a filter, so that no request makes the database compare without end.
const (
	MaxConditions     = 20
	MaxFilterValues   = 100
	MaxGroupingLevels = 2
	MaxSortKeys       = 3
)

// Condition is one test of a filter: a property, how it compares, and what with. Values are names (a status, a
// priority, an estimate, a kind), IDs (a principal, a label, a repository, a branch), an epic's identifier, ValueNone, ValueMe, a time in RFC 3339,
// or the text to look for.
type Condition struct {
	Property Property
	Operator Operator
	Values   []string
}

// Filter is which issues a list shows: those that meet all of its conditions, or any of them. A filter without
// conditions shows every issue. Conditions don't nest: a filter is one level deep. Epics show only when a condition is on
// the kind or on the identifier.
type Filter struct {
	Match      Match
	Conditions []Condition
}

// SortKey is one level of a sort: a property, and whether it sorts from the largest. Issues without the property come
// last either way.
type SortKey struct {
	Property   Property
	Descending bool
}

// valueKind is what a property's values are, which says how a condition's values are checked.
type valueKind int

const (
	valueNames valueKind = iota
	valueIDs
	valueTime
	valueText
	valueIdentifiers
)

// filterRule is what a condition on one property takes: its operators, the kind of its values, and for names, which.
type filterRule struct {
	operators []Operator
	kind      valueKind
	names     []string
}

var (
	enumOperators = []Operator{OperatorIs, OperatorIsNot, OperatorAnyOf, OperatorNoneOf}
	setOperators  = []Operator{OperatorIs, OperatorIsNot, OperatorAnyOf, OperatorNoneOf, OperatorIsSet, OperatorIsNotSet}
)

// filterRules says what a condition on each property takes. The names of a status, a priority and an estimate are the
// API's. A priority or an estimate of "none" is one not set. An identifier names an issue, such as ACME-42 whatever its
// key, or by its number alone. So does an epic, which may also be none.
var filterRules = map[Property]filterRule{
	PropertyIdentifier: {operators: enumOperators, kind: valueIdentifiers},
	PropertyKind:       {operators: enumOperators, kind: valueNames, names: []string{string(KindIssue), string(KindEpic)}},
	PropertyEpic:       {operators: setOperators, kind: valueIdentifiers},
	PropertyStatus:     {operators: enumOperators, kind: valueNames, names: statusNames()},
	PropertyPriority:   {operators: setOperators, kind: valueNames, names: priorityNames},
	PropertyEstimate:   {operators: setOperators, kind: valueNames, names: []string{"none", "xs", "s", "m", "l", "xl"}},
	PropertyAssignee:   {operators: setOperators, kind: valueIDs},
	PropertyCreator:    {operators: setOperators, kind: valueIDs},
	PropertyLabels:     {operators: setOperators, kind: valueIDs},
	PropertyRepository: {operators: setOperators, kind: valueIDs},
	PropertyBranches:   {operators: setOperators, kind: valueIDs},
	PropertyRelations:  {operators: setOperators, kind: valueIDs},
	PropertyCreated:    {operators: []Operator{OperatorBefore, OperatorAfter}, kind: valueTime},
	PropertyUpdated:    {operators: []Operator{OperatorBefore, OperatorAfter}, kind: valueTime},
	PropertyClosed:     {operators: []Operator{OperatorBefore, OperatorAfter, OperatorIsSet, OperatorIsNotSet}, kind: valueTime},
	PropertyText:       {operators: []Operator{OperatorContains}, kind: valueText},
}

// GroupProperties lists what a list groups by. A board's columns take all but the creator.
var GroupProperties = []Property{PropertyStatus, PropertyPriority, PropertyEstimate, PropertyAssignee, PropertyLabels, PropertyRepository,
	PropertyEpic, PropertyCreator}

// SortProperties lists what a list sorts by.
var SortProperties = []Property{PropertyIdentifier, PropertyTitle, PropertyStatus, PropertyPriority, PropertyEstimate, PropertyAssignee,
	PropertyCreator, PropertyRepository, PropertyEpic, PropertyCreated, PropertyUpdated, PropertyClosed}

// statusNames lists the statuses' names.
func statusNames() []string {
	names := make([]string, 0, len(Statuses))
	for _, s := range Statuses {
		names = append(names, string(s))
	}
	return names
}

// invalidFilter is the *orgs.ValidationError of a filter that can't run, saying why.
func invalidFilter(format string, args ...any) error {
	return &orgs.ValidationError{Field: "filter", Code: "filter.invalid", Message: fmt.Sprintf(format, args...)}
}

// ValidateFilter refuses a filter that can't run: an unknown match, property or operator, a property that the
// operator doesn't take, values the operator doesn't take, or more conditions or values than the limits. It answers
// a *orgs.ValidationError that names the condition at fault.
func ValidateFilter(f Filter) error {
	if f.Match != "" && f.Match != MatchAll && f.Match != MatchAny {
		return invalidFilter("match is all or any")
	}
	if len(f.Conditions) > MaxConditions {
		return invalidFilter("at most %d conditions", MaxConditions)
	}
	valueCount := 0
	for n, c := range f.Conditions {
		if err := validateCondition(c); err != nil {
			return invalidFilter("condition %d: %s", n+1, err.Error())
		}
		valueCount += len(c.Values)
	}
	if valueCount > MaxFilterValues {
		return invalidFilter("at most %d values in all", MaxFilterValues)
	}
	return nil
}

// validateCondition says what is wrong with c, or nil.
func validateCondition(c Condition) error {
	rule, ok := filterRules[c.Property]
	if !ok {
		return fmt.Errorf("no property %q", c.Property)
	}
	if !slices.Contains(rule.operators, c.Operator) {
		return fmt.Errorf("%s doesn't take operator %q", c.Property, c.Operator)
	}
	switch c.Operator {
	case OperatorIsSet, OperatorIsNotSet:
		if len(c.Values) > 0 {
			return fmt.Errorf("%s takes no values", c.Operator)
		}
		return nil
	case OperatorAnyOf, OperatorNoneOf:
		if len(c.Values) == 0 {
			return fmt.Errorf("%s takes one value or more", c.Operator)
		}
	default:
		if len(c.Values) != 1 {
			return fmt.Errorf("%s takes one value", c.Operator)
		}
	}
	for _, value := range c.Values {
		if err := validateValue(c.Property, rule, value); err != nil {
			return err
		}
	}
	return nil
}

// validateValue says what is wrong with one of a condition's values, or nil.
func validateValue(p Property, rule filterRule, value string) error {
	switch rule.kind {
	case valueNames:
		if !slices.Contains(rule.names, value) {
			return fmt.Errorf("%s is not a %s", strconv.Quote(value), p)
		}
	case valueIDs:
		_, err := uuid.Parse(value)
		if err != nil && value != ValueNone && (value != ValueMe || (p != PropertyAssignee && p != PropertyCreator)) {
			return fmt.Errorf("%s names no %s: give its ID or none", strconv.Quote(value), p)
		}
	case valueTime:
		if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
			return fmt.Errorf("%s is not a time in RFC 3339", strconv.Quote(value))
		}
	case valueText:
		if strings.TrimSpace(value) == "" || utf8.RuneCountInString(value) > MaxTitle {
			return fmt.Errorf("text holds 1 to %d characters, and not only spaces", MaxTitle)
		}
	case valueIdentifiers:
		if n, ok := ParseIdentifier(value); (!ok || n > math.MaxInt32) && (value != ValueNone || p != PropertyEpic) {
			return fmt.Errorf("%s names no issue: give its identifier, such as ACME-42, or its number", strconv.Quote(value))
		}
	}
	return nil
}

// resolved is f as the store runs it, for the viewer viewerID: "is" becomes "any of", "is not" becomes "none of", "me"
// becomes the viewer's ID, each ID takes its canonical form, each time is in UTC and each identifier is its number. f
// must be valid.
func resolved(f Filter, viewerID uuid.UUID) Filter {
	out := Filter{Match: f.Match, Conditions: make([]Condition, 0, len(f.Conditions))}
	if out.Match == "" {
		out.Match = MatchAll
	}
	for _, c := range f.Conditions {
		switch c.Operator {
		case OperatorIs:
			c.Operator = OperatorAnyOf
		case OperatorIsNot:
			c.Operator = OperatorNoneOf
		}
		values := make([]string, 0, len(c.Values))
		for _, value := range c.Values {
			values = append(values, resolvedValue(filterRules[c.Property].kind, value, viewerID))
		}
		c.Values = values
		out.Conditions = append(out.Conditions, c)
	}
	return out
}

// resolvedValue is one valid value of a condition as the store compares it.
func resolvedValue(kind valueKind, value string, viewerID uuid.UUID) string {
	switch kind {
	case valueIDs:
		if value == ValueMe {
			return viewerID.String()
		}
		if id, err := uuid.Parse(value); err == nil {
			return id.String()
		}
	case valueTime:
		if at, err := time.Parse(time.RFC3339Nano, value); err == nil {
			return at.UTC().Format(time.RFC3339Nano)
		}
	case valueIdentifiers:
		if n, ok := ParseIdentifier(value); ok {
			return strconv.Itoa(n)
		}
	}
	return value
}

// listsEpics reports whether a list with filter f may show epics: only one that asks by kind or by identifier, so nobody
// gets them unasked.
func listsEpics(f Filter) bool {
	return slices.ContainsFunc(f.Conditions, func(c Condition) bool { return c.Property == PropertyKind || c.Property == PropertyIdentifier })
}

// ValidateGrouping refuses a grouping by a property a list doesn't group by, by one property twice, or by more than
// two, with a *orgs.ValidationError.
func ValidateGrouping(groupBy []Property) error {
	invalid := &orgs.ValidationError{Field: "groupBy", Code: "group_by.invalid",
		Message: "group by up to two of status, priority, estimate, assignee, labels, repository, epic and creator, each once"}
	if len(groupBy) > MaxGroupingLevels {
		return invalid
	}
	for n, p := range groupBy {
		if !slices.Contains(GroupProperties, p) || slices.Contains(groupBy[:n], p) {
			return invalid
		}
	}
	return nil
}

// ValidateSort refuses a sort by a property a list doesn't sort by, by one property twice, or by more than three, with
// a *orgs.ValidationError.
func ValidateSort(sort []SortKey) error {
	invalid := &orgs.ValidationError{Field: "sort", Code: "sort.invalid",
		Message: "sort by up to three of identifier, title, status, priority, estimate, assignee, creator, repository, epic, created, updated and closed, each once"}
	if len(sort) > MaxSortKeys {
		return invalid
	}
	for n, k := range sort {
		if !slices.Contains(SortProperties, k.Property) || slices.ContainsFunc(sort[:n], func(o SortKey) bool { return o.Property == k.Property }) {
			return invalid
		}
	}
	return nil
}
