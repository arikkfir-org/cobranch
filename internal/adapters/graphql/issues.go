package graphql

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/issues"
)

// Issues is what the API needs of the issues' service, its organizations' labels included.
type Issues interface {
	ViewerPermissions(ctx context.Context, v issues.Viewer, orgID uuid.UUID) ([]string, error)
	Access(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int) ([]issues.Grant, error)
	Share(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int, principalID uuid.UUID, role issues.Role) error
	Unshare(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int, principalID uuid.UUID) error
	Labels(ctx context.Context, v issues.Viewer, orgID uuid.UUID) ([]issues.Label, error)
	CreateLabel(ctx context.Context, v issues.Viewer, orgID uuid.UUID, in issues.LabelInput) (issues.Label, error)
	UpdateLabel(ctx context.Context, v issues.Viewer, orgID, labelID uuid.UUID, p issues.LabelPatch) (issues.Label, error)
	DeleteLabel(ctx context.Context, v issues.Viewer, orgID, labelID uuid.UUID, version int64) error
	List(ctx context.Context, v issues.Viewer, orgID uuid.UUID, req issues.ListRequest) (issues.Page, error)
	Groups(ctx context.Context, v issues.Viewer, orgID uuid.UUID, req issues.ListRequest) (issues.Groups, error)
	Views(ctx context.Context, v issues.Viewer, orgID uuid.UUID) ([]issues.View, error)
	View(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string) (issues.View, error)
	CreateView(ctx context.Context, v issues.Viewer, orgID uuid.UUID, in issues.ViewInput) (issues.View, error)
	UpdateView(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string, p issues.ViewPatch, version int64) (issues.View, error)
	DeleteView(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string, version int64) error
	Pin(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string) (issues.View, error)
	Unpin(ctx context.Context, v issues.Viewer, orgID uuid.UUID, key string) error
	Create(ctx context.Context, v issues.Viewer, orgID uuid.UUID, in issues.Input) (issues.Issue, error)
	Import(ctx context.Context, v issues.Viewer, orgID uuid.UUID, in issues.ImportedIssue) (issues.Issue, error)
	Preview(ctx context.Context, v issues.Viewer, orgID uuid.UUID, orgSlug, description string) (issues.Preview, error)
	Get(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int) (issues.Issue, error)
	Update(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int, p issues.Patch) (issues.Issue, error)
	Delete(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int, version int64) error
	Activity(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int) ([]issues.Event, error)
	Branches(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int) ([]issues.LinkedBranch, error)
	OfBranch(ctx context.Context, v issues.Viewer, orgID, repoID uuid.UUID, name string) ([]issues.Link, error)
	OfArchivedBranch(ctx context.Context, v issues.Viewer, orgID, repoID, branchID uuid.UUID) ([]issues.Link, error)
	Link(ctx context.Context, v issues.Viewer, orgID, repoID uuid.UUID, name string, number int, verb issues.Verb) (issues.Link, error)
	Unlink(ctx context.Context, v issues.Viewer, orgID, repoID uuid.UUID, name string, number int) error
	Relations(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int) ([]issues.Relation, error)
	Relate(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int, kind issues.RelationKind, other int) (issues.Relation, error)
	Unrelate(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int, kind issues.RelationKind, other int) error
	Place(ctx context.Context, v issues.Viewer, orgID uuid.UUID, epicNumber, number int, place issues.Place) error
	Artifacts(ctx context.Context, v issues.Viewer, orgID uuid.UUID, number int) ([]issues.AttachedArtifact, error)
}

// issuePriorities maps the domain's priorities to the schema's, by number.
var issuePriorities = []IssuePriority{IssuePriorityNone, IssuePriorityUrgent, IssuePriorityHigh, IssuePriorityMedium, IssuePriorityLow}

// statusOf is the domain's status of the schema's, which names it in capitals.
func statusOf(s IssueStatus) issues.Status {
	return issues.Status(strings.ToLower(string(s)))
}

