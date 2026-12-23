// What the @ menu (lib/mentionmenu.js) offers as a person types a mention, kept apart from the DOM so tests can run it.

import { codeSpans } from "./codespans.js";

// mentionAt is the mention being typed in value before caret: where its @ is (start) and what follows it, in lower
// case (query), or null when the caret isn't in one. A mention starts a word, as the API finds them
// (docs/cobranch/designs/mentions.mdx): at the start, or after a character that no username, email or path runs on
// through, and runs on through a username's letters, digits and hyphens; and, as the API skips code, never in code.
export function mentionAt(value, caret) {
  if (inCode(value, caret)) return null;
  const m = /(?:^|[^A-Za-z0-9_@./+=`-])@([A-Za-z0-9-]{0,39})$/.exec(value.slice(0, caret));
  return m ? { start: caret - m[1].length - 1, query: m[1].toLowerCase() } : null;
}

// inCode says whether caret is in code: inside a span of inline or fenced code, or after a run of backticks that
// nothing before it closes yet, as when the code is still being typed. Inline code ends with its paragraph, so an
// unclosed run counts only in the caret's paragraph, but a fence's (three or more) in any.
function inCode(value, caret) {
  if (codeSpans(value).some(([start, end]) => start < caret && caret < end)) return true;
  const before = value.slice(0, caret);
  const closedEnd = codeSpans(before).reduce((end, span) => Math.max(end, span[1]), 0);
  const blank = [...before.matchAll(/\n[ \t]*\n/g)].at(-1);
  const paragraphStart = blank ? blank.index + blank[0].length : 0;
  return [...before.matchAll(/`+/g)].some((run) => run.index >= closedEnd && before[run.index - 1] !== "\\" &&
    (run[0].length >= 3 || run.index >= paragraphStart));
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
