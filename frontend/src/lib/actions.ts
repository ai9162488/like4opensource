// Account actions shared by rows, the bulk bar, menus and the detail panel.
import { get } from 'svelte/store';
import { api, errText } from './api';
import { accounts, focusUID, selection } from './store';
import { checking, confirmRequest, say } from './ui';

function names(uids: string[]): string[] {
  const byUID = new Map(get(accounts).map((a) => [a.uid, a.name || a.uid]));
  const list = uids.map((u) => byUID.get(u) || u);
  if (list.length <= 5) return list;
  return [...list.slice(0, 4), `and ${list.length - 4} more`];
}

export async function startAccounts(uids: string[]): Promise<void> {
  if (uids.length === 0) return;
  try {
    await api.startAccounts(uids);
  } catch (e) {
    say(errText(e));
  }
}

export async function stopAccounts(uids: string[]): Promise<void> {
  if (uids.length === 0) return;
  try {
    await api.stopAccounts(uids);
  } catch (e) {
    say(errText(e));
  }
}

/** Re-checks the logins; rows show "Checking" meanwhile. */
export async function recheck(uids: string[]): Promise<void> {
  if (uids.length === 0) return;
  checking.update((s) => new Set([...s, ...uids]));
  try {
    await api.recheckAccounts(uids);
  } catch (e) {
    say(errText(e));
  } finally {
    checking.update((s) => {
      const n = new Set(s);
      uids.forEach((u) => n.delete(u));
      return n;
    });
  }
}

/** Asks in the app, then removes the accounts from this computer. */
export function askRemove(uids: string[]): void {
  if (uids.length === 0) return;
  const one = uids.length === 1;
  confirmRequest.set({
    title: one ? `Remove ${names(uids)[0]}?` : `Remove ${uids.length} accounts?`,
    text: one
      ? 'The account stops and is deleted from this computer. You can add it again later.'
      : 'These accounts stop and are deleted from this computer. You can add them again later.',
    items: one ? undefined : names(uids),
    ok: one ? 'Remove' : `Remove ${uids.length}`,
    danger: true,
    run: async () => {
      await api.removeAccounts(uids);
      const gone = new Set(uids);
      selection.update((s) => new Set([...s].filter((u) => !gone.has(u))));
      const f = get(focusUID);
      if (f && gone.has(f)) focusUID.set(null);
    },
  });
}

export async function copyText(text: string): Promise<void> {
  try {
    const ok = await api.copy(text);
    say(ok ? 'Copied' : 'Could not copy');
  } catch {
    say('Could not copy');
  }
}
