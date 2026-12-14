// Tests of lib/usernamedata.js, which says what the Console makes of usernames: a name shaped to fit one as the REST
// API shapes it, what is wrong with a name typed as one, and what a username field says once the REST API answered
// whether anyone holds it. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

const { suggestedUsername, usernameShape, usernameVerdict } = await import("../public/assets/lib/usernamedata.js");

test("suggestedUsername shapes a name as the REST API does", () => {
  const cases = [
    { name: "words", text: "Release notes writer", want: "release-notes-writer" },
    { name: "runs of other characters", text: "  Q&A -- bot!! ", want: "q-a-bot" },
    { name: "digits", text: "Builder 2", want: "builder-2" },
    { name: "nothing that fits", text: "שלום", want: "" },
    { name: "empty", text: "", want: "" },
    { name: "too long, cut without a trailing hyphen", text: "a".repeat(38) + " bc", want: "a".repeat(38) },
  ];
  for (const c of cases) assert.equal(suggestedUsername(c.text), c.want, c.name);
});

test("usernameShape says what is wrong with a name before anyone is asked", () => {
  const cases = [
    { name: "fine", typed: "arik-k", want: "" },
    { name: "capitals compare in lower case", typed: "Arik", want: "" },
    { name: "spaces around", typed: "  arik ", want: "" },
    { name: "empty", typed: "  ", want: "Pick a username." },
    { name: "a double hyphen", typed: "arik--k", want: "Letters, digits and single dashes, up to 39, starting and ending with a letter or digit." },
    { name: "a leading hyphen", typed: "-arik", want: "Letters, digits and single dashes, up to 39, starting and ending with a letter or digit." },
    { name: "an underscore", typed: "arik_k", want: "Letters, digits and single dashes, up to 39, starting and ending with a letter or digit." },
    { name: "too long", typed: "a".repeat(40), want: "Letters, digits and single dashes, up to 39, starting and ending with a letter or digit." },
    { name: "the longest", typed: "a".repeat(39), want: "" },
    { name: "reserved", typed: "Admin", want: "admin is reserved. Pick another." },
  ];
  for (const c of cases) assert.equal(usernameShape(c.typed), c.want, c.name);
});

test("usernameVerdict says whether a name may be taken once the REST API answered", () => {
  const cases = [
    { name: "free", check: { username: "arik-k", taken: false }, own: "arik", want: { ok: true, help: "arik-k is free. Lowercase letters, digits and dashes." } },
    { name: "taken", check: { username: "dana", taken: true }, own: "arik", want: { ok: false, help: "dana is taken. Pick another." } },
    { name: "the principal's own", check: { username: "arik", taken: true }, own: "arik", ownHelp: "arik is yours.", want: { ok: true, help: "arik is yours." } },
    { name: "its own, said plainly", check: { username: "arik", taken: true }, own: "arik", want: { ok: true, help: "arik is the current username." } },
    { name: "a new agent's, which has none", check: { username: "builder", taken: true }, own: null, want: { ok: false, help: "builder is taken. Pick another." } },
  ];
  for (const c of cases) assert.deepEqual(usernameVerdict(c.check, c.own, c.ownHelp), c.want, c.name);
});
