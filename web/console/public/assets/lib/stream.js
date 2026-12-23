// stream.js reads a stream of server-sent events that the REST API answers, such as a running job's log (the live logs
// design, https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/live-logs.mdx). It reads with fetch,
// not EventSource. fetch sends the tab's preview header and the page's own Last-Event-ID, and stops with the page's
// abort signal.

import { answer } from "./api.js";
import { afterStream, eventParser } from "./eventstream.js";
import { pause, untilShown } from "./live.js";
import { previewHeaders } from "./preview.js";
import { config } from "./state.js";

// followStream reads the stream at the REST API's path while the tab shows. It calls onEvent with each event's name and
// its data, read as JSON. onEvent answers true for the stream's last event, and the stream then stops.
//
// The stream closes while the tab is hidden, and opens again once it shows. It opens again after a pause too when it
// ends or fails (afterStream). Each new stream carries on after the last event that had an ID. The first carries on
// after lastEventID, when the page gives one: a page that read some of what the stream sends, such as a transcript's
// entries, asks only for the rest. A refusal for good, any 4xx but 429, stops it, and followStream rejects with that
// refusal. It also stops once signal aborts.
export async function followStream(path, onEvent, signal, lastEventID = null) {
  const read = { lastEventID };
  let delay = 1000;
  while (!signal.aborted) {
    await untilShown();
    if (signal.aborted) return;
    const openedAt = Date.now();
    let ending;
    try {
      ending = await readStream(path, read, onEvent, signal);
    } catch (err) {
      ending = err;
    }
    const next = afterStream(signal.aborted ? "stopped" : ending, Date.now() - openedAt, delay);
    if (next.stop && ending instanceof Error && !signal.aborted) throw ending;
    if (next.stop) return;
    if (next.wait) await pause(next.wait);
    delay = next.delay;
  }
}

// readStream reads one stream after read.lastEventID, and keeps the ID of each event that has one there. It answers
// how the stream ended: "last" after onEvent took its last event, "closed" when the server closed it, "hidden" when the
// tab hid, and "stopped" when signal aborted. It rejects when the stream failed, with the problem the API answered, if
// any.
async function readStream(path, read, onEvent, signal) {
  const stop = new AbortController();
  const abort = () => stop.abort();
  const hide = () => { if (document.hidden) stop.abort(); };
  signal.addEventListener("abort", abort, { once: true });
  document.addEventListener("visibilitychange", hide);
  try {
    const headers = { Accept: "text/event-stream", ...previewHeaders() };
    if (read.lastEventID) headers["Last-Event-ID"] = read.lastEventID;
    const r = await fetch(config.restURL + "/v1" + path, { credentials: "include", headers, signal: stop.signal });
    if (!r.ok) await answer(r);
    const reader = r.body.pipeThrough(new TextDecoderStream()).getReader();
    const parse = eventParser();
    for (;;) {
      const { value, done } = await reader.read();
      if (done) return "closed";
      for (const e of parse(value)) {
        if (e.id !== null) read.lastEventID = e.id;
        if (onEvent(e.event, JSON.parse(e.data))) {
          stop.abort();
          return "last";
        }
      }
    }
  } catch (err) {
    if (!stop.signal.aborted) throw err;
    return signal.aborted ? "stopped" : "hidden";
  } finally {
    signal.removeEventListener("abort", abort);
    document.removeEventListener("visibilitychange", hide);
  }
}
