package auth

// The permission catalog of the principals design, by the scope a permission is granted at. A role names permissions
// from it alone; the built-in roles come with migration 2, and the tests hold them to this list.
var (
	InstallationPermissions = []string{"installation.manage", "installation.users.manage", "orgs.create"}
	OrganizationPermissions = []string{
		"org.read", "org.manage", "org.members.manage", "org.grants.manage", "org.principals.manage", "org.audit.read",
		"agents.create", "agents.assign", "repos.create", "issues.read", "issues.write", "issues.manage",
	}
	RepositoryPermissions = []string{
		"repo.read", "repo.push", "repo.merge", "repo.bypass", "repo.manage", "repo.mirrors.manage",
		"annotations.write", "annotations.delete_any", "reviews.submit", "messages.post", "messages.moderate", "jobs.run",
		"secrets.manage", "secrets.read", "delivery.run",
		"artifacts.create", "artifacts.list", "artifacts.read", "artifacts.write", "artifacts.manage",
	}
	// SecretPermissions are the repository permissions a grant on one secret may give.
	SecretPermissions = []string{"secrets.manage", "secrets.read"}
	// ArtifactPermissions are the repository permissions held on one artifact: through a grant on it, on its owner, on its
	// repository or at its organization, and through its audiences.
	ArtifactPermissions = []string{"artifacts.list", "artifacts.read", "artifacts.write", "artifacts.manage"}
	// PersonPermissions are the artifact permissions a grant on a person gives on the artifacts they own, and that
	// everyone holds on their own.
	PersonPermissions = []string{"artifacts.list", "artifacts.read"}
)

// Permissions is every permission of the catalog.
func Permissions() []string {
	all := make([]string, 0, len(InstallationPermissions)+len(OrganizationPermissions)+len(RepositoryPermissions))
	all = append(all, InstallationPermissions...)
	all = append(all, OrganizationPermissions...)
	return append(all, RepositoryPermissions...)
}
