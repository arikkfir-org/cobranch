// Waiting for the lists a page follows to change (lib/live.js), and whether a change shows on that page. It imports
// nothing, so its tests run in Node (web/console/tests/listchange.test.js).

// listChanged is whether answer, what the API answered when asked again about a list (null while it is the one read),
// changes what its page shows: any other list does, unless the page follows it with same(data) and that answers true,
// as a page that shows only some of the list does.
export const listChanged = (answer, same) => !!answer && !(same && same(answer.data));

// sameHead is whether branch name of branches is still at head: a page of that branch's files then shows the same,
// whatever else of the repository's branches changed.
export const sameHead = (branches, name, head) => branches.some((b) => b.name === name && b.head === head);

// followingBranch is the same(data) with which a page of branch name's files follows branches, the repository's as
// the page read them: true while the branch is at the head it had then, and it then brings branches up to date in
// place, for the page's ref picker, which lists them.
export function followingBranch(branches, name) {
  const head = branches.find((b) => b.name === name).head;
  return (data) => {
    if (!sameHead(data.branches, name, head)) return false;
    branches.splice(0, branches.length, ...data.branches);
    return true;
  };
}

// untilShown waits until the tab shows.
export async function untilShown() {
  while (document.hidden) await new Promise((resolve) => document.addEventListener("visibilitychange", resolve, { once: true }));
}

// pause waits delay milliseconds before asking again after a failure, and answers the next delay: twice as long, at
// most a minute.
export async function pause(delay) {
  await new Promise((resolve) => setTimeout(resolve, delay));
  return Math.min(delay * 2, 60000);
}

// watchLists asks the API again, with read (lib/live.js readTagged), about the lists it is given, each a path and the
// ETag of what was read, while still
// answers true and until signal aborts, and answers true once one of them changes, abandoning the others' reads. A
// list read without an ETag isn't asked about, and a list the viewer may no longer read stops being asked about; it
// answers false once none is left to ask about. With gone, a list that is no longer there (404) changed too: a page
// of one thing, such as an issue, shows that it was deleted. A list may come with a third part, same(data): a page
// that shows only some of a list, as a branch's files show one of the repository's branches, says with it whether
// the list as it is now shows the same there, and a change that does is asked past, not answered.
export async function watchLists(read, lists, still, signal, { gone = false } = {}) {
  const stop = new AbortController();
  const abort = () => stop.abort();
  signal.addEventListener("abort", abort, { once: true });
  const watch = async ([path, tag, same]) => {
    let delay = 1000;
    while (!stop.signal.aborted) {
      await untilShown();
      if (stop.signal.aborted || !still()) return false;
      try {
        const answer = await read(path, tag, 15, stop.signal);
        if (listChanged(answer, same)) return true;
        if (answer) tag = answer.tag;
        delay = 1000;
      } catch (err) {
        if (stop.signal.aborted) return false;
        if (err.status === 404) return gone;
        if ([401, 403].includes(err.status)) return false;
        delay = await pause(delay);
      }
    }
    return false;
  };
  const tagged = lists.filter(([, tag]) => tag);
  const changed = await new Promise((resolve) => {
    let pendingCount = tagged.length;
    if (!pendingCount) resolve(false);
    tagged.forEach((list) => watch(list).then((change) => {
      pendingCount--;
      if (change || !pendingCount) resolve(change);
    }));
  });
  stop.abort();
  signal.removeEventListener("abort", abort);
  return changed && !signal.aborted;
}

// burstMillis is how long, in milliseconds, a page waits after a list it follows changed before it draws again: a
// push changes a repository's lists several times within a moment, and the one draw after it reads them all.
export const burstMillis = 250;

// changeSettled is watchLists, answering burstMillis after the change, so the changes of one burst show as one draw;
// false when signal aborted meanwhile.
export async function changeSettled(read, lists, still, signal, options, millis = burstMillis) {
  if (!await watchLists(read, lists, still, signal, options)) return false;
  await new Promise((resolve) => setTimeout(resolve, millis));
  return !signal.aborted;
}
