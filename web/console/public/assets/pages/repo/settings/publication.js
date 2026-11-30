import { publicationReport } from "../../../lib/publication.js";

export const tab = { label: "Publication", order: 40 };
// A report says where secrets sit in what the repository would publish, so only those who may publish it read it.
export const allowed = (can) => can("repo.manage");

// The repository's publication check (lib/publication.js), which it follows with the mirrors that wait for it.
export default async ({ org, repo, at, fail, follow }) => {
  const { lists, elements } = await publicationReport({ org, repo }, { at, fail });
  lists.forEach(([path, tag]) => follow(path, tag));
  return elements;
};
