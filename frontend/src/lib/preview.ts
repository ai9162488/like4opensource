// How the Add accounts preview reads PreviewImport's lines (Task 12 rules):
// a line is skipped when result is "" (err says why), already added when
// result is "Already added", otherwise it is added: Ready, or a problem
// state (Token expired, …) / an unknown account id that it is added with.
import type { PreviewLine } from './api';

export type LineKind = 'ready' | 'warn' | 'bad' | 'already';

export const ALREADY = 'Already added';

export function lineKind(l: PreviewLine): LineKind {
  if (!l.result) return 'bad';
  if (l.result === ALREADY) return 'already';
  if (l.result !== 'Ready' || l.err) return 'warn';
  return 'ready';
}

/** Lines AddImported will save. */
export const willAdd = (l: PreviewLine): boolean => !!l.result && l.result !== ALREADY;

/** Short reason for the 96 px Result column; the fix box has the full text. */
export function shortReason(l: PreviewLine): string {
  if (l.result && l.result !== 'Ready' && l.result !== ALREADY) return l.result;
  const e = l.err || '';
  if (/missing xs/i.test(e)) return 'Missing xs';
  if (/missing c_user/i.test(e)) return 'Missing c_user';
  if (/^Duplicate of line/.test(e)) return 'Duplicate';
  if (/proxy list is empty/i.test(e)) return 'No list proxy';
  if (/^Proxy list line/.test(e)) return 'Bad list proxy';
  if (/proxy is not valid/i.test(e)) return 'Bad proxy';
  if (/^No token or cookie/.test(e)) return 'No login found';
  if (/^No token found/.test(e)) return 'No token';
  if (/holds a cookie|holds a token/.test(e)) return 'Wrong column';
  if (/^Unknown column|^Choose which column/.test(e)) return 'Pick columns';
  if (/account ID is unknown/i.test(e)) return 'ID unknown';
  return 'Not valid';
}

/** One piece of the fix box text: plain text or a `code` word. */
export interface Piece {
  text: string;
  code?: boolean;
}

/** The full explanation shown in the fix box. */
export function fixText(l: PreviewLine): Piece[] {
  const e = l.err || '';
  const cookie = /missing (xs|c_user)/i.exec(e);
  if (cookie) {
    return [
      { text: 'the cookie has no ' },
      { text: cookie[1], code: true },
      { text: ' part, so Facebook will not accept it. Log in again and copy the whole cookie.' },
    ];
  }
  if (l.result && l.result !== 'Ready' && l.result !== ALREADY) {
    const why = l.note ? `${l.note.replace(/\.$/, '')}. ` : '';
    const id = l.err ? ` ${l.err}` : '';
    return [{ text: `${why}It is added as “${l.result}”; fix it later from the account list.${id}` }];
  }
  return [{ text: [e, l.note].filter(Boolean).join(' ') || 'This line cannot be added.' }];
}
