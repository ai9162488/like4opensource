<script lang="ts">
  // The ⚙ popover: the connected like4likes account, Disconnect, update
  // check and the app version.
  import type { Release } from '../lib/api';
  import { api, errText } from '../lib/api';
  import { disconnect, openPopover, profile, running, update, updateState, version } from '../lib/store';
  import { confirmRequest } from '../lib/ui';

  let checking = false;
  let installing = false;
  // A release already found by the background check shows at once.
  let release: Release | null = $update;
  let upToDate = false;
  let err = '';

  async function check(): Promise<void> {
    checking = true;
    err = '';
    upToDate = false;
    release = null;
    try {
      release = await api.checkUpdate();
      upToDate = !release;
    } catch (e) {
      err = errText(e);
    } finally {
      checking = false;
    }
  }

  async function install(): Promise<void> {
    installing = true;
    err = '';
    try {
      await api.installUpdate(); // the app closes when the installer starts
    } catch (e) {
      err = errText(e);
    } finally {
      installing = false;
    }
  }

  async function doDisconnect(): Promise<void> {
    openPopover.set(null);
    await disconnect();
  }

  function askDisconnect(): void {
    if (!$running) {
      doDisconnect();
      return;
    }
    openPopover.set(null);
    confirmRequest.set({
      title: 'Disconnect and stop?',
      text: 'Every account stops. Jobs in hand finish first. You can connect again with your API token.',
      ok: 'Disconnect',
      danger: true,
      run: doDisconnect,
    });
  }
</script>

<div class="pop-body">
  <div class="who">
    <h4>{$profile.Username || 'like4likes account'}</h4>
    <span class="mu">Connected like4likes account</span>
  </div>
  <button class="btn" on:click={askDisconnect}>Disconnect</button>
  <hr />
  {#if $updateState}
    <span>Updating to <b>{$updateState.version}</b>…</span>
  {:else if release}
    <span>Version <b>{release.version}</b> is available.</span>
    <button class="btn pri" disabled={installing} on:click={install}>{installing ? 'Installing…' : `Update to ${release.version}`}</button>
  {:else}
    <button class="btn" disabled={checking} on:click={check}>{checking ? 'Checking…' : 'Check for updates'}</button>
    {#if upToDate}<span class="okl">✓ You're up to date</span>{/if}
  {/if}
  {#if err}<span class="bad" role="alert">{err}</span>{/if}
  <span class="mu ver">Like4LikesTool {$version}</span>
</div>

<style>
  .who { display: flex; flex-direction: column; gap: 2px; }
  .who h4 { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .btn { justify-content: center; height: 32px; }
  hr { border: 0; border-top: 1px solid var(--ln); margin: 0; }
  b { color: var(--tx); }
  .ver { font-size: 11.5px; font-family: var(--f-mono); }
</style>
