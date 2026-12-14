// What the Console makes of usernames, the one name from one namespace for people and agents that names a principal
// installation-wide (design: usernames): a name shaped to fit one, what is wrong with a name typed as one, and what a
// username field says once the REST API answered whether anyone holds it. lib/usernames.js draws the field.

// usernameMaxLength is the most characters a username holds, as the REST API allows.
export const usernameMaxLength = 39;
// reservedUsernames are the words the REST API gives nobody as a username.
const reservedUsernames = ["admin", "administrator", "anonymous", "cobranch", "everyone", "ghost", "installation", "me", "nobody", "root",
  "support", "system"];
// usernamePattern is a username's shape: lower-case letters and digits, joined by single hyphens.
const usernamePattern = /^[a-z0-9]+(-[a-z0-9]+)*$/;

// suggestedUsername shapes text, such as an agent's display name, into a username as the REST API does when it is left
// out: lower case, each run of anything else a hyphen, no hyphen at either end, cut to usernameMaxLength; empty when
// nothing of it fits.
export function suggestedUsername(text) {
  const name = (text || "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "");
  return name.length > usernameMaxLength ? name.slice(0, usernameMaxLength).replace(/-+$/, "") : name;
}

// usernameShape says what is wrong with typed as a username, before anyone asks whether it is taken: "" when it has a
// username's shape, or what the field's help says instead.
export function usernameShape(typed) {
  const name = typed.trim().toLowerCase();
  if (!name) return "Pick a username.";
  if (name.length > usernameMaxLength || !usernamePattern.test(name)) return "Letters, digits and single dashes, up to 39, starting and ending with a letter or digit.";
  if (reservedUsernames.includes(name)) return name + " is reserved. Pick another.";
  return "";
}

// usernameRules is what a username field says before anything is typed into it.
export const usernameRules = "Lowercase letters, digits and dashes.";

// usernameVerdict is what a username field says of the name typed into it once the REST API answered whether anyone
// holds it (check: { username, taken }), for a principal whose own username is own, of which the field says ownHelp:
// whether the name may be taken, and the help that says so.
export function usernameVerdict(check, own, ownHelp) {
  if (check.username === own) return { ok: true, help: ownHelp || own + " is the current username." };
  if (check.taken) return { ok: false, help: check.username + " is taken. Pick another." };
  return { ok: true, help: check.username + " is free. " + usernameRules };
}
