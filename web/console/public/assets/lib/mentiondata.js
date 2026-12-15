// What the @ menu (lib/mentionmenu.js) offers as a person types a mention, kept apart from the DOM so tests can run it.

// mentionAt is the mention being typed in value before caret: where its @ is (start) and what follows it, in lower
// case (query), or null when the caret isn't in one. A mention starts a word, as the API finds them
// (docs/cobranch/designs/mentions.md): at the start, or after a character that no username, email or path runs on
// through, and runs on through a username's letters, digits and hyphens.
export function mentionAt(value, caret) {
  const m = /(?:^|[^A-Za-z0-9_@./+=`-])@([A-Za-z0-9-]{0,39})$/.exec(value.slice(0, caret));
  return m ? { start: caret - m[1].length - 1, query: m[1].toLowerCase() } : null;
}

// mentionChoices are the agents and the people of the organization that a mention being typed as query may name:
// those whose username, or a word of whose name, starts with it, each list by name, at most limit of each. Each is
// { id, kind, name, username }; agents comes as the API lists them, people as its members, and one with no username
// can't be mentioned.
export function mentionChoices(agents, people, query, limit = 6) {
  const q = query.toLowerCase();
  const fits = (c) => !!c.username && (c.username.startsWith(q) || c.name.toLowerCase().split(/\s+/).some((word) => word.startsWith(q)));
  const listed = (list) => list.filter(fits).sort((a, b) => a.name.localeCompare(b.name)).slice(0, limit);
  return {
    agents: listed(agents.filter((a) => !a.retiredAt).map((a) => ({ id: a.id, kind: "agent", name: a.name, username: a.username }))),
    people: listed(people.map((m) => ({ id: m.userID, kind: "person", name: m.displayName, username: m.username }))),
  };
}

// withMention is value with the mention being typed, from start to caret and on through the rest of its word, written
// out as @username and a space, and the caret after that space.
export function withMention(value, start, caret, username) {
  const after = value.slice(caret).replace(/^[A-Za-z0-9-]+/, "");
  const written = "@" + username + (after.startsWith(" ") ? "" : " ");
  return { value: value.slice(0, start) + written + after, caret: start + written.length + (after.startsWith(" ") ? 1 : 0) };
}
