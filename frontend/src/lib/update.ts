// The update under way (updateState) as the UI shows it: the lock on Run /
// Start / Add, the rows that start again after the update, and the words
// of the strip, the run panel and the live feed.
import { derived, readable } from 'svelte/store';
import type { Readable } from 'svelte/store';
import type { AccountView } from './api';
import { PENDING } from './accounts';
import { PROBLEM_STATES } from './kinds';
import { accounts, updateState } from './store';
import type { UpdState } from './store';

/** A row as shown: held = waits for the update; finishing = ends its job in hand first. */
export type RowView = AccountView & { held?: boolean; finishing?: boolean };

/**
 * Run all, Start and Add accounts are refused: always during the automatic
 * update, and once "Update now" has downloaded (while it downloads the
 * accounts keep running).
 */
export function isLocked(s: UpdState | null): boolean {
  return !!s && (s.mandatory || s.phase !== 'downloading');
}

export const updateLocked: Readable<boolean> = derived(updateState, isLocked);

/** The accounts as the list shows them while an update holds them. */
export const shownAccounts: Readable<RowView[]> = derived([accounts, updateState], ([list, s]) => {
  if (!isLocked(s)) return list;
  const restart = new Set(s?.restart || []);
  return list.map((a): RowView => {
    if (a.currentKind) return { ...a, finishing: true } as RowView;
    if (!restart.has(a.uid) || PROBLEM_STATES.has(a.state) || a.state === PENDING) return a;
    return {
      ...a, state: 'Paused', note: 'Starts again after the update', active: false,
      currentKind: '', currentTarget: '', progress: 0, held: true,
    } as RowView;
  });
});

/** Accounts that start again after the update (the ones needing a fix stay stopped, as with Run all). */
export const restartCount: Readable<number> = derived([accounts, updateState], ([list, s]) => {
  if (!s) return 0;
  const restart = new Set(s.restart || []);
  return list.filter((a) => restart.has(a.uid) && !PROBLEM_STATES.has(a.state) && a.state !== PENDING).length;
});

/** Seconds to the next download try, counted down here (0 outside retrying). */
export const retryLeft: Readable<number> = readable(0, (set) => {
  let t: ReturnType<typeof setInterval> | null = null;
  let cur: UpdState | null = null;
  const tick = () => set(cur ? Math.max(0, cur.retryInSec - Math.floor((Date.now() - cur.at) / 1000)) : 0);
  const unsub = updateState.subscribe((s) => {
    cur = s && s.phase === 'retrying' ? s : null;
    if (cur && !t) t = setInterval(tick, 1000);
    if (!cur && t) {
      clearInterval(t);
      t = null;
    }
    tick();
  });
  return () => {
    unsub();
    if (t) clearInterval(t);
  };
});

export function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}

/** "2 min", "45 s"; "" when the next try is due now. */
export function fmtRetry(sec: number): string {
  if (sec <= 0) return '';
  return sec >= 60 ? `${Math.ceil(sec / 60)} min` : `${sec} s`;
}

/** Bytes as "6.4" (MB, one decimal). */
export function fmtMB(bytes: number): string {
  return (Math.max(0, bytes) / 1048576).toFixed(1);
}

/** Release notes as list lines: one per line, bullets ("-", "*", "•") removed. */
export function noteLines(notes: string | undefined | null): string[] {
  return (notes || '')
    .split(/\r?\n/)
    .map((l) => l.trim().replace(/^[-*•]\s*/, '').trim())
    .filter(Boolean);
}

/** The top line of the live feed while an update is under way. */
export function feedRow(s: UpdState, locked: boolean, retry: number, restartN: number): { what: string; sub: string; amount: string; cls: '' | 'no' | 'wt' } {
  switch (s.phase) {
    case 'finishing':
      return {
        what: `Updating to ${s.version}`,
        sub: s.inFlight > 0 ? `no new tasks · ${s.inFlight} finishing` : 'no new tasks · stopping the accounts',
        amount: 'stopping',
        cls: 'wt',
      };
    case 'downloading':
      return {
        what: `Downloading update ${s.version}`,
        sub: locked ? 'all tasks finished and reported' : 'accounts keep running',
        amount: s.totalBytes > 0 ? `${s.percent}%` : '…',
        cls: 'wt',
      };
    case 'installing':
      return {
        what: `Installing ${s.version}`,
        sub: restartN > 0 ? 'accounts start again after reopen' : 'the tool reopens by itself',
        amount: 'install',
        cls: 'wt',
      };
  }
  const r = fmtRetry(retry);
  return { what: 'Update download failed', sub: r ? `retrying in ${r}` : 'retrying now', amount: 'retry', cls: 'no' };
}
