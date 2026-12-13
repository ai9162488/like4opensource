<script lang="ts">
  // Slim banner at the top of the accounts column when a newer version is
  // out (found by the update check at start and every 6 hours).
  import { api, errText } from '../lib/api';
  import { update } from '../lib/store';

  let busy = false;
  let err = '';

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
</script>

{#if $update}
  <div class="upd" role="status">
    <span class="txt">Update to <b>{$update.version}</b> available</span>
    <span class="mu">·</span>
    <button class="btn pri" disabled={busy} on:click={install}>{busy ? 'Updating…' : 'Update now'}</button>
    {#if err}<span class="bad" role="alert" title={err}>{err}</span>{/if}
  </div>
{/if}

<style>
  .upd {
    display: flex; align-items: center; gap: 8px; height: 36px; padding: 0 12px; flex: none; min-width: 0;
    border: 1px solid var(--ln); border-radius: 10px; background: var(--s1); color: var(--tx2); font-size: 12.5px;
  }
  .txt { white-space: nowrap; }
  .txt b { color: var(--tx); font-family: var(--f-mono); font-weight: 500; }
  .bad { color: var(--da); min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .mu { color: var(--mu); }
  .btn { height: 26px; padding: 0 11px; border-radius: 7px; white-space: nowrap; }
</style>
