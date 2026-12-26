package issues

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/orgs"
)

// RelationKind is how an issue relates to another, in the words of the issue that shows it. The store keeps related,
// blocks and duplicates. The other issue shows blocks as blocked_by and duplicates as duplicated_by. Related reads the
// same from both issues.
type RelationKind string

// The five names of a relation.
const (
	RelationRelated      RelationKind = "related"
	RelationBlocks       RelationKind = "blocks"
	RelationBlockedBy    RelationKind = "blocked_by"
	RelationDuplicates   RelationKind = "duplicates"
	RelationDuplicatedBy RelationKind = "duplicated_by"
)

// RelationKinds lists the names of a relation in the order an issue's page shows them.
var RelationKinds = []RelationKind{RelationBlockedBy, RelationBlocks, RelationDuplicates, RelationDuplicatedBy, RelationRelated}

// Inverse is the name the other issue gives the relation.
func (k RelationKind) Inverse() RelationKind {
	switch k {
	case RelationBlocks:
		return RelationBlockedBy
	case RelationBlockedBy:
		return RelationBlocks
	case RelationDuplicates:
		return RelationDuplicatedBy
	case RelationDuplicatedBy:
		return RelationDuplicates
	}
	return k
}

// Stored reports whether the store keeps the relation under this name: related, blocks and duplicates. The other two
// are the same relations read from their other issue.
func (k RelationKind) Stored() bool {
	return k == RelationRelated || k == RelationBlocks || k == RelationDuplicates
}

// already is the relation in a sentence that says the issue has it already, such as "is already blocked by".
func (k RelationKind) already() string {
	switch k {
	case RelationRelated:
		return "is already related to"
	case RelationBlockedBy:
		return "is already blocked by"
	case RelationDuplicatedBy:
		return "is already duplicated by"
	}
	return "already " + string(k)
}

// ParseRelationKind is the relation that name names, or a *orgs.ValidationError.
func ParseRelationKind(name string) (RelationKind, error) {
	k := RelationKind(name)
	if !slices.Contains(RelationKinds, k) {
		return "", &orgs.ValidationError{Field: "kind", Code: "relation.invalid",
			Message: "related, blocks, blocked_by, duplicates or duplicated_by"}
	}
	return k, nil
}

// RelatedIssue is the other issue of a relation.
type RelatedIssue struct {
	ID uuid.UUID
	// Key and Number make its identifier. Key is its organization's issue key as it is now.
	Key    string
	Number int
	// Title is its subject line.
	Title  string
	Status Status
	// RepositoryID is the repository it is about. Who reads its issues, or this one, reads the relation. uuid.Nil is none.
	RepositoryID uuid.UUID
}

// Identifier is how people name the issue, such as ACME-42.
func (i RelatedIssue) Identifier() string {
	return fmt.Sprintf("%s-%d", i.Key, i.Number)
}

// Relation is one of an issue's relations, as the issue shows it: its name in the issue's words, and the other issue.
type Relation struct {
	Kind  RelationKind
	Issue RelatedIssue
	// CreatedBy is who added it. It is nil once they are gone.
	CreatedBy *Principal
	CreatedAt time.Time
}

// Pair is a relation as the store keeps it: From relates to To as Kind says. Kind is related, blocks or duplicates.
// Related has no direction, so its From is the issue with the lower ID.
type Pair struct {
	OrgID uuid.UUID
	From  RelatedIssue
	To    RelatedIssue
	Kind  RelationKind
}

// EventRelation is the relation an issue.relation_added or issue.relation_removed event names: its name in the words
// of the event's issue, and the other issue. IssueDeleted is whether the other issue was deleted since.
type EventRelation struct {
	Kind         RelationKind
	Issue        RelatedIssue
	IssueDeleted bool
}

// RelationError refuses a relation that the issues' other relations rule out. Code names the rule. Message says what
// to do, and names only the issues the viewer reads.
type RelationError struct {
	Code    string
	Message string
}

func (e *RelationError) Error() string { return e.Message }

// pair is the relation that number's issue relates to other's as kind says, as the store keeps it.
func pair(orgID uuid.UUID, issue, other RelatedIssue, kind RelationKind) Pair {
	if !kind.Stored() || kind == RelationRelated && bytes.Compare(issue.ID[:], other.ID[:]) > 0 {
		return Pair{OrgID: orgID, From: other, To: issue, Kind: kind.Inverse()}
	}
	return Pair{OrgID: orgID, From: issue, To: other, Kind: kind}
}

