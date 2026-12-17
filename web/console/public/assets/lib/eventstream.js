// eventstream.js holds what lib/stream.js needs to read the REST API's streams that has nothing to do with a page. It
// reads the text/event-stream format, in which a server sends events to a page as they happen
// (https://html.spec.whatwg.org/multipage/server-sent-events.html). It also says when to open a stream again.

// longStream is how long a stream stays open before its end counts as a normal one, such as the hour a server keeps a
// stream, or a server that stops. The next stream then opens at once, and its pause starts again from a second.
const longStream = 60000;

// afterStream says what follows a stream that stayed open openFor milliseconds and ended as ending: "last" after its
// last event, "closed" when the server closed it, "hidden" when the tab hid, "stopped" when the page stopped it, or
// the error it failed with. delay is the pause before the next stream after a failure. It answers whether to stop, how
// long to wait before the next stream opens, and the pause after the next failure.
//
// The stream stops after its last event, once the page stops it, and when the API refused it for good: any 4xx but
// 429. A tab that shows again opens the next stream at once. Other ends pause a second, then twice as long each time,
// up to a minute. A stream that stayed open a minute ended as streams do, so the pause starts again from a second, and
// a stream the server closed then opens again at once.
export function afterStream(ending, openFor, delay) {
  if (ending === "last" || ending === "stopped") return { stop: true, wait: 0, delay };
  if (ending === "hidden") return { stop: false, wait: 0, delay };
  const status = ending instanceof Error ? ending.status : undefined;
  if (status >= 400 && status < 500 && status !== 429) return { stop: true, wait: 0, delay };
  const from = openFor >= longStream ? 1000 : delay;
  if (openFor >= longStream && ending === "closed") return { stop: false, wait: 0, delay: from };
  return { stop: false, wait: from, delay: Math.min(from * 2, 60000) };
}

// eventParser answers a function that takes a stream's text as it comes, in pieces of any size. The function answers
// the events that the text completes, each as {event, id, data}
// (https://html.spec.whatwg.org/multipage/server-sent-events.html#event-stream-interpretation). An event without an id
// has id null. A comment is no event, and nor is an event with no data.
export function eventParser() {
  let rest = "";
  let event = { event: "", id: null, data: [] };
  return (text) => {
    const lines = (rest + text).split("\n");
    rest = lines.pop();
    const events = [];
    for (const raw of lines) {
      const line = raw.endsWith("\r") ? raw.slice(0, -1) : raw;
      if (line === "") {
        const data = event.data.join("\n");
        if (data) events.push({ event: event.event || "message", id: event.id, data });
        event = { event: "", id: null, data: [] };
        continue;
      }
      if (line.startsWith(":")) continue;
      const colon = line.indexOf(":");
      const name = colon < 0 ? line : line.slice(0, colon);
      const value = colon < 0 ? "" : line.slice(colon + 1).replace(/^ /, "");
      if (name === "event") event.event = value;
      else if (name === "data") event.data.push(value);
      else if (name === "id" && !value.includes("\0")) event.id = value;
    }
    return events;
  };
}
