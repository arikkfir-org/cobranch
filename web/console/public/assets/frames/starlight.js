// Starlight's components, as an MDX page that the Console renders imports them from @astrojs/starlight/components
// (frames/mdx-worker.js): Starlight's are Astro components, which only Astro builds, so Cobranch's own stand in for
// them, drawn as the Console's components (components.css): a Badge as a Tag, an Aside as a Banner, a Card as a
// Card. A component of Starlight's that isn't here renders only its children.
import { jsx, jsxs } from "../vendor/mdx/react-jsx-runtime.js";

// tones are the Console's tones for Starlight's variants of a Badge and types of an Aside.
const tones = { default: "neutral", note: "info", tip: "success", success: "success", caution: "warning", danger: "danger" };

// asideTitles are the titles Starlight gives an Aside of each type that has none of its own.
const asideTitles = { note: "Note", tip: "Tip", caution: "Caution", danger: "Danger" };

// own is what table holds under name, a variant or a type the page gave, or undefined for a name it doesn't hold,
// such as toString.
const own = (table, name) => (Object.hasOwn(table, name) ? table[name] : undefined);

// glyphs are the icons a Banner of each tone shows, as lib/icons.js draws them; the worker can't import that module.
const glyphs = {
  info: '<circle cx="12" cy="12" r="10"/><path d="M12 16v-4"/><path d="M12 8h.01"/>',
  success: '<circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/>',
  warning: '<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3"/><path d="M12 9v4"/><path d="M12 17h.01"/>',
  danger: '<circle cx="12" cy="12" r="10"/><path d="m15 9-6 6"/><path d="m9 9 6 6"/>',
};

export const Badge = ({ text, variant }) => jsx("span", { className: "tag tone-" + (own(tones, variant) || "neutral"), children: text });

export const Aside = ({ type = "note", title, children }) => {
  const tone = own(tones, type) || "info";
  return jsxs("div", { className: "banner banner-" + tone, role: "note", children: [
    jsx("span", { className: "icon", "aria-hidden": "true", children: jsx("svg", { viewBox: "0 0 24 24", dangerouslySetInnerHTML: { __html: glyphs[tone] } }) }),
    jsxs("div", { className: "banner-text", children: [jsx("span", { className: "banner-title", children: title || own(asideTitles, type) || "Note" }), children] }),
  ] });
};

export const Card = ({ title, children }) => jsxs("section", { className: "card", children: [
  jsx("div", { className: "card-header", children: jsx("h3", { className: "card-title", children: title }) }),
  jsx("div", { className: "card-body", children }),
] });

export const LinkCard = ({ title, href, description }) => jsx("a", { className: "card", href, children: jsxs("div", { className: "card-body", children: [
  jsx("span", { className: "card-title", children: title }),
  description && jsx("span", { className: "card-meta", children: description }),
] }) });

export const CardGrid = ({ children }) => jsx("div", { className: "card-grid", children });
