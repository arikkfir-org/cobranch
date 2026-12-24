// The components of Cobranch's design pages, for the .mdx files beside this directory. Each is a React function
// written without JSX, so a build needs nothing special for it. It imports their stylesheets, so whatever renders a
// page draws them with their styles: a site's build, or the Console, which renders an .mdx file as its page.
//
//   Flow, Sequence        a diagram drawn from its data (diagrams.js says what the data may hold)
//   Drawing               a hand-made drawing, from drawings/
//   Figure                a caption and a note around an image or a drawing
//   Cards, Principle,     cards in a grid
//   DesignCard
import { jsx, jsxs } from 'react/jsx-runtime';
import { flow, seq } from './diagrams.js';
import './components.css';
import './drawings.css';

const html = value => ({ dangerouslySetInnerHTML: { __html: value } });

// Text with `code` in it.
const text = value => value?.split('`').map((part, i) => (i % 2 ? jsx('code', { children: part }, i) : part));

const link = (href, children) => (href ? jsx('a', { href, children }) : children);

export function Figure({ id, title, note, href, children }) {
  return jsxs('figure', { id, className: 'dg-fig not-content', children: [
    title && jsx('figcaption', { children: link(href, text(title)) }),
    jsx('div', { className: 'dg-body', children }),
    note && jsx('p', { className: 'dg-note', children: text(note) }),
  ] });
}

const diagram = (draw, { id, title, children, ...spec }) => jsxs('figure', { id, className: 'dg-fig not-content', children: [
  jsx('figcaption', { children: text(title) }),
  jsx('div', { className: 'dg-scroll', ...html(draw(spec)) }),
  children && jsx('div', { className: 'dg-note', children }),
] });

export const Flow = props => diagram(flow, props);
export const Sequence = props => diagram(seq, props);

export const Drawing = ({ of }) => jsx('div', { className: 'dg-scroll not-content', ...html(of) });

export const Cards = ({ children }) => jsx('div', { className: 'design-cards not-content', children });

export function DesignCard({ title, href, status, variant, children }) {
  return jsxs('div', { className: 'design-card not-content', children: [
    jsx('b', { children: link(href, title) }),
    jsx('div', { className: 'design-card-text', children }),
    status && jsx('span', { className: `design-badge ${variant}`, children: status }),
  ] });
}

export function Principle({ number, title, sample, children }) {
  return jsxs('div', { className: 'design-card not-content', children: [
    jsx('div', { ...html(sample) }),
    jsxs('b', { children: [jsx('span', { className: 'design-number', children: number }), title] }),
    jsx('div', { className: 'design-card-text', children }),
  ] });
}
