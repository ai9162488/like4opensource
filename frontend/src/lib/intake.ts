// A mirror of internal/intake (Go) used only to colour the paste box: it finds
// the token, cookie and proxy in each line exactly where the Go parser does,
// with the same rules. The Go side stays the only judge of what is added.

export type Format =
  | 'auto'
  | 'token|proxy'
  | 'cookie|proxy'
  | 'uid|password|2fa|cookie|token|proxy'
  | 'email|password|cookie|proxy'
  | 'custom';

/**
 * Go customRoles. password, 2fa and email only name a column: like skip, the
 * parser reads past them and nothing in them is stored.
 */
export type Role = 'token' | 'cookie' | 'proxy' | 'uid' | 'password' | '2fa' | 'email' | 'skip';
export const ROLES: Role[] = ['token', 'cookie', 'proxy', 'uid', 'password', '2fa', 'email', 'skip'];
/** Go MaxCustomColumns: the most columns a custom order may name. */
export const MAX_COLUMNS = 12;

/** t = token, c = cookie, x = proxy (the mockup's class names). */
export type SpanKind = 't' | 'c' | 'x';
export interface Span {
  start: number;
  end: number;
  kind: SpanKind;
}

export interface LineInfo {
  spans: Span[];
  /** Login kind seen in the line, even when the line is not valid. */
  login: '' | 'token' | 'cookie';
  /** c_user value of a cookie in the line ("" when none). */
  cUser: string;
  /** First characters of the token (for lines without an id). */
  tokenHead: string;
}

const EXPLICIT: Record<string, Role[]> = {
  'token|proxy': ['token', 'proxy'],
  'cookie|proxy': ['cookie', 'proxy'],
  'uid|password|2fa|cookie|token|proxy': ['uid', 'skip', 'skip', 'cookie', 'token', 'proxy'],
  'email|password|cookie|proxy': ['skip', 'skip', 'cookie', 'proxy'],
};

// Go's RE2 \s is [\t\n\f\r ]; JS \s is wider, so the class is spelled out.
const WS = '\\t\\n\\f\\r ';
const TOKEN = /EAA[A-Za-z0-9]{20,}/;
const UID = /^\d{5,20}$/;
const COOKIE_PREFIX = new RegExp(`^[${WS}]*cookie[${WS}]*:[${WS}]*`, 'i');
const HARD_SPLIT = /[|\t]/g;
const SOFT_SPLIT = new RegExp(`[|\\t,;${WS}]+`, 'g');
const PAIR_RUN = new RegExp(
  `[A-Za-z0-9_.\\-]+=[^;${WS}|,"]*(?:(?:;[ ]*|[ ]+)[A-Za-z0-9_.\\-]+=[^;${WS}|,"]*)*`,
  'g',
);
const IPV4 = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/;

/** A piece of the raw line: [start, end) offsets into it. */
interface Piece {
  start: number;
  end: number;
}

const isSpace = (c: string): boolean => /\s/.test(c);

function trimRange(s: string, p: Piece, chars: (c: string) => boolean): Piece {
  let { start, end } = p;
  while (start < end && chars(s[start])) start++;
  while (end > start && chars(s[end - 1])) end--;
  return { start, end };
}

const text = (s: string, p: Piece): string => s.slice(p.start, p.end);

/** Go stripWrap: drop quotes around the whole line (only when unique). */
function stripWrap(s: string, p: Piece): Piece {
  for (;;) {
    p = trimRange(s, p, isSpace);
    const q = s[p.start];
    if (p.end - p.start >= 2 && (q === '"' || q === "'") && s[p.end - 1] === q && !text(s, { start: p.start + 1, end: p.end - 1 }).includes(q)) {
      p = { start: p.start + 1, end: p.end - 1 };
      continue;
    }
    return p;
  }
}

/** Go trimQuotes: quotes and spaces off both ends of a field. */
const trimQuotes = (s: string, p: Piece): Piece => trimRange(s, p, (c) => c === '"' || c === "'" || c === ' ' || c === '\t');

/** Go cleanCookie, as a range. */
function cleanCookie(s: string, p: Piece): Piece {
  p = trimQuotes(s, p);
  const m = COOKIE_PREFIX.exec(text(s, p));
  if (m) p = { start: p.start + m[0].length, end: p.end };
  p = trimRange(s, p, isSpace);
  return trimRange(s, p, (c) => c === ';' || c === ' ' || c === '\t' || c === '"' || c === "'");
}

function cookieValue(cookie: string, key: string): string | null {
  for (const part of cookie.split(';')) {
    const t = part.trim();
    const i = t.indexOf('=');
    if (i >= 0 && t.slice(0, i) === key) return t.slice(i + 1);
  }
  return null;
}

