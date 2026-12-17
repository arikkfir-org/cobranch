// Tests of lib/eventstream.js, which reads the events a server sends a page as they happen, such as a running job's
// log lines, and says when to open a stream again. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { afterStream, eventParser } from "../public/assets/lib/eventstream.js";

test("eventParser", async (t) => {
  const cases = [
    { name: "one event", pieces: ['event: state\ndata: {"state":"running"}\n\n'], want: [[{ event: "state", id: null, data: '{"state":"running"}' }]] },
    {
      name: "an event with an ID",
      pieces: ['event: lines\nid: main:2\ndata: {"lines":["a","b"]}\n\n'],
      want: [[{ event: "lines", id: "main:2", data: '{"lines":["a","b"]}' }]],
    },
    {
      name: "an event split across pieces comes once it ends",
      pieces: ["event: st", "ate\ndata: {}", "\n", "\n"],
      want: [[], [], [], [{ event: "state", id: null, data: "{}" }]],
    },
    {
      name: "two events in one piece",
      pieces: ["event: steps\ndata: []\n\nevent: end\ndata: {}\n\n"],
      want: [[{ event: "steps", id: null, data: "[]" }, { event: "end", id: null, data: "{}" }]],
    },
    { name: "a keepalive comment is no event", pieces: [": keepalive\n\n", "data: 1\n\n"], want: [[], [{ event: "message", id: null, data: "1" }]] },
    { name: "lines of data join with newlines", pieces: ["data: a\ndata: b\n\n"], want: [[{ event: "message", id: null, data: "a\nb" }]] },
    { name: "lines may end in CRLF", pieces: ["event: end\r\ndata: {}\r\n\r\n"], want: [[{ event: "end", id: null, data: "{}" }]] },
    { name: "only the space after the colon goes", pieces: ["data:  two spaces\n\n"], want: [[{ event: "message", id: null, data: " two spaces" }]] },
    { name: "an event with no data is none", pieces: ["event: state\n\n", "event: state\ndata:\n\n"], want: [[], []] },
    { name: "an ID that holds NUL is dropped", pieces: ["id: a\0b\ndata: x\n\n"], want: [[{ event: "message", id: null, data: "x" }]] },
    { name: "a field it doesn't know is skipped", pieces: ["retry: 1000\ndata: x\n\n"], want: [[{ event: "message", id: null, data: "x" }]] },
    { name: "an ID holds for its own event only", pieces: ["id: 1\ndata: a\n\ndata: b\n\n"], want: [[{ event: "message", id: "1", data: "a" }, { event: "message", id: null, data: "b" }]] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const parse = eventParser();
      assert.deepEqual(c.pieces.map((piece) => parse(piece)), c.want);
    });
  }
});

test("afterStream", async (t) => {
  const refusal = (status) => Object.assign(new Error("refused"), { status });
  const minute = 60000;
  const cases = [
    { name: "its last event stops it", ending: "last", openFor: 5000, delay: 4000, want: { stop: true, wait: 0, delay: 4000 } },
    { name: "the page stopping it stops it", ending: "stopped", openFor: 5000, delay: 4000, want: { stop: true, wait: 0, delay: 4000 } },
    { name: "a hidden tab opens it again at once, once it shows", ending: "hidden", openFor: 5000, delay: 4000, want: { stop: false, wait: 0, delay: 4000 } },
    { name: "a short stream the server closed pauses", ending: "closed", openFor: 5000, delay: 1000, want: { stop: false, wait: 1000, delay: 2000 } },
    { name: "a stream the server closed after a minute opens again at once", ending: "closed", openFor: minute, delay: 8000, want: { stop: false, wait: 0, delay: 1000 } },
    { name: "a network failure pauses twice as long each time", ending: new TypeError("Failed to fetch"), openFor: 100, delay: 4000, want: { stop: false, wait: 4000, delay: 8000 } },
    { name: "the pause stops growing at a minute", ending: new TypeError("Failed to fetch"), openFor: 100, delay: 60000, want: { stop: false, wait: 60000, delay: 60000 } },
    { name: "a failure after a minute open pauses a second", ending: new TypeError("network error"), openFor: minute, delay: 32000, want: { stop: false, wait: 1000, delay: 2000 } },
    { name: "too many streams pauses", ending: refusal(429), openFor: 50, delay: 2000, want: { stop: false, wait: 2000, delay: 4000 } },
    { name: "a server error pauses", ending: refusal(503), openFor: 50, delay: 2000, want: { stop: false, wait: 2000, delay: 4000 } },
    { name: "a run the viewer may not read stops it", ending: refusal(404), openFor: 50, delay: 2000, want: { stop: true, wait: 0, delay: 2000 } },
    { name: "a cursor the server refuses stops it", ending: refusal(400), openFor: 50, delay: 2000, want: { stop: true, wait: 0, delay: 2000 } },
    { name: "a sign-in that ended stops it", ending: refusal(401), openFor: 50, delay: 2000, want: { stop: true, wait: 0, delay: 2000 } },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(afterStream(c.ending, c.openFor, c.delay), c.want));
  }
});
