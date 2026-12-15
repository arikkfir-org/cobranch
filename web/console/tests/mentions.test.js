import { test } from "node:test";
import assert from "node:assert/strict";

import { mentionAt, mentionChoices, withMention } from "../public/assets/lib/mentiondata.js";

test("mentionAt finds the mention being typed before the caret, where the API would find one", () => {
  const cases = [
    { name: "an @ alone", value: "@", want: { start: 0, query: "" } },
    { name: "a username begun", value: "Thanks @Ro", want: { start: 7, query: "ro" } },
    { name: "after an opening parenthesis", value: "(@dana", want: { start: 1, query: "dana" } },
    { name: "after a new line", value: "Hi\n@dan", want: { start: 3, query: "dan" } },
    { name: "a hyphenated username", value: "@kf-bot", want: { start: 0, query: "kf-bot" } },
    { name: "an email address", value: "mail dana@example", want: null },
    { name: "a path", value: "see ./@scope", want: null },
    { name: "inside inline code", value: "run `@x", want: null },
    { name: "inside inline code being typed", value: "run `some @da", want: null },
    { name: "after inline code closed", value: "run `x` then @da", want: { start: 13, query: "da" } },
    { name: "after an escaped backtick", value: "a \\` then @da", want: { start: 10, query: "da" } },
    { name: "after a backtick an earlier paragraph left open", value: "it`s\n\n@da", want: { start: 6, query: "da" } },
    { name: "inside a fenced block", value: "```\ncode\n\n@da", want: null },
    { name: "after a fenced block", value: "```\ncode\n```\n@da", want: { start: 13, query: "da" } },
    { name: "a mention already ended", value: "@dana thanks", want: null },
    { name: "a double @", value: "@@dana", want: null },
    { name: "nothing typed", value: "", want: null },
  ];
  for (const c of cases) assert.deepEqual(mentionAt(c.value, c.value.length), c.want, c.name);
  assert.deepEqual(mentionAt("@da and more", 3), { start: 0, query: "da" }, "the caret inside a word");
  assert.equal(mentionAt("run `@da` now", 8), null, "the caret inside closed inline code");
});

test("mentionChoices narrows the organization's agents and people by username or a word of the name", () => {
  const agents = [
    { id: "a1", name: "Reviewer", username: "reviewer" },
    { id: "a2", name: "Researcher", username: "researcher" },
    { id: "a3", name: "Builder", username: "builder" },
    { id: "a4", name: "Retired", username: "retired", retiredAt: "2026-12-01T00:00:00Z" },
  ];
  const people = [
    { userID: "u1", displayName: "Ron Amir", username: "ron" },
    { userID: "u2", displayName: "Dana Levi", username: "dana" },
    { userID: "u3", displayName: "Rina Cohen", username: null },
  ];
  const ids = (found) => ({ agents: found.agents.map((c) => c.id), people: found.people.map((c) => c.id) });
  const cases = [
    { name: "everyone, by name, but the retired and the unnamed", query: "", want: { agents: ["a3", "a2", "a1"], people: ["u2", "u1"] } },
    { name: "by username", query: "re", want: { agents: ["a2", "a1"], people: [] } },
    { name: "by a word of the name", query: "levi", want: { agents: [], people: ["u2"] } },
    { name: "any case", query: "RON", want: { agents: [], people: ["u1"] } },
    { name: "nobody", query: "zed", want: { agents: [], people: [] } },
  ];
  for (const c of cases) assert.deepEqual(ids(mentionChoices(agents, people, c.query)), c.want, c.name);
  assert.deepEqual(mentionChoices(agents, people, "", 1).agents.map((c) => c.id), ["a3"], "at most limit of each");
  assert.deepEqual(mentionChoices(agents, people, "ron").people[0], { id: "u1", kind: "person", name: "Ron Amir", username: "ron" }, "a choice's shape");
});

test("withMention writes the mention out as @username and a space, caret after it", () => {
  const cases = [
    { name: "at the end", value: "Thanks @r", start: 7, caret: 9, want: { value: "Thanks @ron ", caret: 12 } },
    { name: "before a space", value: "@r and more", start: 0, caret: 2, want: { value: "@ron and more", caret: 5 } },
    { name: "the rest of the word replaced", value: "@rxyz, hi", start: 0, caret: 2, want: { value: "@ron , hi", caret: 5 } },
  ];
  for (const c of cases) assert.deepEqual(withMention(c.value, c.start, c.caret, "ron"), c.want, c.name);
});
