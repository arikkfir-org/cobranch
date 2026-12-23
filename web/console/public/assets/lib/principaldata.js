// What the Console shows of a person or an agent wherever it names one (lib/principal.js), kept apart from the DOM so
// tests can run it.

// shownPrincipal is principal p as the Console shows it, from whichever shape the API named it in (Principal, Actor,
// Member, Agent): its ID, name and username, its kind (person, agent, or machine for an API key or a job), and for an
// agent its description and the repository whose /cobranch.yaml declares it, from agent, the organization's own record
// of it, when the Console holds one. Without a kind of its own, p is an agent when agent is given, a person otherwise.
export function shownPrincipal(p, agent = null) {
  const kind = p.kind ? ({ user: "person", agent: "agent" }[p.kind] || "machine") : agent ? "agent" : "person";
  return {
    id: p.id || p.userID || p.principalID || null,
    name: p.displayName || p.name || "",
    username: p.username || (agent && agent.username) || null,
    kind,
    description: (agent && agent.description) || null,
    repositorySlug: (agent && agent.repositorySlug) || null,
  };
}

// principalKind is the line of a Principal card that says what a shown principal is: a person, or an agent of the
// organization named orgName, or of the repository whose /cobranch.yaml declares it.
export function principalKind(shown, orgName) {
  if (shown.kind === "person") return "Person";
  if (shown.repositorySlug) return "Agent of repository " + shown.repositorySlug;
  return orgName ? "Agent of " + orgName : "Agent";
}

// principalPath is the Console path, under its root, of a shown principal's page: an agent's in the organization
// whose agent it is (org, when the Console knows it), or else the address of its username, @username, which is a
// person's page and leads to an agent's (docs/cobranch/designs/mentions.mdx); null for a machine, or for one with
// neither.
export function principalPath(shown, org) {
  if (shown.kind === "machine") return null;
  if (shown.kind === "agent" && org && shown.id) return org.slug + "/agents/" + shown.id;
  return shown.username ? "@" + shown.username : null;
}

// mentioned is the principal a mention in rendered text names, as the API writes one (a link of class mention, with
// the username, kind and ID it resolved to, and the name it showed), in the shape the API names a principal in.
export const mentioned = (data, name) => ({ id: data.id || null, username: data.username || null, kind: data.kind === "agent" ? "agent" : "user", displayName: name });

// cardGap is how far a Principal card sits from the principal it is about, and from the window's edges.
export const cardGap = 8;

// cardPlace is where a Principal card of size card ({ width, height }) opens for a principal at anchor (its bounding
// rectangle) in a window of size view: under it, or over it when only that fits, starting at its left edge but kept
// inside the window.
export function cardPlace(anchor, card, view) {
  const below = anchor.bottom + cardGap, above = anchor.top - cardGap - card.height;
  const top = below + card.height <= view.height - cardGap || above < cardGap ? below : above;
  const left = Math.max(cardGap, Math.min(anchor.left, view.width - card.width - cardGap));
  return { top, left };
}
