// The handle between two parts side by side (Resize handle), which its viewer drags to give one more room, such as the
// Files card beside a diff.

import { h } from "./dom.js";

// arrowStep is how far one press of an arrow moves the handle, in pixels.
const arrowStep = 16;

// resizeHandle is the handle that sets the width of the part before it, named label for assistive technology. range()
// answers that part's least, greatest and current width in pixels ({ min, max, width }); resize(width) shows it at a
// width within them, kept(width) keeps the one its viewer settled on, and reset() goes back to the width it had at
// first. A drag, the arrows, Home and End move it, and a double click resets it.
export function resizeHandle(label, { range, resize, kept, reset }) {
  let drag = null;
  // describe tells assistive technology where the handle is. It can only be measured once the page shows it.
  const describe = () => {
    const { min, max, width } = range();
    for (const [name, value] of [["min", min], ["max", max], ["now", width]]) handle.setAttribute("aria-value" + name, String(Math.round(value)));
  };
  const move = (to) => {
    const { min, max } = range();
    const width = Math.round(Math.max(min, Math.min(max, to)));
    resize(width);
    describe();
    return width;
  };
  const drop = () => {
    if (!drag) return;
    if (drag.width !== null) kept(drag.width);
    drag = null;
    handle.classList.remove("resize-handle-dragged");
  };
  const handle = h("div", { class: "resize-handle", role: "separator", tabindex: "0", title: "Drag to resize", "aria-orientation": "vertical", "aria-label": label,
    onfocus: describe,
    onpointerdown: (e) => {
      if (e.button !== 0) return;
      // The handle hears the whole drag, over a rendered document's frame too.
      handle.setPointerCapture(e.pointerId);
      drag = { from: e.clientX - range().width, width: null };
      handle.classList.add("resize-handle-dragged");
    },
    onpointermove: (e) => {
      if (drag) drag.width = move(e.clientX - drag.from);
    },
    onlostpointercapture: drop,
    ondblclick: () => { reset(); describe(); },
    onkeydown: (e) => {
      const { min, max, width } = range();
      const to = { ArrowLeft: width - arrowStep, ArrowRight: width + arrowStep, Home: min, End: max }[e.key];
      if (to === undefined) return;
      e.preventDefault();
      kept(move(to));
    } }, h("span", { class: "resize-handle-grip" }));
  return handle;
}
