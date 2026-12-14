// Labels and rules for account rows, the detail panel and the live feed.
import type { AccountView, FeedEvent } from './api';
import { PROBLEM_STATES } from './kinds';

export type Tab = 'all' | 'running' | 'pending' | 'attention' | 'off';
export type SortKey = 'earned' | 'name' | 'status';

export const TABS: { id: Tab; label: string; short: string }[] = [
  { id: 'all', label: 'All', short: 'All' },
  { id: 'running', label: 'Running', short: 'Running' },
  { id: 'pending', label: 'Pending review', short: 'Pending' },
  { id: 'attention', label: 'Needs attention', short: 'Attention' },
  { id: 'off', label: 'Off', short: 'Off' },
];

export const SORTS: { id: SortKey; label: string }[] = [
  { id: 'earned', label: 'Earned today' },
  { id: 'name', label: 'Name' },
  { id: 'status', label: 'Status' },
];

export const PENDING = 'Pending review';
export const NOT_ACCEPTED = 'Not accepted';
/** The login works but belongs to another Facebook account (fixed with a new login). */
export const WRONG_ACCOUNT = 'Wrong account';
const LOGIN_DEAD = new Set(['Token expired', 'Cookie expired', 'Checkpoint']);

export function isProblem(a: AccountView): boolean {
  return PROBLEM_STATES.has(a.state);
}

export function isLoginDead(a: AccountView): boolean {
  return LOGIN_DEAD.has(a.state);
}

/** The account needs a new token or cookie: an expired login or someone else's. */
export function needsLogin(a: AccountView): boolean {
  return isLoginDead(a) || a.state === WRONG_ACCOUNT;
}

/** Which tab an account belongs to (the tabs other than All split the list; 'all' = no other tab). */
export function tabOf(a: AccountView): Tab {
  // Held by the update: neither running nor off (it starts again after the
  // update), so it is only counted under All.
  if (isHeld(a)) return 'all';
  if (a.state === PENDING) return 'pending';
  if (isProblem(a)) return 'attention';
  if (a.active) return 'running';
  return 'off';
}

/** The row button: ■ for accounts with a run loop, ▶ for stopped ones. */
export type RowAction = 'stop' | 'start' | 'pending' | 'fix';

export function rowAction(a: AccountView): RowAction {
  if (isProblem(a)) return 'fix';
  if (a.state === PENDING) return 'pending';
  return a.active ? 'stop' : 'start';
}

/** What the Fix button opens for a broken account. */
export function fixMode(a: AccountView): 'login' | 'proxy' | 'accept' {
  if (a.state === 'Proxy failed') return 'proxy';
  if (a.state === NOT_ACCEPTED) return 'accept';
  return 'login';
}

/** The row waits for the update to end (lib/update.ts): grey, not a warning. */
function isHeld(a: AccountView): boolean {
  return !!(a as { held?: boolean }).held;
}

/** Colour of the status dot on the avatar. */
export function dotClass(a: AccountView): string {
  if (isHeld(a)) return '';
  if (isProblem(a)) return 'x';
  if (a.state === 'Running') return 'r';
  if (a.state === 'Waiting' || a.state === 'Paused') return 'w';
  return '';
}

export function pillClass(a: AccountView): string {
  if (isHeld(a)) return '';
  if (isProblem(a)) return 'x';
  if (a.state === PENDING) return 'p';
  if (a.state === 'Running') return 'r';
  if (a.state === 'Waiting' || a.state === 'Paused') return 'w';
  return '';
}

/** Seconds left until t (RFC 3339), or 0. */
export function secondsLeft(t: unknown, nowMs: number): number {
  const ms = timeMs(t);
  if (!ms) return 0;
  return Math.max(0, Math.ceil((ms - nowMs) / 1000));
}

/** Milliseconds of an RFC 3339 time; 0 for the Go zero time or bad input. */
export function timeMs(t: unknown): number {
  if (typeof t !== 'string' || !t || t.startsWith('0001-')) return 0;
  const ms = Date.parse(t);
  return isFinite(ms) ? ms : 0;
}