// estimateOf is the domain's estimate of the schema's, which names it in capitals.
func estimateOf(e IssueEstimate) issues.Estimate {
	if e == IssueEstimateNone {
		return issues.EstimateNone
	}
	return issues.Estimate(strings.ToLower(string(e)))
}

// priorityOf is the domain's priority of the schema's.
func priorityOf(p IssuePriority) issues.Priority {
	for i, schema := range issuePriorities {
		if schema == p {
			return issues.Priority(i)
		}
	}
	return issues.Priority(-1)
}

func issuePrincipal(p *issues.Principal) *IssuePrincipal {
	if p == nil {
		return nil
	}
	return &IssuePrincipal{ID: p.ID.String(), DisplayName: p.DisplayName, Username: optional(p.Username)}
}

// issueOf is i as the API shows it.
func issueOf(i issues.Issue) *Issue {
	out := &Issue{ID: i.ID.String(), OrganizationID: i.OrgID.String(), Kind: IssueKind(strings.ToUpper(string(i.Kind))), Epic: issueEpic(i.Epic), Number: i.Number, Identifier: i.Identifier(), Title: i.Title,
		Description: i.Description, DescriptionFormat: IssueDescriptionFormat(strings.ToUpper(string(i.DescriptionFormat()))), Status: IssueStatus(strings.ToUpper(string(i.Status))),
		StatusOrigin: StatusOrigin(strings.ToUpper(string(i.StatusOrigin))), Priority: issuePriorities[i.Priority],
		Estimate: IssueEstimate(strings.ToUpper(i.Estimate.String())), Assignee: issuePrincipal(i.Assignee),
		CreatedBy: issuePrincipal(i.CreatedBy), CreatedAt: i.CreatedAt.UTC(), UpdatedAt: i.UpdatedAt.UTC(), Version: int(i.Version), BlockedBy: append([]string{}, i.BlockedBy...), ViewerPermissions: append([]string{}, i.ViewerPermissions...)}
	if i.DescriptionHTML != "" {
		out.DescriptionHTML = &i.DescriptionHTML
	}
	if r := i.Repository; r != nil {
		out.Repository = &IssueRepository{ID: r.ID.String(), Slug: r.Slug, Name: r.Name}
	}
	if p := i.Progress; p != nil {
		out.Progress = &EpicProgress{IssueCount: p.IssueCount, DeliveredCount: p.DeliveredCount}
	}
	if t := i.Task; t != nil {
		out.Task = &IssueTask{Number: int(t.Number), State: TaskState(strings.ToUpper(string(t.State)))}
	}
	if b := i.LiveBranch(); b != nil {
		out.Branch = &IssueLiveBranch{RepositoryID: b.Repository.ID.String(), RepositorySlug: b.Repository.Slug, Name: b.Name}
	}
	out.Labels = mapAll(i.Labels, func(l issues.IssueLabel) *IssueLabel {
		return &IssueLabel{ID: l.ID.String(), Name: l.Name, Color: labelColors[l.Color]}
	})
	if i.ClosedAt != nil {
		at := i.ClosedAt.UTC()
		out.ClosedAt = &at
	}
	if len(i.Group) > 0 {
		out.Group = i.Group
	}
	return out
}

// issueEpic is an issue's epic, or a group's, as the API shows it; nil for none.
func issueEpic(e *issues.RelatedIssue) *IssueEpic {
	if e == nil {
		return nil
	}
	return &IssueEpic{ID: e.ID.String(), Number: e.Number, Identifier: e.Identifier(), Title: e.Title, Status: IssueStatus(strings.ToUpper(string(e.Status)))}
}

