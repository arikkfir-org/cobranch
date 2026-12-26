package auth

import "slices"

// The permission catalog of the principals design, by the scope a permission is granted at. A role names permissions
// from it alone; the built-in roles come with migration 2, and the tests hold them to this list.
var (
	InstallationPermissions = []string{"installation.manage", "installation.users.manage", "orgs.create"}
	OrganizationPermissions = []string{
		"org.view", "org.read", "org.manage", "org.members.manage", "org.grants.manage", "org.principals.manage", "org.audit.read",
		"agents.create", "agents.assign", "repos.create", "issues.read", "issues.write", "issues.manage", "issues.import",
	}
	RepositoryPermissions = []string{
		"repo.read", "repo.push", "repo.merge", "repo.bypass", "repo.manage", "repo.mirrors.manage",
		"annotations.write", "annotations.delete_any", "reviews.submit", "messages.post", "messages.moderate", "jobs.run",
		"secrets.manage", "secrets.read", "delivery.run", "webhooks.manage",
		"artifacts.create", "artifacts.list", "artifacts.read", "artifacts.write", "artifacts.manage",
		"issues.read", "issues.write", "issues.manage",
	}
	// SecretPermissions are the repository permissions a grant on one secret may give.
	SecretPermissions = []string{"secrets.manage", "secrets.read"}
	// ArtifactPermissions are the repository permissions held on one artifact: through a grant on it, on its owner, on its
	// repository or at its organization, and through its audiences.
	ArtifactPermissions = []string{"artifacts.list", "artifacts.read", "artifacts.write", "artifacts.manage"}
	// IssuePermissions are the permissions held on one issue: through a grant on it, on its repository or at its
	// organization. A grant on it gives issues.read, or issues.write too.
	IssuePermissions = []string{"issues.read", "issues.write", "issues.manage"}
	// PersonPermissions are the artifact permissions a grant on a person gives on the artifacts they own, and that
	// everyone holds on their own.
	PersonPermissions = []string{"artifacts.list", "artifacts.read"}
	// VisitorPermissions are the permissions anyone holds through Anonymous's grants, whatever Anonymous is granted:
	// reading alone (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/public-access.mdx, "The
	// clamp").
	VisitorPermissions = []string{"org.view", "repo.read", "issues.read", "artifacts.list", "artifacts.read"}
)

// Permissions is every permission of the catalog, each once: issues.read, issues.write and issues.manage are
// organization permissions and repository ones.
func Permissions() []string {
	all := make([]string, 0, len(InstallationPermissions)+len(OrganizationPermissions)+len(RepositoryPermissions))
	all = append(all, InstallationPermissions...)
	all = append(all, OrganizationPermissions...)
	for _, p := range RepositoryPermissions {
		if !slices.Contains(all, p) {
			all = append(all, p)
		}
	}
	return all
}