// relatedOf is issue as one of its relations shows it.
func relatedOf(issue Issue) RelatedIssue {
	r := RelatedIssue{ID: issue.ID, Key: issue.Key, Number: issue.Number, Title: issue.Title, Status: issue.Status}
	if issue.Repository != nil {
		r.RepositoryID = issue.Repository.ID
	}
	return r
}

// Relations lists the relations of one of the organization's issues, by name in the order RelationKinds gives and then
// by the other issue's number. It takes issues.read. A relation to an issue v doesn't read is left out.
func (s *Service) Relations(ctx context.Context, v Viewer, orgID uuid.UUID, number int) ([]Relation, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Relations")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	r, err := s.reaches(ctx, v, orgID)
	if err != nil {
		return nil, recordFailure(span, "listing the issue's relations", err)
	}
	issue, err := s.store.Get(ctx, orgID, number)
	if err != nil {
		return nil, recordFailure(span, "listing the issue's relations", err)
	}
	if !r.covers(issue) {
		return nil, ErrNotFound
	}
	all, err := s.store.Relations(ctx, issue.ID)
	if err != nil {
		return nil, recordFailure(span, "listing the issue's relations", err)
	}
	return sortedRelations(slices.DeleteFunc(all, func(rel Relation) bool { return !r.coversIssue(rel.Issue.ID, rel.Issue.RepositoryID) })), nil
}

// sortedRelations is list sorted by name, in the order RelationKinds gives, and then by the other issue's number.
func sortedRelations(list []Relation) []Relation {
	slices.SortFunc(list, func(a, b Relation) int {
		return cmp.Or(cmp.Compare(slices.Index(RelationKinds, a.Kind), slices.Index(RelationKinds, b.Kind)), cmp.Compare(a.Issue.Number, b.Issue.Number))
	})
	return list
}

// Relate relates the issue numbered number to the one numbered other as kind says, in the words of number's issue, for
// v. It answers the relation as number's issue shows it. It takes what relating says. Two issues
// have one relation at most. Adding the one they have again changes nothing. When the issue duplicates other, its
// status becomes Duplicate in the same transaction.
func (s *Service) Relate(ctx context.Context, v Viewer, orgID uuid.UUID, number int, kind RelationKind, other int) (Relation, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Relate")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number),
		attribute.String("cobranch.issue.relation", string(kind)), attribute.Int("cobranch.issue.other", other))
	issue, otherIssue, r, err := s.relating(ctx, v, orgID, number, kind, other)
	if err != nil {
		return Relation{}, recordFailure(span, "relating the issues", err)
	}
	p := pair(orgID, relatedOf(issue), relatedOf(otherIssue), kind)
	err = s.store.Transact(ctx, v.ID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, p.From.ID, p.To.ID); err != nil {
			return wrap("locking the issues", err)
		}
		related, err := s.check(ctx, p, r)
		if err != nil || related {
			return err
		}
		if err := s.store.Relate(ctx, v.ID, p); err != nil {
			return wrap("adding the relation", err)
		}
		if p.Kind == RelationDuplicates {
			return s.restatus(ctx, v, p.From.ID, StatusDuplicate)
		}
		return nil
	})
	if err != nil {
		return Relation{}, recordFailure(span, "relating the issues", err)
	}
	return s.relationOf(ctx, issue, otherIssue)
}

