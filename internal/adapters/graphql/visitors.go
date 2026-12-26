package graphql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// anyoneReaches are the fields that take no credential and read nothing of an organization's, by their object and name:
// one more must be named here, so that taking none is a choice someone made.
var anyoneReaches = []string{"Query.version", "Query.viewer"}

// visitorDirective is the directive that marks a field visitors read (api/graphql/schema.graphqls).
const visitorDirective = "visitor"

// costlyReads are the fields visitors read that take the most of a server and of what it calls, by their object and
// name, each of which draws on its address's costly reads (server.CostlyReads): diffs, a Markdown file's rendered
// change, blame, a tree's last commits and runs' and deliveries' logs.
var costlyReads = []string{"Repository.branchDiff", "Repository.branchDiffCounts", "Repository.archivedBranchDiff",
	"Repository.archivedBranchDiffCounts", "Repository.commitDiff", "Repository.blame", "Repository.markdownDiff",
	"Repository.treeCommits", "Run.logs", "Subscription.runLog", "Subscription.deliveryLog"}

// reviewMutations are the mutations a review task's token may ask for (auth.RefuseReviews), as the REST API's
// reviewsReach: its review, comments and replies on branches and issues, resolving the threads it opened, and its
// own transcript and spend.
var reviewMutations = []string{"submitReview", "startChatThread", "postChatMessage", "resolveChatThread",
	"startIssueChatThread", "postIssueChatMessage", "resolveIssueChatThread", "appendTranscriptEntry", "recordTaskSpend"}

// rateLimited is the code of the error that refuses a visitor's field past their address's allowances.
const rateLimited = "RATE_LIMITED"

// admit is the field middleware that holds every field that runs a resolver to whom it admits, before the resolver
// runs: a caller with no credential reaches only the fields marked for visitors (@visitor), as a visitor
// (auth.AsVisitor), and those named in anyoneReaches; a signed-in caller who visits where the field reads (visits) reads
// the marked fields as a visitor and finds every other there missing; anyone else reaches every field as themselves,
// and its services answer them. A field's children run in the context its middleware passes on, so that a visitor's
// read stays a visitor's below it. A field that runs no resolver shows what its parent read. An app its person let only
// read is refused every mutation, FORBIDDEN (auth.RefuseReadOnlyApps), and a review every one but its own
// (reviewMutations).
func (r *Resolver) admit(ctx context.Context, next graphql.Resolver) (any, error) {
	fc := graphql.GetFieldContext(ctx)
	if fc == nil || !fc.IsResolver {
		return next(ctx)
	}
	if fc.Object == "Mutation" && auth.RefuseReadOnlyApps(ctx) != nil {
		return nil, refuse(ctx, forbidden, "app.read_only", "the app may only read: its person let it read, not change")
	}
	if fc.Object == "Mutation" && !slices.Contains(reviewMutations, fc.Field.Name) && auth.RefuseReviews(ctx) != nil {
		return nil, refuse(ctx, forbidden, "review.read_only", "a review reads, submits its review, comments and replies, and changes nothing else")
	}
	ctx, err := r.admitted(ctx, fc)
	if err == nil {
		err = drawVisitor(ctx, fc)
	}
	if err != nil {
		return nil, err
	}
	return next(ctx)
}

// drawVisitor takes a visitor's read of the field fc names from their address's allowances: the operation from its
// requests once (decisions.drawn), and a costly read (costlyReads) from its costly reads too; past them, it refuses the
// field RATE_LIMITED, with when to ask again. A preview, and anyone else's read, draws nothing.
func drawVisitor(ctx context.Context, fc *graphql.FieldContext) error {
	if _, previewing := auth.PreviewOf(ctx); !auth.Visiting(ctx) || previewing {
		return nil
	}
	decided, _ := ctx.Value(visitsKey{}).(*decisions)
	err := decided.drawn(ctx)
	if err == nil && slices.Contains(costlyReads, fc.Object+"."+fc.Field.Name) {
		err = server.Draw(ctx, server.CostlyReads)
	}
	var limited *server.RateLimitedError
	if errors.As(err, &limited) {
		return &gqlerror.Error{Path: graphql.GetPath(ctx), Message: limited.Error(),
			Extensions: map[string]any{"code": rateLimited, "reason": "rate.limited", "retryAfterSeconds": limited.RetryAfterSeconds()}}
	}
	return err //nolint:wrapcheck // server.Draw refuses with RateLimitedError alone
}

