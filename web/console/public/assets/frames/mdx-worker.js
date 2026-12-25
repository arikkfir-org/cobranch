// The MDX renderer's worker (lib/mdx.js). It compiles an MDX page, loads the modules the page imports, renders the
// page to HTML with React and answers that HTML, the page's stylesheets and its title. It runs in the renderer
// frame, with no origin and no network. The Console reads each file the page imports, from the page's repository at
// the page's commit, and posts it here. Each module the page imports becomes a module of the worker's own making (a
// blob: URL), whose imports name the modules they need: React's from the Console's files, Starlight's components
// from Cobranch's own (frames/starlight.js), and any other package's a stand-in that renders only its children. It
// also draws an issue's MDX description, which runs no code: it parses the description and draws its syntax tree with
// Cobranch's components (frames/mdx-description.js).
import { compile, createProcessor, parse, rehypeSlug, remarkFrontmatter, remarkGfm, toHast, toJsxRuntime } from "../vendor/mdx/mdx.js";
import { createElement } from "../vendor/mdx/react.js";
import { renderToStaticMarkup } from "../vendor/mdx/react-dom-server.js";
import { Fragment, jsx, jsxs } from "../vendor/mdx/react-jsx-runtime.js";
import { Flow, Sequence } from "./designs.js";
import { components, evaluater, shown } from "./mdx-description.js";
import { frontmatterTitle, importsOf, isFileSpecifier, kindOf, lengthReason, reasonOf, resolve, specifierPath, standIn, waitLoop, withImports } from "./mdx-modules.js";
import * as starlightComponents from "./starlight.js";

const vendor = (name) => new URL("../vendor/mdx/" + name, import.meta.url).href;

// packages are the modules a page's modules may import by name, one copy of React for them all.
const packages = { react: vendor("react.js"), "react/jsx-runtime": vendor("react-jsx-runtime.js") };

// starlight is where Cobranch's own Starlight components are, and the names they have.
const starlight = { specifier: "@astrojs/starlight/components", url: new URL("starlight.js", import.meta.url).href, names: Object.keys(starlightComponents) };

// frontmatter keeps the YAML front matter of a page, which remark-frontmatter reads, on the compiled file's data.
const frontmatter = () => (tree, file) => {
  const yaml = tree.children.find((node) => node.type === "yaml");
  if (yaml) file.data.frontmatter = yaml.value;
};

// compiled compiles text, an MDX page or, with format "md", a Markdown file, into a module whose default export is
// its content, as a component.
const compiled = (text, format = "mdx") => compile(text, { format, outputFormat: "program",
  remarkPlugins: [remarkFrontmatter, frontmatter, remarkGfm], rehypePlugins: [rehypeSlug] });

const blobOf = (code) => URL.createObjectURL(new Blob([code], { type: "text/javascript" }));

// reads are the Console's answers this worker waits for, by their read's ID.
const reads = new Map();
let lastReadID = 0;

// read asks the Console for the file at path, of the page's repository at the page's commit: its text, or, with as
// "url", the address of its bytes, which an image takes. A file that can't be read throws why, about the file.
function read(path, as = "text") {
  return new Promise((resolve, reject) => {
    const readID = ++lastReadID;
    reads.set(readID, (answer) => (typeof answer.error === "string" ? reject(located(new Error(answer.error), path)) : resolve(answer)));
    postMessage({ read: path, as, readID });
  });
}

// located marks err as being about the file at path, which its reason names (mdx-modules.js reasonOf).
const located = (err, path) => {
  if (err && typeof err === "object" && !err.path) err.path = path;
  return err;
};

