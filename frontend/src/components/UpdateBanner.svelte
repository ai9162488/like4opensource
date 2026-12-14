<script lang="ts">
  // Slim strip at the top of the accounts column: a newer version is out
  // (found by the update check at start and every 30 minutes), or an update
  // is under way (orange: finishing jobs, downloading, installing; red: the
  // download failed and is retried by itself).
  import { DOWNLOAD_URL, api, errText, openURL } from '../lib/api';
  import { openPopover, update, updateState } from '../lib/store';
  import { togglePopover } from '../lib/ui';
  import { fmtMB, fmtRetry, noteLines, plural, retryLeft } from '../lib/update';

  let busy = false;
  let err = '';
  let retrying = false;
  let notesBtn: HTMLButtonElement;

  $: s = $updateState;
  $: hasNotes = !!$update && noteLines($update.notes).length > 0;
  $: retryText = fmtRetry($retryLeft);
  $: if (s) err = '';

  async function install(): Promise<void> {
    busy = true;
    err = '';
    try {
      await api.installUpdate(); // the app closes when the installer starts
    } catch (e) {
      err = errText(e);
    } finally {
      busy = false;
    }
  }

  async function retry(): Promise<void> {
    retrying = true;
    try {
      await api.retryUpdateNow();
    } catch {
      // The try already started (the strip changes by itself).
    } finally {
      retrying = false;
    }
  }

  function notes(): void {
    togglePopover({ key: 'notes', kind: 'notes', anchor: notesBtn, uids: [] });
  }
</script>

{#if s}
  {#if s.phase === 'finishing'}
    <div class="upd req" role="status">
      <div class="ring" />
      <span class="txt"><b>Updating to {s.version}.</b>
        {s.inFlight > 0 ? `Finishing ${plural(s.inFlight, 'task', 'tasks')} in progress…` : 'Stopping the accounts…'}</span>
    </div>
  {:else if s.phase === 'downloading'}
    <div class="upd req" role="status">
      <span class="txt"><b>Downloading update {s.version}…</b>{#if s.totalBytes > 0}&nbsp;{s.percent}%{/if}</span>
      {#if s.totalBytes > 0}
        <div class="bar2"><i style="width:{s.percent}%" /></div>
        <em>{fmtMB(s.doneBytes)} / {fmtMB(s.totalBytes)} MB</em>
      {:else if s.doneBytes > 0}
        <span class="sp" />
        <em>{fmtMB(s.doneBytes)} MB</em>
      {/if}
    </div>
  {:else if s.phase === 'installing'}
    <div class="upd req" role="status">
      <div class="ring" />
      <span class="txt"><b>Installing…</b> the tool will reopen</span>
    </div>
  {:else}
    <div class="upd bad" role="alert">
      <span class="txt"><b>Couldn't download the update.</b> {retryText ? `Retrying in ${retryText}.` : 'Retrying now…'}</span>
      <span class="sp" />
      <button class="btn pri" disabled={retrying || !retryText} on:click={retry}>↻ Try again</button>
      <span class="mu">·</span>
      <button class="lnk" on:click={() => openURL(DOWNLOAD_URL)}>Download manually</button>
    </div>
  {/if}
{:else if $update}
  <div class="upd" role="status">
    <span class="txt">Version <b>{$update.version}</b> is available.</span>
    {#if hasNotes}
      <span class="mu">·</span>
      <button bind:this={notesBtn} class="lnk" class:open={$openPopover?.key === 'notes'} aria-haspopup="dialog" on:click={notes}>What's new</button>
    {/if}
    <span class="mu">·</span>
    <button class="btn pri" disabled={busy} on:click={install}>{busy ? 'Updating…' : 'Update now'}</button>
    {#if err}<span class="bad" role="alert" title={err}>{err}</span>{/if}
  </div>
{/if}

<style>
  /* Rules of the approved mockup (tools/tool.cjs of the 14/12 release mockup). */
  .upd {
    display: flex; align-items: center; gap: 8px; height: 36px; padding: 0 12px; flex: none; min-width: 0;
    border: 1px solid var(--ln); border-radius: 10px; background: var(--s1); color: var(--tx2); font-size: 12.5px;
  }
  .txt { white-space: nowrap; }
  .txt b { color: var(--tx); font-family: var(--f-mono); font-weight: 500; }
  .bad { color: var(--da); min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .mu { color: var(--mu); }
  .btn { height: 26px; padding: 0 11px; border-radius: 7px; white-space: nowrap; }
  .lnk { color: var(--prt); font-weight: 600; white-space: nowrap; font-size: 12.5px; padding: 0; }
  .lnk:hover, .lnk.open { text-decoration: underline; }
  /* Automatic update: orange = warning (no purple). Download failed: red. */
  .upd.req { border-color: color-mix(in srgb, var(--wa) 45%, var(--ln)); background: var(--was); color: var(--wa); }
  .upd.bad { border-color: color-mix(in srgb, var(--da) 45%, var(--ln)); background: var(--das); color: var(--da); }
  .upd.req .txt b, .upd.bad .txt b { font-family: var(--f-body); font-weight: 700; color: inherit; }
  .ring {
    width: 16px; height: 16px; flex: none; border-radius: 50%; display: grid; place-items: center;
    background: conic-gradient(currentColor 0 70%, transparent 70% 100%); animation: spin 1.6s linear infinite;
  }
  .ring::after { content: ''; width: 10px; height: 10px; border-radius: 50%; background: var(--was); }
  @keyframes spin { to { transform: rotate(360deg); } }
  @media (prefers-reduced-motion: reduce) { .ring { animation: none; } }
  .bar2 { flex: 1; min-width: 60px; height: 6px; border-radius: 3px; background: color-mix(in srgb, var(--wa) 22%, transparent); overflow: hidden; }
  .bar2 i { display: block; height: 100%; border-radius: 3px; background: var(--wa); transition: width .3s; }
  /* Narrow window (mid column ~536 px): tighter so the failed-download strip fits. */
  @media (max-width: 1199px) {
    .upd { gap: 6px; padding: 0 10px; }
    .upd.bad { font-size: 12px; }
    .upd.bad .mu { display: none; }
    .upd.bad .btn { padding: 0 9px; font-size: 12px; }
    .upd.bad .lnk { font-size: 12px; }
  }
  em { font-style: normal; font-family: var(--f-mono); font-size: 11.5px; white-space: nowrap; }
</style>
