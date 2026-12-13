<script lang="ts">
  // A floating box with an arrow pointing at the button that opened it.
  // Rendered in <body> (never clipped by a scroll area) and re-placed every
  // frame, so it follows its button when rows move. Opens below; flips up
  // when there is not enough room. Closes on Esc, on a click outside, or when
  // its button disappears.
  import { createEventDispatcher, onDestroy, onMount } from 'svelte';
  import { portal } from '../lib/ui';

  export let anchor: HTMLElement;
  export let variant: 'pop' | 'menu' = 'pop';
  export let width = 320;
  /** start: arrow near the left edge; end: right edge near the frame's right edge. */
  export let align: 'start' | 'end' = 'end';
  /** Measure from the closest [data-pop-frame] (a row or the bulk bar) instead of the button. */
  export let useFrame = true;
  /** end-aligned with a frame: the popover's right edge sits this far inside the frame. */
  export let inset = 8;
  /** Distance from the frame's edge; negative values overlap the frame. */
  export let gap = -12;
  export let label = '';

  const dispatch = createEventDispatcher<{ close: void }>();
  const ARROW = 6; // half the arrow box
  const TOP_LIMIT = 52; // keep clear of the title bar

  let node: HTMLElement;
  let x = 0;
  let y = 0;
  let ax = 20;
  let up = false;
  let shown = false;
  let raf = 0;
  let last = '';

  function place(): void {
    raf = requestAnimationFrame(place);
    if (!anchor || !anchor.isConnected) {
      dispatch('close');
      return;
    }
    const a = anchor.getBoundingClientRect();
    if (a.width === 0 && a.height === 0) {
      dispatch('close');
      return;
    }
    const frame = useFrame ? (anchor.closest('[data-pop-frame]') as HTMLElement | null) : null;
    const f = frame ? frame.getBoundingClientRect() : a;
    const g = frame ? gap : 12;
    const W = window.innerWidth;
    const H = window.innerHeight;
    const h = node.offsetHeight;
    const cx = a.left + a.width / 2;

    let left = align === 'start' ? cx - 27 : (frame ? f.right - inset : a.right + 3) - width;
    left = Math.min(Math.max(8, left), W - width - 8);

    const downTop = f.bottom + g;
    const upBottom = f.top - g;
    const below = H - 8 - downTop;
    const above = upBottom - TOP_LIMIT;
    const goUp = h > below && above > below;
    let top = goUp ? upBottom - h : downTop;
    top = Math.max(TOP_LIMIT, Math.min(top, H - 8 - h));
    // The arrow box sits inside the 1 px border; centre it on the button.
    const arrow = Math.min(Math.max(cx - left - 1 - ARROW, 12), width - 14 - 2 * ARROW);

    const key = `${left}|${top}|${arrow}|${goUp}`;
    if (key !== last) {
      last = key;
      x = left;
      y = top;
      ax = arrow;
      up = goUp;
    }
    shown = true;
  }

  function outside(e: MouseEvent): void {
    const t = e.target as Node | null;
    if (!t || node.contains(t) || (anchor && anchor.contains(t))) return;
    // Clicks inside a dialog opened from the popover do not close it.
    if ((t as HTMLElement).closest?.('[data-keep-popover]')) return;
    dispatch('close');
  }

  function key(e: KeyboardEvent): void {
    if (e.key === 'Escape') {
      e.stopPropagation();
      dispatch('close');
    }
  }

  onMount(() => {
    place();
    window.addEventListener('mousedown', outside, true);
    window.addEventListener('contextmenu', outside, true);
    window.addEventListener('keydown', key, true);
  });

  onDestroy(() => {
    cancelAnimationFrame(raf);
    window.removeEventListener('mousedown', outside, true);
    window.removeEventListener('contextmenu', outside, true);
    window.removeEventListener('keydown', key, true);
  });
</script>

<div
  use:portal
  bind:this={node}
  class="float {variant}"
  class:up
  class:shown
  role="dialog"
  aria-label={label}
  style="left:{x}px;top:{y}px;width:{width}px"
>
  <i class="arr" style="left:{ax}px" />
  <slot />
</div>

<style>
  .float {
    position: fixed; z-index: 50; visibility: hidden; background: var(--s1); border: 1px solid var(--pr); color: var(--tx2);
    font-family: var(--f-body); font-size: 13px; line-height: 1.5; user-select: none;
  }
  .float.shown { visibility: visible; }
  .pop { padding: 14px; border-radius: 12px; box-shadow: 0 24px 50px -18px rgba(0, 0, 0, .6); font-size: 12.5px; }
  .menu { padding: 6px; border-radius: 11px; box-shadow: 0 20px 40px -16px rgba(0, 0, 0, .55); }
  .arr {
    position: absolute; width: 12px; height: 12px; background: var(--s1); border: 1px solid var(--pr);
    border-width: 0 1px 1px 0; top: -7px; transform: rotate(225deg);
  }
  .up .arr { top: auto; bottom: -7px; transform: rotate(45deg); }
</style>
