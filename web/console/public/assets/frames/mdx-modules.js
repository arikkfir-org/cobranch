// How the MDX renderer's worker loads the modules of a page (frames/mdx-worker.js): what kind of module each file is,
// which file an import names, and how the worker rewrites a module so that its imports name the modules it made.
// Nothing here runs a page or reaches anything, so the Console (lib/mdx.js) and the tests use it too.

// resolve is the repository path that ref, a link or an import of the file at path, names: from the repository's
// root when it starts with a slash, else from the file's directory. It is null when ref climbs above the root.
export function resolve(path, ref) {
  const parts = ref.startsWith("/") ? [] : path.split("/").slice(0, -1);
  for (const part of ref.split("/")) {
    if (part === "" || part === ".") continue;
    if (part !== "..") parts.push(part);
    else if (parts.length) parts.pop();
    else return null;
  }
  return parts.join("/");
}

// kinds are the kinds of the files a page may import, by their extensions. Any other file, such as a component that
// another framework compiles (.astro, .vue, .tsx), is "other", and the worker stands in for it.
const kinds = new Map(Object.entries({ js: "script", mjs: "script", mdx: "mdx", md: "markdown", css: "style", json: "json",
  png: "image", jpg: "image", jpeg: "image", gif: "image", webp: "image", avif: "image", svg: "image" }));

// kindOf is the kind of the file at path: "script", "mdx", "markdown", "style", "json", "image" or "other".
export function kindOf(path) {
  const name = path.slice(path.lastIndexOf("/") + 1).toLowerCase(), dot = name.lastIndexOf(".");
  return (dot > 0 && kinds.get(name.slice(dot + 1))) || "other";
}

// specifierPath is the path an import's specifier names, without the query and the fragment that a bundler may add
// to it (./style.css?inline).
export const specifierPath = (specifier) => specifier.replace(/[?#].*$/, "");

// isFileSpecifier tells whether an import names a file of the repository rather than a package: by a relative path or
// one from the root.
export const isFileSpecifier = (specifier) => /^\.{0,2}\//.test(specifier);

// importsOf lists the imports of program, a module's syntax tree as acorn reads it: each import, each re-export that
// names a module, and each import() of a string. Each has the specifier, the place of its string in the module's
// source (quotes included), and the names it takes from the module, "default" for a default import. A namespace
// import and export * list no names, since they take them all.
export function importsOf(program) {
  const imports = [];
  walk(program, (node) => {
    const source = node.type === "ImportExpression" ? node.source : node.source && /^(Import|Export(Named|All))Declaration$/.test(node.type) ? node.source : null;
    if (!source || source.type !== "Literal" || typeof source.value !== "string") return;
    const names = (node.specifiers || []).flatMap((s) => {
      if (s.type === "ImportDefaultSpecifier") return ["default"];
      const name = s.type === "ImportSpecifier" ? s.imported : s.type === "ExportSpecifier" ? s.local : null;
      return name ? [name.name ?? name.value] : [];
    });
    imports.push({ specifier: source.value, start: source.start, end: source.end, names });
  });
  return imports.sort((a, b) => a.start - b.start);
}

// walk visits node and every node beneath it, in the order of their fields.
function walk(node, visit) {
  visit(node);
  for (const value of Object.values(node)) {
    for (const child of Array.isArray(value) ? value : [value]) {
      if (child && typeof child.type === "string") walk(child, visit);
    }
  }
}

// withImports is code with each of imports, as importsOf lists them, naming instead the module at the URL urls holds
// at its index.
export function withImports(code, imports, urls) {
  let out = "", at = 0;
  imports.forEach((im, i) => {
    out += code.slice(at, im.start) + JSON.stringify(urls[i]);
    at = im.end;
  });
  return out + code.slice(at);
}

// waitLoop is the loop that path's module would close if it waited for file's: [path, file, …, path], through waits,
// the files each file's module waits for while it is being made. It is null when there is none. A loop of modules
// that wait for each other would never end, so the worker stops the page with it instead.
export function waitLoop(waits, path, file) {
  const seen = new Set();
  const walk = (at) => {
    if (at === path) return [at];
    if (seen.has(at)) return null;
    seen.add(at);
    for (const next of waits.get(at) ?? []) {
      const rest = walk(next);
      if (rest) return [at, ...rest];
    }
    return null;
  };
  const loop = walk(file);
  return loop && [path, ...loop];
}

// standIn is the source of a module that stands in for one the worker can't load, such as a package or a component
// that another framework compiles: each of names, the names one import takes from it, is a component that renders
// only its children, so their text still shows. With starlight, Cobranch's own Starlight components (its url and
// names), the names it has come from there.
export function standIn(names, starlight = null) {
  const own = starlight ? names.filter((name) => starlight.names.includes(name)) : [];
  const rest = [...new Set([...names.filter((name) => !own.includes(name)), "default"])];
  return (own.length ? "export { " + own.join(", ") + " } from " + JSON.stringify(starlight.url) + ";\n" : "") +
    "const standIn = (props) => props.children ?? null;\n" +
    "export { " + rest.map((name) => "standIn as " + JSON.stringify(name)).join(", ") + " };\n";
}

// frontmatterTitle is the title a page's YAML front matter gives it, or "": the top-level title, plain, quoted, or
// a block of the indented lines after it, folded into one line, as a heading holds it.
export function frontmatterTitle(yaml) {
  const line = /^title:[ \t]*(.*)$/m.exec(yaml || "");
  if (!line) return "";
  const value = line[1].trim();
  if (/^[>|][-+1-9]*(\s+#.*)?$/.test(value)) {
    const after = yaml.slice(line.index + line[0].length + 1).split("\n");
    const end = after.findIndex((l) => l.trim() !== "" && !/^[ \t]/.test(l));
    return (end < 0 ? after : after.slice(0, end)).map((l) => l.trim()).filter(Boolean).join(" ");
  }
  if (value.startsWith('"')) {
    try {
      return JSON.parse(value.slice(0, value.lastIndexOf('"') + 1));
    } catch {
      return value.slice(1, value.lastIndexOf('"'));
    }
  }
  if (value.startsWith("'")) return value.slice(1, value.lastIndexOf("'")).replaceAll("''", "'");
  return value.replace(/\s+#.*$/, "");
}

// lengthReason is why a page that renders to more than htmlLength characters of HTML and stylesheets can't be shown.
export const lengthReason = (htmlLength) => "it renders to more than " + (htmlLength >> 20) + " MiB";

// reasonOf is why a page can't be shown, from err as MDX, acorn or the page's own code threw it: the first line of its
// message, after the file it is about when it isn't the page itself (err.path) and the line MDX or acorn names. The
// places the message names itself, such as (7:17-7:24), go: the line says where. An error that names its place only
// in its message, such as MDX's for a tag that is never closed, is at the line of the first.
export function reasonOf(err) {
  const first = String((err && (err.reason || err.message)) || err).split("\n")[0];
  const message = first.replace(/\s*\(\d+:\d+(-\d+:\d+)?\)/g, "").replace(/[.:]+$/, "");
  const named = /\((\d+):\d+(-\d+:\d+)?\)/.exec(first);
  const line = (err && (err.place?.start?.line ?? err.place?.line ?? err.loc?.line ?? err.line)) || (named && Number(named[1]));
  const where = [err && err.path, line ? "line " + line : null].filter(Boolean).join(", ");
  return where ? where + ": " + message : message;
}
