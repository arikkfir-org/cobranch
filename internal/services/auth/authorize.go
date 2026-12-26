package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
)

// Scope is where a grant applies: the installation, an organization, a repository, or one secret, one artifact or one
// issue, for its own permissions only, or a person, for the artifacts they own.
type Scope string

// The scopes.
const (
	ScopeInstallation Scope = "installation"
	ScopeOrganization Scope = "organization"
	ScopeRepository   Scope = "repository"
	ScopeSecret       Scope = "secret"
	ScopeArtifact     Scope = "artifact"
	ScopeUser         Scope = "user"
	ScopeIssue        Scope = "issue"
)

// ErrForbidden is a principal that lacks a permission it needs.
var ErrForbidden = errors.New("forbidden")

// Grants is what the authorizer reads: the permissions a principal's roles hold at a scope, through every grant it
// has there. scopeID is uuid.Nil at the installation. A grant reaches its scope and everything inside it: at a
// repository, Permissions answers the permissions of the grants on it and the repository permissions of the roles at
// its organization; at a secret, the secret permissions of the grants on it, on its repository and at its
// organization; at an artifact, the artifact permissions of those grants, of the grants on its owner and of its
// audiences; at an issue, the issue permissions of the grants on it, on its repository and at its organization.
type Grants interface {
	Permissions(ctx context.Context, principalID uuid.UUID, scope Scope, scopeID uuid.UUID) ([]string, error)
	// Repositories lists the IDs of the organization's repositories where the principal holds permission, through a
	// grant on the repository or a role at the organization.
	Repositories(ctx context.Context, principalID, orgID uuid.UUID, permission string) ([]uuid.UUID, error)
	// Issues lists the IDs of the organization's issues where one of the principals holds permission through a grant on
	// the issue itself, and every one of them holds it there through any grant.
	Issues(ctx context.Context, principalIDs []uuid.UUID, orgID uuid.UUID, permission string) ([]uuid.UUID, error)
	// Public lists the permissions Anonymous's grants give at an organization or a repository, which every principal
	// holds there besides its own: none while the installation forbids public access, and at a repository only those
	// of the grants on it while its organization is public too, since a grant at an organization never reaches its
	// repositories for Anonymous. At an artifact, artifacts.list and artifacts.read while its public audience views it
	// and Public gives repo.read on its repository.
	Public(ctx context.Context, scope Scope, scopeID uuid.UUID) ([]string, error)
	// PublicRepositories lists the IDs of the organization's repositories where Anonymous's grants give permission, as
	// Public answers at each.
	PublicRepositories(ctx context.Context, orgID uuid.UUID, permission string) ([]uuid.UUID, error)
	// PublicArtifacts lists the IDs of the organization's artifacts, those attached to the repository for a repoID,
	// that everyone lists and reads, as Public answers at each.
	PublicArtifacts(ctx context.Context, orgID, repoID uuid.UUID) ([]uuid.UUID, error)
	// OrganizationOf names the organization a repository, a secret, an artifact or an issue is in; ErrNotFound for one
	// that isn't there.
	OrganizationOf(ctx context.Context, scope Scope, scopeID uuid.UUID) (uuid.UUID, error)
}

// Authorizer is the service layer's one authorizer: every check of a permission goes through it, and nothing is
// cached between requests, so a revoked grant fails the very next one
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/principals-and-permissions.mdx).
type Authorizer struct {
	grants Grants
}

// NewAuthorizer returns an Authorizer that reads grants.
func NewAuthorizer(grants Grants) *Authorizer {
	return &Authorizer{grants: grants}
}

// Holds lists the permissions principalID holds at the scope, sorted: those its own grants give it, and those
// Anonymous's give everyone there (public). Of its own, under a personal token of theirs, only those the token lists
// too; under a run's or a delivery's token of theirs, also what the run or the delivery may do there; under a task
// token of theirs, only those the task's assigner holds there too, and none that a task at a commit or a review withholds; under an
// app's token of theirs, only what they let the app do, and only in the organizations they let it act in; under a Git
// credential of theirs, what the credential that made it holds, only on its repository and only what its access lists.
// What is public it holds whatever its credential.
func (a *Authorizer) Holds(ctx context.Context, principalID uuid.UUID, scope Scope, scopeID uuid.UUID) ([]string, error) {
	permissions, err := a.Own(ctx, principalID, scope, scopeID)
	if err != nil {
		return nil, err
	}
	publicPermissions, err := a.public(ctx, scope, scopeID)
	if err != nil {
		return nil, err
	}
	permissions = append(permissions, publicPermissions...)
	slices.Sort(permissions)
	return slices.Compact(permissions), nil
}