/** Splits p on a global regex; returns the fields between matches. */
function split(s: string, p: Piece, re: RegExp): Piece[] {
  const out: Piece[] = [];
  const sub = text(s, p);
  re.lastIndex = 0;
  let from = 0;
  for (let m = re.exec(sub); m; m = re.exec(sub)) {
    if (m[0].length === 0) {
      re.lastIndex++;
      continue;
    }
    out.push({ start: p.start + from, end: p.start + m.index });
    from = m.index + m[0].length;
  }
  out.push({ start: p.start + from, end: p.end });
  return out;
}

function isIP(h: string): boolean {
  if (IPV4.test(h)) return true;
  if (!h.includes(':') || !/^[0-9A-Fa-f:.]+$/.test(h)) return false;
  try {
    new URL(`http://[${h}]/`);
    return true;
  } catch {
    return false;
  }
}

interface ProxySpec {
  host: string;
  scheme: boolean;
}

/** Go netx.ParseProxy: null when the text is not a valid proxy. */
export function parseProxy(raw: string): ProxySpec | null {
  let s = raw.trim();
  if (s === '') return null;
  let scheme = false;
  const si = s.indexOf('://');
  if (si >= 0) {
    const sc = s.slice(0, si).toLowerCase();
    if (sc !== 'http' && sc !== 'socks5') return null;
    s = s.slice(si + 3).replace(/\/$/, '');
    scheme = true;
  }
  let hostPort = s;
  let credsBefore = false;
  const at = s.lastIndexOf('@');
  if (at >= 0) {
    // strings.Cut(auth, ":"): user and password before the "@".
    const auth = s.slice(0, at);
    const c = auth.indexOf(':');
    credsBefore = (c >= 0 ? auth.slice(0, c) : auth) !== '' || (c >= 0 ? auth.slice(c + 1) : '') !== '';
    hostPort = s.slice(at + 1);
  }
  let host: string;
  let port: string;
  let auth = '';
  if (hostPort.startsWith('[')) {
    const end = hostPort.indexOf(']');
    if (end < 0 || end + 1 >= hostPort.length || hostPort[end + 1] !== ':') return null;
    host = hostPort.slice(1, end);
    const rest = hostPort.slice(end + 2);
    const c = rest.indexOf(':');
    port = c >= 0 ? rest.slice(0, c) : rest;
    auth = c >= 0 ? rest.slice(c + 1) : '';
  } else {
    // strings.SplitN(hostPort, ":", 4)
    const parts: string[] = [];
    let rest = hostPort;
    while (parts.length < 3) {
      const c = rest.indexOf(':');
      if (c < 0) break;
      parts.push(rest.slice(0, c));
      rest = rest.slice(c + 1);
    }
    parts.push(rest);
    if (parts.length < 2 || parts.length === 3) return null;
    [host, port] = parts;
    if (parts.length === 4) auth = parts[2] + ':' + parts[3];
  }
  if (auth !== '' && credsBefore) return null;
  if (!/^[+-]?\d+$/.test(port)) return null;
  const n = Number(port);
  if (n < 1 || n > 65535) return null;
  if (host === '') return null;
  return { host, scheme };
}

/** Go hostNameRe: a DNS host name with at least one dot and a letter TLD. */
const HOST_NAME = /^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}$/;

/** Go hostNameProxy: a scheme-less host:port:user:pass with a host name. */
function hostNameProxy(p: string, spec: ProxySpec): boolean {
  const parts = p.trim().split(':');
  return parts.length === 4 && !/[@[\]]/.test(p) && HOST_NAME.test(spec.host) && parts[2] !== '' && parts[3] !== '';
}

/** Go autoProxy: ok = the field is a proxy; bad = it tried to be one and failed. */
function autoProxy(p: string): { ok: boolean; bad: boolean } {
  const scheme = p.includes('://');
  if (!scheme && !p.includes(':')) return { ok: false, bad: false };
  const spec = parseProxy(p);
  if (!spec) return { ok: false, bad: scheme };
  if (!scheme && spec.host !== 'localhost' && !isIP(spec.host) && !hostNameProxy(p, spec)) return { ok: false, bad: false };
  return { ok: true, bad: false };
}

function empty(): LineInfo {
  return { spans: [], login: '', cUser: '', tokenHead: '' };
}

/** What the Go parser finds in one raw line of the paste box. */
export function analyseLine(raw: string, format: Format, custom: Role[]): LineInfo {
  let p: Piece = { start: 0, end: raw.length };
  if (raw.startsWith('﻿')) p.start = 1;
  p = trimRange(raw, p, isSpace);
  if (p.start === p.end || raw[p.start] === '#') return empty();
  p = stripWrap(raw, p);
  if (format === 'auto') return auto(raw, p);
  const roles = format === 'custom' ? custom : EXPLICIT[format];
  if (!roles) return empty();
  // Go refuses every line of a custom order with too many or unknown columns.
  if (format === 'custom' && (roles.length > MAX_COLUMNS || roles.some((r) => !ROLES.includes(r)))) return empty();
  return explicit(raw, p, roles);
}

