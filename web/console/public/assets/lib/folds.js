// The files of a diff that its viewer collapsed, as this browser keeps them in its local storage, a key for each diff:
// a commit's page keeps them under its commit, so the same files show collapsed when the page opens again.

// foldedFiles reads the paths of the files kept collapsed under key in storage and answers what keeps them: has(path)
// tells whether the file at path is collapsed, and set(path, on) collapses it, or expands it, and writes the paths
// back, removing key once none is left. Storage that can't be read keeps nothing collapsed, and storage that can't be
// written (a private window, a full quota) keeps them only while the page is open. Without storage, it keeps them in
// this browser's local storage.
export function foldedFiles(key, storage = localStorageOrNone()) {
  const paths = new Set(read(key, storage));
  return {
    has: (path) => paths.has(path),
    set(path, on) {
      if (on) paths.add(path);
      else paths.delete(path);
      try {
        if (paths.size) storage.setItem(key, JSON.stringify([...paths]));
        else storage.removeItem(key);
      } catch {
        // The page still shows the change; only the next visit won't.
      }
    },
  };
}

// read is the paths kept under key in storage: none when it holds none, holds what isn't a list of paths, or can't be
// read.
function read(key, storage) {
  try {
    const paths = JSON.parse(storage.getItem(key) ?? "[]");
    return Array.isArray(paths) ? paths.filter((p) => typeof p === "string") : [];
  } catch {
    return [];
  }
}

// localStorageOrNone is this browser's local storage, or null where reading it throws, as a browser that may not keep
// data for the page does (storage disabled, cookies blocked, an opaque origin).
function localStorageOrNone() {
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}
