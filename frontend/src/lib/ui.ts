// UI-only state shared by several components: the one open popover, the
// in-app confirm dialog, the add-accounts dialog request, notices and the
// countdown clock.
import { readable, writable } from 'svelte/store';
import { accounts, openPopover } from './store';
import { timeMs } from './accounts';
import type { SortKey } from './accounts';

export type PopKind = 'menu' | 'fix' | 'proxy' | 'kinds' | 'cap' | 'settings' | 'sort' | 'notes';

/**
 * The open popover. `key` names the button that opened it (that button is
 * drawn filled while the popover is open); `row` is the account row that is
 * highlighted meanwhile.
 */
export interface PopState {
  key: string;
  kind: PopKind;
  anchor: HTMLElement;
  uids: string[];
  row?: string;
  /** fix: which field to show. */
  mode?: 'login' | 'proxy' | 'accept';
  /** Popover opened from the bulk bar (text says "N selected accounts"). */
  bulk?: boolean;
}

/** Opens p, or closes it when the same button opened the current one. */
export function togglePopover(p: PopState): void {
  openPopover.update((cur) => (cur && cur.key === p.key && cur.kind === p.kind ? null : p));
}

export function closePopover(): void {
  openPopover.set(null);
}

export interface ConfirmRequest {
  title: string;
  text: string;
  ok: string;
  danger?: boolean;
  /** Lines listed under the text (e.g. account names). */
  items?: string[];
  run: () => Promise<void> | void;
}

/** The in-app confirm dialog (Remove). */
export const confirmRequest = writable<ConfirmRequest | null>(null);

/** Set by the Add accounts / Import file buttons; the add dialog reads it. */
export const addDialog = writable<null | 'paste' | 'file'>(null);

/** Window narrower than the mockup's 1200 px (compact labels). */
export const narrow = readable(false, (set) => {
  const mq = window.matchMedia('(max-width: 1199px)');
  const update = () => set(mq.matches);
  update();
  mq.addEventListener('change', update);
  return () => mq.removeEventListener('change', update);
});

/** Moves the node to <body> so scroll areas never clip it. */
export function portal(node: HTMLElement): { destroy: () => void } {
  document.body.appendChild(node);
  return {
    destroy() {
      node.remove();
    },
  };
}

/** Accounts whose login is being re-checked (rows show it). */
export const checking = writable<Set<string>>(new Set());

/** A short message shown at the bottom of the window for a few seconds. */
export const notice = writable('');
let noticeTimer: ReturnType<typeof setTimeout> | undefined;
export function say(msg: string): void {
  notice.set(msg);
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => notice.set(''), 6000);
}

/**
 * Wall clock for countdowns: ticks every second only while some account
 * has a wait time in the future, otherwise it updates with the accounts.
 */
export const waitNow = readable(Date.now(), (set) => {
  let t: ReturnType<typeof setInterval> | null = null;
  const unsub = accounts.subscribe((list) => {
    const now = Date.now();
    const need = list.some((a) => timeMs(a.waitUntil) > now);
    if (need && !t) t = setInterval(() => set(Date.now()), 1000);
    if (!need && t) {
      clearInterval(t);
      t = null;
    }
    set(now);
  });
  return () => {
    unsub();
    if (t) clearInterval(t);
  };
});

/** Selected accounts that are shown in the list (what the bulk bar acts on). */
export const shownSelection = writable<string[]>([]);

/** Sort order of the account list. */
export const sortKey = writable<SortKey>('earned');