export function pillText(a: AccountView, nowMs: number): string {
  if (a.state === 'Waiting') {
    const s = secondsLeft(a.waitUntil, nowMs);
    return s > 0 ? `Waiting ${fmtWait(s)}` : 'Waiting';
  }
  if (a.state === 'Ready' && a.active && a.note === 'Queued') return 'Queued';
  return a.state || 'Ready';
}

/** "14s", "9m 05s", "42m", "9h 59m", "23h": at most 6 characters so the pill fits. */
export function fmtWait(s: number): string {
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 10) return `${m}m ${String(s % 60).padStart(2, '0')}s`;
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  return h < 10 ? `${h}h ${m % 60}m` : `${h}h`;
}

const REACTION_ICONS: Record<string, string> = {
  like: '👍', love: '❤', care: '🤗', haha: '😆', wow: '😮', sad: '😢', angry: '😡',
};

/** Short job name for rows: "Follow", "Reaction ❤", … */
export function kindLabel(kind: string): string {
  if (REACTION_ICONS[kind]) return `Reaction ${REACTION_ICONS[kind]}`;
  switch (kind) {
    case 'follow': return 'Follow';
    case 'like_page': return 'Like page';
    case 'commentfb': return 'Comment';
    case 'share': return 'Share';
    case 'join_group': return 'Join group';
    case 'review_page': return 'Review page';
  }
  return kind || 'Job';
}

/** Second line of a row's status. */
export function statusLine(a: AccountView): string {
  switch (a.state) {
    case 'Token expired': return 'Paste a new token to keep earning';
    case 'Cookie expired': return 'Paste a new cookie to keep earning';
    case 'Checkpoint': return 'Facebook asks to confirm this account';
    case 'Proxy failed': return a.note || 'The proxy did not answer';
    case NOT_ACCEPTED: return a.note || 'like4likes did not accept this account';
    case WRONG_ACCOUNT: return a.note || 'This login belongs to another Facebook account';
    case PENDING: return a.note || 'like4likes is reviewing this account';
    case 'Waiting': return a.note || 'No jobs for this account right now';
    case 'Paused': return a.note || 'Paused';
    case 'Off': return 'Turned off';
  }
  if (a.active) return a.note === 'Queued' ? 'Waiting for a free slot' : a.note || 'Looking for the next job';
  return 'Waiting for Run';
}

/** "Jessica Morgan" → "Jessica M." */
export function shortName(name: string): string {
  const parts = (name || '').trim().split(/\s+/).filter(Boolean);
  if (parts.length < 2) return parts[0] || 'Account';
  return `${parts[0]} ${parts[parts.length - 1][0].toUpperCase()}.`;
}

export function initials(name: string): string {
  const parts = (name || '').split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  if (parts.length >= 2) return (parts[0][0] + parts[parts.length - 1][0]).toUpperCase();
  return (parts[0] || '?').slice(0, 2).toUpperCase();
}

const AVATAR_COLOURS = ['#6a4cf0', '#0e7490', '#b45309', '#5c5a82', '#cc2a48', '#7a4300', '#0f7a4f', '#9333ea', '#2563eb', '#be185d'];

/** A stable avatar colour per account. */
export function avatarColour(uid: string): string {
  let h = 0;
  for (let i = 0; i < uid.length; i++) h = (h * 31 + uid.charCodeAt(i)) >>> 0;
  return AVATAR_COLOURS[h % AVATAR_COLOURS.length];
}

/** Full proxy text (detail panel, row tooltip). */
export function proxyLong(a: AccountView): string {
  const label = a.proxyLabel || 'Direct';
  if (label === 'Direct') return 'Direct · your IP';
  return a.state === 'Proxy failed' ? `${label} · not responding` : label;
}

/**
 * Proxy cell of a row: the host only, so an IPv4 proxy always fits (the
 * type and "not responding" are in the tooltip and the status line);
 * "Direct · your IP" as in the mockup when there is room.
 */
export function proxyShort(a: AccountView, compact = false): string {
  const label = a.proxyLabel || 'Direct';
  if (label === 'Direct') return compact ? 'Direct' : 'Direct · your IP';
  return label.startsWith('SOCKS5 · ') ? label.slice(9) : label;
}