// admitted returns the context the field fc names runs in, which admits whom admit says, or the error that refuses it;
// a request that asks for a preview (asksPreview) is admitted as the preview's.
func (r *Resolver) admitted(ctx context.Context, fc *graphql.FieldContext) (context.Context, error) {
	if p, ok := ctx.Value(previewKey{}).(*previewRequest); ok {
		return p.admitted(ctx, fc)
	}
	marked := fc.Field.Definition != nil && fc.Field.Definition.Directives.ForName(visitorDirective) != nil
	v, signedIn := auth.Viewer(ctx)
	switch {
	case slices.Contains(anyoneReaches, fc.Object+"."+fc.Field.Name):
		return ctx, nil
	case !signedIn && marked:
		return auth.AsVisitor(ctx), nil
	case !signedIn:
		return nil, signInFirst(ctx)
	case auth.Visiting(ctx) && marked:
		return ctx, nil
	}
	at := scopeOf(fc)
	visitor := auth.Visiting(ctx)
	if !visitor {
		var err error
		if visitor, err = r.visits(ctx, v.User, at); err != nil {
			return nil, fail(ctx, err, at.kind, "finding whether the viewer visits the "+at.kind)
		}
	}
	switch {
	case !visitor:
		return ctx, nil
	case marked:
		return auth.AsVisitor(ctx), nil
	}
	return nil, refuse(ctx, notFound, at.kind+".not_found", "there is no such "+at.kind+", or you may not see it")
}

// scope is where a field reads: an organization or a repository, by what the API showed of it, by the slug
// Query.organization names, or by the ID a query's or a subscription's own argument names; kind says which, and is
// empty for a field that reads nothing of an organization's.
type scope struct {
	kind string
	org  *Organization
	repo *Repository
	slug string
	id   string
}

// scopeOf is where the field fc names reads: the organization or the repository nearest above it, the organization
// Query.organization names, or the repository or organization a query or a subscription names by its repositoryID or
// organizationID, such as the chat updates a subscription follows. A mutation's service answers whom it names by ID.
func scopeOf(fc *graphql.FieldContext) scope {
	for parent := fc.Parent; parent != nil; parent = parent.Parent {
		switch result := parent.Result.(type) {
		case *Organization:
			return scope{kind: "organization", org: result}
		case **Organization:
			return scope{kind: "organization", org: *result}
		case *Repository:
			return scope{kind: "repository", repo: result}
		case **Repository:
			return scope{kind: "repository", repo: *result}
		}
	}
	if fc.Object == "Query" && fc.Field.Name == "organization" {
		slug, _ := fc.Args["slug"].(string)
		return scope{kind: "organization", slug: slug}
	}
	if fc.Object != "Query" && fc.Object != "Subscription" {
		return scope{}
	}
	if id, ok := fc.Args["repositoryID"].(string); ok {
		return scope{kind: "repository", id: id}
	}
	if id, ok := fc.Args["organizationID"].(string); ok {
		return scope{kind: "organization", id: id}
	}
	return scope{}
}

// visits reports whether v visits at (orgs.Service.Visits, repos.Service.Visits), once an operation: every field of a
// list asks the same of its repository. Where nothing of an organization's is read there are no visitors.
func (r *Resolver) visits(ctx context.Context, v auth.User, at scope) (bool, error) {
	var key string
	var decide func() (bool, error)
	switch {
	case at.repo != nil:
		key, decide = "repository "+at.repo.ID, func() (bool, error) { return r.repositoryVisits(ctx, v, at.repo) }
	case at.org != nil:
		key, decide = "organization "+at.org.ID, func() (bool, error) { return r.organizationVisits(ctx, v, at.org) }
	case at.slug != "":
		key, decide = "organization slug "+at.slug, func() (bool, error) { return r.organizationVisitor(ctx, v, at.slug) }
	case at.id != "":
		key, decide = at.kind+" "+at.id, func() (bool, error) { return r.visitorByID(ctx, v, at) }
	default:
		return false, nil
	}
	decided, _ := ctx.Value(visitsKey{}).(*decisions)
	return decided.of(key, decide)
}

