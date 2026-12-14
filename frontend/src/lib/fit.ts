// A Svelte action for a big one-line number with its unit: the font steps
// down 2 px at a time from the CSS size until the whole line (number and
// unit) fits the box, so the unit is never cut. A line that fits keeps the
// CSS size untouched (no inline style). If even the smallest size does not
// fit, the element gets the class "wrap" (the unit can then go under the
// number). Runs again when the text or the box width changes and when the
// web fonts finish loading.

export interface FitOptions {
  /** Changes whenever the text changes (the shown string). */
  key: string;
  /** Smallest font size in px. */
  min: number;
}

export function fitText(node: HTMLElement, opts: FitOptions): { update(o: FitOptions): void; destroy(): void } {
  let o = opts;
  let width = -1;

  function fit(): void {
    node.style.fontSize = '';
    node.classList.remove('wrap');
    let size = parseFloat(getComputedStyle(node).fontSize);
    while (node.scrollWidth > node.clientWidth && size - 2 >= o.min) {
      size -= 2;
      node.style.fontSize = `${size}px`;
    }
    if (node.scrollWidth > node.clientWidth) node.classList.add('wrap');
    width = node.clientWidth;
  }

  const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(() => {
    if (node.clientWidth !== width) fit();
  });
  ro?.observe(node);
  fit();
  document.fonts?.ready.then(fit).catch(() => {});

  return {
    update(next: FitOptions): void {
      const changed = next.key !== o.key || next.min !== o.min;
      o = next;
      // After Svelte has written the new text; still before the next paint.
      if (changed) queueMicrotask(fit);
    },
    destroy(): void {
      ro?.disconnect();
    },
  };
}