const STATUS_ORDER = ['Running', 'Waiting', 'Paused', 'Ready', PENDING, 'Token expired', 'Cookie expired', 'Checkpoint', WRONG_ACCOUNT, 'Proxy failed', NOT_ACCEPTED, 'Off'];

export function sortAccounts(list: AccountView[], key: SortKey): AccountView[] {
  const byName = (a: AccountView, b: AccountView) => (a.name || a.uid).localeCompare(b.name || b.uid) || a.uid.localeCompare(b.uid);
  const out = [...list];
  if (key === 'name') return out.sort(byName);
  if (key === 'status') {
    const rank = (a: AccountView) => {
      const i = STATUS_ORDER.indexOf(a.state);
      return (i < 0 ? STATUS_ORDER.length : i) - (a.active ? 0.5 : 0);
    };
    return out.sort((a, b) => rank(a) - rank(b) || byName(a, b));
  }
  return out.sort((a, b) => (b.earnedToday || 0) - (a.earnedToday || 0) || byName(a, b));
}

export function matches(a: AccountView, q: string): boolean {
  if (!q) return true;
  const s = q.trim().toLowerCase();
  return (a.name || '').toLowerCase().includes(s) || a.uid.toLowerCase().includes(s);
}

// ---- live feed ----

export interface FeedLine {
  time: string;
  who: string;
  what: string;
  sub: string;
  amount: string;
  cls: '' | 'no' | 'wt';
}

const VERBS: Record<string, string> = {
  follow: 'followed a profile',
  like_page: 'liked a page',
  commentfb: 'commented on a post',
  share: 'shared a post',
  join_group: 'joined a group',
  review_page: 'reviewed a page',
};

export function hhmm(t: unknown): string {
  const ms = timeMs(t);
  if (!ms) return '';
  const d = new Date(ms);
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function splitNote(note: string): [string, string] {
  const i = note.indexOf(': ');
  return i < 0 ? [note, ''] : [note.slice(0, i), note.slice(i + 2)];
}

export function feedLine(e: FeedEvent, fmt: (n: number) => string): FeedLine {
  const base = { time: hhmm(e.At), who: shortName(e.Name || e.UID) };
  switch (e.Type) {
    case 'done': {
      const what = REACTION_ICONS[e.Kind] ? `reacted ${REACTION_ICONS[e.Kind]} to a post` : VERBS[e.Kind] || 'finished a job';
      return { ...base, what, sub: e.Target, amount: fmt(e.Amount), cls: '' };
    }
    case 'failed':
      return { ...base, what: 'could not finish', sub: e.Note || kindLabel(e.Kind), amount: 'failed', cls: 'no' };
    case 'skipped':
      return { ...base, what: 'skipped a job', sub: e.Note || kindLabel(e.Kind), amount: 'skipped', cls: 'wt' };
    case 'wait': {
      const [state, rest] = splitNote(e.Note);
      const what = state === PENDING ? 'is under review' : state === 'Paused' ? 'was paused' : 'is waiting';
      return { ...base, what, sub: rest, amount: 'wait', cls: 'wt' };
    }
  }
  const [head, rest] = splitNote(e.Note || '');
  const problem = PROBLEM_STATES.has(head);
  return {
    ...base,
    what: problem ? 'stopped' : head ? head.charAt(0).toLowerCase() + head.slice(1) : 'changed',
    sub: problem ? `${head} · ${rest}` : rest,
    amount: problem ? 'stopped' : '',
    cls: problem ? 'no' : 'wt',
  };
}

/** One line for the detail panel's recent jobs. */
export function jobLine(e: FeedEvent): string {
  const k = kindLabel(e.Kind);
  if (e.Type === 'done') {
    if (REACTION_ICONS[e.Kind]) return `Reacted ${REACTION_ICONS[e.Kind]} ${e.Target}`;
    switch (e.Kind) {
      case 'follow': return `Followed ${e.Target}`;
      case 'like_page': return `Liked page ${e.Target}`;
      case 'commentfb': return `Commented on ${e.Target}`;
      case 'share': return `Shared ${e.Target}`;
    }
    return `${k} ${e.Target}`;
  }
  if (e.Type === 'failed') return `${k} failed: ${e.Note || 'unknown reason'}`;
  return `${k} skipped: ${e.Note || 'no reason given'}`;
}
