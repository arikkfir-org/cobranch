import { spanClass } from "./ansi.js";
import { h } from "./dom.js";

// logText is the text of a log's line (Log/Line) as its ANSI codes style it: each run of it in a span of its style's
// class, or as it is when it has no style. The run page's logs and a delivery's draw their lines with it.
export const logText = (runs) => h("span", { class: "log-text" }, runs.map(({ text, style }) => {
  const className = spanClass(style);
  return className ? h("span", { class: className }, text) : text;
}));
