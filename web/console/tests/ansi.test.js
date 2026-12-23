// Tests of lib/ansi.js, which reads the ANSI escape sequences in a step's log for the run page. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { ansiLines, ansiReader, plainText, spanClass } from "../public/assets/lib/ansi.js";

const E = "\x1b";

// drawn is a log's lines as the run page draws them: each run's text beside its class, "" for plain text.
const drawnLines = (lines) => lines.map((runs) => runs.map(({ text: t, style }) => [t, spanClass(style)]));
const drawn = (text) => drawnLines(ansiLines(text));

test("ansiLines", async (t) => {
  const cases = [
    { name: "plain text", text: "hello\nworld", want: [[["hello", ""]], [["world", ""]]] },
    {
      name: "Terraform's init",
      text: `${E}[0m${E}[1m${E}[32mTerraform has been successfully initialized!${E}[0m${E}[32m${E}[0m`,
      want: [[["Terraform has been successfully initialized!", "tone-success log-bold"]]],
    },
    { name: "a style carries across lines", text: `${E}[31mone\ntwo${E}[0m three`, want: [[["one", "tone-danger"]], [["two", "tone-danger"], [" three", ""]]] },
    { name: "a line of codes alone stays a line", text: `a\n${E}[0m\nb`, want: [[["a", ""]], [], [["b", ""]]] },
    { name: "other CSI sequences are dropped", text: `${E}[2K${E}[1Gdone${E}[?25h`, want: [[["done", ""]]] },
    { name: "OSC ended by ST is dropped", text: `${E}]8;;https://example.com${E}\\link${E}]8;;${E}\\ end`, want: [[["link", ""], [" end", ""]]] },
    { name: "OSC ended by BEL is dropped", text: `${E}]0;title\x07x`, want: [[["x", ""]]] },
    { name: "an unended OSC stops at the line's end", text: `${E}]0;title\nx`, want: [[], [["x", ""]]] },
    {
      name: "256 and 24-bit colours with semicolons",
      text: `${E}[38;5;9mred${E}[38;5;200mpink${E}[38;2;1;2;3mrgb${E}[1;38;2;0;0;0;4mboth${E}[0mz`,
      want: [[["red", "tone-danger"], ["pink", ""], ["rgb", ""], ["both", "log-bold log-underline"], ["z", ""]]],
    },
    {
      name: "colon sub-parameters belong to their code",
      text: `${E}[1;38:2::255:0:0mred${E}[4:2mdouble${E}[4:0moff${E}[38:5:2mgreen`,
      want: [[["red", "log-bold"], ["double", "log-bold log-underline"], ["off", "log-bold"], ["green", "tone-success log-bold"]]],
    },
    { name: "backgrounds are ignored", text: `${E}[41;97mx${E}[48;5;1my`, want: [[["x", ""], ["y", ""]]] },
    { name: "bright black and faint are muted", text: `${E}[90mgray${E}[0m${E}[2mfaint${E}[22mok`, want: [[["gray", "log-muted"], ["faint", "log-muted"], ["ok", ""]]] },
    { name: "an empty SGR resets", text: `${E}[1mb${E}[mn`, want: [[["b", "log-bold"], ["n", ""]]] },
    { name: "italic and underline and their resets", text: `${E}[3;4mx${E}[23my${E}[24mz`, want: [[["x", "log-italic log-underline"], ["y", "log-underline"], ["z", ""]]] },
    { name: "blue, cyan and magenta are info", text: `${E}[35ma${E}[36mb${E}[34mc${E}[33md${E}[39me`, want: [[["a", "tone-info"], ["b", "tone-info"], ["c", "tone-info"], ["d", "tone-warning"], ["e", ""]]] },
    { name: "black and white are unstyled", text: `${E}[30ma${E}[97mb`, want: [[["a", ""], ["b", ""]]] },
    { name: "a lone ESC is dropped", text: `a${E}`, want: [[["a", ""]]] },
    { name: "a charset sequence is dropped", text: `${E}(Bx`, want: [[["x", ""]]] },
    { name: "brackets without ESC are text", text: "[0m literal", want: [[["[0m literal", ""]]] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(drawn(c.text), c.want));
  }
});

test("plainText", async (t) => {
  const cases = [
    { name: "a reason that quotes a reset", text: `Terraform failed: ${E}[0m.`, want: "Terraform failed: ." },
    { name: "colours dropped, lines kept", text: `${E}[31mError:${E}[0m denied\nnext`, want: "Error: denied\nnext" },
    { name: "text without escapes", text: "it depends on root network", want: "it depends on root network" },
    { name: "no text", text: undefined, want: undefined },
    { name: "empty text", text: "", want: "" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(plainText(c.text), c.want));
  }
});

test("ansiReader", async (t) => {
  // Each case reads its pieces one after another, as a running job's stream sends its lines.
  const cases = [
    { name: "a style carries to the next piece", pieces: [`${E}[31mone`, "two", `${E}[0mthree`], want: [[[["one", "tone-danger"]]], [[["two", "tone-danger"]]], [[["three", ""]]]] },
    { name: "a reset in one piece ends the style for the next", pieces: [`${E}[1mbold${E}[0m`, "plain"], want: [[[["bold", "log-bold"]]], [[["plain", ""]]]] },
    { name: "plain pieces stay plain", pieces: ["a\nb", "c"], want: [[[["a", ""]], [["b", ""]]], [[["c", ""]]]] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const read = ansiReader();
      assert.deepEqual(c.pieces.map((piece) => drawnLines(read(piece))), c.want);
    });
  }
});
