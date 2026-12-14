// Typed wrappers over the Go bindings (wailsjs/go/main/App) and the Wails runtime.
// Every Go error rejects with a plain English sentence; errText turns any
// rejection into a string the UI can show.
import * as App from '../../wailsjs/go/main/App';
import { BrowserOpenURL, ClipboardSetText, EventsOn } from '../../wailsjs/runtime/runtime';
import type { feed, l4l, main, netx, selfupdate, vault } from '../../wailsjs/go/models';

export type Profile = l4l.Profile;
export type Settings = vault.Settings;
export type DayStats = vault.DayStats;
export type AccountView = main.AccountView;
export type UIState = main.UIState;
export type FeedEvent = feed.Event;
export type PreviewLine = main.PreviewLine;
export type AddSummary = main.AddSummary;
export type ProbeResult = netx.ProbeResult;
export type Release = selfupdate.Release;
export type UpdateState = main.UpdateState;

/** Payload of the "global" event. */
export interface GlobalView {
  connected: boolean;
  profile: Profile;
  globalBlock: string;
  blockUntil: string;
  running: boolean;
  today: DayStats;
  /** like4likes refused the saved token (the connect screen says so). */
  refused: boolean;
}

export const SIGNUP_URL = 'https://web.like4likes.com/register';
export const API_DOCS_URL = 'https://web.like4likes.com/api-docs';
/** The site's download page ("Download manually"). */
export const DOWNLOAD_URL = 'https://web.like4likes.com/download';

/** Turns a rejected binding call into a message for the user. */
export function errText(e: unknown): string {
  if (typeof e === 'string' && e.trim()) return e.trim();
  if (e instanceof Error && e.message) return e.message;
  return 'Something went wrong. Please try again.';
}

export const api = {
  state: (): Promise<UIState> => App.State(),
  connect: (token: string): Promise<Profile> => App.Connect(token),
  disconnect: (): Promise<void> => App.Disconnect(),
  profile: (): Promise<Profile> => App.Profile(),

  runAll: (): Promise<void> => App.RunAll(),
  stopAll: (): Promise<void> => App.StopAll(),
  startAccounts: (uids: string[]): Promise<void> => App.StartAccounts(uids),
  stopAccounts: (uids: string[]): Promise<void> => App.StopAccounts(uids),
  removeAccounts: (uids: string[]): Promise<void> => App.RemoveAccounts(uids),
  recheckAccounts: (uids: string[]): Promise<void> => App.RecheckAccounts(uids),
  setProxy: (uids: string[], mode: 'rotate' | 'same' | 'remove', list: string): Promise<void> =>
    App.SetProxy(uids, mode, list),
  checkProxy: (proxy: string): Promise<ProbeResult> => App.CheckProxy(proxy),
  updateSecret: (uid: string, secret: string): Promise<void> => App.UpdateSecret(uid, secret),
  setAccountKinds: (uids: string[], kinds: string[]): Promise<void> => App.SetAccountKinds(uids, kinds),
  /** null follows the run settings; 0 means no limit. */
  setAccountDailyCap: (uids: string[], cap: number | null): Promise<void> => App.SetAccountDailyCap(uids, cap),

  previewImport: (text: string, format: string, custom: string[], proxyMode: string, proxyList: string): Promise<PreviewLine[]> =>
    App.PreviewImport(text, format, custom, proxyMode, proxyList),
  addImported: (text: string, format: string, custom: string[], proxyMode: string, proxyList: string): Promise<AddSummary> =>
    App.AddImported(text, format, custom, proxyMode, proxyList),
  /** Shows the system file picker; resolves to the file's text ("" when cancelled). */
  pickImportFile: (): Promise<string> => App.PickImportFile(),

  /** Always pass the full settings object: missing fields would be saved as zero. */
  saveSettings: (s: Settings): Promise<void> => App.SaveSettings(s),

  checkUpdate: (): Promise<Release | null> => App.CheckUpdate(),
  installUpdate: (): Promise<void> => App.InstallUpdate(),
  /** Try again: the automatic update downloads now (only while it waits to retry). */
  retryUpdateNow: (): Promise<void> => App.RetryUpdateNow(),

  minimise: (): Promise<void> => App.Minimise(),
  toggleMaximise: (): Promise<void> => App.ToggleMaximise(),
  quit: (): Promise<void> => App.Quit(),
  quitNow: (): Promise<void> => App.QuitNow(),

  copy: (text: string): Promise<boolean> => ClipboardSetText(text),
};

export function openURL(url: string): void {
  BrowserOpenURL(url);
}

export function onEvent<T = unknown>(name: 'feed' | 'status' | 'global' | 'confirm-quit' | 'update' | 'updateState', cb: (data: T) => void): () => void {
  return EventsOn(name, cb);
}
