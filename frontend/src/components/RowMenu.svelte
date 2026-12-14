<script lang="ts">
  // The ⋯ / right-click menu of one account. Broken accounts get no Start:
  // they start from their fix.
  import type { AccountView } from '../lib/api';
  import { isProblem, PENDING } from '../lib/accounts';
  import { askRemove, copyText, recheck, startAccounts, stopAccounts } from '../lib/actions';
  import { isRunnable, openPopover } from '../lib/store';
  import type { PopState } from '../lib/ui';
  import { updateLocked } from '../lib/update';

  export let a: AccountView;
  export let pop: PopState;

  $: broken = isProblem(a);
  // Accounts under review start by themselves once approved (Run all).
  // Nothing starts while an update holds the accounts.
  $: canStart = !broken && !a.active && a.state !== PENDING && isRunnable(a) && !$updateLocked;

  function close(): void {
    openPopover.set(null);
  }

  /** Swaps the menu for another popover on the same button. */
  function open(kind: PopState['kind'], mode?: PopState['mode']): void {
    openPopover.set({ ...pop, kind, mode });
  }

  function run(f: () => unknown): void {
    close();
    f();
  }
</script>

<div class="menu-body" role="menu">
  {#if a.active}
    <button role="menuitem" on:click={() => run(() => stopAccounts([a.uid]))}>Stop</button>
  {:else if canStart}
    <button role="menuitem" on:click={() => run(() => startAccounts([a.uid]))}>Start</button>
  {/if}
  <button role="menuitem" on:click={() => open('fix', 'login')}>Update token or cookie</button>
  <button role="menuitem" on:click={() => open('proxy')}>Set proxy</button>
  <button role="menuitem" on:click={() => open('kinds')}>Job types</button>
  <button role="menuitem" on:click={() => run(() => recheck([a.uid]))}>Check account</button>
  <button role="menuitem" disabled={a.unverified} on:click={() => run(() => copyText(a.uid))}>Copy UID</button>
  <hr />
  <button role="menuitem" class="no" on:click={() => run(() => askRemove([a.uid]))}>Remove<kbd>Del</kbd></button>
</div>