// loader loads the modules of one page. Each file of the repository loads once, and its module's imports name the
// modules the loader made. styles are the stylesheets the modules import, in the order they import them. waits are
// the files each file's module waits for while it is being made, which tell imports that go round through files
// that load at once, such as two that the page imports and that import each other. Stylesheets longer than
// htmlLength together stop the page as soon as they are read.
function loader(htmlLength) {
  const made = new Map(), styles = [], waits = new Map();
  let styleLength = 0;

  // module is the URL of the module that code, the file at path, makes, once the modules it imports are made. chain
  // is the files that import it, through each other, which an import that goes round would close.
  async function module(path, code, chain) {
    let program;
    try {
      program = parse(code, { ecmaVersion: "latest", sourceType: "module" });
    } catch (err) {
      throw located(err, path);
    }
    const imports = importsOf(program);
    const urls = await Promise.all(imports.map((im) => target(im, path, chain)));
    return blobOf(withImports(code, imports, urls));
  }

  // target is the URL of the module that im, an import of the file at path, names.
  function target({ specifier, names }, path, chain) {
    if (Object.hasOwn(packages, specifier)) return packages[specifier];
    if (specifier === starlight.specifier) return blobOf(standIn(names, starlight));
    if (!isFileSpecifier(specifier)) return blobOf(standIn(names));
    const file = resolve(path, specifierPath(specifier));
    if (file === null) throw located(new Error("it imports " + specifier + ", which is outside its repository"), path);
    if (chain.includes(file)) throw new Error("its imports go round: " + [...chain, file].join(" → "));
    if (kindOf(file) === "other") return blobOf(standIn(names));
    const loop = waitLoop(waits, path, file);
    if (loop) throw new Error("its imports go round: " + loop.join(" → "));
    if (!waits.has(path)) waits.set(path, new Set());
    waits.get(path).add(file);
    if (!made.has(file)) made.set(file, load(file, [...chain, file]).finally(() => waits.delete(file)));
    return made.get(file);
  }

  // load is the URL of the module that the file at path makes, by its kind.
  async function load(path, chain) {
    const kind = kindOf(path), slot = kind === "style" ? styles.push("") - 1 : -1;
    if (kind === "image") return blobOf("export default " + JSON.stringify((await read(path, "url")).url) + ";");
    const { text } = await read(path);
    if (kind === "style") {
      styles[slot] = text;
      styleLength += text.length;
      if (styleLength > htmlLength) throw new Error(lengthReason(htmlLength));
      return blobOf("");
    }
    try {
      if (kind === "json") return blobOf("export default " + JSON.stringify(JSON.parse(text)) + ";");
      if (kind === "script") return await module(path, text, chain);
      return await module(path, String(await compiled(text, kind === "mdx" ? "mdx" : "md")), chain);
    } catch (err) {
      throw located(err, path);
    }
  }

  return { module, styles };
}

// render renders source, the MDX page at path, and answers its HTML, stylesheets and title, or why it can't be
// shown. A page longer than htmlLength isn't sent: the Console would refuse it, but only once its thread had copied it.
async function render({ id, source, path, htmlLength }) {
  try {
    const page = await compiled(source);
    const { module, styles } = loader(htmlLength);
    const { default: Content } = await import(await module(path, String(page), [path]));
    const html = renderToStaticMarkup(createElement(Content));
    const css = styles.join("\n");
    if (html.length + css.length > htmlLength) postMessage({ id, error: lengthReason(htmlLength) });
    else postMessage({ id, html, css, title: frontmatterTitle(page.data.frontmatter) });
  } catch (err) {
    postMessage({ id, error: reasonOf(err) });
  }
}

// descriptionParser parses a description as MDX pages are parsed, with GitHub's Markdown, and goes no further.
const descriptionParser = createProcessor({ remarkPlugins: [remarkGfm] });

// descriptionComponents are the components a description may use, by name.
const descriptionComponents = Object.fromEntries(components.map((name) => [name, { ...starlightComponents, Flow, Sequence }[name]]));

// renderDescription draws description, an issue's MDX description, and answers its HTML, or why it can't be shown. Its
// syntax tree is drawn as it may show (mdx-description.js shown), as HTML with ids on headings, as an MDX page's is.
// Its components' properties are read as data, and nothing in it is evaluated.
function renderDescription({ id, description, htmlLength }) {
  try {
    const tree = toHast(shown(descriptionParser.parse(description), description), { passThrough: ["mdxJsxFlowElement", "mdxJsxTextElement"] });
    rehypeSlug()(tree);
    const html = renderToStaticMarkup(toJsxRuntime(tree, { Fragment, jsx, jsxs, createEvaluater: () => evaluater(descriptionComponents) }));
    if (html.length > htmlLength) postMessage({ id, error: lengthReason(htmlLength) });
    else postMessage({ id, html, css: "", title: "" });
  } catch (err) {
    postMessage({ id, error: reasonOf(err) });
  }
}

addEventListener("message", (e) => {
  const message = e.data;
  if (!message || typeof message !== "object") return;
  if (reads.has(message.readID)) {
    reads.get(message.readID)(message);
    reads.delete(message.readID);
  } else if (typeof message.description === "string") renderDescription(message);
  else if (typeof message.source === "string" && typeof message.path === "string") render(message);
});
postMessage({ ready: true });