func issueEvent(e issues.Event) *IssueEvent {
	out := &IssueEvent{ID: e.ID.String(), Kind: e.Kind, Actor: issuePrincipal(e.Actor), App: appOf(e.App), At: e.At.UTC(),
		Changes: make([]*IssueChange, 0, len(e.Changes))}
	for _, c := range e.Changes {
		change := &IssueChange{Field: c.Field}
		if c.From != "" {
			change.From = &c.From
		}
		if c.To != "" {
			change.To = &c.To
		}
		out.Changes = append(out.Changes, change)
	}
	if e.StatusOrigin != "" {
		origin := StatusOrigin(strings.ToUpper(string(e.StatusOrigin)))
		out.StatusOrigin = &origin
	}
	if c := e.Cause; c != nil {
		out.Cause = &IssueEventCause{Event: BranchEvent(strings.ToUpper(string(c.Event)))}
		if c.Branch != "" {
			out.Cause.Repository, out.Cause.Branch = &c.RepositorySlug, &c.Branch
		}
		if c.Issue != nil {
			identifier := c.Issue.Identifier()
			out.Cause.Issue = &identifier
		}
	}
	if b := e.Branch; b != nil {
		out.Branch = &IssueEventBranch{Origin: linkOrigins[b.Origin], Verb: verbs.schemaOf(b.Verb), PreviousVerb: verbs.schemaOf(b.PreviousVerb)}
		if b.Name != "" {
			out.Branch.Repository, out.Branch.Name = &b.RepositorySlug, &b.Name
		}
	}
	if t := e.Task; t != nil {
		out.Task = &IssueEventTask{Number: int(t.Number)}
		if t.Branch != "" {
			out.Task.Branch = &t.Branch
		}
	}
	if r := e.Relation; r != nil {
		out.Relation = &IssueEventRelation{Kind: IssueRelationKind(strings.ToUpper(string(r.Kind))), Number: r.Issue.Number,
			Identifier: r.Issue.Identifier(), Deleted: r.IssueDeleted}
	}
	out.Artifact = issueEventArtifact(e.Artifact)
	return out
}

// issueEventArtifact is the artifact an event names, as the API shows it, without a title once it isn't on the issue;
// nil for none.
func issueEventArtifact(a *issues.EventArtifact) *IssueEventArtifact {
	if a == nil {
		return nil
	}
	out := &IssueEventArtifact{ID: a.ID.String()}
	if a.Title != "" {
		out.Title = &a.Title
	}
	return out
}

// linkVerbs maps a link's verbs between the domain and the schema, both ways.
type linkVerbs struct {
	schema map[issues.Verb]LinkVerb
	domain map[LinkVerb]issues.Verb
}

// verbs maps the domain's verbs of a link to the schema's, and back.
var verbs = linkVerbs{
	schema: map[issues.Verb]LinkVerb{issues.VerbFixes: LinkVerbFixes, issues.VerbPartOf: LinkVerbPartOf},
	domain: map[LinkVerb]issues.Verb{LinkVerbFixes: issues.VerbFixes, LinkVerbPartOf: issues.VerbPartOf},
}

// schemaOf is the schema's verb for v, nil for none.
func (m linkVerbs) schemaOf(v issues.Verb) *LinkVerb {
	verb, ok := m.schema[v]
	if !ok {
		return nil
	}
	return &verb
}

// linkOrigins and verbOrigins map what made a link and who set its verb, from the domain to the schema.
var (
	linkOrigins = map[issues.LinkOrigin]LinkOrigin{issues.LinkOriginName: LinkOriginName, issues.LinkOriginDescription: LinkOriginDescription,
		issues.LinkOriginHand: LinkOriginHand}
	verbOrigins = map[issues.VerbOrigin]VerbOrigin{issues.VerbOriginText: VerbOriginText, issues.VerbOriginHand: VerbOriginHand}
)

// relationKindOf is the domain's name of a relation of the schema's, which names it in capitals.
func relationKindOf(k IssueRelationKind) issues.RelationKind {
	return issues.RelationKind(strings.ToLower(string(k)))
}

// issueRelation is one of an issue's relations as the API shows it.
func issueRelation(r issues.Relation) *IssueRelation {
	return &IssueRelation{Kind: IssueRelationKind(strings.ToUpper(string(r.Kind))), CreatedBy: issuePrincipal(r.CreatedBy), CreatedAt: r.CreatedAt.UTC(),
		Issue: &RelatedIssue{Number: r.Issue.Number, Identifier: r.Issue.Identifier(), Title: r.Issue.Title,
			Status: IssueStatus(strings.ToUpper(string(r.Issue.Status)))}}
}

