<script lang="ts">
  // Renders the one open popover (store.openPopover) next to its button.
  import Popover from './Popover.svelte';
  import RowMenu from './RowMenu.svelte';
  import FixPopover from './FixPopover.svelte';
  import ProxyPopover from './ProxyPopover.svelte';
  import KindsPopover from './KindsPopover.svelte';
  import CapPopover from './CapPopover.svelte';
  import SettingsPopover from './SettingsPopover.svelte';
  import { SORTS } from '../lib/accounts';
  import { accounts, openPopover } from '../lib/store';
  import { sortKey } from '../lib/ui';

  $: p = $openPopover;
  $: picked = p ? p.uids.map((u) => $accounts.find((a) => a.uid === u)).filter((a): a is NonNullable<typeof a> => !!a) : [];
  // An account popover whose accounts were all removed closes.
  $: if (p && p.uids.length > 0 && picked.length === 0) openPopover.set(null);
  $: one = picked[0];
  $: menu = p?.kind === 'menu' || p?.kind === 'sort';
  $: width = p?.kind === 'menu' ? 210 : p?.kind === 'sort' ? 170 : p?.kind === 'settings' ? 260 : 320;

  function close(): void {
    openPopover.set(null);
  }
</script>

{#if p && (p.uids.length === 0 || picked.length > 0)}
  {#key p.key + '|' + p.kind}
    <Popover
      anchor={p.anchor}
      variant={menu ? 'menu' : 'pop'}
      {width}
      align={p.bulk ? 'start' : 'end'}
      inset={p.kind === 'menu' ? 11 : 9}
      gap={p.bulk ? 9 : -13}
      useFrame={p.kind !== 'settings' && p.kind !== 'sort'}
      label={p.kind}
      on:close={close}
    >
      {#if p.kind === 'menu' && one}
        <RowMenu a={one} pop={p} />
      {:else if (p.kind === 'fix' || (p.kind === 'proxy' && !p.bulk)) && one}
        <FixPopover a={one} mode={p.kind === 'proxy' ? 'proxy' : p.mode || 'login'} />
      {:else if p.kind === 'proxy'}
        <ProxyPopover uids={picked.map((a) => a.uid)} />
      {:else if p.kind === 'kinds'}
        <KindsPopover {picked} bulk={!!p.bulk} />
      {:else if p.kind === 'cap' && one}
        <CapPopover a={one} />
      {:else if p.kind === 'settings'}
        <SettingsPopover />
      {:else if p.kind === 'sort'}
        <div class="menu-body" role="menu">
          {#each SORTS as s (s.id)}
            <button role="menuitemradio" aria-checked={$sortKey === s.id} class:hi={$sortKey === s.id} on:click={() => { sortKey.set(s.id); close(); }}>
              {s.label}{#if $sortKey === s.id}<kbd>✓</kbd>{/if}
            </button>
          {/each}
        </div>
      {/if}
    </Popover>
  {/key}
{/if}
