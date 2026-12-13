// What reads answered, by key, for the parts of a page the Console draws again on every page, such as the sidebar's
// sections (lib/sidebar.js) and a tab bar's counts (lib/tabs.js): a part draws at once what its read last answered,
// and, until a read of its own first settles, nothing, so it draws once, as it is, never one thing and then another.
//
// It imports nothing of the browser's, so its tests run in Node (web/console/tests/reads.test.js).

// readStore keeps, by key, the value that key's newest read answered, whether a read of it settled yet, answered or
// failed, and the read in flight; a read stays fresh for freshMillis by the clock now.
export function readStore(freshMillis, now = Date.now) {
  const entries = new Map();
  return {
    // entry is key's { value, settled, failed, at, reading }, or undefined before its first read.
    entry: (key) => entries.get(key),
    // settled is whether a read of key settled yet, answered or failed.
    settled: (key) => !!entries.get(key)?.settled,
    // read reads key with load, unless a read of it started less than freshMillis ago and again is false, and answers
    // the promise of that read settling, the read in flight included. A read that answers keeps its value and then
    // calls answered, whose error alone the promise rejects with; one that fails keeps the value before it, marked
    // failed.
    read(key, load, again = false, answered = () => {}) {
      const entry = entries.get(key);
      if (!again && entry && now() - entry.at < freshMillis) return entry.reading || Promise.resolve();
      const reading = Promise.resolve().then(load).then((value) => {
        entries.set(key, { value, settled: true, failed: false, at: now(), reading: null });
        answered(value);
      }, () => {
        entries.set(key, { ...entries.get(key), settled: true, failed: true, reading: null });
      });
      entries.set(key, { ...entry, at: now(), reading });
      return reading;
    },
    // keep sets key's value as a part learnt it without a read, as a tab does once it changes what it counts.
    keep(key, value) {
      entries.set(key, { ...entries.get(key), value, settled: true, failed: false, at: now() });
    },
  };
}

// busyLongestMillis is how long, in milliseconds, busyUntil waits for reads before it shows what it hides anyway: a read
// that takes longer has stalled, and must not keep a page's navigation out of sight.
const busyLongestMillis = 5000;

// busyUntil marks el busy (aria-busy, which the stylesheet draws hidden) until every read of reads settles, when
// settled is false: some part of el has never read what it draws. It answers once el shows, which it does however the
// reads end, and after longestMillis at most.
export function busyUntil(el, settled, reads, longestMillis = busyLongestMillis) {
  if (settled) return Promise.resolve();
  el.setAttribute("aria-busy", "true");
  let timer;
  const longest = new Promise((resolve) => { timer = setTimeout(resolve, longestMillis); });
  return Promise.race([Promise.allSettled(reads), longest]).then(() => {
    clearTimeout(timer);
    el.removeAttribute("aria-busy");
  });
}