// issueArtifact is an artifact on an issue as the API shows it.
func issueArtifact(a issues.AttachedArtifact) *IssueArtifact {
	return &IssueArtifact{ID: a.ID.String(), Title: a.Title, Kind: ArtifactKind(strings.ToUpper(string(a.Kind))), Head: int(a.Head), MediaType: a.MediaType,
		Size: a.Size, OpenToReaders: a.OpenToReaders, Readable: a.Readable, Manageable: a.Manageable, AttachedBy: issuePrincipal(a.AttachedBy),
		AttachedAt: a.AttachedAt.UTC(), Version: int(a.Version)}
}

// branchIssue is a branch's link as the API shows it.
func branchIssue(l issues.Link) *BranchIssue {
	return &BranchIssue{Issue: issueOf(l.Issue), Verb: verbs.schema[l.Verb], LinkOrigin: linkOrigins[l.LinkOrigin], VerbOrigin: verbOrigins[l.VerbOrigin]}
}

func issueBranch(b issues.LinkedBranch) *IssueBranch {
	out := &IssueBranch{Repository: &IssueRepository{ID: b.Repository.ID.String(), Slug: b.Repository.Slug, Name: b.Repository.Name}, Name: b.Name,
		Head: b.Head, Deleted: b.Deleted, Stage: BranchStage(strings.ToUpper(string(b.Stage))), Verb: verbs.schema[b.Verb], LinkOrigin: linkOrigins[b.LinkOrigin], VerbOrigin: verbOrigins[b.VerbOrigin],
		LinkedAt: b.LinkedAt.UTC()}
	if b.Status != "" {
		status := branchStatuses[code.BranchStatus(b.Status)]
		out.Status = &status
	}
	return out
}

// issueFail is fail for issues: NOT_FOUND for an issue, a branch or a label that isn't there, CONFLICT for an issue or
// a label that changed, for a label's name that another has, and for a relation that the issues' others rule out.
func issueFail(ctx context.Context, err error, what string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, issues.ErrNotFound):
		return refuse(ctx, notFound, "issue.not_found", "there is no such issue, or you may not see it")
	case errors.Is(err, issues.ErrGranteeNotFound):
		return refuse(ctx, notFound, "grant.not_found", "there is no such principal in the organization, or it holds no role on the issue")
	case errors.Is(err, issues.ErrBranchNotFound):
		return refuse(ctx, notFound, "branch.not_found", "there is no such branch, or you may not see it")
	case errors.Is(err, issues.ErrChanged):
		return refuse(ctx, conflict, "precondition.failed", "the issue changed since you read it: read it again")
	case errors.Is(err, issues.ErrNumberTaken):
		return refuse(ctx, conflict, "issue.number_taken", "another issue of the organization has this number")
	case errors.Is(err, issues.ErrLabelNotFound):
		return refuse(ctx, notFound, "label.not_found", "there is no such label, or you may not see it")
	case errors.Is(err, issues.ErrLabelChanged):
		return refuse(ctx, conflict, "precondition.failed", "the label changed since you read it: read it again")
	case errors.Is(err, issues.ErrLabelTaken):
		return refuse(ctx, conflict, "label.taken", "the organization has a label of that name")
	}
	if rerr, ok := errors.AsType[*issues.RelationError](err); ok {
		return refuse(ctx, conflict, rerr.Code, rerr.Message)
	}
	return fail(ctx, err, "organization", what)
}

// ids are the IDs a list names, or BAD_USER_INPUT for one that isn't an ID.
func ids(ctx context.Context, field string, values []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(values))
	for _, v := range values {
		id, err := uuid.Parse(v)
		if err != nil {
			return nil, refuse(ctx, badUserInput, field+".invalid", "not an ID")
		}
		out = append(out, id)
	}
	return out, nil
}

