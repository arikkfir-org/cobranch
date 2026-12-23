// What the Console says about an app a person let act as them, a connected app, in their account and in an
// organization's settings: where it is from, what it may do and where
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Signing in with OAuth").
import { appHost, onThisComputer } from "./consent.js";

// accessWords are what an app may do, as its access names it.
export const accessWords = { read: "Read only", write: "Read and write", administer: "Read, write and run the installation" };

// appFrom is where a connected app is from: the host of its document, and whether it gets its person's approval on
// their own computer.
export const appFrom = (connected) => appHost(connected.app.id) + (onThisComputer(connected.redirectURI) ? " · on this computer" : "");

// appReach is where a connected app acts: all its person's organizations, or those its grant names, by their names in
// orgNames (an organization's ID to its name) where the viewer knows them.
export function appReach(connected, orgNames) {
  const ids = connected.organizationIDs;
  if (!ids) return "All organizations";
  const names = ids.map((id) => orgNames.get(id)).filter(Boolean);
  return names.length === ids.length ? names.join(", ") : ids.length + (ids.length === 1 ? " organization" : " organizations");
}

// appsCount is how many apps a list holds and how many people let them act, as an organization's settings count them.
export function appsCount(apps) {
  const peopleCount = new Set(apps.map((a) => a.person && a.person.id)).size;
  return apps.length + (apps.length === 1 ? " app · " : " apps · ") + peopleCount + (peopleCount === 1 ? " person" : " people");
}
