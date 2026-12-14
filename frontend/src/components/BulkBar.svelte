<script lang="ts">
  // Replaces the search bar while accounts are selected. Only the buttons
  // that fit the selection are enabled; the one that opened a popover is
  // filled, and its popover points at it.
  import { createEventDispatcher } from 'svelte';
  import type { AccountView } from '../lib/api';
  import { askRemove, recheck, startAccounts, stopAccounts } from '../lib/actions';
  import { PENDING } from '../lib/accounts';
  import { isRunnable, openPopover } from '../lib/store';
  import { togglePopover } from '../lib/ui';
  import { updateLocked } from '../lib/update';

  /** Selected accounts in the order they are shown. */
  export let picked: AccountView[] = [];
  /** Every shown row is selected. */
  export let all = false;

  const dispatch = createEventDispatcher<{ toggleAll: void; clear: void }>();

  let proxyBtn: HTMLButtonElement;
  let kindsBtn: HTMLButtonElement;
  let checkingNow = false;

  $: uids = picked.map((a) => a.uid);
  $: n = picked.length;
  // Under-review accounts are not started from here (their row shows ⏳).
  // Nothing starts while an update holds the accounts.
  $: startable = $updateLocked ? [] : picked.filter((a) => !a.active && a.state !== PENDING && isRunnable(a)).map((a) => a.uid);
  $: stoppable = picked.filter((a) => a.active).map((a) => a.uid);
  $: startTitle =
    startable.length > 0 ? '' : $updateLocked ? 'Updating' : stoppable.length === n ? `All ${n} are already running` : 'None of these accounts can start';
  $: openKey = $openPopover?.key;

  async function checkNow(): Promise<void> {
    checkingNow = true;
    try {
      await recheck(uids);
    } finally {
      checkingNow = false;
    }
  }
</script>

<div class="bar bulk" data-pop-frame>
  <button
    class="cb"
    class:on={all}
    class:part={!all}
    role="checkbox"
    aria-checked={all ? 'true' : 'mixed'}
    aria-label={all ? 'Clear the selection' : 'Select all shown accounts'}
    on:click={() => dispatch('toggleAll')}
  />
  <b>{n} selected</b>
  <span class="sp" />
  <button class="bb" class:go={startable.length > 0} class:dis={startable.length === 0} disabled={startable.length === 0} title={startTitle} on:click={() => startAccounts(startable)}>
    ▶ Start{#if startable.length > 0}<i>{startable.length}</i>{/if}
  </button>
  <button class="bb" class:stopx={stoppable.length > 0} class:dis={stoppable.length === 0} disabled={stoppable.length === 0} title={stoppable.length ? '' : 'None of these is running'} on:click={() => stopAccounts(stoppable)}>
    ■ Stop{#if stoppable.length > 0}<i>{stoppable.length}</i>{/if}
  </button>
  <button
    bind:this={proxyBtn}
    class="bb"
    class:on={openKey === 'bulk:proxy'}
    on:click={() => togglePopover({ key: 'bulk:proxy', kind: 'proxy', anchor: proxyBtn, uids, bulk: true })}>Proxy ▾</button>
  <button
    bind:this={kindsBtn}
    class="bb"
    class:on={openKey === 'bulk:kinds'}
    on:click={() => togglePopover({ key: 'bulk:kinds', kind: 'kinds', anchor: kindsBtn, uids, bulk: true })}><span class="long">Job types</span><span class="short">Types</span></button>
  <button class="bb" disabled={checkingNow} on:click={checkNow}>{#if checkingNow}Checking…{:else}<span class="long">Re-check</span><span class="short">Check</span>{/if}</button>
  <button class="bb no" on:click={() => askRemove(uids)}>Remove</button>
  <button class="x" title="Clear the selection" aria-label="Clear the selection" on:click={() => dispatch('clear')}>✕</button>
</div>

<style>
  .bar {
    display: flex; align-items: center; gap: 6px; height: 42px; padding: 0 10px; border-radius: 10px; flex: none; position: relative;
    border: 1px solid color-mix(in srgb, var(--pr) 50%, var(--ln)); background: var(--prs);
  }
  .bar > b { white-space: nowrap; font-weight: 600; }
  .bb {
    height: 28px; padding: 0 8px; border-radius: 7px; border: 1px solid var(--ln); background: var(--s1); color: var(--tx);
    font-weight: 600; font-size: 12px; display: inline-flex; align-items: center; gap: 5px; white-space: nowrap; flex: none;
  }
  .bb:hover:not(:disabled) { border-color: var(--ln2); }
  .bb.go { background: var(--pr); border-color: var(--pr); color: #fff; }
  .bb.stopx { background: var(--da); border-color: var(--da); color: #fff; }
  .bb.dis, .bb:disabled { opacity: .4; }
  .bb i { font-style: normal; font-family: var(--f-mono); font-size: 11px; padding: 0 5px; border-radius: 5px; background: rgba(255, 255, 255, .22); }
  .bb.no { color: var(--da); }
  .bb.on { background: var(--pr); border-color: var(--pr); color: #fff; }
  .x { color: var(--mu); padding: 0 2px 0 4px; }
  .x:hover { color: var(--tx); }
  .short { display: none; }
  /* Narrow window (mid column under ~560 px): shorter labels, tighter gaps. */
  @media (max-width: 1199px) {
    .bar { gap: 4px; padding: 0 8px; }
    .bb { padding: 0 6px; gap: 4px; }
    .long { display: none; }
    .short { display: inline; }
  }
</style>
