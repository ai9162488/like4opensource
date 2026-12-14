<script lang="ts">
  import { createEventDispatcher } from 'svelte';
  import type { RowView } from '../lib/update';
  import { updateLocked } from '../lib/update';
  import {
    avatarColour, dotClass, fixMode, initials, kindLabel, pillClass, pillText, proxyLong, proxyShort, rowAction, statusLine, PENDING,
  } from '../lib/accounts';
  import { fmtUSDC } from '../lib/money';
  import { startAccounts, stopAccounts } from '../lib/actions';
  import { openPopover } from '../lib/store';
  import { narrow, togglePopover } from '../lib/ui';

  export let a: RowView;
  export let selected = false;
  /** Opened in the detail panel, or a menu / fix box of this row is open. */
  export let focused = false;
  export let checking = false;
  export let nowMs = Date.now();

  const dispatch = createEventDispatcher<{ check: { shift: boolean }; focus: void }>();

  let moreBtn: HTMLButtonElement;
  let fixBtn: HTMLButtonElement;

  $: action = rowAction(a);
  $: px = proxyShort(a, $narrow);
  $: running = a.state === 'Running';
  $: earned = a.earnedToday || 0;
  $: amount = earned > 0 ? fmtUSDC(earned, true) : a.state === PENDING ? '—' : fmtUSDC(0);
  $: menuOpen = $openPopover?.key === `more:${a.uid}`;
  $: fixOpen = $openPopover?.key === `fix:${a.uid}`;

  function openMenu(): void {
    togglePopover({ key: `more:${a.uid}`, kind: 'menu', anchor: moreBtn, uids: [a.uid], row: a.uid });
  }

  function openFix(): void {
    togglePopover({ key: `fix:${a.uid}`, kind: 'fix', anchor: fixBtn, uids: [a.uid], row: a.uid, mode: fixMode(a) });
  }

  function context(e: MouseEvent): void {
    e.preventDefault();
    if (!menuOpen) openMenu();
  }

  function rowKey(e: KeyboardEvent): void {
    if (e.target !== e.currentTarget) return;
    if (e.key === 'Enter') dispatch('focus');
    if (e.key === ' ') {
      e.preventDefault();
      dispatch('check', { shift: e.shiftKey });
    }
  }
</script>

<div
  class="acc"
  class:sel={selected}
  class:focus={focused}
  data-uid={a.uid}
  data-pop-frame
  role="row"
  tabindex="-1"
  aria-selected={selected}
  on:click={() => dispatch('focus')}
  on:keydown={rowKey}
  on:contextmenu={context}
