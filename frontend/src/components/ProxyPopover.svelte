<script lang="ts">
  // Proxy for several selected accounts: rotate a list over them (in the
  // order they are shown), the same proxy for all, or no proxy.
  import { onMount } from 'svelte';
  import { api, errText } from '../lib/api';
  import { openPopover } from '../lib/store';

  /** Account ids in display order (rotation follows it). */
  export let uids: string[] = [];

  type Mode = 'rotate' | 'same' | 'remove';
  const MODES: { id: Mode; label: string }[] = [
    { id: 'rotate', label: 'Rotate this list' },
    { id: 'same', label: 'Same for all' },
    { id: 'remove', label: 'Remove proxy' },
  ];

  let mode: Mode = 'rotate';
  let list = '';
  let busy = false;
  let err = '';
  let area: HTMLTextAreaElement;

  $: n = uids.length;
  $: lines = list.split(/\r?\n/).filter((l) => l.trim() && !l.trim().startsWith('#')).length;
  $: canApply = !busy && n > 0 && (mode === 'remove' || lines > 0);

  onMount(() => area?.focus());

  async function apply(): Promise<void> {
    err = '';
    busy = true;
    try {
      await api.setProxy(uids, mode, mode === 'remove' ? '' : list);
      openPopover.set(null);
    } catch (e) {
      err = errText(e);
    } finally {
      busy = false;
    }
  }
</script>

<div class="pop-body">
  <h4>Proxy for {n} selected {n === 1 ? 'account' : 'accounts'}</h4>
  <textarea
    bind:this={area}
    bind:value={list}
    class="pta"
    rows="3"
    disabled={mode === 'remove'}
    placeholder={'One proxy per line\nip:port · ip:port:user:pass\nhttp:// or socks5://'}
    spellcheck="false"
    aria-label="Proxy list"
  />
  <div class="seg" role="radiogroup" aria-label="How to use the list">
    {#each MODES as m (m.id)}
      <button role="radio" aria-checked={mode === m.id} class:on={mode === m.id} on:click={() => (mode = m.id)}>{m.label}</button>
    {/each}
  </div>
  {#if mode === 'rotate' && lines > 0 && lines < n}
    <span class="mu">{lines} {lines === 1 ? 'proxy' : 'proxies'} for {n} accounts: the list repeats.</span>
  {:else if mode === 'remove'}
    <span class="mu">These accounts will use your own internet.</span>
  {/if}
  {#if err}<span class="bad" role="alert">{err}</span>{/if}
  <div class="pf">
    <button class="btn" on:click={() => openPopover.set(null)}>Cancel</button>
    <button class="btn pri" disabled={!canApply} on:click={apply}>{busy ? 'Applying…' : `Apply to ${n}`}</button>
  </div>
</div>
