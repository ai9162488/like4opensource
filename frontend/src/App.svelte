<script lang="ts">
  import { onMount } from 'svelte';
  import TitleBar from './components/TitleBar.svelte';
  import ConnectScreen from './components/ConnectScreen.svelte';
  import RunPanel from './components/RunPanel.svelte';
  import AccountList from './components/AccountList.svelte';
  import LiveFeed from './components/LiveFeed.svelte';
  import DetailPanel from './components/DetailPanel.svelte';
  import PopoverHost from './components/PopoverHost.svelte';
  import ConfirmDialog from './components/ConfirmDialog.svelte';
  import AddAccountsDialog from './components/AddAccountsDialog.svelte';
  import { errText } from './lib/api';
  import { askRemove } from './lib/actions';
  import { confirmQuit, focusUID, initStore, openPopover, route, selection, settings } from './lib/store';
  import { addDialog, confirmRequest, notice, shownSelection } from './lib/ui';
  import { shownAccounts } from './lib/update';

  let loadError = '';

  // The saved theme wins once the settings are loaded; dark until then.
  $: if ($settings) document.documentElement.dataset.theme = $settings.theme === 'light' ? 'light' : 'dark';
  $: focused = $focusUID ? $shownAccounts.find((a) => a.uid === $focusUID) : undefined;
  // Leaving the main screen closes whatever was open on it.
  $: if ($route !== 'main') {
    openPopover.set(null);
    addDialog.set(null);
  }

  onMount(() => {
    initStore().catch((e) => (loadError = errText(e)));
  });

  function typing(t: EventTarget | null): boolean {
    const el = t as HTMLElement | null;
    return !!el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.isContentEditable);
  }

  // A file dropped outside the Add accounts dialog must not replace the page
  // (the webview would open it); the dialog handles its own drops.
  function noDrop(e: DragEvent): void {
    e.preventDefault();
    if (e.type === 'dragover' && !$addDialog && e.dataTransfer) e.dataTransfer.dropEffect = 'none';
  }

  // Del removes the selected accounts that are shown (like the bulk bar's
  // Remove), or the open one; Esc closes the details, then clears the
  // selection. Popovers and dialogs handle Esc first.
  function key(e: KeyboardEvent): void {
    if ($route !== 'main' || $confirmRequest || $confirmQuit || $addDialog || typing(e.target)) return;
    if (e.key === 'Delete') {
      const uids = $shownSelection.length > 0 ? [...$shownSelection] : $focusUID ? [$focusUID] : [];
      if (uids.length > 0) {
        e.preventDefault();
        openPopover.set(null);
        askRemove(uids);
      }
    } else if (e.key === 'Escape' && !$openPopover) {
      if ($focusUID) focusUID.set(null);
      else if ($selection.size > 0) selection.set(new Set());
    }
  }
</script>

<svelte:window on:keydown={key} on:dragover={noDrop} on:drop={noDrop} />

<div class="app">
  <TitleBar full={$route === 'main'} />
  {#if $route === 'connect'}
    <ConnectScreen />
  {:else if $route === 'main'}
    <div class="body">
      <RunPanel />
      <AccountList />
      {#if focused}
        <DetailPanel a={focused} />
      {:else}
        <LiveFeed />
      {/if}
    </div>
    <PopoverHost />
    {#if $addDialog}<AddAccountsDialog mode={$addDialog} />{/if}
    {#if $notice}<div class="notice" role="status">{$notice}</div>{/if}
  {:else if loadError}
    <div class="fail" role="alert">{loadError}</div>
  {/if}
  <ConfirmDialog />
</div>

<style>
  .app { height: 100%; display: flex; flex-direction: column; }
  .body {
    flex: 1; min-height: 0; display: grid; grid-template-columns: 272px minmax(0, 1fr) 290px; grid-template-rows: minmax(0, 1fr);
    background-image: linear-gradient(var(--grid) 1px, transparent 1px), linear-gradient(90deg, var(--grid) 1px, transparent 1px);
    background-size: 28px 28px;
  }
  /* Below the mockup's 1200 px the right column gives 18 px to the account list. */
  @media (max-width: 1199px) {
    .body { grid-template-columns: 272px minmax(0, 1fr) 272px; }
  }
  .fail { flex: 1; display: grid; place-items: center; color: var(--da); padding: 20px; text-align: center; }
  .notice {
    position: fixed; left: 50%; bottom: 18px; transform: translateX(-50%); z-index: 60; max-width: 520px;
    padding: 9px 14px; border-radius: 10px; border: 1px solid var(--ln2); background: var(--s1); color: var(--tx);
    font-size: 12.5px; box-shadow: 0 16px 40px -16px rgba(0, 0, 0, .6);
  }
</style>
