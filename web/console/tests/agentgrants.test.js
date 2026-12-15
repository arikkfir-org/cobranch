// Tests of lib/agentgrants.js, which says what the Console makes of an agent's grants: the roles at the organization a
// viewer may still give it, and the paths that give and take a role at the organization or on a repository. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

import { grantableOrgRoles, grantPath, revokePath } from "../public/assets/lib/agentgrants.js";

const guest = { id: "r-guest", name: "Guest", permissions: ["org.view", "org.read"] };
const member = { id: "r-member", name: "Member", permissions: ["org.view", "org.read", "repo.write"] };
const owner = { id: "r-owner", name: "Owner", permissions: ["org.view", "org.read", "repo.write", "org.grants.manage"] };
const roles = [guest, member, owner];

test("grantableOrgRoles offers the roles the agent lacks at the organization and the viewer covers", () => {
  const cases = [
    { name: "nothing held, owner viewer", grants: [], viewer: owner.permissions, want: ["Guest", "Member", "Owner"] },
    { name: "Member held", grants: [{ roleID: member.id }], viewer: owner.permissions, want: ["Guest", "Owner"] },
    { name: "a repository's Member isn't held at the organization", grants: [{ roleID: member.id, repositorySlug: "website" }], viewer: owner.permissions,
      want: ["Guest", "Member", "Owner"] },
    { name: "viewer lacks repo.write", grants: [], viewer: ["org.view", "org.read", "org.grants.manage"], want: ["Guest"] },
    { name: "everything covered is held", grants: [{ roleID: guest.id }, { roleID: member.id }], viewer: member.permissions, want: [] },
  ];
  for (const c of cases) {
    assert.deepEqual(grantableOrgRoles(roles, c.grants, c.viewer).map((r) => r.name), c.want, c.name);
  }
});

test("grantPath and revokePath name the organization's agent roles or a repository's access", () => {
  const cases = [
    { name: "at the organization", repo: "", grant: "/orgs/acme/agents/a-1/roles", revoke: "/orgs/acme/agents/a-1/roles/r-member" },
    { name: "on a repository", repo: "website", grant: "/orgs/acme/repos/website/access/a-1/roles", revoke: "/orgs/acme/repos/website/access/a-1/roles/r-member" },
  ];
  for (const c of cases) {
    assert.equal(grantPath("acme", "a-1", c.repo), c.grant, c.name);
    assert.equal(revokePath("acme", "a-1", { roleID: "r-member", repositorySlug: c.repo || undefined }), c.revoke, c.name);
  }
});
