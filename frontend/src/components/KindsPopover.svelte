<script lang="ts">
  // Job types for one or several accounts. They replace the run settings
  // for these accounts; "Use run settings" removes the override.
  import type { AccountView } from '../lib/api';
  import { api, errText } from '../lib/api';
  import { KIND_CHIPS, chipOn, toggleChip } from '../lib/kinds';
  import type { KindChip } from '../lib/kinds';
  import { openPopover, settings } from '../lib/store';

  export let picked: AccountView[] = [];
  export let bulk = false;

  $: n = picked.length;
  $: uids = picked.map((a) => a.uid);
  // Start from the accounts' own list when they all share one, else the run settings.
  const first = picked[0]?.kinds || [];
  const same = picked.every((a) => JSON.stringify(a.kinds || []) === JSON.stringify(first));
  const custom = same && first.length > 0;
  const anyCustom = picked.some((a) => (a.kinds || []).length > 0);
  const now = custom
    ? n1(picked.length, 'This account has its own job types.', 'These accounts have their own job types.')
    : anyCustom
      ? 'Some of these accounts have their own job types.'
      : 'Now: same as the run settings.';

  function n1(count: number, one: string, many: string): string {
    return count === 1 ? one : many;
  }
  let kinds: string[] = custom ? [...first] : [...($settings?.kinds || [])];

  let busy = false;
  let err = '';

  $: onCount = KIND_CHIPS.filter((c) => chipOn(c, kinds)).length;

  function toggle(c: KindChip): void {
    kinds = toggleChip(c, kinds, !chipOn(c, kinds));
  }

  async function save(list: string[]): Promise<void> {
    err = '';
    busy = true;
    try {
      await api.setAccountKinds(uids, list);
      openPopover.set(null);
    } catch (e) {
      err = errText(e);
    } finally {
      busy = false;
    }
  }
</script>

<div class="pop-body">
  <h4>{bulk ? `Job types for ${n} selected ${n === 1 ? 'account' : 'accounts'}` : `Job types · ${picked[0]?.name || picked[0]?.uid || ''}`}</h4>
  <span>{now} Choose the types {n === 1 ? 'this account does' : 'these accounts do'}.</span>
  <div class="kinds">
    {#each KIND_CHIPS as c (c.label)}
      <button class="chip" class:on={chipOn(c, kinds)} aria-pressed={chipOn(c, kinds)} on:click={() => toggle(c)}>{c.label}</button>
    {/each}
  </div>
  {#if onCount === 0}<span class="bad">Pick at least one job type.</span>{/if}
  {#if err}<span class="bad" role="alert">{err}</span>{/if}
  <div class="pf">
    <button class="btn use" disabled={busy || !anyCustom} title="Follow the run settings again" on:click={() => save([])}>Use run settings</button>
    <span class="sp" />
    <button class="btn" on:click={() => openPopover.set(null)}>Cancel</button>
    <button class="btn pri" disabled={busy || onCount === 0} on:click={() => save(kinds)}>{busy ? 'Saving…' : n === 1 ? 'Apply' : `Apply to ${n}`}</button>
  </div>
</div>

<style>
  .kinds { display: flex; flex-wrap: wrap; gap: 6px; }
  .use { padding: 0 10px; }
</style>
