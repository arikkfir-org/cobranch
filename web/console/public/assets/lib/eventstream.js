// eventstream.js reads the text/event-stream format, in which a server sends events to a page as they happen
// (https://html.spec.whatwg.org/multipage/server-sent-events.html). lib/stream.js reads the REST API's streams with it.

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
