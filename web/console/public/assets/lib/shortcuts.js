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

// sendKey is whether key event e is the shortcut that sends a text area's form: ⌘Enter on a Mac, Ctrl+Enter elsewhere,
// and no other modifier. sendKeyName is it as a title says it, and sendKeyARIA as aria-keyshortcuts names it.
export const sendKey = (e, onMac = mac()) => e.key === "Enter" && e.metaKey === onMac && e.ctrlKey === !onMac && !e.altKey && !e.shiftKey;
export const sendKeyName = (onMac = mac()) => (onMac ? "⌘Enter" : "Ctrl+Enter");
export const sendKeyARIA = (onMac = mac()) => (onMac ? "Meta+Enter" : "Control+Enter");

// sendButton is the button that sends text area text's form, the one Enter in its fields would press: the form's first
// submit button, wherever it sits (a dialog's is in its footer), or null when it is in no form or one with none.
const sendButton = (text) => text.tagName === "TEXTAREA" && text.form ? [...text.form.elements].find((el) => el.type === "submit") || null : null;

// sendForm answers key event e when it is the send shortcut, pressed once, in a text area: it submits the form as its
// button would, the form's checks and its handler included. It does nothing while the button is disabled (the form is
// sending), when the text area is required and holds only blanks, or when the text area answered the key itself (the
// chat's composer sends on Enter).
export function sendForm(e, onMac = mac()) {
  if (e.defaultPrevented || e.repeat || e.isComposing || !sendKey(e, onMac)) return;
  const button = sendButton(e.target);
  if (!button || button.disabled || (e.target.required && !e.target.value.trim())) return;
  e.preventDefault();
  e.target.form.requestSubmit(button);
}

// hintSend has the button a text area's form sends with say the shortcut, in its title and aria-keyshortcuts, each time
// the text area takes the focus (focus event e), after the label the button has then; a button with a title of its own
// keeps it.
export function hintSend(e, onMac = mac()) {
  const button = sendButton(e.target);
  if (!button || (button.title && !button.hasAttribute("aria-keyshortcuts"))) return;
  button.title = button.textContent.trim() + " (" + sendKeyName(onMac) + ")";
  button.setAttribute("aria-keyshortcuts", sendKeyARIA(onMac));
}
