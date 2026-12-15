// Hide whitespace in the Console's diffs (lib/diff.js): the choice this browser keeps, and the API's URL for it.

// whitespaceKey is where this browser keeps whether its viewer hides changes of whitespace alone in diffs, on every
// page: "ignore" while they do.
const whitespaceKey = "cobranch.diff.whitespace";

// chosenWhitespace reads the choice kept in storage and answers what keeps it: ignored() is true once its viewer chose
// to hide changes of whitespace alone, and set(on) keeps their choice. Storage that can't be read shows whitespace,
// and storage that can't be written keeps the choice only while the page is open. Without storage, it keeps it in this
// browser's local storage.
export function chosenWhitespace(storage = localStorageOrNone()) {
  let ignored = false;
  try {
    ignored = storage.getItem(whitespaceKey) === "ignore";
  } catch {
    // No storage, or none that can be read: whitespace shows.
  }
  return {
    ignored: () => ignored,
    set(on) {
      ignored = Boolean(on);
      try {
        storage.setItem(whitespaceKey, ignored ? "ignore" : "show");
      } catch {
        // The page still shows the choice; only the next visit won't.
      }
    },
  };
}

// whitespaceURL is url, a diff's API path that may hold a query already, asking for the diff without changes of
// whitespace alone when ignored says so.
export function whitespaceURL(url, ignored) {
  return ignored ? url + (url.includes("?") ? "&" : "?") + "whitespace=ignore" : url;
}

// localStorageOrNone is this browser's local storage, or null where reading it throws.
function localStorageOrNone() {
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}
