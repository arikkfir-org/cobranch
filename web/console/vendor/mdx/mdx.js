// What the MDX renderer's worker compiles a page with (public/assets/frames/mdx-worker.js): MDX's compiler, with
// GitHub's Markdown, front matter and ids on headings, and acorn, which reads the imports of the page's own modules.
// An issue's description is only parsed, by MDX's parser, and drawn from its syntax trees, Markdown's (mdast) turned
// into HTML's (hast) and HTML's into React's elements, so that none of it runs.
export { compile, createProcessor } from "@mdx-js/mdx";
export { default as remarkGfm } from "remark-gfm";
export { default as remarkFrontmatter } from "remark-frontmatter";
export { default as rehypeSlug } from "rehype-slug";
export { parse } from "acorn";
export { toHast } from "mdast-util-to-hast";
export { toJsxRuntime } from "hast-util-to-jsx-runtime";
