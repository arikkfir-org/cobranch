// The renderer frame's script (lib/diagrams.js): Mermaid, drawing one diagram for each message the Console posts and
// answering its SVG or why it can't be drawn. It runs with no origin and reaches no network, and takes nothing from
// the Console but those messages: a diagram's source, the look to draw it in and the width of its document.

import mermaid from "../vendor/mermaid/mermaid.esm.min.mjs";

// secure are the settings a diagram's own directives can't change: Mermaid's, and the look, which is the Console's.
const secure = ["secure", "securityLevel", "startOnLoad", "maxTextSize", "suppressErrorRendering", "maxEdges",
  "theme", "themeVariables", "themeCSS", "fontFamily", "darkMode", "htmlLabels"];

addEventListener("message", async (e) => {
  if (e.source !== parent || !e.data || typeof e.data.source !== "string") return;
  const { id, source, look, width } = e.data;
  try {
    // Strict: a diagram's click actions and HTML are off. Labels are SVG text, so a drawing embeds no HTML.
    mermaid.initialize({ startOnLoad: false, securityLevel: "strict", secure, suppressErrorRendering: true, maxTextSize: 50000, maxEdges: 500,
      theme: "base", darkMode: look.dark, fontFamily: look.fontFamily, themeVariables: look.variables, themeCSS: look.css,
      htmlLabels: false, flowchart: { htmlLabels: false } });
    document.body.style.width = width + "px";
    const { svg } = await mermaid.render(id, source);
    parent.postMessage({ id, svg }, "*");
  } catch (err) {
    parent.postMessage({ id, error: String((err && err.message) || err) }, "*");
  } finally {
    // What a failed drawing left behind would be measured with the next one.
    document.body.replaceChildren();
  }
});
parent.postMessage({ ready: true }, "*");
