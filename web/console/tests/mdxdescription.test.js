// Tests of frames/mdx-description.js, which reads an issue's MDX description as data and runs none of it: which
// expressions are data, how a description's syntax tree shows, and how its components and properties are read. Run
// with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { components, dataOf, evaluater, shown } from "../public/assets/frames/mdx-description.js";

// Expressions as acorn reads them.
const literal = (value) => ({ type: "Literal", value });
const name = (n) => ({ type: "Identifier", name: n });
const property = (key, value, more = {}) => ({ type: "Property", kind: "init", computed: false, method: false, key, value, ...more });
const object = (...properties) => ({ type: "ObjectExpression", properties });
const array = (...elements) => ({ type: "ArrayExpression", elements });
const template = (cooked, expressions = []) => ({ type: "TemplateLiteral", expressions, quasis: [{ value: { cooked } }] });

test("dataOf", async (t) => {
  const cases = [
    { name: "text", node: literal("x"), want: "x" },
    { name: "a number", node: literal(3), want: 3 },
    { name: "a negative number", node: { type: "UnaryExpression", operator: "-", argument: literal(3) }, want: -3 },
    { name: "a boolean and null", node: array(literal(true), literal(null)), want: [true, null] },
    { name: "a template with no expression", node: template("plain"), want: "plain" },
    { name: "an object of lists", node: object(property(name("nodes"), array(object(property(literal("id"), literal("a"))))), property(literal(1), literal(2))),
      want: { nodes: [{ id: "a" }], 1: 2 } },
    { name: "a template with an expression", node: template("a", [name("b")]), throws: true },
    { name: "a name", node: name("x"), throws: true },
    { name: "a call", node: { type: "CallExpression", callee: name("alert"), arguments: [] }, throws: true },
    { name: "a function", node: { type: "ArrowFunctionExpression", params: [], body: literal(1) }, throws: true },
    { name: "a regular expression", node: { type: "Literal", value: /x/, regex: { pattern: "x", flags: "" } }, throws: true },
    { name: "a big integer", node: { type: "Literal", value: 1n, bigint: "1" }, throws: true },
    { name: "not of a number", node: { type: "UnaryExpression", operator: "!", argument: literal(true) }, throws: true },
    { name: "a list with a hole", node: array(literal(1), null), throws: true },
    { name: "a list with a spread", node: array({ type: "SpreadElement", argument: name("x") }), throws: true },
    { name: "a computed key", node: object(property(name("k"), literal(1), { computed: true })), throws: true },
    { name: "a shorthand property", node: object(property(name("k"), name("k"), { shorthand: true })), throws: true },
    { name: "a method", node: object(property(name("m"), { type: "FunctionExpression" }, { method: true })), throws: true },
    { name: "a getter", node: object(property(name("g"), { type: "FunctionExpression" }, { kind: "get" })), throws: true },
    { name: "an object spread", node: object({ type: "SpreadElement", argument: name("x") }), throws: true },
  ];
  for (const c of cases) {
    await t.test(c.name, () => (c.throws ? assert.throws(() => dataOf(c.node), /it isn't data/) : assert.deepEqual(dataOf(c.node), c.want)));
  }
  await t.test("__proto__ is a property of its own", () => {
    const value = dataOf(object(property(literal("__proto__"), object(property(name("x"), literal(1))))));
    assert.equal(Object.getPrototypeOf(value), Object.prototype);
    assert.equal(value.x, undefined);
    assert.deepEqual(Object.keys(value), ["__proto__"]);
  });
});

// at is the place of the first fragment of source at or after from, as a parser marks a node's.
const at = (source, fragment, from = 0) => {
  const offset = source.indexOf(fragment, from);
  assert.ok(offset >= 0, fragment + " is in the source");
  const line = source.slice(0, offset).split("\n").length;
  return { start: { offset, line }, end: { offset: offset + fragment.length } };
};

const text = (value) => ({ type: "text", value });
const paragraph = (...children) => ({ type: "paragraph", children });
const root = (...children) => ({ type: "root", children });

// jsx is an element of tag in source, at the first place of fragment, with its attributes and children.
const jsx = (flow, tag, source, fragment, attributes = [], children = []) =>
  ({ type: flow ? "mdxJsxFlowElement" : "mdxJsxTextElement", name: tag, attributes, children, position: at(source, fragment) });

// placed is node at the place of fragment in source.
const placed = (node, source, fragment) => ({ ...node, position: at(source, fragment) });

// expressionProperty is a property whose value is the expression in braces.
const expressionProperty = (key, expression) =>
  ({ type: "mdxJsxAttribute", name: key, value: { type: "mdxJsxAttributeValueExpression", data: { estree: { body: [{ type: "ExpressionStatement", expression }] } } } });

// esm is module code of source, its program's statements as acorn reads them.
const esm = (source, fragment, ...body) => placed({ type: "mdxjsEsm", value: fragment, data: { estree: { body } } }, source, fragment);
const importOf = (...specifiers) => ({ type: "ImportDeclaration", specifiers });
const named = (local) => ({ type: "ImportSpecifier", local: name(local) });

test("shown", async (t) => {
  const cases = [
    (() => {
      const source = "import { Aside, Badge } from '@astrojs/starlight/components';\n\nHi";
      return { name: "an import of components goes", source, tree: root(esm(source, source.split("\n")[0], importOf(named("Aside"), named("Badge"))), paragraph(text("Hi"))),
        want: root(paragraph(text("Hi"))) };
    })(),
    (() => {
      const source = "import x from 'evil';";
      return { name: "an import of anything else shows as its text", source, tree: root(esm(source, source, importOf({ type: "ImportDefaultSpecifier", local: name("x") }))),
        want: root(paragraph(text(source))) };
    })(),
    (() => {
      const source = "import * as Aside from 'x';";
      return { name: "an import of a namespace shows as its text", source, tree: root(esm(source, source, importOf({ type: "ImportNamespaceSpecifier", local: name("Aside") }))),
        want: root(paragraph(text(source))) };
    })(),
    (() => {
      const source = "export const y = 1;";
      return { name: "an export shows as its text", source, tree: root(esm(source, source, { type: "ExportNamedDeclaration" })), want: root(paragraph(text(source))) };
    })(),
    (() => {
      const source = "{alert(1)}";
      return { name: "an expression as a block shows as its text", source, tree: root(placed({ type: "mdxFlowExpression", value: "alert(1)" }, source, source)),
        want: root(paragraph(text(source))) };
    })(),
    (() => {
      const source = "Sum: {1 + 1}";
      return { name: "an expression in a sentence shows as its text", source,
        tree: root(paragraph(text("Sum: "), placed({ type: "mdxTextExpression", value: "1 + 1" }, source, "{1 + 1}"))),
        want: root(paragraph(text("Sum: "), text("{1 + 1}"))) };
    })(),
    (() => {
      const source = "<div onClick={go}>\n  Inside\n</div>";
      const inside = placed(paragraph(text("Inside")), source, "Inside");
      return { name: "a tag that names no component shows as its text around its content", source,
        tree: root(jsx(true, "div", source, source, [], [inside])),
        want: root(paragraph(text("<div onClick={go}>")), inside, paragraph(text("</div>"))) };
    })(),
    (() => {
      const source = "a <Foo bar={x}>kid</Foo> b";
      const kid = placed(text("kid"), source, "kid");
      return { name: "a tag in a sentence shows as its text", source,
        tree: root(paragraph(text("a "), jsx(false, "Foo", source, "<Foo bar={x}>kid</Foo>", [], [kid]), text(" b"))),
        want: root(paragraph(text("a "), text("<Foo bar={x}>"), kid, text("</Foo>"), text(" b"))) };
    })(),
    (() => {
      const source = "<Foo><Bar>x</Bar></Foo>";
      const x = placed(text("x"), source, "x");
      return { name: "a tag in another that names no component", source,
        tree: root(paragraph(jsx(false, "Foo", source, source, [], [jsx(false, "Bar", source, "<Bar>x</Bar>", [], [x])]))),
        want: root(paragraph(text("<Foo>"), text("<Bar>"), x, text("</Bar>"), text("</Foo>"))) };
    })(),
    (() => {
      const source = "<Foo />";
      return { name: "an empty tag that names no component", source, tree: root(jsx(true, "Foo", source, source)), want: root(paragraph(text(source))) };
    })(),
    (() => {
      const source = "<>x</>";
      const x = placed(text("x"), source, "x");
      return { name: "a fragment", source, tree: root(paragraph(jsx(false, null, source, source, [], [x]))), want: root(paragraph(text("<>"), x, text("</>"))) };
    })(),
  ];
  for (const c of cases) await t.test(c.name, () => assert.deepEqual(shown(c.tree, c.source), c.want));

  await t.test("a component alone in a paragraph is a block, as MDX makes it", () => {
    const source = "<Badge text=\"New\" /> <Badge text=\"Old\" />";
    const first = jsx(false, "Badge", source, "<Badge text=\"New\" />", [{ type: "mdxJsxAttribute", name: "text", value: "New" }]);
    const second = jsx(false, "Badge", source, "<Badge text=\"Old\" />", [{ type: "mdxJsxAttribute", name: "text", value: "Old" }]);
    const tree = shown(root(paragraph(first, text(" "), second)), source);
    assert.deepEqual(tree.children.map((node) => [node.type, node.attributes[0].value]), [["mdxJsxFlowElement", "New"], ["mdxJsxFlowElement", "Old"]]);
  });
  await t.test("a component in a sentence stays in it", () => {
    const source = "New: <Badge text=\"x\" />";
    const badge = jsx(false, "Badge", source, "<Badge text=\"x\" />");
    assert.deepEqual(shown(root(paragraph(text("New: "), badge)), source), root(paragraph(text("New: "), badge)));
  });
  await t.test("a component keeps its data and shows its content", () => {
    const source = "<Card title={\"T\"} wide>\n{x}\n</Card>";
    const card = jsx(true, "Card", source, source, [expressionProperty("title", literal("T")), { type: "mdxJsxAttribute", name: "wide", value: null }],
      [placed({ type: "mdxFlowExpression", value: "x" }, source, "{x}")]);
    const tree = shown(root(card), source);
    assert.deepEqual(tree.children[0].children, [paragraph(text("{x}"))]);
    assert.equal(tree.children[0].attributes.length, 2);
  });
  await t.test("a property that is code stops it, at its line", () => {
    const source = "Intro\n\n<Card title={alert(1)}>x</Card>";
    const card = jsx(true, "Card", source, "<Card", [expressionProperty("title", { type: "CallExpression", callee: name("alert"), arguments: [] })]);
    assert.throws(() => shown(root(paragraph(text("Intro")), card), source), { message: "Card's title must be text, a number, a list or an object", line: 3 });
  });
  await t.test("properties given all at once stop it", () => {
    const source = "<Card {...props}>x</Card>";
    const card = jsx(true, "Card", source, source, [{ type: "mdxJsxExpressionAttribute", value: "...props" }]);
    assert.throws(() => shown(root(card), source), { message: "Card's properties must each have a name", line: 1 });
  });
});

test("evaluater", async (t) => {
  const Aside = () => null;
  const read = evaluater({ Aside });
  await t.test("a component by its name", () => assert.equal(read.evaluateExpression(name("Aside")), Aside));
  await t.test("a name that is no component", () => assert.throws(() => read.evaluateExpression(name("toString")), /isn't one of Cobranch's components/));
  await t.test("a property's data", () => assert.deepEqual(read.evaluateExpression(array(literal(1))), [1]));
  await t.test("module code", () => assert.throws(() => read.evaluateProgram({ body: [] }), /runs no code/));
});

test("components are those the API detects", async () => {
  const goSource = await readFile(new URL("../../../internal/services/issues/format.go", import.meta.url), "utf8");
  const list = /Components = \[\]string\{([^}]*)\}/.exec(goSource);
  assert.ok(list, "format.go lists Components");
  assert.deepEqual(components, [...list[1].matchAll(/"(\w+)"/g)].map((m) => m[1]));
});
