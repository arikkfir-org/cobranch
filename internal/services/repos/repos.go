// Package repos is the domain of repositories: an organization's Git repositories, their slugs and settings, and the
// grants that reach them. It knows nothing of HTTP, Git's protocol or PostgreSQL: adapters bring those through its
// port, Store, and every permission check goes through sign-in's authorizer
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/git-hosting.mdx, "Repositories").
package repos

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
)

// Visibility is who reaches a repository, as its grants say: the API infers it, and only public is set, by SetVisibility.
type Visibility string

// The visibilities.
const (
	// VisibilityPrivate is a repository only its creator and its organization's Owners reach.
	VisibilityPrivate Visibility = "private"
	// VisibilityInternal is a repository someone else reaches too, through a grant on it or a role at the
	// organization.
	VisibilityInternal Visibility = "internal"
	// VisibilityPublic is a repository everyone reads, while the installation allows public access: Anonymous holds
	// Public reader on it and Visitor at its organization.
	VisibilityPublic Visibility = "public"
)

// ObjectFormatSHA1 is the object format of every repository for now; SHA-256 repositories arrive later, with no
// migration of the data.
const ObjectFormatSHA1 = "sha1"

// Repository is one of an organization's Git repositories: a slug for its URLs, unique in the organization, a name
// and a description. Every repository opens on main, its default branch, which nobody changes.
type Repository struct {
	ID           uuid.UUID
	OrgID        uuid.UUID
	Slug         string
	Name         string
	Description  string
	ObjectFormat string
	// CreatedBy is who created it; uuid.Nil once they are gone.
	CreatedBy  uuid.UUID
	CreatedAt  time.Time
	Visibility Visibility
}

// Input is what makes or changes a repository. An empty Name is the slug.
type Input struct {
	Slug        string
	Name        string
	Description string
}

// Usage is what an organization takes of what its limits cap, each against the limit that applies to it, with what
// each of its repositories the viewer reads takes.
type Usage struct {
	// Repositories counts the organization's repositories, every one of them.
	Repositories limits.Quota
	// GitData is the bytes of the organization's repositories' active packs, every repository's.
	GitData limits.Quota
	// Artifacts is the bytes of every version of the organization's artifacts.
	Artifacts limits.Quota
	// RunArtifacts is the bytes of the archives the organization's runs registered, until they expire.
	RunArtifacts limits.Quota
	// ByRepository lists the repositories the viewer reads, by slug, each with its Git data.
	ByRepository []RepositoryUsage
}

// RepositoryUsage is one repository's share of its organization's Git data.
type RepositoryUsage struct {
	Repository Repository
	// GitData is the bytes of its active packs.
	GitData int64
}

// ListEntry is a repository as its organization's list shows it: the repository and its summary.
type ListEntry struct {
	Repository
	Summary Summary
}

// Summary sums up a repository for its organization's list: its open branches and how many of them are Ready, when
// its last push was recorded, how its main stands, and whether it is working.
type Summary struct {
	// OpenBranches counts its live branches but main and those merged already.
	OpenBranches int
	// ReadyBranches counts those of them that are Ready.
	ReadyBranches int
	// LastPushAt is when its last push was recorded; zero before its first.
	LastPushAt time.Time
	Main       MainStatus
	// Working says whether one of its job runs or deliveries is running now, on any branch.
	Working bool
	// Icon is the name of its icon, one of the Console's that its organization's default model picked from its README
	// on main; "" for the folder.
	Icon string
}

// MainStatus is how a repository's main stands by the annotations on its head.
type MainStatus string

// The ways main stands.
const (
	// MainNone is a head with no annotations, or a repository without main yet.
	MainNone MainStatus = "none"
	// MainRunning is a head with an annotation pending or in progress and none failed.
	MainRunning MainStatus = "running"
	// MainFailing is a head with an annotation failed.
	MainFailing MainStatus = "failing"
	// MainPassing is a head whose every annotation succeeded.
	MainPassing MainStatus = "passing"
)

// Principal is who may hold grants on an organization's repositories: one of its members, or one of its API keys.
type Principal struct {
	ID          uuid.UUID
	Kind        auth.Kind
	DisplayName string
	// Username is its username; empty for a principal that holds none, such as an API key.
	Username string
	// Declared says whether it is a repository's agent, whose permissions its main's /cobranch.yaml declares.
	Declared bool
}

