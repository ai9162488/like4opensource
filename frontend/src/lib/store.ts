// App state as Svelte stores, fed by State() and the Go events
// (status, global, feed, confirm-quit).
import { get, readable, writable } from 'svelte/store';
import { api, errText, onEvent } from './api';
import type { AccountView, DayStats, FeedEvent, GlobalView, Profile, Release, Settings, UIState, UpdateState } from './api';
import { PROBLEM_STATES } from './kinds';
import type { PopState } from './ui';

export type Route = 'loading' | 'connect' | 'main';

const FEED_CAP = 500;

export const route = writable<Route>('loading');
export const version = writable('');
export const connected = writable(false);
export const profile = writable<Profile>({ Username: '', Balance: 0, Currency: '' } as Profile);
export const settings = writable<Settings | null>(null);
export const settingsError = writable('');
export const accounts = writable<AccountView[]>([]);
export const today = writable<DayStats>(emptyDay());
export const feedEvents = writable<FeedEvent[]>([]);
export const running = writable(false);
/** When the current run started (client clock; the backend does not keep it). */
export const runningSince = writable<number | null>(null);
export const globalBlock = writable('');
/** like4likes refused the saved token: the connect screen asks for a new one. */
export const refused = writable(false);
/** A newer release found by the update check (null when this is the latest). */
export const update = writable<Release | null>(null);

/** The update under way ("updateState"), with when this phase was first seen (client clock). */
export interface UpdState extends UpdateState {
  /** When this payload arrived (retry countdown). */
  at: number;
  /** When the phase began. */
  phaseAt: number;
}
/** null when no update is under way. */
export const updateState = writable<UpdState | null>(null);
export const blockUntil = writable<string>('');
export const selection = writable<Set<string>>(new Set());
export const focusUID = writable<string | null>(null);
/** The one open popover (see ui.ts); null when none is open. */
export const openPopover = writable<PopState | null>(null);
/** Set when the window is closed while accounts are active; the UI asks "Stop and exit?". */
export const confirmQuit = writable(false);

/** Wall clock, ticking every 15 s (hour bars, run time, day change). */
export const now = readable(new Date(), (set) => {
  const t = setInterval(() => set(new Date()), 15000);
  return () => clearInterval(t);
});

export function emptyDay(): DayStats {
  return { total: 0, done: 0, failed: 0, skipped: 0, byHour: new Array(24).fill(0), byUid: {}, jobsByUid: {} } as DayStats;
}

/** Same filter as runnableLocked in app.go: enabled, real id, no problem state. */
export function isRunnable(a: AccountView): boolean {
  return a.enabled && !a.unverified && !PROBLEM_STATES.has(a.state);
}

// ---- event wiring ----

let started = false;
let statusSeq = 0;
let globalSeq = 0;
let updateSeq = 0;
let updStateSeq = 0;
let feedBuffer: FeedEvent[] | null = null;
let inflight: Promise<void> | null = null;

/** Subscribes to the Go events, then loads the full state. Call once. */
export async function initStore(): Promise<void> {
  if (started) return;
  started = true;
  // Subscribe first so nothing is missed while State() is on its way.
  onEvent<AccountView[]>('status', (rows) => {
    statusSeq++;
    applyAccounts(rows || []);
  });
  onEvent<GlobalView>('global', (g) => {
    globalSeq++;
    applyGlobal(g);
  });
  onEvent<FeedEvent>('feed', (ev) => {
    if (!ev) return;
    if (feedBuffer) feedBuffer.push(ev);
    feedEvents.update((list) => [ev, ...list].slice(0, FEED_CAP));
  });
  onEvent('confirm-quit', () => confirmQuit.set(true));
  onEvent<Release | null>('update', (rel) => {
    updateSeq++;
    update.set(rel && rel.version ? rel : null);
  });
  onEvent<UpdateState | null>('updateState', (s) => {
    updStateSeq++;
    applyUpdState(s);
  });

  let day = dayKey(new Date());
  now.subscribe((d) => {
    const k = dayKey(d);
    if (k !== day) {
      day = k;
      // Today's totals are only pushed while accounts change; reload at midnight.
      refresh().catch(() => {});
    }
  });

  await refresh();
}

/** Reloads everything with State(); newer events received meanwhile win. */
export function refresh(): Promise<void> {
  if (inflight) return inflight;
  inflight = load().finally(() => {
    inflight = null;
  });
  return inflight;
}

async function load(): Promise<void> {
  const s0 = statusSeq;
  const g0 = globalSeq;
  const u0 = updateSeq;
  const us0 = updStateSeq;
  feedBuffer = [];
  let st: UIState;
  try {
    st = await api.state();
  } catch (e) {
    feedBuffer = null;
    throw e;
  }
  const buffered = feedBuffer || [];
  feedBuffer = null;

  version.set(st.version || '');
  if (updateSeq === u0) update.set(st.update && st.update.version ? st.update : null);
  if (updStateSeq === us0) applyUpdState(st.updateState);
  if (savesPending === 0) settings.set(normalizeSettings(st.settings));
  if (statusSeq === s0) applyAccounts(st.accounts || []);
  if (globalSeq === g0) {
    applyGlobal({
      connected: st.connected,
      profile: st.profile,
      globalBlock: st.globalBlock,
      blockUntil: st.blockUntil,
      running: st.running,
      today: st.today,
      refused: !!st.refused,
    });
  }
  // Events that arrived during the call go on top unless State() has them already.
  const base = st.feed || [];
  const seen = new Set(base.slice(0, 100).map(feedKey));
  const extra = buffered.filter((e) => !seen.has(feedKey(e))).reverse();
  feedEvents.set([...extra, ...base].slice(0, FEED_CAP));
}

