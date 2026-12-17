// ansi.js reads the ANSI escape sequences a step's log holds, as tools write them to colour and emphasise what they
// print, so the run page draws a line as the tool meant it rather than with the codes as text.

// escapes are the escape sequences in a log: a CSI sequence (ESC [, its parameters and final byte, SGR when it ends
// in m), an OSC sequence (ESC ], up to BEL or ST, never past the line), any other ESC and the bytes it takes, or a lone
// ESC.
const escapes = /\x1b(?:\[([0-?]*)[ -/]*([@-~])|\][^\x07\x1b\n]*(?:\x07|\x1b\\)?|[ -/]*[0-~])?/g;

// basicTones are the tones of the eight basic colours, black to white, in the design system's status colours: blue
// and cyan are info, and magenta too, since violet means AI. Black and white have none, so they read in both themes.
const basicTones = [null, "danger", "success", "warning", "info", "info", "info", null];

// colourTone is the tone of a colour of the 16 a terminal names (0 to 7 and their bright forms, 8 to 15): bright black
// is the log's muted text, and any other colour of 256 or of 24 bits has none.
const colourTone = (n) => (n === 8 ? "muted" : n >= 0 && n < 16 ? basicTones[n % 8] : null);

// plain is the style of text no code changed.
const plain = { tone: null, bold: false, dim: false, italic: false, underline: false };

// styled is the style after an SGR sequence's parameters, applied in order. A parameter it doesn't draw (a background,
// inverse, blink) leaves the style as it is. A parameter's colon sub-parameters belong to it (4:3 is a curly
// underline, 38:2::255:0:0 a colour of 24 bits); an extended colour written with semicolons has its own parameters
// read past.
function styled(style, parameters) {
  const codes = parameters.split(";").map((p) => p.split(":").map((n) => (n === "" ? 0 : Number(n))));
  const next = { ...style };
  for (let i = 0; i < codes.length; i++) {
    const [code, ...subs] = codes[i];
    if (code === 0) Object.assign(next, plain);
    else if (code === 1) next.bold = true;
    else if (code === 2) next.dim = true;
    else if (code === 3) next.italic = true;
    else if (code === 4) next.underline = subs[0] !== 0;
    else if (code === 22) Object.assign(next, { bold: false, dim: false });
    else if (code === 23) next.italic = false;
    else if (code === 24) next.underline = false;
    else if (code >= 30 && code <= 37) next.tone = colourTone(code - 30);
    else if (code === 39) next.tone = null;
    else if (code >= 90 && code <= 97) next.tone = colourTone(code - 90 + 8);
    else if (code === 38 || code === 48) {
      const colour = subs.length ? subs : codes.slice(i + 1, i + 3).map(([n]) => n);
      if (code === 38) next.tone = colour[0] === 5 ? colourTone(colour[1]) : null;
      if (!subs.length) i += colour[0] === 5 ? 2 : colour[0] === 2 ? 4 : 1;
    }
  }
  return next;
}

// ansiLines are a log's lines, each the runs of text it holds with the style its escape sequences gave them: a style
// carries from line to line until a code changes it, as in a terminal. Sequences other than SGR are dropped.
export const ansiLines = (text) => styledLines(text, plain).lines;

// ansiReader answers a function that reads a log's lines as ansiLines does, a few at a time as they come, such as a
// running job's log as its stream sends it. The style the lines before left carries to the next ones.
export function ansiReader() {
  let style = plain;
  return (text) => {
    const read = styledLines(text, style);
    style = read.style;
    return read.lines;
  };
}

// styledLines are text's lines as ansiLines reads them, from style, and the style they leave.
function styledLines(text, from) {
  const lines = [[]];
  let style = from;
  const add = (part) => {
    part.split("\n").forEach((piece, i) => {
      if (i > 0) lines.push([]);
      if (piece) lines[lines.length - 1].push({ text: piece, style });
    });
  };
  let at = 0;
  for (const match of text.matchAll(escapes)) {
    add(text.slice(at, match.index));
    if (match[2] === "m") style = styled(style, match[1]);
    at = match.index + match[0].length;
  }
  add(text.slice(at));
  return { lines, style };
}

// spanClass is the class of a run of text in a log's line: its tone and how it's emphasised, or none for plain text.
export function spanClass(style) {
  const classes = [];
  if (style.tone === "muted" || (style.dim && !style.tone)) classes.push("log-muted");
  else if (style.tone) classes.push("tone-" + style.tone);
  if (style.bold) classes.push("log-bold");
  if (style.italic) classes.push("log-italic");
  if (style.underline) classes.push("log-underline");
  return classes.join(" ");
}

// plainText is text without its escape sequences, for a line of prose that quotes a log, such as a delivery's reason;
// text that holds none, or none at all, is as it was.
export const plainText = (text) => (text ? ansiLines(text).map((runs) => runs.map((run) => run.text).join("")).join("\n") : text);
