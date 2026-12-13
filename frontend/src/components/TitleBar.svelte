<script lang="ts">
  import Logo from './Logo.svelte';
  import { api } from '../lib/api';
  import { fmtUSDC, currencyLabel } from '../lib/money';
  import { openPopover, profile, settings, saveSettings } from '../lib/store';
  import { togglePopover } from '../lib/ui';

  /** Main screen: show the account pill and the settings button. */
  export let full = false;

  let gear: HTMLButtonElement;

  function initials(name: string): string {
    const parts = (name || '').split(/[^A-Za-z0-9]+/).filter(Boolean);
    if (parts.length >= 2) return (parts[0][0] + parts[1][0]).toUpperCase();
    return (parts[0] || '').slice(0, 2).toUpperCase();
  }

  function toggleTheme(): void {
    const next = document.documentElement.dataset.theme === 'light' ? 'dark' : 'light';
    document.documentElement.dataset.theme = next;
    if ($settings) saveSettings({ theme: next });
  }
</script>

<header class="tb" style="--wails-draggable:drag">
  <div class="brand"><Logo size={24} />Like4Likes<i>Tool</i></div>
  <span class="sp" />
  {#if full}
    <div class="who" title={$profile.Username}>
      <div class="av">{initials($profile.Username)}</div>
      <b>{$profile.Username || '…'}</b>
      <span>Balance</span>
      <span class="coin">{fmtUSDC($profile.Balance)}</span>
      <span>{currencyLabel($profile.Currency)}</span>
    </div>
  {/if}
  <button class="ico" title="Theme" aria-label="Switch light or dark theme" disabled={!$settings} on:click={toggleTheme}>◐</button>
  {#if full}
    <button
      bind:this={gear}
      class="ico"
      class:open={$openPopover?.key === 'settings'}
      title="Settings"
      aria-label="Settings"
      on:click={() => togglePopover({ key: 'settings', kind: 'settings', anchor: gear, uids: [] })}>⚙</button>
  {/if}
  <div class="wc">
    <button title="Minimise" aria-label="Minimise" on:click={() => api.minimise()}>—</button>
    <button title="Maximise" aria-label="Maximise" on:click={() => api.toggleMaximise()}>▢</button>
    <button class="close" title="Close" aria-label="Close" on:click={() => api.quit()}>✕</button>
  </div>
</header>

<style>
  .tb {
    height: 48px; flex: none; display: flex; align-items: center; gap: 12px; padding: 0 0 0 16px;
    border-bottom: 1px solid var(--ln); background: var(--s3);
  }
  .brand { display: flex; align-items: center; gap: 9px; font-family: var(--f-display); font-weight: 600; font-size: 15px; letter-spacing: -.01em; }
  .brand i { font-style: normal; color: var(--prt); }
  .who {
    display: flex; align-items: center; gap: 10px; padding: 5px 12px 5px 5px;
    border: 1px solid var(--ln); border-radius: 999px; background: var(--s1); white-space: nowrap;
  }
  .who .av {
    width: 26px; height: 26px; border-radius: 50%; background: linear-gradient(135deg, #7c5cff, #37e5ff);
    display: grid; place-items: center; font-weight: 700; font-size: 11px; color: #fff;
  }
  .who b { font-weight: 600; max-width: 180px; overflow: hidden; text-overflow: ellipsis; }
  .who span { color: var(--mu); }
  .who .coin { font-family: var(--f-mono); color: var(--tx); font-weight: 500; }
  button, .who { --wails-draggable: no-drag; }
  .ico { width: 34px; height: 34px; border-radius: 9px; display: grid; place-items: center; color: var(--mu); border: 1px solid transparent; }
  .ico:hover:not(:disabled) { border-color: var(--ln); color: var(--tx2); }
  .ico:disabled { opacity: .5; }
  .ico.open { background: var(--pr); border-color: var(--pr); color: #fff; }
  .wc { display: flex; height: 48px; }
  .wc button { width: 46px; height: 48px; display: grid; place-items: center; color: var(--mu); font-size: 14px; }
  .wc button:hover { background: var(--s2); color: var(--tx); }
  .wc .close:hover { background: #e81123; color: #fff; }
</style>
