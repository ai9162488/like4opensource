<script lang="ts">
  // Daily job limit of one account: its own limit (∞ = no limit) or the
  // run settings' one; "Use run settings" removes the account's own limit.
  import type { AccountView } from '../lib/api';
  import { api, errText } from '../lib/api';
  import { canCapDown, canCapUp, capText, nextCap } from '../lib/cap';
  import { openPopover, settings } from '../lib/store';

  export let a: AccountView;

  const own = a.dailyCap !== null && a.dailyCap !== undefined;
  $: runCap = $settings?.dailyCap ?? 0;
  let value: number = own ? (a.dailyCap as number) : $settings?.dailyCap ?? 0;

  let busy = false;
  let err = '';

  async function save(cap: number | null): Promise<void> {
    err = '';
    busy = true;
    try {
      await api.setAccountDailyCap([a.uid], cap);
      openPopover.set(null);
    } catch (e) {
      err = errText(e);
    } finally {
      busy = false;
    }
  }
</script>

<div class="pop-body">
  <h4>Daily limit · {a.name || a.uid}</h4>
  <span>
    {own ? `This account has its own limit (run settings: ${capText(runCap)}).` : `Now: same as the run settings (${capText(runCap)}).`}
    Jobs this account does each day.
  </span>
  <div class="row">
    <span>Jobs per day</span>
    <div class="step">
      <button aria-label="Lower limit" disabled={busy || !canCapDown(value)} on:click={() => (value = nextCap(value, -1))}>−</button>
      <b title={value === 0 ? 'No limit' : ''}>{value === 0 ? '∞' : value}</b>
      <button aria-label="Higher limit" disabled={busy || !canCapUp(value)} on:click={() => (value = nextCap(value, 1))}>+</button>
    </div>
  </div>
  {#if err}<span class="bad" role="alert">{err}</span>{/if}
  <div class="pf">
    <button class="btn use" disabled={busy || !own} title="Follow the run settings again" on:click={() => save(null)}>Use run settings</button>
    <span class="sp" />
    <button class="btn" on:click={() => openPopover.set(null)}>Cancel</button>
    <button class="btn pri" disabled={busy} on:click={() => save(value)}>{busy ? 'Saving…' : 'Apply'}</button>
  </div>
</div>

<style>
  .row { display: flex; align-items: center; justify-content: space-between; gap: 10px; color: var(--tx2); }
  .step { display: flex; align-items: center; border: 1px solid var(--ln); border-radius: 8px; background: var(--s1); height: 30px; }
  .step button { width: 28px; height: 100%; text-align: center; color: var(--mu); border-radius: 7px; }
  .step button:hover:not(:disabled) { color: var(--tx); background: var(--s2); }
  .step button:disabled { opacity: .4; }
  .step b { min-width: 46px; text-align: center; font-family: var(--f-mono); font-weight: 500; color: var(--tx); border-inline: 1px solid var(--ln); line-height: 28px; }
  .use { padding: 0 10px; }
</style>