// Own lists what principalID's own grants give it at the scope, as its credential lets it use them: what Holds answers
// without what is public, and nothing for Anonymous, whose grants count for everyone, and only through public. It tells
// a visitor, who reads only what anyone may, from a reader of its own. A request that reads as a visitor (AsVisitor)
// holds nothing of its own, whoever makes it, so someone who previews as a visitor holds what a visitor would.
func (a *Authorizer) Own(ctx context.Context, principalID uuid.UUID, scope Scope, scopeID uuid.UUID) ([]string, error) {
	if principalID == AnonymousID || Visiting(ctx) {
		return nil, nil
	}
	if reached, err := a.reaches(ctx, principalID, scope, scopeID); err != nil || !reached {
		return nil, err
	}
	permissions, err := a.grants.Permissions(ctx, principalID, scope, scopeID)
	if err != nil {
		return nil, fmt.Errorf("reading %s's permissions: %w", principalID, err)
	}
	permissions = widened(ctx, principalID, scope, scopeID, narrowed(ctx, principalID, permissions))
	if task, capped := assignedBy(ctx, principalID); capped {
		if permissions, err = a.capped(ctx, task, permissions, scope, scopeID); err != nil {
			return nil, err
		}
	}
	if withheldPermissions := withheld(ctx, principalID); len(withheldPermissions) > 0 {
		permissions = slices.DeleteFunc(slices.Clone(permissions), func(p string) bool { return slices.Contains(withheldPermissions, p) })
	}
	return gitNarrowed(ctx, principalID, scope, scopeID, permissions), nil
}

// public lists what Anonymous's grants give everyone at the scope, clamped: of whatever Anonymous holds, only the
// VisitorPermissions count, so no grant to it, however it was made, lets anyone change anything. Anonymous holds
// grants at organizations and on repositories alone, and an artifact's public audience gives everyone the artifact's
// two visitor permissions. A public issue is public through its repository, where to ask.
func (a *Authorizer) public(ctx context.Context, scope Scope, scopeID uuid.UUID) ([]string, error) {
	if scope != ScopeOrganization && scope != ScopeRepository && scope != ScopeArtifact {
		return nil, nil
	}
	permissions, err := a.grants.Public(ctx, scope, scopeID)
	if err != nil {
		return nil, fmt.Errorf("reading what is public at the %s: %w", scope, err)
	}
	return slices.DeleteFunc(slices.Clone(permissions), func(p string) bool { return !slices.Contains(VisitorPermissions, p) }), nil
}

// runToken is the run's or the delivery's token the request comes with, when it acts as principalID.
func runToken(ctx context.Context, principalID uuid.UUID) (Credential, bool) {
	v, ok := Viewer(ctx)
	if !ok || (v.Credential.Kind != CredentialRunToken && v.Credential.Kind != CredentialDeliveryToken) || v.User.ID != principalID {
		return Credential{}, false
	}
	return v.Credential, true
}

// widened is held and what a run's or a delivery's token of principalID's lets it do at the scope besides: see and read
// the organization, and do what its job declared, or read, on the repository. A job or a target holds no role but Secret
// reader; the rest it may do only while a run of it runs, or a delivery to it renders, there.
func widened(ctx context.Context, principalID uuid.UUID, scope Scope, scopeID uuid.UUID, permissions []string) []string {
	run, ok := runToken(ctx, principalID)
	switch {
	case !ok:
		return permissions
	case scope == ScopeOrganization && scopeID == run.OrgID:
		return append(slices.Clone(permissions), "org.read", "org.view")
	case scope == ScopeRepository && scopeID == run.RepoID:
		return append(slices.Clone(permissions), run.Permissions...)
	}
	return permissions
}

// narrowed is what of held principalID may use under the request's credential: all of it, unless the request comes
// with a personal token of principalID's, which uses only the permissions it lists, and org.view with org.read, since
// whoever reads an organization sees it: a token made before org.view lists org.read alone; or with an app's token of
// principalID's, which uses what its grant lets it (oauthNarrowed).
func narrowed(ctx context.Context, principalID uuid.UUID, permissions []string) []string {
	v, ok := Viewer(ctx)
	if !ok || v.User.ID != principalID {
		return permissions
	}
	switch {
	case v.Credential.Kind == CredentialOAuth:
		return oauthNarrowed(v.Credential.OAuth, permissions)
	case v.Credential.Kind != CredentialPersonalToken:
		return permissions
	}
	listed := v.Credential.Permissions
	if slices.Contains(listed, "org.read") {
		listed = append(slices.Clone(listed), "org.view")
	}
	return slices.DeleteFunc(slices.Clone(permissions), func(p string) bool { return !slices.Contains(listed, p) })
}

