// The MDX renderer frame's script (lib/mdx.js). It starts the worker that renders a page (frames/mdx-worker.js) and
// passes messages between the worker and the Console. The page's code runs in the worker, on a thread of its own, so a
// page that never stops holds up nothing but the worker, and the Console stops it with this frame. A worker's script
// must come from its frame's origin, and this frame has none, so the worker starts from a script of the frame's own
// making that imports the worker's module. That script is a classic one: a browser starts no module worker from a
// frame with no origin.
const script = new URL("mdx-worker.js", import.meta.url).href;
const start = "import(" + JSON.stringify(script) + ").catch((err) => postMessage({ failed: String(err && err.message || err) }));";
const worker = new Worker(URL.createObjectURL(new Blob([start], { type: "text/javascript" })));

worker.addEventListener("message", (e) => parent.postMessage(e.data, "*"));
worker.addEventListener("error", (e) => {
  e.preventDefault();
  parent.postMessage({ failed: e.message || "the renderer couldn't be loaded" }, "*");
});
addEventListener("message", (e) => {
  if (e.source === parent) worker.postMessage(e.data);
});
