package issues

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// Verb says what a branch does for an issue it links to: it fixes the issue, or it is part of the work on it, which
// more branches finish.
type Verb string

// The verbs of a link.
const (
	VerbFixes  Verb = "fixes"
	VerbPartOf Verb = "part-of"
)

// verbs are the verbs of a link, in the order a branch lists its issues by.
var verbs = []Verb{VerbFixes, VerbPartOf}

// Valid is whether v is one of the verbs.
func (v Verb) Valid() bool {
	return slices.Contains(verbs, v)
}

// LinkOrigin says what made a branch's link to an issue: the branch's name, its description, or a person by hand. The
// text's links follow the text. A link by hand stands until a person unlinks it.
type LinkOrigin string

// What makes a link.
const (
	LinkOriginName        LinkOrigin = "name"
	LinkOriginDescription LinkOrigin = "description"
	LinkOriginHand        LinkOrigin = "hand"
)

// VerbOrigin says who set a link's verb: the branch's text, or a person by hand. The text no longer changes a verb set
// by hand.
type VerbOrigin string

// Who sets a verb.
const (
	VerbOriginText VerbOrigin = "text"
	VerbOriginHand VerbOrigin = "hand"
)

// LinkedBranch is a branch linked to an issue, as the issue's page lists it: its repository, its name, its head and
// its status as a request to merge, empty until a push works it out, whether it was deleted since, its stage, and its
// link.
type LinkedBranch struct {
	Repository Repository
	Name       string
	Head       string
	Status     string
	Deleted    bool
	Stage      Stage
	Verb       Verb
	LinkOrigin LinkOrigin
	VerbOrigin VerbOrigin
	LinkedAt   time.Time
}

// Branch is a branch of one of the organization's repositories, live or archived, with its links.
type Branch struct {
	ID         uuid.UUID
	OrgID      uuid.UUID
	Repository Repository
	Name       string
	// Links are the branch's links to issues, with the issues a person unlinked it from.
	Links []BranchLink
}

// BranchLink is a branch's link to one issue, or a person's unlink of it from one.
type BranchLink struct {
	IssueID    uuid.UUID
	Verb       Verb
	LinkOrigin LinkOrigin
	VerbOrigin VerbOrigin
	// Unlinked is whether a person unlinked the branch from the issue. The text never links it again.
	Unlinked bool
	// Key is the organization's issue key when the branch's text last named the issue. After the key changes, the
	// text still follows the link under the key it holds, so text written before the change keeps its links.
	Key string
}

// link is the branch's link to the issue, linked or unlinked, and whether it has one.
func (b Branch) link(issueID uuid.UUID) (BranchLink, bool) {
	for _, l := range b.Links {
		if l.IssueID == issueID {
			return l, true
		}
	}
	return BranchLink{}, false
}

// Link is an issue a branch works on, as the branch's page shows it, with the link's verb and origins.
type Link struct {
	Issue      Issue
	Verb       Verb
	LinkOrigin LinkOrigin
	VerbOrigin VerbOrigin
}

// EventBranch is the branch an issue.branch_linked or issue.branch_unlinked event names; its repository's slug and its
// name are blank for a viewer who doesn't read the repository.
type EventBranch struct {
	RepositoryID   uuid.UUID
	RepositorySlug string
	Name           string
	// Origin is what made the link, undid it or changed its verb: the branch's name, its description, or a hand.
	Origin LinkOrigin
	// Verb is the link's verb, its new one after a change. It is empty for an unlink, and in the events recorded before
	// links had verbs.
	Verb Verb
	// PreviousVerb is the verb that a change of the verb replaced. It is empty for every other event.
	PreviousVerb Verb
}

// ErrBranchNotFound is a branch that isn't one of the repository's live branches.
var ErrBranchNotFound = errors.New("no such branch")

// IssueNumberIn is the number of the issue a branch's name names under the organization's key: the first of those that
// IssueNumbersIn lists but the epics', whose numbers are epicNumbers, since an epic has no branches.
func IssueNumberIn(name, key string, epicNumbers ...int) (int, bool) {
	for _, n := range IssueNumbersIn(name, key) {
		if !slices.Contains(epicNumbers, n) {
			return n, true
		}
	}
	return 0, false
}

// IssueNumbersIn lists the numbers that a branch's name holds under the organization's key: of each identifier that
// stands as a word of its own, in any case, bounded by the name's ends or by anything but a letter or a digit of any
// script, so acme-42-login, alice/ACME-42 and fix/acme-42_retry name 42, acme-420 names 420, and xacme-42 and caféacme-42
// none. A number never starts with 0, so acme-042 names none, as no identifier is written so. The default branch names
// none.
func IssueNumbersIn(name, key string) []int {
	if name == git.DefaultBranch || key == "" {
		return nil
	}
	var out []int
	for _, m := range regexp.MustCompile(`(?i)`+regexp.QuoteMeta(key)+`-([1-9][0-9]*)`).FindAllStringSubmatchIndex(name, -1) {
		n, err := strconv.Atoi(name[m[2]:m[3]])
		if err == nil && n <= maxNumber && standsAlone(name, m[0], m[1]) {
			out = append(out, n)
		}
	}
	return out
}