// oauthNarrowed is what of held an app may use under grant: OAuthReadPermissions alone when its person let it read, all
// but managing the installation when they let it write too, and all of it when they let it run the installation.
func oauthNarrowed(grant OAuthGrant, permissions []string) []string {
	return slices.DeleteFunc(slices.Clone(permissions), func(p string) bool {
		switch grant.Access {
		case OAuthAdminister:
			return false
		case OAuthWrite:
			return slices.Contains(oauthWithholds, p)
		}
		return !slices.Contains(OAuthReadPermissions, p)
	})
}

// oauthGrant is the grant of the app's token the request comes with, when it acts as principalID.
func oauthGrant(ctx context.Context, principalID uuid.UUID) (OAuthGrant, bool) {
	v, ok := Viewer(ctx)
	if !ok || v.Credential.Kind != CredentialOAuth || v.User.ID != principalID {
		return OAuthGrant{}, false
	}
	return v.Credential.OAuth, true
}

// ActsIn reports whether the request may act as principalID in organization orgID: always, but under an app's token of
// principalID's whose person let it act in other organizations alone, and never under a Git credential of theirs,
// which does nothing but Git on its repository. The Authorizer asks it of every permission, and services ask it where
// a person acts on an organization with no permission, such as answering its invitation.
func ActsIn(ctx context.Context, principalID, orgID uuid.UUID) bool {
	if _, ok := gitGrant(ctx, principalID); ok {
		return false
	}
	grant, ok := oauthGrant(ctx, principalID)
	return !ok || grant.Reaches(orgID)
}

// reaches reports whether the request may act as principalID at the scope: always, but under an app's token of
// principalID's whose person picked organizations, only in one of them, and never at the installation, which none of
// them holds.
func (a *Authorizer) reaches(ctx context.Context, principalID uuid.UUID, scope Scope, scopeID uuid.UUID) (bool, error) {
	grant, ok := oauthGrant(ctx, principalID)
	if !ok || grant.OrgIDs == nil {
		return true, nil
	}
	switch scope {
	case ScopeOrganization:
		return grant.Reaches(scopeID), nil
	case ScopeRepository, ScopeSecret, ScopeArtifact, ScopeIssue:
		orgID, err := a.grants.OrganizationOf(ctx, scope, scopeID)
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("finding the organization of the %s: %w", scope, err)
		}
		return grant.Reaches(orgID), nil
	}
	return false, nil
}

// assignedBy reports whether the request comes with a task token of principalID's whose assigner caps what
// principalID holds, and that task's grant, whose AssignerID is uuid.Nil once the assigner is gone, when the token
// holds nothing. A task Cobranch started names the agent itself, whose own grants are the cap.
func assignedBy(ctx context.Context, principalID uuid.UUID) (TaskGrant, bool) {
	v, ok := Viewer(ctx)
	if !ok || v.Credential.Kind != CredentialTaskToken || v.User.ID != principalID || v.Credential.Task.AssignerID == principalID {
		return TaskGrant{}, false
	}
	return v.Credential.Task, true
}

// ErrReview is a change asked with the token of a review that a review doesn't make.
var ErrReview = fmt.Errorf("%w: a review reads, submits its review, comments and replies, and changes nothing else", ErrForbidden)

// RefuseReviews is ErrReview under the token of a review task, and nil under any other credential. The agent of a review
// may hold wide roles for its other tasks, and the review's shell reads its token, so the APIs ask it before every
// change but a review's own: its review, its comments and replies, and its transcript.
func RefuseReviews(ctx context.Context) error {
	if v, ok := Viewer(ctx); ok && v.Credential.Kind == CredentialTaskToken && v.Credential.Task.IsReview {
		return ErrReview
	}
	return nil
}

// reviewWithholds are what a review never may on top of commitWithholds: moderating chats, those of issues included, so
// that among threads it resolves only those it opened.
var reviewWithholds = append(slices.Clone(commitWithholds), "messages.moderate", "issues.manage")