>
  <button
    class="cb"
    class:on={selected}
    role="checkbox"
    aria-checked={selected}
    aria-label="Select {a.name || a.uid}"
    on:click|stopPropagation={(e) => dispatch('check', { shift: e.shiftKey })}
  />
  <div class="pic {dotClass(a)}" style="background:{avatarColour(a.uid)}">{initials(a.name || a.uid)}</div>
  <div class="nm">
    <b title={a.name}>{a.name || 'Unknown account'}</b>
    <span>{a.unverified ? 'ID unknown' : a.uid}</span>
  </div>
  <div class="via">
    <span class="tag" class:ck={a.login === 'cookie'}>{a.login === 'cookie' ? 'COOKIE' : 'TOKEN'}</span>
    <div class="px" title={proxyLong(a)}>{px}</div>
  </div>
  <div class="st">
    <div class="sth">
      <span class="pill {pillClass(a)}" title={a.state}>{checking ? 'Checking…' : pillText(a, nowMs)}</span>
      <em class:z={earned <= 0}>{amount}</em>
    </div>
    {#if a.finishing}
      <small title="{kindLabel(a.currentKind)} → {a.currentTarget}">Finishing this task…</small>
    {:else if running && a.currentKind}
      <small title="{kindLabel(a.currentKind)} → {a.currentTarget}">{kindLabel(a.currentKind)} → <b>{a.currentTarget}</b></small>
    {:else}
      <small title={statusLine(a)}>{statusLine(a)}</small>
    {/if}
    {#if running && a.progress > 0}<div class="prog"><i style="width:{Math.round(a.progress * 100)}%" /></div>{/if}
  </div>
  <div class="act">
    {#if action === 'stop'}
      <button class="pb stop" title="Stop this account" aria-label="Stop this account" on:click|stopPropagation={() => stopAccounts([a.uid])}>■</button>
    {:else if action === 'start' && $updateLocked}
      <button class="pb go dis" disabled title="Updating" aria-label="Start this account (updating)">▶</button>
    {:else if action === 'start'}
      <button class="pb go" title="Start this account" aria-label="Start this account" on:click|stopPropagation={() => startAccounts([a.uid])}>▶</button>
    {:else if action === 'pending'}
      <button class="pb off" disabled title="like4likes is reviewing this account" aria-label="Under review">⏳</button>
    {:else}
      <button
        bind:this={fixBtn}
        class="pb fixb"
        class:open={fixOpen}
        title={a.state === 'Proxy failed' ? 'Change the proxy' : a.state === 'Not accepted' ? 'Send it for review again' : 'Paste a new login'}
        on:click|stopPropagation={openFix}>Fix</button>
    {/if}
    <button bind:this={moreBtn} class="more" class:open={menuOpen} title="More" aria-label="More actions" on:click|stopPropagation={openMenu}>⋯</button>
  </div>
</div>

<style>
  .acc {
    position: relative; display: grid; grid-template-columns: 16px 36px minmax(0, 1fr) minmax(0, 1fr) minmax(0, 1.45fr) 70px;
    align-items: center; gap: 10px; padding: 10px 12px; border: 1px solid var(--ln); border-radius: 11px; background: var(--s1);
    flex: none; outline: 0;
  }
  .acc:hover { border-color: var(--ln2); }
  .acc.sel { background: color-mix(in srgb, var(--pr) 13%, var(--s1)); border-color: color-mix(in srgb, var(--pr) 70%, var(--ln)); }
  .acc.focus {
    background: color-mix(in srgb, var(--pr) 17%, var(--s1)); border-color: var(--pr);
    box-shadow: inset 4px 0 0 var(--pr), 0 0 0 3px var(--prs);
  }
  .acc.focus .nm b { color: var(--prt); }
  .via { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
  .px { font-size: 11.5px; color: var(--mu); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .st { min-width: 0; display: flex; flex-direction: column; gap: 4px; }
  .sth { display: flex; align-items: center; justify-content: space-between; gap: 6px; }
  .sth em { font-style: normal; font-family: var(--f-mono); font-weight: 500; font-size: 12px; color: var(--tx); white-space: nowrap; }
  .sth em.z { color: var(--mu); }
  /* A long amount wins over a long pill: the pill ends in "…" (its title has the full state). */
  .sth em { flex: none; }
  .sth .pill { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
  .st small { font-size: 11.5px; color: var(--mu); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .st small b { color: var(--tx2); font-weight: 500; }
  .prog { height: 3px; border-radius: 2px; background: var(--s2); overflow: hidden; }
  .prog i { display: block; height: 100%; background: linear-gradient(90deg, var(--pr), var(--cy)); transition: width .4s; }
  .act { display: flex; gap: 4px; justify-content: flex-end; min-width: 0; }
  .pb.dis { opacity: .4; cursor: not-allowed; }
  /* Narrow window: give the status column the room it needs (same grid as the header). */
  @media (max-width: 1199px) {
    /* Floors fit the longest name / UID, an IPv4 proxy and the widest pill + amount. */
    .acc { grid-template-columns: 16px 36px minmax(108px, 1fr) minmax(85px, .8fr) minmax(158px, 1.5fr) 70px; gap: 6px; padding: 10px; }
    .sth { gap: 4px; }
    .sth .pill { font-size: 11px; padding: 2px 7px; }
  }
</style>