// Access is a principal's grants on a repository: the roles it holds there, and every role that reaches it.
type Access struct {
	Principal Principal
	// Roles are the roles it holds on the repository itself; none for a principal its organization's roles alone reach.
	Roles []orgs.Role
	// Grants are the roles that reach the repository, how and since when: its grants there first, then its roles at
	// the repository's organization that give any repository permission, which reach every repository of it.
	Grants []Grant
}

// Through is how a principal holds a role on a repository.
type Through string

// The ways a role reaches a repository.
const (
	// ThroughRepository is a grant on the repository itself.
	ThroughRepository Through = "repository"
	// ThroughOrganization is a role at the repository's organization, which reaches every repository of it.
	ThroughOrganization Through = "organization"
)

// Grant is a role that reaches a repository, with how and since when: the Console's Access tab lists one a row.
type Grant struct {
	Role    orgs.Role
	Through Through
	Since   time.Time
}

// The errors the domain answers; an adapter maps each to its status.
var (
	// ErrNotFound is a repository, or a principal it may grant to, that isn't there, or a repository the viewer may
	// not see.
	ErrNotFound = errors.New("not found")
	// ErrSlugTaken is a slug another repository of the organization has.
	ErrSlugTaken = errors.New("another repository of this organization has this slug")
	// ErrGranted is a role the principal already holds on the repository.
	ErrGranted = errors.New("the principal already holds this role on the repository")
	// ErrOrganizationPrivate is a repository turned public while its organization is private.
	ErrOrganizationPrivate = errors.New("the repository's organization is private: turn it public first")
	// ErrTerraformEnvironments is a repository deleted while environments of its hold Terraform roots, or a delivery
	// may be applying some, whose destroy clones the repository and so can't run once it is gone.
	ErrTerraformEnvironments = errors.New("the repository's environments hold Terraform roots, which can't be torn down once it is deleted: " +
		"let their deliveries end, then tear them down, by deleting their branches or taking their targets out of main's /cobranch.yaml")
)

// Purgeable is a repository being deleted whose rows may go: its organization, when it was deleted, and how many of
// its environments live still, which a teardown that failed, or one that didn't end within PurgeWait, leaves in their
// clusters.
type Purgeable struct {
	ID               uuid.UUID
	OrgID            uuid.UUID
	DeletingAt       time.Time
	LiveEnvironments int64
}

// slugPattern is a letter or digit, then letters, digits, hyphens, dots and underscores.
var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// ReservedSlugs are the Console's pages under an organization, which no repository may take: one per page module of
// its pages/org but index.js, the organization's home. One a line, so two changes that each add a page add a line each.
var ReservedSlugs = []string{
	"activity",
	"agents",
	"api-keys",
	"artifacts",
	"issues",
	"members",
	"new",
	"repos",
	"roles",
	"secrets",
	"settings",
	"tasks",
}

// ValidateSlug reports whether slug may name a repository: 1 to 100 lowercase letters, digits, hyphens, dots and
// underscores, starting with a letter or digit, not ending in .git, and none of the Console's pages.
func ValidateSlug(slug string) error {
	switch {
	case len(slug) > 100 || !slugPattern.MatchString(slug) || strings.HasSuffix(slug, ".git"):
		return &orgs.ValidationError{Field: "slug", Code: "slug.invalid",
			Message: "a slug is 1 to 100 lowercase letters, digits, hyphens, dots and underscores, starting with a letter or digit and not ending in .git"}
	case slices.Contains(ReservedSlugs, slug):
		return &orgs.ValidationError{Field: "slug", Code: "slug.reserved", Message: "this slug is one of the Console's pages"}
	}
	return nil
}

// Validate normalizes in, or refuses it: its slug, a name of 1 to 100 characters (the slug when empty) and a
// description of at most 500.
func Validate(in Input) (Input, error) {
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	if in.Name == "" {
		in.Name = in.Slug
	}
	var descriptionErr error
	if len(in.Description) > 500 {
		descriptionErr = &orgs.ValidationError{Field: "description", Code: "description.invalid", Message: "a description is at most 500 characters"}
	}
	if err := errors.Join(ValidateSlug(in.Slug), orgs.ValidateName(in.Name), descriptionErr); err != nil {
		return in, err
	}
	return in, nil
}

// RepositoryPermissions keeps those of permissions that apply at a repository, as a role's do on a repository it is
// granted at: a custom role of the organization may hold organization permissions too.
func RepositoryPermissions(permissions []string) []string {
	var out []string
	for _, p := range permissions {
		if slices.Contains(auth.RepositoryPermissions, p) {
			out = append(out, p)
		}
	}
	return out
}