// withheld are the permissions the request's task token withholds from principalID, whatever its agent, its assigner or
// its job may: none for any other credential.
func withheld(ctx context.Context, principalID uuid.UUID) []string {
	switch {
	case !atCommit(ctx, principalID):
		return nil
	case RefuseReviews(ctx) != nil:
		return reviewWithholds
	}
	return commitWithholds
}

// commitWithholds are what a task that works at one commit never may, whatever its agent, its assigner or its job
// may: a review reads the head it reviews, a job's task checks a commit, and one asked in an archived branch's chat
// reads its head; none pushes anything.
var commitWithholds = []string{"repo.push", "repo.merge", "repo.bypass"}

// atCommit reports whether the request comes with a task token of principalID's whose task works at one commit, as every
// review does, or is a job's run's, whoever assigned it: such a task pushes nothing.
func atCommit(ctx context.Context, principalID uuid.UUID) bool {
	v, ok := Viewer(ctx)
	return ok && v.Credential.Kind == CredentialTaskToken && v.User.ID == principalID &&
		(v.Credential.Task.AtCommit || v.Credential.Task.IsReview || v.Credential.Task.Run.RepoID != uuid.Nil)
}

// capped keeps of held what the task's assigner holds at the scope too: nothing once the assigner is gone. A job's
// task is capped by what the job's run may do, as the run's own token is (widened), and pushes nothing (atCommit).
func (a *Authorizer) capped(ctx context.Context, task TaskGrant, permissions []string, scope Scope, scopeID uuid.UUID) ([]string, error) {
	if task.AssignerID == uuid.Nil || ended(task) {
		return nil, nil
	}
	assignerPermissions, err := a.grants.Permissions(ctx, task.AssignerID, scope, scopeID)
	if err != nil {
		return nil, fmt.Errorf("reading the permissions of %s, who assigned the task: %w", task.AssignerID, err)
	}
	if run := task.Run; run.RepoID != uuid.Nil {
		switch {
		case scope == ScopeOrganization && scopeID == task.OrgID:
			assignerPermissions = append(assignerPermissions, "org.read", "org.view")
		case scope == ScopeRepository && scopeID == run.RepoID:
			assignerPermissions = append(assignerPermissions, run.Permissions...)
		}
	}
	return slices.DeleteFunc(slices.Clone(permissions), func(p string) bool { return !slices.Contains(assignerPermissions, p) }), nil
}

// ended reports whether task is a job's run's whose run ended, which leaves it nothing to do.
func ended(task TaskGrant) bool {
	return task.IsJob && task.Run.RepoID == uuid.Nil
}

// Can reports whether principalID holds permission at the scope: nil when it does, ErrForbidden when it doesn't.
func (a *Authorizer) Can(ctx context.Context, principalID uuid.UUID, permission string, scope Scope, scopeID uuid.UUID) error {
	permissions, err := a.Holds(ctx, principalID, scope, scopeID)
	if err != nil {
		return err
	}
	if !slices.Contains(permissions, permission) {
		return fmt.Errorf("%w: %s at the %s", ErrForbidden, permission, scope)
	}
	return nil
}

// Granted reports whether principalID's own grants, or Anonymous's, give it permission at the scope, whatever
// credential the request comes with: what principalID may do when it acts for itself. Holds, which a credential
// narrows, answers what this request may do as principalID.
func (a *Authorizer) Granted(ctx context.Context, principalID uuid.UUID, permission string, scope Scope, scopeID uuid.UUID) (bool, error) {
	permissions, err := a.grants.Permissions(ctx, principalID, scope, scopeID)
	if err != nil {
		return false, fmt.Errorf("reading %s's permissions: %w", principalID, err)
	}
	if slices.Contains(permissions, permission) {
		return true, nil
	}
	publicPermissions, err := a.public(ctx, scope, scopeID)
	return slices.Contains(publicPermissions, permission), err
}