function tokenSpan(s: string, p: Piece): Span | null {
  const m = TOKEN.exec(text(s, p));
  return m ? { start: p.start + m.index, end: p.start + m.index + m[0].length, kind: 't' } : null;
}

function auto(s: string, p: Piece): LineInfo {
  const info = empty();
  const m = COOKIE_PREFIX.exec(text(s, p));
  if (m) p = { start: p.start + m[0].length, end: p.end };

  let cookie: Piece | null = null;
  const sub = text(s, p);
  PAIR_RUN.lastIndex = 0;
  for (let r = PAIR_RUN.exec(sub); r; r = PAIR_RUN.exec(sub)) {
    if (r[0].length === 0) {
      PAIR_RUN.lastIndex++;
      continue;
    }
    const run: Piece = { start: p.start + r.index, end: p.start + r.index + r[0].length };
    const c = cleanCookie(s, run);
    const ct = text(s, c);
    if (cookieValue(ct, 'c_user') !== null || cookieValue(ct, 'xs') !== null) {
      cookie = c;
      // The rest of the line is split around the whole run (Go replaces it by "|").
      const before: Piece = { start: p.start, end: run.start };
      const after: Piece = { start: run.end, end: p.end };
      const parts = [...split(s, before, SOFT_SPLIT), ...split(s, after, SOFT_SPLIT)];
      return finishAuto(s, info, parts, c);
    }
  }
  return finishAuto(s, info, split(s, p, SOFT_SPLIT), cookie);
}

function finishAuto(s: string, info: LineInfo, raw: Piece[], cookie: Piece | null): LineInfo {
  const parts = raw.map((x) => trimQuotes(s, x));
  let token: Span | null = null;
  for (const x of parts) {
    token = tokenSpan(s, x);
    if (token) break;
  }
  let proxy: Piece | null = null;
  for (const x of parts) {
    const f = text(s, x);
    if (f === '' || TOKEN.test(f) || UID.test(f)) continue;
    const r = autoProxy(f);
    if (r.bad) return lineError(s, info, token, cookie);
    if (r.ok) {
      proxy = x;
      break;
    }
  }
  return build(s, info, token, cookie, proxy);
}

/** A line the Go parser rejects: nothing is coloured, the login kind is kept for the preview. */
function lineError(s: string, info: LineInfo, token: Span | null, cookie: Piece | null): LineInfo {
  if (token) {
    info.login = 'token';
    info.tokenHead = s.slice(token.start, token.start + 6);
  } else if (cookie) info.login = 'cookie';
  if (cookie) info.cUser = cookieValue(text(s, cookie), 'c_user') ?? '';
  return info;
}

function build(s: string, info: LineInfo, token: Span | null, cookie: Piece | null, proxy: Piece | null): LineInfo {
  let cookieOK = false;
  if (cookie) {
    const ct = text(s, cookie);
    const cu = cookieValue(ct, 'c_user') ?? '';
    const xs = cookieValue(ct, 'xs') ?? '';
    cookieOK = cu !== '' && xs !== '';
    info.cUser = cu;
  }
  if (token) {
    info.login = 'token';
    info.tokenHead = s.slice(token.start, token.start + 6);
  } else if (cookie) info.login = 'cookie';
  // Go: a line without a usable login is an error, so nothing is coloured.
  if (!token && !cookieOK) return info;
  if (token) info.spans.push(token);
  if (cookie && cookieOK) info.spans.push({ start: cookie.start, end: cookie.end, kind: 'c' });
  if (proxy && proxy.end > proxy.start) info.spans.push({ start: proxy.start, end: proxy.end, kind: 'x' });
  info.spans.sort((a, b) => a.start - b.start);
  return info;
}

function explicit(s: string, p: Piece, roles: Role[]): LineInfo {
  const info = empty();
  if (!roles.some((r) => r === 'token' || r === 'cookie')) return info;
  const cells = split(s, p, HARD_SPLIT);
  let token: Span | null = null;
  let cookie: Piece | null = null;
  let proxy: Piece | null = null;
  for (let i = 0; i < cells.length && i < roles.length; i++) {
    const c = trimQuotes(s, cells[i]);
    const f = text(s, c);
    if (f === '') continue;
    switch (roles[i]) {
      case 'token':
        token = tokenSpan(s, c);
        if (!token) {
          if (f.includes('c_user=') || f.includes('xs=')) info.login = 'cookie';
          return info;
        }
        break;
      case 'cookie':
        if (TOKEN.test(f) && !f.includes('=')) return lineError(s, info, tokenSpan(s, c), null);
        cookie = cleanCookie(s, c);
        break;
      case 'proxy':
        if (!parseProxy(f)) return lineError(s, info, token, cookie);
        proxy = c;
        break;
    }
  }
  return build(s, info, token, cookie, proxy);
}