// issueInput is input as the domain takes it.
func issueInput(ctx context.Context, input IssueInput) (issues.Input, error) {
	in := issues.Input{Title: input.Title}
	if input.Kind != nil {
		in.Kind = issues.Kind(strings.ToLower(string(*input.Kind)))
	}
	if input.EpicNumber != nil {
		in.EpicNumber = *input.EpicNumber
	}
	if input.Description != nil {
		in.Description = *input.Description
	}
	if input.Status != nil {
		in.Status = statusOf(*input.Status)
	}
	if input.Priority != nil {
		in.Priority = priorityOf(*input.Priority)
	}
	if input.Estimate != nil {
		in.Estimate = estimateOf(*input.Estimate)
	}
	for _, id := range []struct {
		field string
		value *string
		into  *uuid.UUID
	}{{"assigneeID", input.AssigneeID, &in.AssigneeID}, {"repositoryID", &input.RepositoryID, &in.RepositoryID}} {
		if id.value == nil {
			continue
		}
		parsedID, err := uuid.Parse(*id.value)
		if err != nil {
			return in, refuse(ctx, badUserInput, id.field+".invalid", "not an ID")
		}
		*id.into = parsedID
	}
	var err error
	in.LabelIDs, err = ids(ctx, "labelIDs", input.LabelIDs)
	return in, err
}

// importedIssue is input as the domain takes it.
func importedIssue(ctx context.Context, input IssueImport) (issues.ImportedIssue, error) {
	created, err := issueInput(ctx, *input.Issue)
	if err != nil {
		return issues.ImportedIssue{}, err
	}
	in := issues.ImportedIssue{Input: created, Number: input.Number, CreatedAt: input.CreatedAt, ClosedAt: input.ClosedAt}
	if input.UpdatedAt != nil {
		in.UpdatedAt = *input.UpdatedAt
	}
	if in.CreatorID, err = uuid.Parse(input.CreatorID); err != nil {
		return in, refuse(ctx, badUserInput, "creatorID.invalid", "not an ID")
	}
	for _, c := range input.Comments {
		var comment issues.ImportedComment
		if comment.ImportedMessage, err = importedMessage(ctx, c.AuthorID, c.CreatedAt, c.Body); err != nil {
			return in, err
		}
		for _, r := range c.Replies {
			reply, err := importedMessage(ctx, r.AuthorID, r.CreatedAt, r.Body)
			if err != nil {
				return in, err
			}
			comment.Replies = append(comment.Replies, reply)
		}
		in.Comments = append(in.Comments, comment)
	}
	return in, nil
}

func importedMessage(ctx context.Context, authorID string, at time.Time, body string) (issues.ImportedMessage, error) {
	id, err := uuid.Parse(authorID)
	if err != nil {
		return issues.ImportedMessage{}, refuse(ctx, badUserInput, "authorID.invalid", "not an ID")
	}
	return issues.ImportedMessage{AuthorID: id, CreatedAt: at, Body: body}, nil
}

// issuePatch is input as the domain takes it: null clears an assignee, a repository or an epic.
func issuePatch(ctx context.Context, input IssuePatch) (issues.Patch, error) {
	p := issues.Patch{Title: input.Title, Description: input.Description}
	if input.Status != nil {
		s := statusOf(*input.Status)
		p.Status = &s
	}
	if input.Priority != nil {
		priority := priorityOf(*input.Priority)
		p.Priority = &priority
	}
	if input.Estimate != nil {
		estimate := estimateOf(*input.Estimate)
		p.Estimate = &estimate
	}
	var err error
	if p.AssigneeID, err = idOrClear(ctx, "assigneeID", input.AssigneeID); err != nil {
		return p, err
	}
	if input.LabelIDs != nil {
		labels, err := ids(ctx, "labelIDs", input.LabelIDs)
		if err != nil {
			return p, err
		}
		p.LabelIDs = &labels
	}
	if number, set := input.EpicNumber.ValueOK(); set {
		if p.EpicNumber, err = epicOrClear(number); err != nil {
			return p, issueFail(ctx, err, "reading the epic")
		}
	}
	p.RepositoryID, err = idOrClear(ctx, "repositoryID", input.RepositoryID)
	return p, err
}