// Repositories lists the IDs of the organization's repositories where principalID holds permission, as Holds would
// answer at each: those where Anonymous's grants give it to everyone, and those principalID's own give it. Of its own,
// every one of them when one of its roles at the organization holds it, and otherwise those its grants on them give
// it; none under a personal token of theirs that doesn't list it, its run's or its delivery's repository under a token
// of one that may, and under a task token of theirs only those where the task's assigner holds it too, and none that
// a task at a commit withholds; under an app's token of theirs, none its grant withholds, and none in an organization
// it doesn't reach; under a Git credential of theirs, none, since it lists nothing.
func (a *Authorizer) Repositories(ctx context.Context, principalID, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	ids, err := a.OwnRepositories(ctx, principalID, orgID, permission)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(VisitorPermissions, permission) {
		return ids, nil
	}
	publicIDs, err := a.grants.PublicRepositories(ctx, orgID, permission)
	if err != nil {
		return nil, fmt.Errorf("listing the public repositories where everyone holds %s: %w", permission, err)
	}
	for _, id := range publicIDs {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// PublicArtifacts lists the IDs of the organization's artifacts, those attached to repoID for a repoID, where everyone
// holds permission, as Holds adds it to anyone's own at each: those whose public audience views them while their
// repository is public, and those open on an issue of a public repository. None for a permission no visitor holds, or that the public audience doesn't give.
func (a *Authorizer) PublicArtifacts(ctx context.Context, orgID, repoID uuid.UUID, permission string) ([]uuid.UUID, error) {
	if !slices.Contains(publicArtifactPermissions, permission) {
		return nil, nil
	}
	ids, err := a.grants.PublicArtifacts(ctx, orgID, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the public artifacts: %w", err)
	}
	return ids, nil
}

// publicArtifactPermissions are the permissions an artifact's public audience, or a public issue it is open on, gives
// everyone: of the VisitorPermissions, those at an artifact.
var publicArtifactPermissions = []string{"artifacts.list", "artifacts.read"}

// Issues lists the IDs of the organization's issues that were shared with principalID one by one, where it holds
// permission: those with a grant on the issue itself, whatever its repository gives beside it. None where Among lists
// none, and under a task token of principalID's only those where the task's assigner holds the permission too, by any
// grant: an agent given one issue works on it for whoever reads its repository, and the reverse.
func (a *Authorizer) Issues(ctx context.Context, principalID, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	if principalID == AnonymousID || Visiting(ctx) || len(narrowed(ctx, principalID, []string{permission})) == 0 ||
		!ActsIn(ctx, principalID, orgID) {
		return nil, nil
	}
	principalIDs := []uuid.UUID{principalID}
	if task, capped := assignedBy(ctx, principalID); capped {
		if task.AssignerID == uuid.Nil || ended(task) {
			return nil, nil
		}
		principalIDs = append(principalIDs, task.AssignerID)
	}
	ids, err := a.grants.Issues(ctx, principalIDs, orgID, permission)
	if err != nil {
		return nil, fmt.Errorf("listing the issues shared with %s where it holds %s: %w", principalID, permission, err)
	}
	return ids, nil
}

// IssueScopes lists the IDs of the scopes in the organization that give principalID permission, one of the issues',
// below the organization: the repositories where it holds it (Repositories), for their issues, and the single issues
// (Issues). Whoever lists issues, or what is about them, for a principal that doesn't hold permission at the
// organization keeps to those in one of these scopes.
func (a *Authorizer) IssueScopes(ctx context.Context, principalID, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	repoIDs, err := a.Repositories(ctx, principalID, orgID, permission)
	if err != nil {
		return nil, err
	}
	issueIDs, err := a.Issues(ctx, principalID, orgID, permission)
	return append(slices.Clone(repoIDs), issueIDs...), err
}

// Outsider reports whether principalID holds nothing of its own in the organization: neither at it (Own) nor, of what
// visitors read, on any of its repositories (OwnRepositories) or on a single issue (Issues), so that all it reads there
// is what everyone may. It is the one rule for who visits an organization, for the transports and the services alike.
func (a *Authorizer) Outsider(ctx context.Context, principalID, orgID uuid.UUID) (bool, error) {
	own, err := a.Own(ctx, principalID, ScopeOrganization, orgID)
	if err != nil || len(own) > 0 {
		return false, err
	}
	for _, permission := range visitorRepositoryPermissions {
		repoIDs, err := a.OwnRepositories(ctx, principalID, orgID, permission)
		if err != nil || len(repoIDs) > 0 {
			return false, err
		}
	}
	issueIDs, err := a.Issues(ctx, principalID, orgID, "issues.read")
	return err == nil && len(issueIDs) == 0, err
}

// visitorRepositoryPermissions are the visitor permissions held on a repository (VisitorPermissions), which the
// reads marked for visitors ask for there: a caller who holds any of them on one of an organization's repositories,
// such as a token that lists issues.read alone, reads that repository's part of the organization's lists as themselves.
var visitorRepositoryPermissions = slices.DeleteFunc(slices.Clone(VisitorPermissions), func(p string) bool {
	return !slices.Contains(RepositoryPermissions, p)
})

// OwnRepositories lists the IDs of the organization's repositories where principalID's own grants give it permission,
// as its credential lets it use them: Repositories without those where Anonymous's grants give it to everyone, and
// none for Anonymous, whose grants count for everyone, nor for a request that reads as a visitor, as Own.
func (a *Authorizer) OwnRepositories(ctx context.Context, principalID, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	if principalID == AnonymousID || Visiting(ctx) || len(narrowed(ctx, principalID, []string{permission})) == 0 ||
		slices.Contains(withheld(ctx, principalID), permission) || !ActsIn(ctx, principalID, orgID) {
		return nil, nil
	}
	ids, err := a.grants.Repositories(ctx, principalID, orgID, permission)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories where %s holds %s: %w", principalID, permission, err)
	}
	if run, ok := runToken(ctx, principalID); ok && run.OrgID == orgID && slices.Contains(run.Permissions, permission) &&
		!slices.Contains(ids, run.RepoID) {
		ids = append(ids, run.RepoID)
	}
	task, capped := assignedBy(ctx, principalID)
	switch {
	case !capped:
		return ids, nil
	case task.AssignerID == uuid.Nil, ended(task):
		return nil, nil
	}
	assignerRepoIDs, err := a.grants.Repositories(ctx, task.AssignerID, orgID, permission)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories where %s, who assigned the task, holds %s: %w", task.AssignerID, permission, err)
	}
	if run := task.Run; run.RepoID != uuid.Nil {
		if task.OrgID == orgID && slices.Contains(run.Permissions, permission) {
			assignerRepoIDs = append(assignerRepoIDs, run.RepoID)
		}
	}
	keptIDs := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if slices.Contains(assignerRepoIDs, id) {
			keptIDs = append(keptIDs, id)
		}
	}
	return keptIDs, nil
}