function feedKey(e: FeedEvent): string {
  return [e.At, e.UID, e.Type, e.Kind, e.Target, e.Note, e.Amount].join('|');
}

function dayKey(d: Date): string {
  return `${d.getFullYear()}-${d.getMonth()}-${d.getDate()}`;
}

function applyUpdState(s: UpdateState | null | undefined): void {
  if (!s || !s.phase) {
    updateState.set(null);
    return;
  }
  const prev = get(updateState);
  const now = Date.now();
  const same = !!prev && prev.phase === s.phase;
  updateState.set({
    ...s,
    restart: Array.isArray(s.restart) ? s.restart : [],
    at: now,
    phaseAt: same && prev ? prev.phaseAt : now,
  } as UpdState);
}

function applyAccounts(rows: AccountView[]): void {
  accounts.set(rows);
  const uids = new Set(rows.map((a) => a.uid));
  const sel = get(selection);
  if ([...sel].some((u) => !uids.has(u))) {
    selection.set(new Set([...sel].filter((u) => uids.has(u))));
  }
  const f = get(focusUID);
  if (f && !uids.has(f)) focusUID.set(null);
}

function applyGlobal(g: GlobalView): void {
  if (!g) return;
  connected.set(!!g.connected);
  profile.set(g.profile || ({ Username: '', Balance: 0, Currency: '' } as Profile));
  globalBlock.set(g.globalBlock || '');
  blockUntil.set(g.blockUntil || '');
  today.set(normalizeDay(g.today));
  setRunning(!!g.running);
  refused.set(!g.connected && !!g.refused);
  const r = get(route);
  if (!g.connected) route.set('connect');
  else if (r === 'loading') route.set('main');
}

function setRunning(r: boolean): void {
  if (r && !get(running)) runningSince.set(Date.now());
  if (!r) runningSince.set(null);
  running.set(r);
}

function normalizeDay(d: DayStats | null | undefined): DayStats {
  const e = emptyDay();
  if (!d) return e;
  return {
    ...e,
    ...d,
    byHour: Array.isArray(d.byHour) && d.byHour.length === 24 ? d.byHour : e.byHour,
    byUid: d.byUid || {},
    jobsByUid: d.jobsByUid || {},
  } as DayStats;
}

// ---- settings ----

/** Mirrors the clamps of SaveSettings in app.go so the UI never shows a value that is not stored. */
export function normalizeSettings(s: Settings): Settings {
  const int = (v: unknown, d: number) => (typeof v === 'number' && isFinite(v) ? Math.round(v) : d);
  const parallel = Math.min(Math.max(int(s?.parallel, 5), 1), 50);
  const delayMinSec = Math.max(int(s?.delayMinSec, 8), 0);
  const delayMaxSec = Math.max(int(s?.delayMaxSec, 15), delayMinSec);
  return {
    apiToken: s?.apiToken || '',
    theme: s?.theme === 'light' ? 'light' : 'dark',
    parallel,
    delayMinSec,
    delayMaxSec,
    dailyCap: Math.max(int(s?.dailyCap, 60), 0),
    kinds: Array.isArray(s?.kinds) ? [...s.kinds] : [],
    proxyFallback: s?.proxyFallback === 'list' ? 'list' : 'direct',
  } as Settings;
}

let savesPending = 0;
let chain: Promise<void> = Promise.resolve();
let queued: Promise<void> | null = null;

/**
 * Applies a change to the settings at once and saves the full settings object.
 * Saves run one at a time; edits made while a save waits are sent with it.
 * Never rejects: a failed save sets settingsError and reloads the stored values.
 */
export function saveSettings(patch: Partial<Settings>): Promise<void> {
  const cur = get(settings);
  if (!cur) return Promise.resolve();
  settings.set(normalizeSettings({ ...cur, ...patch } as Settings));
  settingsError.set('');
  if (queued) return queued;
  savesPending++;
  const done = chain
    .then(() => {
      queued = null;
      const s = get(settings);
      return s ? api.saveSettings(s) : undefined;
    })
    .then(
      () => {
        savesPending--;
      },
      async (e) => {
        savesPending--;
        settingsError.set(errText(e));
        // Show what is really stored.
        try {
          const st = await api.state();
          if (savesPending === 0) settings.set(normalizeSettings(st.settings));
        } catch {
          /* keep the local values */
        }
      },
    );
  queued = done;
  chain = done;
  return done;
}

// ---- actions shared by several components ----

export async function disconnect(): Promise<void> {
  await api.disconnect();
  refused.set(false);
  selection.set(new Set());
  focusUID.set(null);
  openPopover.set(null);
  route.set('connect');
}
