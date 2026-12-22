// The Console's keyboard shortcuts: which key each is, and how a button's title says it.

const mac = () => /Mac|iPhone|iPad/.test(globalThis.navigator?.platform || "");

// paneKey is whether key event e is the conversation pane's shortcut: ⌘J on a Mac, Ctrl+J elsewhere, and no other
// modifier, so that Ctrl+J on a Mac still breaks a line in a field.
export const paneKey = (e, onMac = mac()) => (e.key || "").toLowerCase() === "j" && e.metaKey === onMac && e.ctrlKey === !onMac && !e.altKey && !e.shiftKey;

// paneKeyName is the shortcut as a title says it, and paneKeyARIA as aria-keyshortcuts names it.
export const paneKeyName = (onMac = mac()) => (onMac ? "⌘J" : "Ctrl+J");
export const paneKeyARIA = (onMac = mac()) => (onMac ? "Meta+J" : "Control+J");

// togglePane answers key event e when it is the pane's shortcut, pressed once, on a page that shows the pane's toggle:
// it opens or closes the pane with setOpen, and closing from inside the pane hands the focus to the toggle, which
// stays on screen. Any other event is left to the page and the browser.
export function togglePane(e, toggle, pane, setOpen, onMac = mac()) {
  if (e.repeat || !paneKey(e, onMac) || toggle.hidden || !toggle.isConnected) return;
  e.preventDefault();
  const within = !pane.hidden && pane.contains(toggle.ownerDocument.activeElement);
  setOpen(pane.hidden);
  if (within) toggle.focus();
}
