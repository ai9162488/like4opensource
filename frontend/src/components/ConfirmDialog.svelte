<script lang="ts">
  // In-app confirm dialogs: Remove (confirmRequest) and "Stop and exit?"
  // when the window is closed while accounts are working (confirmQuit).
  import { tick } from 'svelte';
  import { api, errText } from '../lib/api';
  import { accounts, confirmQuit } from '../lib/store';
  import { confirmRequest } from '../lib/ui';
  import type { ConfirmRequest } from '../lib/ui';

  let busy = false;
  let err = '';
  let okBtn: HTMLButtonElement;
  let cancelBtn: HTMLButtonElement;
  let dlg: HTMLDivElement;

  $: working = $accounts.filter((a) => a.active).length;
  $: quitReq = {
    title: 'Stop and exit?',
    text: `${working === 1 ? '1 account is' : `${working} accounts are`} working. They stop now; a job in hand finishes first (up to 20 seconds).`,
    ok: 'Stop and exit',
    danger: true,
    run: () => api.quitNow(),
  } as ConfirmRequest;
  $: req = $confirmRequest || ($confirmQuit ? quitReq : null);
  // Focus once when the dialog opens (not on every status update); a
  // destructive action never sits under Enter by default.
  let wasOpen = false;
  $: if (!!req !== wasOpen) {
    wasOpen = !!req;
    if (req) tick().then(() => (req?.danger ? cancelBtn : okBtn)?.focus());
  }

  function cancel(): void {
    if (busy) return;
    err = '';
    if ($confirmRequest) confirmRequest.set(null);
    else confirmQuit.set(false);
  }

  async function ok(): Promise<void> {
    if (!req || busy) return;
    busy = true;
    err = '';
    try {
      await req.run();
      if ($confirmRequest) confirmRequest.set(null);
      else confirmQuit.set(false);
    } catch (e) {
      err = errText(e);
    } finally {
      busy = false;
    }
  }

  function key(e: KeyboardEvent): void {
    if (!req) return;
    if (e.key === 'Escape') {
      e.stopPropagation();
      cancel();
    } else if (e.key === 'Tab' && dlg) {
      // Keep the focus inside the dialog: Tab / Shift+Tab cycle its buttons.
      const items = [...dlg.querySelectorAll<HTMLElement>('button:not(:disabled)')];
      if (items.length === 0) return;
      e.preventDefault();
      e.stopPropagation();
      const i = items.indexOf(document.activeElement as HTMLElement);
      const next = i < 0 ? 0 : (i + (e.shiftKey ? -1 : 1) + items.length) % items.length;
      items[next].focus();
    }
  }
</script>

<svelte:window on:keydown|capture={key} />

{#if req}
  <div class="veil" data-keep-popover>
    <div bind:this={dlg} class="dlg" role="alertdialog" aria-modal="true" aria-labelledby="confirm-title">
      <div class="dh"><h3 id="confirm-title">{req.title}</h3></div>
      <div class="dbody">
        <p>{req.text}</p>
        {#if req.items && req.items.length > 0}
          <ul>{#each req.items as it}<li>{it}</li>{/each}</ul>
        {/if}
        {#if err}<p class="bad" role="alert">{err}</p>{/if}
      </div>
      <div class="df">
        <button bind:this={cancelBtn} class="btn" disabled={busy} on:click={cancel}>Cancel</button>
        <button bind:this={okBtn} class="btn" class:danger={req.danger} class:pri={!req.danger} disabled={busy} on:click={ok}>{busy ? 'Please wait…' : req.ok}</button>
      </div>
    </div>
  </div>
{/if}

<style>
  .veil { position: fixed; inset: 48px 0 0 0; z-index: 80; background: var(--veil); display: grid; place-items: center; }
  .dlg { width: 420px; border-radius: 16px; border: 1px solid var(--ln); background: var(--s1); box-shadow: 0 40px 90px -30px rgba(0, 0, 0, .7); overflow: hidden; }
  .dh { padding: 18px 22px 0; }
  .dh h3 { margin: 0; font-family: var(--f-display); font-size: 17px; font-weight: 600; }
  .dbody { padding: 10px 22px 18px; color: var(--tx2); }
  .dbody p { margin: 0; }
  .dbody ul { margin: 10px 0 0; padding-left: 18px; color: var(--tx); }
  .dbody .bad { color: var(--da); margin-top: 10px; }
  .df { display: flex; justify-content: flex-end; gap: 10px; padding: 14px 22px; border-top: 1px solid var(--ln); }
</style>
