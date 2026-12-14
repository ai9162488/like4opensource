<script lang="ts">
  // Middle column: header, tabs, the search / bulk bar and the account rows
  // (scrolling inside their area, with a thin scrollbar and a bottom fade).
  import { onDestroy, tick } from 'svelte';
  import AccountRow from './AccountRow.svelte';
  import BulkBar from './BulkBar.svelte';
  import UpdateBanner from './UpdateBanner.svelte';
  import { TABS, SORTS, matches, sortAccounts, tabOf } from '../lib/accounts';
  import type { SortKey, Tab } from '../lib/accounts';
  import type { AccountView } from '../lib/api';
  import { currencyLabel } from '../lib/money';
  import { focusUID, openPopover, profile, selection } from '../lib/store';
  import { shownAccounts as accounts, updateLocked } from '../lib/update';
  import { addDialog, checking, narrow, shownSelection, sortKey, togglePopover, waitNow } from '../lib/ui';

  let tab: Tab = 'all';
  let query = '';
  let sortBtn: HTMLButtonElement;
  let lastClicked: string | null = null;

  $: counts = {
    all: $accounts.length,
    running: $accounts.filter((a) => tabOf(a) === 'running').length,
    pending: $accounts.filter((a) => tabOf(a) === 'pending').length,
    attention: $accounts.filter((a) => tabOf(a) === 'attention').length,
    off: $accounts.filter((a) => tabOf(a) === 'off').length,
  } as Record<Tab, number>;
  // Rows never move under the pointer: while the pointer is over the list, a
  // popover is open or rows are selected, the shown order is kept and only
  // rows that join or leave are applied (new ones at the end). The full sort
  // runs again when that ends, or when the sort, tab or search changes.
  let hovering = false;
  let order: string[] = [];
  let arrangedFor = '';
  $: frozen = hovering || !!$openPopover || $selection.size > 0;
  $: members = $accounts.filter((a) => (tab === 'all' || tabOf(a) === tab) && matches(a, query));
  $: shown = arrange(members, $sortKey, frozen, tab + '\u0000' + query);

  function arrange(list: AccountView[], key: SortKey, hold: boolean, filter: string): AccountView[] {
    const by = new Map(list.map((a) => [a.uid, a]));
    const k = key + '\u0000' + filter;
    if (!hold || k !== arrangedFor) {
      arrangedFor = k;
      const sorted = sortAccounts(list, key);
      order = sorted.map((a) => a.uid);
      return sorted;
    }
    const kept = order.filter((u) => by.has(u));
    const keptSet = new Set(kept);
    const added = sortAccounts(list.filter((a) => !keptSet.has(a.uid)), key);
    order = [...kept, ...added.map((a) => a.uid)];
    return order.map((u) => by.get(u) as AccountView);
  }
  $: picked = shown.filter((a) => $selection.has(a.uid));
  $: shownSelection.set(picked.map((a) => a.uid));
  $: hidden = $selection.size - picked.length;
  $: allPicked = shown.length > 0 && picked.length === shown.length;
  $: cur = currencyLabel($profile.Currency);
  $: sortLabel = SORTS.find((s) => s.id === $sortKey)?.label || '';
  $: rowHi = $openPopover?.row || null;

  // Changing the tab or the search drops selected rows that are no longer
  // shown, so a bulk action never touches rows the user cannot see.
  let filterKey = '';
  $: pruneOnFilter(tab + '\u0000' + query);
  function pruneOnFilter(k: string): void {
    if (k === filterKey) return;
    filterKey = k;
    const visible = new Set(shown.map((a) => a.uid));
    const sel = $selection;
    if ([...sel].some((u) => !visible.has(u))) selection.set(new Set([...sel].filter((u) => visible.has(u))));
    lastClicked = null;
  }

  function check(uid: string, shift: boolean): void {
    const next = new Set($selection);
    if (shift && lastClicked && lastClicked !== uid) {
      const ids = shown.map((a) => a.uid);
      const i = ids.indexOf(lastClicked);
      const j = ids.indexOf(uid);
      if (i >= 0 && j >= 0) {
        // The range takes the new state of the clicked box (checked ⇒ unchecks).
        const on = !next.has(uid);
        for (const u of ids.slice(Math.min(i, j), Math.max(i, j) + 1)) {
          if (on) next.add(u);
          else next.delete(u);
        }
        selection.set(next);
        lastClicked = uid;
        return;
      }
    }
    if (next.has(uid)) next.delete(uid);
    else next.add(uid);
    selection.set(next);
    lastClicked = uid;
  }

  function toggleAll(): void {
    if (allPicked) selection.set(new Set());
    else selection.set(new Set(shown.map((a) => a.uid)));
  }

  // ---- scrollbar (the native one is hidden; this one matches the mockup) ----
  let list: HTMLDivElement;
  let thumbTop = 0;
  let thumbH = 0;
  let track = 0;
  let overflow = false;

  function measure(): void {
    if (!list) return;
    const { scrollTop, scrollHeight, clientHeight } = list;
    track = Math.max(0, clientHeight - 16);
    overflow = scrollHeight > clientHeight + 1;
    thumbH = overflow ? Math.max(28, (clientHeight / scrollHeight) * track) : 0;
    const room = track - thumbH;
    const max = scrollHeight - clientHeight;
    thumbTop = overflow && max > 0 ? (scrollTop / max) * room : 0;
  }

  $: shown, tick().then(measure);
  const ro = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(() => measure()) : null;
  $: if (list && ro) ro.observe(list);
  onDestroy(() => ro?.disconnect());

  let drag: { y: number; top: number } | null = null;
  function thumbDown(e: PointerEvent): void {
    drag = { y: e.clientY, top: list.scrollTop };
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    e.preventDefault();
  }
  function thumbMove(e: PointerEvent): void {
    if (!drag) return;
    const room = track - thumbH;
    if (room <= 0) return;
    const max = list.scrollHeight - list.clientHeight;
    list.scrollTop = drag.top + ((e.clientY - drag.y) / room) * max;
  }
  function trackDown(e: PointerEvent): void {
    if (e.target !== e.currentTarget) return;
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
    list.scrollTop += (e.clientY - r.top < thumbTop ? -1 : 1) * list.clientHeight * 0.9;
  }

