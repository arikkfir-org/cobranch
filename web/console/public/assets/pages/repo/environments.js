import { api } from "../../lib/api.js";
import { branchSubject } from "../../lib/chat.js";
import { h } from "../../lib/dom.js";
import { deliveryPage as deliveryOf } from "../../lib/delivery.js";
import { emptyCentred, environmentCard, environmentsCard, targetsCard } from "../../lib/environments.js";
import { icon } from "../../lib/icons.js";
import { readTagged } from "../../lib/live.js";
import { candidateFor } from "../../lib/mergequeue.js";

export const nav = { label: "Delivery", order: 30 };
export const accepts = (rest) => rest.length <= 2;
export const heading = () => true;
// crumbs name the Delivery tab, an environment under it, or one of its deliveries by its number.
export const crumbs = ({ root, rest }) => (rest.length === 2 ? [{ label: "Delivery #" + rest[1] }]
  : [{ label: "Delivery", href: root + "/environments" }, ...(rest.length ? [{ label: "Environment" }] : [])]);
// subject is an environment's branch's conversation, on the environment's page and on its deliveries'. A merge queue
// candidate's environment shows the queued branch's conversation.
export const subject = ({ org, repo, path, at, rest, can }) => rest.length ? api("GET", path + "/environments/" + encodeURIComponent(rest[0]))
  .then((e) => {
    // A visitor's candidate names no queued branch, so its environment shows no conversation.
    const candidate = candidateFor(e.candidate, e.branch);
    const branch = candidate ? candidate.branch : e.branch;
    return branch ? branchSubject(org, repo, path, at, branch, can) : null;
  }) : null;
export default (ctx) => ctx.rest.length === 2 ? deliveryOf(ctx) : ctx.rest.length ? environmentPage(ctx, ctx.rest[0]) : deliveryPage(ctx);

// deliveryPage is the repository's Delivery tab: its environments and the targets main's /cobranch.yaml declares, or
// how to declare them when it declares none. It follows both with follow(path, tag).
async function deliveryPage({ path, at, follow, orgCan }) {
  const [envs, targets] = await Promise.all(["environments", "targets"].map(async (list) => {
    const { data, tag } = await readTagged(path + "/" + list);
    follow(path + "/" + list, tag);
    return data[list];
  }));
  const none = emptyCentred("globe", "No delivery targets", "Declare targets under delivery in /cobranch.yaml on main: each names the branches or tags it delivers, " +
    "a cluster and a namespace. Every live branch a target matches then gets an environment, and a target of tags one with its first tag.");
  if (!targets.length) return envs.length ? [environmentsCard(at, envs), none] : [none];
  // Environments in the order main declares their targets, as the Targets card lists them; an environment whose target
  // main no longer declares, until it is torn down, last.
  const order = new Map(targets.map((t, i) => [t.name, i]));
  const rank = (e) => (order.has(e.target.displayName) ? order.get(e.target.displayName) : targets.length);
  envs.sort((a, b) => rank(a) - rank(b));
  return [environmentsCard(at, envs), targetsCard(at, targets, !orgCan("org.read"))];
}

// environmentPage is an environment's page: its card, the full width, under a button back to Delivery. It follows the
// environment, which says once it is torn down.
async function environmentPage(ctx, id) {
  const back = h("a", { class: "btn btn-ghost", href: ctx.root + "/environments", "data-nav": "" }, icon("arrow-left"), "Delivery");
  const at = ctx.path + "/environments/" + encodeURIComponent(id);
  let e;
  try {
    const answer = await readTagged(at);
    e = answer.data;
    ctx.follow(at, answer.tag);
  } catch (err) {
    if (err.status !== 404 && err.status !== 400) throw err;
    return [h("div", { class: "environment-page" }, back, emptyCentred("globe", "No such environment", "This repository has no such environment, or it was torn down."))];
  }
  return [h("div", { class: "environment-page" }, back, await environmentCard(ctx, e, { page: true, live: await branchLives(ctx.path, e) }))];
}

// branchLives reports whether environment e's branch, in the repository at path, still is, which says why a teardown
// deletes it. An environment of tags has none to ask about.
export async function branchLives(path, e) {
  if (!e.branch) return true;
  return api("GET", path + "/branches/" + encodeURIComponent(e.branch)).then(() => true, (err) => {
    if (err.status === 404) return false;
    throw err;
  });
}
