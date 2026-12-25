// Cobranch's own diagrams, Flow and Sequence, as an issue's description draws them (frames/mdx-worker.js), the same
// as a design page does (docs/cobranch/designs/components/index.js): from their data, with a copy of the design pages'
// diagrams.js and its stylesheet, components.css, in designs/. The Console's image is built from web/console alone,
// and an MDX page reads no file through a link, so the Console keeps copies, and a test keeps them the same as the
// design pages' (tests/designcopies.test.js).
import { jsx, jsxs } from "../vendor/mdx/react-jsx-runtime.js";
import { flow, seq } from "./designs/diagrams.js";

// text is value with its `code` drawn as code, as a design page's caption draws it.
const text = (value) => (value == null ? value : String(value).split("`").map((part, i) => (i % 2 ? jsx("code", { children: part }, i) : part)));

// diagram is the figure a design page draws for draw, flow or seq, from spec, the diagram's data, under its title and
// over its note. Data it can't draw stops the description, with why.
const diagram = (name, draw, { id, title, children, ...spec }) => {
  let svg;
  try {
    svg = draw(spec);
  } catch (err) {
    throw new Error(name + " can't be drawn from its data: " + ((err && err.message) || err));
  }
  return jsxs("figure", { id, className: "dg-fig not-content", children: [
    jsx("figcaption", { children: text(title) }),
    jsx("div", { className: "dg-scroll", dangerouslySetInnerHTML: { __html: svg } }),
    children && jsx("div", { className: "dg-note", children }),
  ] });
};

export const Flow = (props) => diagram("Flow", flow, props);
export const Sequence = (props) => diagram("Sequence", seq, props);
