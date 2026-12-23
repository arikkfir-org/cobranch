// A choice this browser keeps for its viewer on every page, such as Hide whitespace or Hide viewed in diffs.

// keptChoice reads the choice kept at key in storage and answers what keeps it: on() is true once its viewer turned it
// on, kept as onValue, and set(on) keeps their choice, as onValue or offValue. Storage that can't be read, or a value
// it doesn't know, reads as off, and storage that can't be written keeps the choice only while the page is open.
// Without storage, it keeps it in this browser's local storage.
export function keptChoice(key, onValue, offValue, storage = localStorageOrNone()) {
  let on = false;
  try {
    on = storage.getItem(key) === onValue;
  } catch {
    // No storage, or none that can be read: the choice is off.
  }
  return {
    on: () => on,
    set(value) {
      on = Boolean(value);
      try {
        storage.setItem(key, on ? onValue : offValue);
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