// organizationVisits reports whether v visits org, as the API showed it.
func (r *Resolver) organizationVisits(ctx context.Context, v auth.User, org *Organization) (bool, error) {
	orgID, err := uuid.Parse(org.ID)
	if err != nil {
		return false, fmt.Errorf("reading organization %s's ID: %w", org.Slug, err)
	}
	visibility := orgs.VisibilityPrivate
	if org.Visibility == OrganizationVisibilityPublic {
		visibility = orgs.VisibilityPublic
	}
	visitor, err := r.Orgs.Visits(ctx, v, orgs.Organization{ID: orgID, Slug: org.Slug, Visibility: visibility})
	if err != nil {
		return false, fmt.Errorf("finding whether %s visits organization %s: %w", v.ID, org.Slug, err)
	}
	return visitor, nil
}

// organizationVisitor reports whether v visits the organization slug names.
func (r *Resolver) organizationVisitor(ctx context.Context, v auth.User, slug string) (bool, error) {
	visitor, err := r.Orgs.Visitor(ctx, v, slug)
	if err != nil {
		return false, fmt.Errorf("finding whether %s visits organization %s: %w", v.ID, slug, err)
	}
	return visitor, nil
}

// visitorByID reports whether v visits the repository or organization at names by ID. An ID that is no UUID names
// nothing, which has no visitors: its resolver refuses it.
func (r *Resolver) visitorByID(ctx context.Context, v auth.User, at scope) (bool, error) {
	id, err := uuid.Parse(at.id)
	if err != nil {
		return false, nil //nolint:nilerr // an ID that is no UUID names nothing, which its resolver refuses
	}
	visitor := r.Orgs.VisitorByID
	if at.kind == "repository" {
		visitor = r.Repos.VisitorByID
	}
	visits, err := visitor(ctx, v, id)
	if err != nil {
		return false, fmt.Errorf("finding whether %s visits %s %s: %w", v.ID, at.kind, id, err)
	}
	return visits, nil
}

// repositoryVisits reports whether v visits repo, as the API showed it.
func (r *Resolver) repositoryVisits(ctx context.Context, v auth.User, repo *Repository) (bool, error) {
	repoID, err := uuid.Parse(repo.ID)
	if err != nil {
		return false, fmt.Errorf("reading repository %s's ID: %w", repo.Slug, err)
	}
	orgID, err := uuid.Parse(repo.OrganizationID)
	if err != nil {
		return false, fmt.Errorf("reading repository %s's organization ID: %w", repo.Slug, err)
	}
	visitor, err := r.Repos.Visits(ctx, v, repos.Repository{ID: repoID, OrgID: orgID, Slug: repo.Slug, Visibility: repos.Visibility(lower(repo.Visibility))})
	if err != nil {
		return false, fmt.Errorf("finding whether %s visits repository %s: %w", v.ID, repo.Slug, err)
	}
	return visitor, nil
}

// visitsKey is the context key of an operation's decisions.
type visitsKey struct{}

// decisions are an operation's answers of whether its viewer visits, by where, and, once a visitor's field drew the
// operation from their address's requests, what that answered.
type decisions struct {
	mu      sync.Mutex
	byAt    map[string]bool
	drew    bool
	drawErr error
}

// withDecisions runs an operation with decisions of its own, which its fields share.
func withDecisions(ctx context.Context, next graphql.OperationHandler) graphql.ResponseHandler {
	return next(context.WithValue(ctx, visitsKey{}, &decisions{byAt: map[string]bool{}}))
}

// drawn takes the operation from the requests of the address the request ctx belongs to came from (server.Draw) the
// first time, and answers what that did every time after: an operation is one request, however many fields a visitor
// reads with it. Without decisions, it draws every time.
func (d *decisions) drawn(ctx context.Context) error {
	if d == nil {
		return server.Draw(ctx, server.Requests) //nolint:wrapcheck // the gate answers the refusal as it is
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.drew {
		d.drew, d.drawErr = true, server.Draw(ctx, server.Requests)
	}
	return d.drawErr
}

// of answers the decision key names, deciding it with decide the first time; without decisions, every time.
func (d *decisions) of(key string, decide func() (bool, error)) (bool, error) {
	if d == nil {
		return decide()
	}
	d.mu.Lock()
	decided, ok := d.byAt[key]
	d.mu.Unlock()
	if ok {
		return decided, nil
	}
	decided, err := decide()
	if err != nil {
		return false, err
	}
	d.mu.Lock()
	d.byAt[key] = decided
	d.mu.Unlock()
	return decided, nil
}