// maxNumber is the highest number an issue can have.
const maxNumber = 1<<31 - 1

// Branches lists the branches linked to one of the organization's issues, of the repositories v reads; it takes
// issues.read.
func (s *Service) Branches(ctx context.Context, v Viewer, orgID uuid.UUID, number int) ([]LinkedBranch, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Branches")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	issue, err := s.get(ctx, v, orgID, number)
	if err != nil {
		return nil, recordFailure(span, "listing the issue's branches", err)
	}
	all, err := s.store.Branches(ctx, issue.ID)
	if err != nil {
		return nil, recordFailure(span, "listing the issue's branches", err)
	}
	readable, err := s.readable(ctx, v, orgID)
	if err != nil {
		return nil, recordFailure(span, "listing the issue's branches", err)
	}
	linkedBranches := make([]LinkedBranch, 0, len(all))
	for _, b := range all {
		if slices.Contains(readable, b.Repository.ID) {
			linkedBranches = append(linkedBranches, b)
		}
	}
	return linkedBranches, nil
}

// OfBranch lists the issues a live branch of the organization's repository works on, for v: those it fixes first,
// then those it is part of, each by number. It leaves out the issues v doesn't read, since a branch shows its issues
// only to those who read them. It answers none when v doesn't read the repository or the branch doesn't live, as the
// branch's own page answers those.
func (s *Service) OfBranch(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, name string) ([]Link, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.OfBranch")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name))
	if name == git.DefaultBranch {
		return nil, nil
	}
	r, err := s.reaches(ctx, v, orgID)
	if errors.Is(err, orgs.ErrNotFound) || errors.Is(err, auth.ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, recordFailure(span, "reading the branch's issues", err)
	}
	b, err := s.branch(ctx, v, orgID, repoID, name)
	if errors.Is(err, ErrBranchNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, recordFailure(span, "reading the branch's issues", err)
	}
	links, err := s.linksOf(ctx, v, orgID, r, b)
	if err != nil {
		return nil, recordFailure(span, "reading the branch's issues", err)
	}
	return links, nil
}

// OfArchivedBranch lists the issues an archived branch of the organization's repository worked on, for v, as OfBranch
// lists a live one's. It answers none when v doesn't read the repository or it has no archived branch of that ID.
// The archived branch's page shows them.
func (s *Service) OfArchivedBranch(ctx context.Context, v Viewer, orgID, repoID, branchID uuid.UUID) ([]Link, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.OfArchivedBranch")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.id", branchID.String()))
	r, err := s.reaches(ctx, v, orgID)
	if errors.Is(err, orgs.ErrNotFound) || errors.Is(err, auth.ErrForbidden) {
		return nil, nil
	}
	if err != nil {
		return nil, recordFailure(span, "reading the archived branch's issues", err)
	}
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeRepository, repoID)
	if err != nil {
		return nil, recordFailure(span, "reading the archived branch's issues",
			fmt.Errorf("reading the viewer's permissions on the repository: %w", err))
	}
	if !slices.Contains(permissions, repos.PermRead) {
		return nil, nil
	}
	b, err := s.store.ArchivedBranch(ctx, orgID, repoID, branchID)
	if errors.Is(err, ErrBranchNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, recordFailure(span, "reading the archived branch's issues", wrap("finding the archived branch", err))
	}
	links, err := s.linksOf(ctx, v, orgID, r, b)
	if err != nil {
		return nil, recordFailure(span, "reading the archived branch's issues", err)
	}
	return links, nil
}

// linksOf lists the issues b works on, for v, who reads the issues r reaches: fixes first, then part-of, each by
// number. It leaves out the issues a person unlinked, and those beyond r, which a visitor's read finds not there at
// all.
func (s *Service) linksOf(ctx context.Context, v Viewer, orgID uuid.UUID, r reach, b Branch) ([]Link, error) {
	var readable []uuid.UUID
	links := []Link{}
	for _, l := range b.Links {
		if l.Unlinked {
			continue
		}
		issue, err := s.store.ByID(ctx, l.IssueID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, wrap("finding the issue", err)
		}
		if !r.covers(issue) {
			continue
		}
		if readable == nil {
			if readable, err = s.readable(ctx, v, orgID); err != nil {
				return nil, err
			}
		}
		links = append(links, Link{Issue: shown(marked(issue, r), readable), Verb: l.Verb, LinkOrigin: l.LinkOrigin, VerbOrigin: l.VerbOrigin})
	}
	slices.SortFunc(links, func(a, b Link) int {
		return cmp.Or(cmp.Compare(slices.Index(verbs, a.Verb), slices.Index(verbs, b.Verb)), cmp.Compare(a.Issue.Number, b.Issue.Number))
	})
	return links, nil
}

