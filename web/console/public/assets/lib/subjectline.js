import { h } from "./dom.js";

// mark finds the next piece of inline Markdown a subject line renders (Subject line in the design system): a
// backslash's escape, code, bold, strikethrough, italic, or a link. Code comes before the rest, because nothing renders
// inside it. Bold comes before italic, so ** is never read as two italics.
const mark = new RegExp([
  /\\([\\`*_~[\]()])/.source,
  /`([^`]+)`/.source,
  /\*\*(\S(?:[^]*?\S)?)\*\*/.source,
  /__(\S(?:[^]*?\S)?)__/.source,
  /~~(\S(?:[^]*?\S)?)~~/.source,
  /\*(\S(?:[^]*?\S)?)\*/.source,
  /(?<![\p{L}\p{N}_])_(\S(?:[^]*?\S)?)_(?![\p{L}\p{N}_])/.source,
  /\[([^\]]+)\]\([^()\s]*\)/.source,
].join("|"), "u");

// pieces are a subject line's text and marks, in order: each piece of text as a string, and each mark as what make
// makes of its kind (code, strong, del or em) and its own pieces. A link is its text alone: the line links nowhere.
function pieces(text, make) {
  const out = [];
  let rest = text;
  for (let m = mark.exec(rest); m; m = mark.exec(rest)) {
    if (m.index) out.push(rest.slice(0, m.index));
    const [, escaped, code, bold, underscoreBold, struck, italic, underscoreItalic, link] = m;
    if (escaped !== undefined) out.push(escaped);
    else if (code !== undefined) out.push(make("code", [code]));
    else if ((bold ?? underscoreBold) !== undefined) out.push(make("strong", pieces(bold ?? underscoreBold, make)));
    else if (struck !== undefined) out.push(make("del", pieces(struck, make)));
    else if ((italic ?? underscoreItalic) !== undefined) out.push(make("em", pieces(italic ?? underscoreItalic, make)));
    else out.push(...pieces(link, make));
    rest = rest.slice(m.index + m[0].length);
  }
  if (rest) out.push(rest);
  return out;
}

// subjectLine is an issue's subject line as the Console shows it wherever an issue shows: its inline Markdown rendered,
// code, bold, italic and strikethrough, and a link as its text. It builds elements, never HTML, so the line can hold
// nothing but text and those marks. size is the Subject line's Size, "large" or "small"; left out, it is Medium.
export const subjectLine = (text, size) =>
  h("span", { class: size ? "subject-line subject-line-" + size : "subject-line" }, pieces(text, (tag, children) => h(tag, {}, children)));

// plainSubject is a subject line's words without their marks, for a tooltip, a page title or a branch name.
export const plainSubject = (text) => pieces(text, (_, children) => children.join("")).join("");
