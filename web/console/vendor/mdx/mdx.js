// What the MDX renderer's worker compiles a page with (public/assets/frames/mdx-worker.js): MDX's compiler, with
// GitHub's Markdown, front matter and ids on headings, and acorn, which reads the imports of the page's own modules.
export { compile } from "@mdx-js/mdx";
export { default as remarkGfm } from "remark-gfm";
export { default as remarkFrontmatter } from "remark-frontmatter";
export { default as rehypeSlug } from "rehype-slug";
export { parse } from "acorn";