// Among lists those of the objects of organization orgID that list answers where principalID holds permission, as Holds
// would answer for each: list gives the IDs where a principal's grants give it. None for Anonymous, whose grants give
// no object of that kind to everyone yet, nor for a request that reads as a visitor, as Own, and none under a personal
// token of theirs that doesn't list it, nor under an app's token of theirs whose grant withholds it or doesn't reach the
// organization,
// and under a task token of theirs only those where the task's assigner holds it too, and none under a Git credential
// of theirs. A run's or a delivery's token widens nothing here. The services list objects that are scopes of their
// own, such as artifacts, with it.
func (a *Authorizer) Among(ctx context.Context, principalID, orgID uuid.UUID, permission string, list func(ctx context.Context, principalID uuid.UUID) ([]uuid.UUID, error)) ([]uuid.UUID, error) {
	if principalID == AnonymousID || Visiting(ctx) || len(narrowed(ctx, principalID, []string{permission})) == 0 ||
		!ActsIn(ctx, principalID, orgID) {
		return nil, nil
	}
	ids, err := list(ctx, principalID)
	if err != nil {
		return nil, fmt.Errorf("listing where %s holds %s: %w", principalID, permission, err)
	}
	task, capped := assignedBy(ctx, principalID)
	switch {
	case !capped:
		return ids, nil
	case task.AssignerID == uuid.Nil, ended(task):
		return nil, nil
	}
	assignerIDs, err := list(ctx, task.AssignerID)
	if err != nil {
		return nil, fmt.Errorf("listing where %s, who assigned the task, holds %s: %w", task.AssignerID, permission, err)
	}
	return slices.DeleteFunc(ids, func(id uuid.UUID) bool { return !slices.Contains(assignerIDs, id) }), nil
}

// Renders reports whether the request comes with the token of delivery deliveryID, the one credential that may upload
// its render: nil when it does, ErrForbidden when it doesn't.
func (a *Authorizer) Renders(ctx context.Context, deliveryID uuid.UUID) error {
	v, ok := Viewer(ctx)
	if !ok || v.Credential.Kind != CredentialDeliveryToken || v.Credential.ID != deliveryID {
		return fmt.Errorf("%w: only the delivery's own token uploads its render", ErrForbidden)
	}
	return nil
}

// Covers reports whether held includes every one of permissions: the grant rules, under which nobody grants or
// revokes more than they hold.
func Covers(heldPermissions, permissions []string) bool {
	for _, p := range permissions {
		if !slices.Contains(heldPermissions, p) {
			return false
		}
	}
	return true
}
