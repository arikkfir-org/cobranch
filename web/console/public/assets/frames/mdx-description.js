// How the MDX renderer's worker reads an issue's MDX description (frames/mdx-worker.js), which may use Cobranch's
// components and runs no code (docs/cobranch/designs/issue-management.mdx). The worker only parses the description,
// and draws its syntax tree as it is here: an import of components is accepted and ignored, other module code and
// each expression in braces show as their text, a tag that names no component shows as its text around its content,
// and a component's properties must be data. Nothing here runs anything, so the tests use it too.

// components are the components a description may use, as the API detects them (internal/services/issues).
export const components = ["Aside", "Badge", "Card", "CardGrid", "Steps", "Tabs", "TabItem", "Flow", "Sequence"];

// dataOf is the value that node, an expression of a description as acorn reads it, holds as data: text, a number, a
// boolean, null, or a list or an object of those, written out. It throws for anything else, such as a name, a call or
// a template with an expression in it, since that would be code.
export function dataOf(node) {
  switch (node && node.type) {
    case "Literal":
      if (node.regex === undefined && node.bigint === undefined) return node.value;
      break;
    case "TemplateLiteral":
      if (node.expressions.length === 0) return node.quasis[0].value.cooked;
      break;
    case "UnaryExpression":
      if ((node.operator === "-" || node.operator === "+") && node.argument.type === "Literal" && typeof node.argument.value === "number") {
        return node.operator === "-" ? -node.argument.value : node.argument.value;
      }
      break;
    case "ArrayExpression":
      return node.elements.map(dataOf);
    case "ObjectExpression":
      return objectOf(node);
  }
  throw new Error("it isn't data");
}

// objectOf is the object that node, an object expression, holds. Each key is set as the object's own, so that a key
// such as __proto__ is one more property and changes nothing else.
function objectOf(node) {
  const out = {};
  for (const p of node.properties) {
    if (p.type !== "Property" || p.kind !== "init" || p.computed || p.method) throw new Error("it isn't data");
    const key = p.key.type === "Identifier" ? p.key.name : p.key.type === "Literal" ? String(p.key.value) : null;
    if (key === null) throw new Error("it isn't data");
    Object.defineProperty(out, key, { value: dataOf(p.value), enumerable: true, writable: true, configurable: true });
  }
  return out;
}

// lineError is an error about line of a description, which the worker's reason names (mdx-modules.js reasonOf).
const lineError = (message, line) => Object.assign(new Error(message), { line });

// checkProperties throws unless every property of node, a component's element, is data.
function checkProperties(node) {
  for (const attribute of node.attributes) {
    const line = (attribute.position || node.position).start.line;
    if (attribute.type === "mdxJsxExpressionAttribute") throw lineError(node.name + "'s properties must each have a name", line);
    if (!attribute.value || typeof attribute.value !== "object") continue;
    const statement = attribute.value.data && attribute.value.data.estree && attribute.value.data.estree.body[0];
    try {
      dataOf(statement && statement.type === "ExpressionStatement" ? statement.expression : null);
    } catch {
      throw lineError(node.name + "'s " + attribute.name + " must be text, a number, a list or an object", line);
    }
  }
}

// importsComponents tells whether node, module code of a description, only imports components by their names.
function importsComponents(node) {
  const program = node.data && node.data.estree;
  return Boolean(program) && program.body.every((statement) => statement.type === "ImportDeclaration" && statement.specifiers.length > 0 &&
    statement.specifiers.every((s) => s.type !== "ImportNamespaceSpecifier" && components.includes(s.local.name)));
}

const paragraph = (value) => ({ type: "paragraph", children: [{ type: "text", value }] });

const isJSX = (node) => node.type === "mdxJsxFlowElement" || node.type === "mdxJsxTextElement";

// unravel makes each paragraph of parent that holds only components' tags, between spaces, those components as blocks
// of their own, as MDX does (@mdx-js/mdx remark-mark-and-unravel), so that a description draws as a page that says
// the same.
function unravel(parent) {
  parent.children = parent.children.flatMap((node) => {
    if (node.type !== "paragraph") return [node];
    const kept = node.children.filter((child) => child.type !== "text" || !/^[\t\r\n ]*$/.test(child.value));
    if (kept.length === 0 || !kept.every((child) => child.type === "mdxJsxTextElement")) return [node];
    return kept.map((child) => ({ ...child, type: "mdxJsxFlowElement" }));
  });
}

// shown is tree, the syntax tree of a description whose text is source, as the description may show. It throws, with
// the line, at a component's property that isn't data.
export function shown(tree, source) {
  const text = (node) => source.slice(node.position.start.offset, node.position.end.offset);
  const asText = (value, flow) => (flow ? paragraph(value) : { type: "text", value });
  // tagsAround is node, an element that names no component, as the text of its tags around its content, as blocks
  // where it is one.
  const tagsAround = (node) => {
    const flow = node.type === "mdxJsxFlowElement", first = node.children[0], last = node.children[node.children.length - 1];
    if (!first) return [asText(text(node), flow)];
    const open = source.slice(node.position.start.offset, first.position.start.offset).trimEnd();
    const close = source.slice(last.position.end.offset, node.position.end.offset).trimStart();
    visit(node);
    return [asText(open, flow), ...node.children, asText(close, flow)];
  };
  const shownNode = (node) => {
    if (node.type === "mdxjsEsm") return importsComponents(node) ? [] : [paragraph(text(node))];
    if (node.type === "mdxFlowExpression" || node.type === "mdxTextExpression") return [asText(text(node), node.type === "mdxFlowExpression")];
    if (isJSX(node) && !components.includes(node.name)) return tagsAround(node);
    if (isJSX(node)) checkProperties(node);
    if (node.children) visit(node);
    return [node];
  };
  // visit shows the children of parent, then unravels the paragraphs that hold only components.
  const visit = (parent) => {
    parent.children = parent.children.flatMap(shownNode);
    unravel(parent);
  };
  visit(tree);
  return tree;
}

// evaluater is how the worker's JSX runtime (hast-util-to-jsx-runtime) reads what a shown description's elements
// name: a component by its name, from byName, or a property as data. A description holds no module code once shown.
export const evaluater = (byName) => ({
  evaluateExpression: (node) => {
    if (node.type !== "Identifier") return dataOf(node);
    if (!Object.hasOwn(byName, node.name)) throw new Error(node.name + " isn't one of Cobranch's components");
    return byName[node.name];
  },
  evaluateProgram: () => {
    throw new Error("a description runs no code");
  },
});
