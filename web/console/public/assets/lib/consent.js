// What the consent page (pages/authorize.js) says about an app that asks to act as the viewer: where it comes from,
// where it sends them back to, and why Cobranch can't ask them, by the Auth server's codes. An app names itself by
// the address of its Client ID Metadata Document, its client ID, and lists the addresses it may send people back to
// there (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Signing in with
// OAuth").

// mappedLoopback is an IPv6 address that maps an IPv4 one in 127.0.0.0/8, as URL writes it: ::ffff:7fxx:xxxx.
const mappedLoopback = /^\[::ffff:7f[0-9a-f]{2}:[0-9a-f]{1,4}\]$/;

// isLoopback is whether hostname, as URL writes it, names the viewer's own computer, where an app on it listens for
// its answer: localhost, an IPv4 address in 127.0.0.0/8, IPv6's ::1, or an IPv6 address that maps an IPv4 loopback
// one, as the Auth server reads it (auth.Loopback).
const isLoopback = (hostname) => hostname === "localhost" || hostname === "[::1]" || /^127\.\d+\.\d+\.\d+$/.test(hostname) ||
  mappedLoopback.test(hostname);

// hostOf is the host of an address, or the address itself when it isn't one.
const hostOf = (address) => {
  try {
    return new URL(address).host;
  } catch {
    return address;
  }
};

// onThisComputer is whether the app sends the viewer back to their own computer, where any app on it could listen.
export const onThisComputer = (redirectURI) => {
  try {
    return isLoopback(new URL(redirectURI).hostname);
  } catch {
    return false;
  }
};

// sendsTo is where the app sends the viewer back to, as the page names it: its host, or their own computer.
export const sendsTo = (redirectURI) => onThisComputer(redirectURI) ? "This computer (localhost)" : hostOf(redirectURI);

// appHost is the host the app's document is at, which the page names as where the app is from.
export const appHost = (clientID) => hostOf(clientID);

// documentAt is the address of the app's document without its scheme, as the page names it.
export const documentAt = (clientID) => clientID.replace(/^https:\/\//, "");

// cantAsk is why Cobranch can't ask the viewer about an app, by the Auth server's code, with the app's document's
// address when the code is about it.
export function cantAsk(code, clientID) {
  const at = clientID ? ", at " + documentAt(clientID) + "," : "";
  const reasons = {
    redirect_uri: "The app's document" + at + " doesn't list the address the app asked to send you back to.",
    client_document: "Cobranch couldn't read the app's document" + at + " or it isn't one an app signs in with.",
    client_id: "The app didn't name itself by the address of its document, so Cobranch can't tell which app it is.",
    expired: "The app's request expired, or was answered already.",
  };
  return (reasons[code] || "Something went wrong on our side.") + " Nothing was shared. Go back to the app and try again.";
}

// managesInstallation is whether the viewer manages the installation, which lets them allow an app to run it too.
export const managesInstallation = (viewer) => Boolean(viewer && viewer.permissions && viewer.permissions.includes("installation.manage"));

// answerOf is the consent page's answer to the Auth server: allow or deny, and when allow, what the app may do and
// where, null for every organization the viewer belongs to, now and later.
export const answerOf = (allow, access, picked) => allow
  ? { allow: true, access, organizations: picked ? [...picked] : null }
  : { allow: false };