/** Splits text the way the Go parser counts lines (by "\n"). */
export function textLines(t: string): string[] {
  return t.split('\n');
}

/** Turns any line ending into "\n" (files from Windows, old Mac). */
export function normaliseNewlines(t: string): string {
  return t.replace(/\r\n?/g, '\n');
}

/** Columns of an explicit-format line (split on | or tab). */
export function columnCount(lines: string[], limit = 50): number {
  let n = 0;
  let seen = 0;
  for (const raw of lines) {
    const s = raw.trim();
    if (s === '' || s.startsWith('#')) continue;
    n = Math.max(n, s.split(/[|\t]/).length);
    if (++seen >= limit) break;
  }
  return n;
}

const EMAIL = /^[^@\s:|]+@[^@\s:|]+\.[A-Za-z]{2,}$/;
/** A 2FA secret: base32, 16 to 64 letters, often written in groups of four. */
const TWO_FA = /^[A-Z2-7]{16,64}$/;

/**
 * Best guess of each column's role from the first account line of lines.
 * token, cookie, uid and proxy go to the first cell that looks like one (a
 * second digit-only cell after the uid is a password, not another uid); an
 * email and a 2FA key are named; a plain cell right after the uid or an
 * email is that login's password. Everything else is skip.
 */
export function guessRoles(lines: string[], columns: number): Role[] {
  let first = '';
  for (const l of lines) {
    const s = l.trim();
    if (s !== '' && !s.startsWith('#')) {
      first = s;
      break;
    }
  }
  const cells = first === '' ? [] : first.split(/[|\t]/).map((c) => c.replace(/^["' \t]+|["' \t]+$/g, ''));
  const roles: Role[] = [];
  const taken = new Set<Role>();
  const take = (r: Role): boolean => (taken.has(r) ? false : (taken.add(r), true));
  for (let i = 0; i < columns; i++) {
    const c = cells[i] ?? '';
    const prev = roles[i - 1];
    let r: Role = 'skip';
    if (c === '') r = 'skip';
    else if (c.includes('c_user=') || c.includes('xs=')) r = take('cookie') ? 'cookie' : 'skip';
    else if (TOKEN.test(c)) r = take('token') ? 'token' : 'skip';
    else if (UID.test(c) && take('uid')) r = 'uid';
    else if (!taken.has('proxy') && (autoProxy(c).ok || (c.includes('://') && parseProxy(c)))) r = (take('proxy'), 'proxy');
    else if (EMAIL.test(c)) r = 'email';
    else if (TWO_FA.test(c.replace(/ /g, ''))) r = '2fa';
    else if (prev === 'uid' || prev === 'email') r = 'password';
    roles.push(r);
  }
  return roles;
}

/**
 * The custom order shown for n columns: the user's own pick where there is
 * one, else the guess. When no column holds a token or cookie yet, the first
 * column the user has not picked becomes token (Go needs one).
 */
export function customOrder(guess: Role[], picked: (Role | null)[], n: number): Role[] {
  const roles: Role[] = [];
  for (let i = 0; i < n; i++) roles.push(picked[i] ?? guess[i] ?? 'skip');
  if (!roles.some((r) => r === 'token' || r === 'cookie')) {
    const free = roles.findIndex((_, i) => !picked[i]);
    if (free >= 0) roles[free] = 'token';
  }
  return roles;
}

const ESC: Record<string, string> = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
export const escapeHTML = (s: string): string => s.replace(/[&<>"']/g, (c) => ESC[c]);

/**
 * The paste box overlay as HTML for lines[0..] (line numbers start at
 * first + 1): coloured spans where the parser found a token / cookie /
 * proxy, muted lines for the ones the preview skips. The dialog passes only
 * the lines in view, so a 5 MB paste costs the same as a short one.
 */
export function overlayHTML(lines: string[], first: number, format: Format, custom: Role[], muted: Set<number>): string {
  const out: string[] = [];
  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i];
    if (muted.has(first + i + 1)) {
      out.push(`<span class="k">${escapeHTML(raw)}</span>`);
      continue;
    }
    const { spans } = analyseLine(raw, format, custom);
    let at = 0;
    let html = '';
    for (const sp of spans) {
      if (sp.start < at) continue;
      html += escapeHTML(raw.slice(at, sp.start)) + `<u class="${sp.kind}">${escapeHTML(raw.slice(sp.start, sp.end))}</u>`;
      at = sp.end;
    }
    out.push(html + escapeHTML(raw.slice(at)));
  }
  return out.join('\n');
}