// relating finds the two issues a change of their relation names, for v, who must read both and hold issues.write on
// number's issue, on its repository, or at the organization. A change that makes other a duplicate, or no longer one, sets its
// status,
// so it takes issues.write there too. It answers them with the issues v reaches. Relating an issue to itself is a
// *orgs.ValidationError.
func (s *Service) relating(ctx context.Context, v Viewer, orgID uuid.UUID, number int, kind RelationKind, other int) (Issue, Issue, reach, error) {
	writable, err := s.reachOf(ctx, v, orgID, PermWrite)
	if err != nil {
		return Issue{}, Issue{}, reach{}, err
	}
	if _, err := ParseRelationKind(string(kind)); err != nil {
		return Issue{}, Issue{}, reach{}, err
	}
	if number == other {
		return Issue{}, Issue{}, reach{}, &orgs.ValidationError{Field: "other", Code: "relation.self", Message: "an issue never relates to itself"}
	}
	r, err := s.reaches(ctx, v, orgID)
	if err != nil {
		return Issue{}, Issue{}, reach{}, err
	}
	issue, err := s.store.Get(ctx, orgID, number)
	if err != nil {
		return Issue{}, Issue{}, reach{}, wrap("finding the issue", err)
	}
	otherIssue, err := s.store.Get(ctx, orgID, other)
	if err != nil {
		return Issue{}, Issue{}, reach{}, wrap("finding the other issue", err)
	}
	if !r.covers(issue) || !r.covers(otherIssue) {
		return Issue{}, Issue{}, reach{}, ErrNotFound
	}
	if err := refusal(issue, PermWrite, writable, r); err != nil {
		return Issue{}, Issue{}, reach{}, err
	}
	if kind == RelationDuplicatedBy {
		if err := refusal(otherIssue, PermWrite, writable, r); err != nil {
			return Issue{}, Issue{}, reach{}, err
		}
	}
	return issue, otherIssue, r, nil
}

// check reads the relations of p's issues, with both issues locked, and refuses p when they rule it out. The two
// issues may already relate another way. A duplicate may not point at an issue that is a duplicate itself, and an
// issue may not become a duplicate when it duplicates another already or when others duplicate it. check reports
// whether the two issues already relate as p says. Each refusal names only the issues r reaches.
func (s *Service) check(ctx context.Context, p Pair, r reach) (bool, error) {
	fromRelations, err := s.store.Relations(ctx, p.From.ID)
	if err != nil {
		return false, wrap("reading the issue's relations", err)
	}
	for _, rel := range fromRelations {
		if rel.Issue.ID != p.To.ID {
			continue
		}
		if rel.Kind == p.Kind {
			return true, nil
		}
		return false, &RelationError{Code: "relation.exists", Message: fmt.Sprintf("%s %s %s. Two issues have one relation at most: remove that one first.",
			p.From.Identifier(), rel.Kind.already(), rel.Issue.Identifier())}
	}
	if p.Kind != RelationDuplicates {
		return false, nil
	}
	toRelations, err := s.store.Relations(ctx, p.To.ID)
	if err != nil {
		return false, wrap("reading the other issue's relations", err)
	}
	return false, duplicateRefusal(p, fromRelations, toRelations, r)
}

// duplicateRefusal refuses p, a duplicates relation, when the relations of its issues rule it out. It answers nil when
// they don't.
func duplicateRefusal(p Pair, fromRelations, toRelations []Relation, r reach) error {
	for _, rel := range fromRelations {
		if rel.Kind == RelationDuplicates {
			return &RelationError{Code: "relation.already_duplicate", Message: fmt.Sprintf("%s already duplicates %s. An issue duplicates one issue at most.",
				p.From.Identifier(), named(rel.Issue, r))}
		}
	}
	for _, rel := range toRelations {
		if rel.Kind == RelationDuplicates {
			return &RelationError{Code: "relation.duplicate_of_duplicate", Message: fmt.Sprintf("%s is a duplicate itself, of %s. Point at that issue instead.",
				p.To.Identifier(), named(rel.Issue, r))}
		}
	}
	var duplicates []string
	unreadCount := 0
	for _, rel := range fromRelations {
		switch {
		case rel.Kind != RelationDuplicatedBy:
		case r.coversIssue(rel.Issue.ID, rel.Issue.RepositoryID):
			duplicates = append(duplicates, rel.Issue.Identifier())
		default:
			unreadCount++
		}
	}
	if unreadCount > 0 {
		duplicates = append(duplicates, fmt.Sprintf("%d you don't read", unreadCount))
	}
	if len(duplicates) > 0 {
		return &RelationError{Code: "relation.has_duplicates", Message: fmt.Sprintf("%s can't be a duplicate, because other issues duplicate it: %s.",
			p.From.Identifier(), strings.Join(duplicates, ", "))}
	}
	return nil
}

// named is the identifier of issue when r reaches it, and otherwise says that the viewer doesn't read it.
func named(issue RelatedIssue, r reach) string {
	if r.coversIssue(issue.ID, issue.RepositoryID) {
		return issue.Identifier()
	}
	return "an issue you don't read"
}

