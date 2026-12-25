// A choice this browser keeps for its viewer on every page, such as Hide whitespace in diffs, or which files one shows.

// keptChoice reads the choice kept at key in storage and answers what keeps it: on() is true once its viewer turned it
// on, kept as onValue, and set(on) keeps their choice, as onValue or offValue. Storage that can't be read, or a value
// it doesn't know, reads as off, and storage that can't be written keeps the choice only while the page is open.
// Without storage, it keeps it in this browser's local storage.
export function keptChoice(key, onValue, offValue, storage) {
  const text = keptText(key, storage);
  return { on: () => text.value() === onValue, set: (on) => text.set(on ? onValue : offValue) };
}

// keptText reads the text kept at key in storage and answers what keeps it, for a choice of more than two: value() is
// that text, "" when none is kept, and set(value) keeps another. Storage behaves as keptChoice says.
export function keptText(key, storage = localStorageOrNone()) {
  let text = "";
  try {
    text = storage.getItem(key) ?? "";
  } catch {
    // No storage, or none that can be read: nothing was chosen.
  }
  return {
    value: () => text,
    set(value) {
      text = value;
      try {
        storage.setItem(key, value);
      } catch {
        // The page still shows the choice; only the next visit won't.
      }
    },
  };
}

// localStorageOrNone is this browser's local storage, or null where reading it throws.
function localStorageOrNone() {
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}
