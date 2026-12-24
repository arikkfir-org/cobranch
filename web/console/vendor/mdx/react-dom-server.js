// React's server renderer, which turns a page's elements into HTML in the MDX renderer's worker.
import server from "react-dom/server.browser";

export const { renderToStaticMarkup } = server;
