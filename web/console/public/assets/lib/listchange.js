// Whether a change to a list a page follows shows on that page (lib/live.js watchLists). It imports nothing, so its
// tests run in Node (web/console/tests/listchange.test.js).

// listChanged is whether answer, what the API answered when asked again about a list (null while it is the one read),
// changes what its page shows: any other list does, unless the page follows it with same(data) and that answers true,
// as a page that shows only some of the list does.
export const listChanged = (answer, same) => !!answer && !(same && same(answer.data));

// sameHead is whether branch name of branches is still at head: a page of that branch's files then shows the same,
// whatever else of the repository's branches changed.
export const sameHead = (branches, name, head) => branches.some((b) => b.name === name && b.head === head);
