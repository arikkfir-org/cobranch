// The drafts of a review on a branch's diff (Figma "Draft comment"): a comment on a line, or a reply to a thread, that
// waits in the browser tab to be sent with the viewer's review (lib/reviews.js reviewDrafting).

import { markCode } from "./codemarks.js";
import { h } from "./dom.js";
import { plural } from "./format.js";
import { mentionMenu } from "./mentionmenu.js";

// reviewDrafts holds the comments and replies a reviewer drafted on a branch's changes, by repository, branch and
// head, until they submit their review, so that a review arrives whole: a head that moved on starts afresh. The tab's
// session keeps them too, so that loading the page again keeps them.
const reviewDrafts = new Map();

// draftsOf is the drafting on the changes of the repository's branch at head: the comments, each an anchor and a body,
// the replies, each a thread's ID and a body, and changed, which keeps them as they are now and calls shown, which the
// review form sets to show how many it sends.
export function draftsOf(path, branch, head) {
  const key = "cobranch.review-drafts\n" + [path, branch, head].join("\n");
  if (!reviewDrafts.has(key)) {
    let comments = [], replies = [];
    try {
      const stored = JSON.parse(sessionStorage.getItem(key) || "[]");
      // A tab of an older Console kept the comments alone.
      if (Array.isArray(stored)) comments = stored;
      else if (stored && Array.isArray(stored.comments) && Array.isArray(stored.replies)) ({ comments, replies } = stored);
    } catch {
      // a tab without storage, or drafts it can't read, starts afresh
    }
    reviewDrafts.set(key, { branch, comments, replies, shown: () => {}, changed() {
      try {
        if (this.comments.length || this.replies.length) sessionStorage.setItem(key, JSON.stringify({ comments: this.comments, replies: this.replies }));
        else sessionStorage.removeItem(key);
      } catch {
        // Without the tab's storage, the drafts last until the page is loaded again.
      }
      this.shown();
    } });
  }
  return reviewDrafts.get(key);
}

// draftedNote says what a review sends of what drafting holds: "With 2 comments and 1 reply on the changes.", or
// nothing.
export function draftedNote(drafting) {
  const n = drafting.replies.length;
  const parts = [drafting.comments.length ? plural(drafting.comments.length, "comment") : "", n ? (n === 1 ? "1 reply" : n + " replies") : ""].filter(Boolean);
  return parts.length ? "With " + parts.join(" and ") + " on the changes." : "";
}

// draftForm writes a draft: its text, starting at body, then Cancel, which calls cancel, and the button label names,
// which hands done what was written.
export function draftForm(body, placeholder, label, done, cancel) {
  const text = h("textarea", { class: "textarea", required: true, maxlength: 20000, placeholder, "aria-label": "Draft" });
  const submit = (e) => {
    e.preventDefault();
    if (text.value.trim()) done(text.value);
  };
  const form = h("form", { class: "draft-form", onsubmit: submit }, markCode(mentionMenu(text)),
    h("div", { class: "draft-form-actions" }, h("button", { class: "btn btn-sm", type: "button", onclick: cancel }, "Cancel"),
      h("button", { class: "btn btn-sm btn-primary", type: "submit" }, label)));
  text.value = body; // once its code is marked, which draws what it is set to
  return form;
}

// draftCard is draft d of the drafts in list, as it waits for the review: Edit writes it again in place, and Remove
// takes it out of list and calls removed with the card; changed hears of either.
export function draftCard(list, d, changed, removed) {
  const card = h("div", {});
  const shown = () => card.replaceChildren(h("div", { class: "draft-comment" },
    h("div", { class: "draft-comment-header" }, h("span", { class: "tag tone-info" }, "Draft"), h("span", { class: "muted" }, "Sent with your review"),
      h("span", { class: "spacer" }), h("button", { class: "btn btn-sm btn-ghost", type: "button", onclick: edit }, "Edit"),
      h("button", { class: "btn btn-sm btn-ghost", type: "button", onclick: remove }, "Remove")),
    h("p", { class: "draft-comment-text" }, d.body)));
  const edit = () => {
    const form = draftForm(d.body, "", "Save", (body) => { d.body = body; shown(); changed(); }, shown);
    card.replaceChildren(form);
    form.querySelector("textarea").focus();
  };
  const remove = () => {
    list.splice(list.indexOf(d), 1);
    removed(card);
    changed();
  };
  shown();
  return card;
}