// branch finds the live branch of the organization's repository by name, which v reads, or ErrBranchNotFound.
func (s *Service) branch(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, name string) (Branch, error) {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeRepository, repoID)
	if err != nil {
		return Branch{}, fmt.Errorf("reading the viewer's permissions on the repository: %w", err)
	}
	if !slices.Contains(permissions, repos.PermRead) {
		return Branch{}, ErrBranchNotFound
	}
	b, err := s.store.Branch(ctx, orgID, repoID, name)
	if err != nil {
		return Branch{}, wrap("finding the branch", err)
	}
	return b, nil
}

// linkable finds the live branch of the organization's repository by name, which v reads, and the issue of number,
// for a change of the branch's link to it by hand. It takes issues.write on the issue's repository, or at the
// organization, and repo.read on the branch's. An issue v doesn't read is refused as one that isn't there. The default
// branch and Cobranch's own branches link to no issue, and no branch links to an epic.
func (s *Service) linkable(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, name string, number int) (Branch, Issue, error) {
	if _, err := s.reachOf(ctx, v, orgID, PermWrite); err != nil {
		return Branch{}, Issue{}, err
	}
	if name == git.DefaultBranch {
		return Branch{}, Issue{}, &orgs.ValidationError{Field: "branch", Code: "branch.default", Message: "the default branch works on no issue"}
	}
	if git.Hidden(name) {
		return Branch{}, Issue{}, &orgs.ValidationError{Field: "branch", Code: "branch.hidden",
			Message: "a branch only Cobranch writes works on no issue"}
	}
	b, err := s.branch(ctx, v, orgID, repoID, name)
	if err != nil {
		return Branch{}, Issue{}, err
	}
	issue, _, err := s.allowed(ctx, v, orgID, number, PermWrite)
	if errors.Is(err, ErrNotFound) {
		return Branch{}, Issue{}, &orgs.ValidationError{Field: "number", Code: "issue.invalid", Message: "not an issue of this organization that you read"}
	}
	if err != nil {
		return Branch{}, Issue{}, err
	}
	if issue.Kind == KindEpic {
		return Branch{}, Issue{}, &orgs.ValidationError{Field: "number", Code: "issue.epic", Message: "an epic has no branches: link an issue in it"}
	}
	return b, issue, nil
}

// Link links a live branch of the organization's repository to one of its issues by hand, for v, beside the issues it
// already works on, and answers the link, with the issue as the link left it. It takes what linkable says. A verb sets
// the link's verb by hand, and the text no longer changes it. Without one, a new link
// takes the verb the branch's text gives the issue, or fixes, and a link the branch has stays as it is. A link
// moves the issue as far as its least advanced branch, for v. The default branch and Cobranch's own branches work on no
// issue.
func (s *Service) Link(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, name string, number int, verb Verb) (Link, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Link")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name),
		attribute.Int("cobranch.issue.number", number), attribute.String("cobranch.issue.verb", string(verb)))
	if verb != "" && !verb.Valid() {
		return Link{}, &orgs.ValidationError{Field: "verb", Code: "verb.invalid", Message: "the verb is fixes or part-of"}
	}
	b, issue, err := s.linkable(ctx, v, orgID, repoID, name, number)
	if err != nil {
		return Link{}, recordFailure(span, "linking the branch", err)
	}
	current, ok := b.link(issue.ID)
	if !ok || current.Unlinked || (verb != "" && (verb != current.Verb || current.VerbOrigin != VerbOriginHand)) {
		if current, err = s.store.Link(ctx, v.ID, b, issue.ID, verb); err != nil {
			return Link{}, recordFailure(span, "linking the branch", err)
		}
	}
	if issue, err = s.find(ctx, v, orgID, number); err != nil {
		return Link{}, recordFailure(span, "linking the branch", fmt.Errorf("reading the issue back: %w", err))
	}
	return Link{Issue: issue, Verb: current.Verb, LinkOrigin: current.LinkOrigin, VerbOrigin: current.VerbOrigin}, nil
}

// Unlink unlinks a live branch of the organization's repository from one of its issues by hand, for v, so its text
// never links it again. It takes what linkable says. Unlinking an issue the branch doesn't
// link still keeps its text from linking it.
func (s *Service) Unlink(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, name string, number int) error {
	ctx, span := tracer.Start(ctx, "issues.Service.Unlink")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name),
		attribute.Int("cobranch.issue.number", number))
	b, issue, err := s.linkable(ctx, v, orgID, repoID, name, number)
	if err != nil {
		return recordFailure(span, "unlinking the branch", err)
	}
	if current, ok := b.link(issue.ID); ok && current.Unlinked {
		return nil
	}
	return recordFailure(span, "unlinking the branch", s.store.Unlink(ctx, v.ID, b, issue.ID))
}
