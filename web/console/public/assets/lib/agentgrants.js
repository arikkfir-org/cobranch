// What the Console makes of an agent's grants, apart from Settings · Agents, which draws them: the roles at the
// organization a viewer may still give the agent, and the paths that give and take a role at the organization or on
// one of its repositories.

// grantableOrgRoles is the organization's roles that the agent doesn't hold there yet and whose every permission the
// viewer holds at the organization.
export const grantableOrgRoles = (roles, grants, viewerPermissions) => {
  const held = new Set(grants.filter((g) => !g.repositorySlug).map((g) => g.roleID));
  return roles.filter((r) => !held.has(r.id) && r.permissions.every((p) => viewerPermissions.includes(p)));
};

// grantPath is where a role goes to give it to the agent: at the organization when repoSlug is empty, else on that
// repository.
export const grantPath = (orgSlug, agentID, repoSlug) => repoSlug
  ? "/orgs/" + orgSlug + "/repos/" + repoSlug + "/access/" + agentID + "/roles"
  : "/orgs/" + orgSlug + "/agents/" + agentID + "/roles";

// revokePath is the path that takes grant g away from the agent, where g was given.
export const revokePath = (orgSlug, agentID, g) => grantPath(orgSlug, agentID, g.repositorySlug) + "/" + g.roleID;