// restatus moves the issue of id to status for v, with its event issue.changed, within the caller's transaction. It
// changes nothing when the issue has that status already.
func (s *Service) restatus(ctx context.Context, v Viewer, id uuid.UUID, status Status) error {
	cur, err := s.store.ByID(ctx, id)
	if err != nil {
		return wrap("finding the issue", err)
	}
	if cur.Status == status {
		return nil
	}
	next := cur
	next.Status, next.StatusOrigin, next.ClosedAt = status, StatusOriginHand, closedAt(cur, status, s.now())
	_, err = s.store.Update(ctx, v.ID, next, cur.Version, []Change{{Field: "status", From: string(cur.Status), To: string(status)}})
	return wrap("changing the issue's status", err)
}

// relationOf reads the relation between issue and other again, as issue shows it.
func (s *Service) relationOf(ctx context.Context, issue, other Issue) (Relation, error) {
	all, err := s.store.Relations(ctx, issue.ID)
	if err != nil {
		return Relation{}, fmt.Errorf("reading the relation back: %w", err)
	}
	for _, rel := range all {
		if rel.Issue.ID == other.ID {
			return rel, nil
		}
	}
	return Relation{}, fmt.Errorf("reading the relation back: %w", ErrNotFound)
}

// Unrelate removes the relation that the issue numbered number has to the one numbered other, named kind in the words
// of number's issue, for v. It takes what relating says. Removing a relation the two issues
// don't have changes nothing. When it removes a duplicates relation, the duplicate moves to Backlog in the same
// transaction.
func (s *Service) Unrelate(ctx context.Context, v Viewer, orgID uuid.UUID, number int, kind RelationKind, other int) error {
	ctx, span := tracer.Start(ctx, "issues.Service.Unrelate")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number),
		attribute.String("cobranch.issue.relation", string(kind)), attribute.Int("cobranch.issue.other", other))
	issue, otherIssue, _, err := s.relating(ctx, v, orgID, number, kind, other)
	if err != nil {
		return recordFailure(span, "removing the relation", err)
	}
	p := pair(orgID, relatedOf(issue), relatedOf(otherIssue), kind)
	err = s.store.Transact(ctx, v.ID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, p.From.ID, p.To.ID); err != nil {
			return wrap("locking the issues", err)
		}
		return s.unrelate(ctx, v, p)
	})
	return recordFailure(span, "removing the relation", err)
}

// unrelate removes p for v, within the caller's transaction. When p is a duplicates relation, the duplicate moves to
// Backlog. It changes nothing when p's issues don't relate as p says.
func (s *Service) unrelate(ctx context.Context, v Viewer, p Pair) error {
	removed, err := s.store.Unrelate(ctx, v.ID, p)
	if err != nil {
		return wrap("removing the relation", err)
	}
	if !removed || p.Kind != RelationDuplicates {
		return nil
	}
	return s.restatus(ctx, v, p.From.ID, StatusBacklog)
}

// unrelateAll removes every relation of issue for v, within the caller's transaction, before the issue is deleted.
// The issues that duplicate it move to Backlog.
func (s *Service) unrelateAll(ctx context.Context, v Viewer, issue Issue) error {
	all, err := s.store.Relations(ctx, issue.ID)
	if err != nil {
		return wrap("reading the issue's relations", err)
	}
	for _, rel := range all {
		p := pair(issue.OrgID, relatedOf(issue), rel.Issue, rel.Kind)
		if rel.Kind == RelationDuplicatedBy {
			err = s.unrelate(ctx, v, p)
		} else {
			_, err = s.store.Unrelate(ctx, v.ID, p)
		}
		if err != nil {
			return wrap("removing the issue's relations", err)
		}
	}
	return nil
}

// unduplicate removes the duplicates relation of issue, a Duplicate that a person moves to another status, for v,
// within the caller's transaction. Its status is the caller's to set.
func (s *Service) unduplicate(ctx context.Context, v Viewer, issue Issue) error {
	all, err := s.store.Relations(ctx, issue.ID)
	if err != nil {
		return wrap("reading the issue's relations", err)
	}
	for _, rel := range all {
		if rel.Kind != RelationDuplicates {
			continue
		}
		if _, err := s.store.Unrelate(ctx, v.ID, pair(issue.OrgID, relatedOf(issue), rel.Issue, rel.Kind)); err != nil {
			return wrap("removing the duplicate's relation", err)
		}
	}
	return nil
}