</script>

<section class="mid">
  <UpdateBanner />
  <div class="mh">
    <h3>Accounts<span>{$accounts.length}</span></h3>
    <span class="sp" />
    <button class="btn" class:dis={$updateLocked} disabled={$updateLocked} title={$updateLocked ? 'Updating' : undefined} on:click={() => addDialog.set('file')}>⇪ Import file</button>
    <button class="btn pri" class:dis={$updateLocked} disabled={$updateLocked} title={$updateLocked ? 'Updating' : undefined} on:click={() => addDialog.set('paste')}>＋ Add accounts</button>
  </div>

  <div class="tabs" role="tablist">
    {#each TABS as t (t.id)}
      <button role="tab" aria-selected={tab === t.id} class:on={tab === t.id} class:att={t.id === 'attention'} on:click={() => (tab = t.id)}>
        <span class="long">{t.label}</span><span class="short">{t.short}</span><b>{counts[t.id]}</b>
      </button>
    {/each}
  </div>

  {#if picked.length > 0}
    <BulkBar {picked} all={allPicked} on:toggleAll={toggleAll} on:clear={() => selection.set(new Set())} />
  {:else}
    <div class="bar norm">
      <button
        class="cb"
        class:part={hidden > 0}
        role="checkbox"
        aria-checked="false"
        aria-label="Select all shown accounts"
        disabled={shown.length === 0}
        on:click={toggleAll}
      />
      <span class="bl">Select all</span>
      <label class="search">⌕ <input bind:value={query} placeholder={$narrow ? 'Search' : 'Search name or UID'} spellcheck="false" /></label>
      <span class="sp" />
      <button
        bind:this={sortBtn}
        class="sort"
        class:on={$openPopover?.key === 'sort'}
        on:click={() => togglePopover({ key: 'sort', kind: 'sort', anchor: sortBtn, uids: [] })}>Sort: <b>{sortLabel} ▾</b></button>
    </div>
  {/if}

  <div class="lh" role="row">
    <span>Account</span><span>Login · Proxy</span><span><i>Status</i><i>Today, {cur}</i></span>
  </div>

  <div class="lw" on:mouseenter={() => (hovering = true)} on:mouseleave={() => (hovering = false)}>
    <div class="list" bind:this={list} on:scroll={measure} role="grid" aria-label="Accounts">
      {#each shown as a (a.uid)}
        <AccountRow
          {a}
          selected={$selection.has(a.uid)}
          focused={$focusUID === a.uid || rowHi === a.uid}
          checking={$checking.has(a.uid)}
          nowMs={$waitNow}
          on:check={(e) => check(a.uid, e.detail.shift)}
          on:focus={() => focusUID.set(a.uid)}
        />
      {:else}
        <div class="empty">
          {#if $accounts.length === 0}
            No accounts yet. Press <b>Add accounts</b> to paste tokens or cookies.
          {:else if query}
            No account matches “{query}”.
          {:else}
            No accounts in this tab.
          {/if}
        </div>
      {/each}
    </div>
    {#if overflow}
      <!-- svelte-ignore a11y-no-static-element-interactions -->
      <i class="sbar" on:pointerdown={trackDown}>
        <b style="top:{thumbTop}px;height:{thumbH}px" on:pointerdown|stopPropagation={thumbDown} on:pointermove={thumbMove} on:pointerup={() => (drag = null)} />
      </i>
    {/if}
  </div>
</section>

<style>
  .mid { min-width: 0; min-height: 0; display: flex; flex-direction: column; gap: 14px; padding: 20px 20px 0; }
  .mh { display: flex; align-items: center; gap: 12px; flex: none; }
  .mh h3 { margin: 0; font-family: var(--f-display); font-size: 18px; font-weight: 600; }
  .mh h3 span { color: var(--mu); font-weight: 500; margin-left: 4px; }
  .mh .btn.dis { opacity: .4; cursor: not-allowed; }
  .tabs { display: flex; gap: 4px; border-bottom: 1px solid var(--ln); flex: none; }
  .tabs button { padding: 8px 12px; color: var(--mu); font-weight: 500; border-bottom: 2px solid transparent; margin-bottom: -1px; white-space: nowrap; }
  .tabs button:hover:not(.on) { color: var(--tx2); }
  .tabs b { font-family: var(--f-mono); font-weight: 500; margin-left: 6px; font-size: 11.5px; padding: 1px 6px; border-radius: 6px; background: var(--s2); color: var(--tx2); }
  .tabs button.on { color: var(--tx); border-color: var(--pr); font-weight: 600; }
  .tabs button.on b { background: var(--pr); color: #fff; }
  .tabs button.att b { background: var(--das); color: var(--da); }
  .short { display: none; }
  .bar { display: flex; align-items: center; gap: 8px; height: 42px; padding: 0 12px; border-radius: 10px; border: 1px solid var(--ln); background: var(--s1); flex: none; }
  .bar .bl { color: var(--mu); font-size: 12.5px; white-space: nowrap; }
  .search {
    height: 30px; flex: 1; max-width: 240px; min-width: 0; white-space: nowrap; overflow: hidden; font-size: 12.5px; border-radius: 9px;
    border: 1px solid var(--ln); background: var(--s1); display: flex; align-items: center; gap: 8px; padding: 0 10px; color: var(--mu);
  }
  .search:focus-within { border-color: var(--pr); }
  .search input { flex: 1; min-width: 0; border: 0; outline: 0; background: transparent; color: var(--tx); font-size: 12.5px; padding: 0; }
  .search input::placeholder { color: var(--mu); opacity: 1; }
  .sort { color: var(--mu); font-size: 12.5px; white-space: nowrap; border-radius: 6px; padding: 2px 4px; margin-right: -4px; }
  .sort b { color: var(--tx2); font-weight: 600; }
  .sort:hover b, .sort.on b { color: var(--prt); }
  .lh {
    display: grid; grid-template-columns: 16px 36px minmax(0, 1fr) minmax(0, 1fr) minmax(0, 1.45fr) 70px; gap: 10px; padding: 0 27px 0 13px;
    font-size: 11px; font-weight: 600; letter-spacing: .05em; text-transform: uppercase; color: var(--mu); flex: none;
  }
  .lh span { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .lh span:nth-child(1) { grid-column: 3; }
  .lh span:nth-child(3) { display: flex; justify-content: space-between; gap: 6px; white-space: nowrap; }
  .lh i { font-style: normal; }
  .lw { position: relative; flex: 1; min-height: 0; display: flex; }
  .lw::after {
    content: ''; position: absolute; left: 0; right: 14px; bottom: 0; height: 36px;
    background: linear-gradient(transparent, var(--bg)); pointer-events: none;
  }
  .list {
    display: flex; flex-direction: column; gap: 8px; overflow-y: auto; min-height: 0; flex: 1; padding: 0 14px 16px 0;
    scrollbar-width: none;
  }
  .list::-webkit-scrollbar { width: 0; }
  .sbar { position: absolute; right: 0; top: 0; bottom: 16px; width: 6px; border-radius: 6px; background: var(--s2); }
  .sbar b { position: absolute; left: 0; right: 0; border-radius: 6px; background: var(--ln2); cursor: default; touch-action: none; }
  .sbar b:hover { background: color-mix(in srgb, var(--ln2) 70%, var(--mu)); }
  .empty { padding: 28px 12px; text-align: center; color: var(--mu); }
  .empty b { color: var(--tx2); }
  /* Narrow window: shorter tab names so the five tabs fit. */
  @media (max-width: 1199px) {
    .mid { padding: 20px 10px 0; }
    .list { padding-right: 10px; }
    .lw::after { right: 10px; }
    .lh { grid-template-columns: 16px 36px minmax(108px, 1fr) minmax(85px, .8fr) minmax(158px, 1.5fr) 70px; gap: 6px; padding: 0 21px 0 11px; letter-spacing: .02em; }
    .tabs button { padding: 8px 9px; }
    .tabs .long { display: none; }
    .tabs .short { display: inline; }
  }
</style>
