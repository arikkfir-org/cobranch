// The Console's keyboard shortcuts: which key each is, and how a button's title says it.

const mac = () => /Mac|iPhone|iPad/.test(globalThis.navigator?.platform || "");

// paneKey is whether key event e is the conversation pane's shortcut: ⌘J on a Mac, Ctrl+J elsewhere, and no other
// modifier, so that Ctrl+J on a Mac still breaks a line in a field.
export const paneKey = (e, onMac = mac()) => (e.key || "").toLowerCase() === "j" && e.metaKey === onMac && e.ctrlKey === !onMac && !e.altKey && !e.shiftKey;

// paneKeyName is the shortcut as a title says it.
export const paneKeyName = (onMac = mac()) => (onMac ? "⌘J" : "Ctrl+J");