// epicOrClear is the epic's number that a field names, 0 for null.
func epicOrClear(number *int) (*int, error) {
	if number == nil {
		return new(int), nil
	}
	if *number < 1 {
		return nil, issues.ErrInvalidEpic
	}
	return number, nil
}

// idOrClear is the ID an omittable field names, uuid.Nil for null, or nil when it is left out.
func idOrClear(ctx context.Context, field string, value graphql.Omittable[*string]) (*uuid.UUID, error) {
	v, set := value.ValueOK()
	switch {
	case !set:
		return nil, nil
	case v == nil:
		return &uuid.Nil, nil
	}
	id, err := uuid.Parse(*v)
	if err != nil {
		return nil, refuse(ctx, badUserInput, field+".invalid", "not an ID")
	}
	return &id, nil
}

// issueVersion is the version expectedVersion names, from 1, or 0 without one.
func issueVersion(ctx context.Context, expectedVersion *int) (int64, error) {
	if expectedVersion == nil {
		return 0, nil
	}
	if *expectedVersion < 1 {
		return 0, refuse(ctx, badUserInput, "version.invalid", "a version of the issue, from 1")
	}
	return int64(*expectedVersion), nil
}

// issueOrg is the viewer and the organization an issue's operation names.
func issueOrg(ctx context.Context, organizationID string) (issues.Viewer, uuid.UUID, error) {
	v, err := viewer(ctx)
	if err != nil {
		return issues.Viewer{}, uuid.Nil, err
	}
	orgID, err := parseID(ctx, organizationID, "organization")
	if err != nil {
		return issues.Viewer{}, uuid.Nil, err
	}
	return v.User, orgID, nil
}

// labelColors maps the domain's colours to the schema's.
var labelColors = map[issues.Color]LabelColor{issues.ColorGray: LabelColorGray, issues.ColorBlue: LabelColorBlue, issues.ColorGreen: LabelColorGreen,
	issues.ColorYellow: LabelColorYellow, issues.ColorRed: LabelColorRed}

// colorOf is the domain's colour of the schema's.
func colorOf(c LabelColor) issues.Color {
	for domain, schema := range labelColors {
		if schema == c {
			return domain
		}
	}
	return issues.Color(c)
}

// labelOf is l as the API shows it.
func labelOf(l issues.Label) *Label {
	return &Label{ID: l.ID.String(), Name: l.Name, Color: labelColors[l.Color], Description: l.Description, Issues: l.IssueCount,
		CreatedAt: l.CreatedAt.UTC(), UpdatedAt: l.UpdatedAt.UTC(), Version: int(l.Version)}
}

// labelOrg is the viewer, the organization and the label a label's change names, and the version it expects, from 1,
// or 0 for whichever is there.
func labelOrg(ctx context.Context, organizationID, id string, expectedVersion *int) (issues.Viewer, uuid.UUID, uuid.UUID, int64, error) {
	v, orgID, err := issueOrg(ctx, organizationID)
	if err != nil {
		return issues.Viewer{}, uuid.Nil, uuid.Nil, 0, err
	}
	labelID, err := parseID(ctx, id, "label")
	if err != nil {
		return issues.Viewer{}, uuid.Nil, uuid.Nil, 0, err
	}
	if expectedVersion == nil {
		return v, orgID, labelID, 0, nil
	}
	if *expectedVersion < 1 {
		return issues.Viewer{}, uuid.Nil, uuid.Nil, 0, refuse(ctx, badUserInput, "version.invalid", "a version of the label, from 1")
	}
	return v, orgID, labelID, int64(*expectedVersion), nil
}

// issueGrant is a role on an issue as the API shows it.
func issueGrant(g issues.Grant) *IssueGrant {
	return &IssueGrant{PrincipalID: g.Principal.ID.String(), Kind: string(g.Principal.Kind), DisplayName: g.Principal.DisplayName,
		Username: optional(g.Principal.Username), Role: IssueRole(strings.ToUpper(string(g.Role)))}
}
