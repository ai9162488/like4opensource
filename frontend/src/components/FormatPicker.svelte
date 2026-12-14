<script lang="ts">
  // The Format list of the Add accounts dialog (mockup §4): one radio row per
  // layout with an example, Custom order with a role per column, and the
  // proxy / separator note under the list. The dialog owns the custom
  // columns: this list only reports a picked role and the + / − clicks.
  import { createEventDispatcher } from 'svelte';
  import { MAX_COLUMNS, ROLES } from '../lib/intake';
  import type { Format, Role } from '../lib/intake';

  export let format: Format = 'auto';
  export let custom: Role[] = [];
  /** A column can be added (fewer than MAX_COLUMNS shown). */
  export let canAdd = true;
  /** The last column can be removed (it is past the pasted columns and the minimum of 2). */
  export let canRemove = false;
  /** Columns in the widest pasted line, when that is more than MAX_COLUMNS. */
  export let tooWide = 0;

  const dispatch = createEventDispatcher<{ role: { i: number; role: Role }; add: void; remove: void }>();

  interface Row {
    id: Format;
    name: string;
    code: boolean;
    example: string;
    /** Mono font like the mockup (all rows but Auto-detect). */
    mono: boolean;
  }

  const ROWS: Row[] = [
    { id: 'auto', name: 'Auto-detect', code: false, example: 'finds token, cookie and proxy anywhere in the line · recommended', mono: false },
    { id: 'token|proxy', name: 'token|proxy', code: true, example: 'EAAAAU…|1.2.3.4:8080', mono: true },
    { id: 'cookie|proxy', name: 'cookie|proxy', code: true, example: 'c_user=…; xs=…|1.2.3.4:8080', mono: true },
    { id: 'uid|password|2fa|cookie|token|proxy', name: 'uid|password|2fa|cookie|token|proxy', code: true, example: 'account shop export', mono: true },
    { id: 'email|password|cookie|proxy', name: 'email|password|cookie|proxy', code: true, example: '', mono: true },
    { id: 'custom', name: 'Custom order…', code: false, example: 'pick what each column is', mono: true },
  ];

  function pick(id: Format): void {
    format = id;
  }

  function key(e: KeyboardEvent, id: Format): void {
    if (e.target !== e.currentTarget) return;
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      pick(id);
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const i = ROWS.findIndex((r) => r.id === id) + (e.key === 'ArrowDown' ? 1 : -1);
      const next = ROWS[(i + ROWS.length) % ROWS.length];
      pick(next.id);
      const row = (e.currentTarget as HTMLElement).parentElement?.querySelector<HTMLElement>(`[data-format="${next.id}"]`);
      row?.focus();
    }
  }

  function setRole(i: number, r: string): void {
    dispatch('role', { i, role: r as Role });
  }
</script>

<div class="fmts" role="radiogroup" aria-label="Format">
  {#each ROWS as r (r.id)}
    <div
      class="fo"
      class:custom={r.id === 'custom'}
      class:on={format === r.id}
      role="radio"
      aria-checked={format === r.id}
      tabindex={format === r.id ? 0 : -1}
      data-format={r.id}
      on:click={() => pick(r.id)}
      on:keydown={(e) => key(e, r.id)}
    >
      <i />
      {#if r.code}<code>{r.name}</code>{:else}<b>{r.name}</b>{/if}
      {#if r.id === 'custom' && format === 'custom'}
        <span class="roles">
          {#each custom as role, i}
            <select class="role" aria-label={`Column ${i + 1}`} value={role} on:change={(e) => setRole(i, e.currentTarget.value)} on:click|stopPropagation>
              {#each ROLES as o}<option value={o}>{o}</option>{/each}
            </select>
          {/each}
          <span class="cols">
            <button class="colb" aria-label="Add a column" title={canAdd ? 'Add a column' : `At most ${MAX_COLUMNS} columns`} disabled={!canAdd} on:click|stopPropagation={() => dispatch('add')}>+ column</button>
            <button class="colb" aria-label="Remove the last column" title="Remove the last column" disabled={!canRemove} on:click|stopPropagation={() => dispatch('remove')}>−</button>
          </span>
          {#if tooWide > 0}<span class="wide">Lines have {tooWide} columns · the first {MAX_COLUMNS} are read</span>{/if}
        </span>
      {:else}
        <span class:mono={r.mono}>{r.example}</span>
      {/if}
    </div>
  {/each}
  <div class="fnote">
    Proxy (optional): <b>ip:port · host:port:user:pass · user:pass@ip:port · http:// · socks5://</b><br />
    {#if format === 'auto'}
      Other host-name forms need <b>http://</b> or <b>socks5://</b> · separators: <b>| ; , tab</b>
    {:else}
      Separators: <b>| tab</b>
    {/if}
  </div>
</div>

<style>
  .fmts { display: flex; flex-direction: column; border: 1px solid var(--ln); border-radius: 10px; background: var(--s1); overflow: hidden; flex: none; }
  .fo {
    display: grid; grid-template-columns: 14px auto minmax(0, 1fr); gap: 8px; align-items: center; padding: 4px 10px; font-size: 12px;
    cursor: pointer; outline-offset: -2px;
  }
  .fo + .fo { border-top: 1px solid var(--ln); }
  .fo:hover:not(.on) { background: color-mix(in srgb, var(--s2) 70%, transparent); }
  .fo i { width: 12px; height: 12px; border-radius: 50%; border: 1.5px solid var(--ln2); }
  .fo.on { background: var(--prs); }
  .fo.on i { border: 4px solid var(--pr); }
  .fo b { font-weight: 600; }
  .fo code {
    font-family: var(--f-mono); font-size: 11px; padding: 1px 5px; border-radius: 5px; background: var(--s2); color: var(--tx); line-height: 1.5;
  }
  .fo span { color: var(--mu); font-size: 11.5px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; font-family: var(--f-body); }
  .fo span.mono { font-family: var(--f-mono); }
  /* Every column's role stays visible: the selects wrap onto more lines, never scroll. */
  .fo .roles { display: flex; flex-wrap: wrap; gap: 3px 4px; overflow: visible; white-space: normal; padding: 1px 0; }
  .fo.custom.on { align-items: start; }
  .fo.custom.on > i, .fo.custom.on > b { margin-top: 3px; }
  .role {
    appearance: none; -webkit-appearance: none; flex: none; height: 20px; padding: 0 15px 0 5px; border-radius: 5px; border: 1px solid var(--ln2);
    background: var(--s1) no-repeat right 4px center / 8px 5px; color: var(--tx); font-family: var(--f-mono); font-size: 11px; cursor: pointer;
    background-image: linear-gradient(45deg, transparent 50%, var(--mu) 50%), linear-gradient(-45deg, transparent 50%, var(--mu) 50%);
    background-size: 4px 4px, 4px 4px; background-position: right 8px center, right 4px center;
  }
  .role:focus-visible { outline: 2px solid var(--pr); outline-offset: 0; }
  /* + column / −: neutral, same height and border as a role select. */
  .fo .cols { display: inline-flex; gap: 4px; flex: none; overflow: visible; }
  .colb {
    height: 20px; padding: 0 6px; min-width: 20px; border-radius: 5px; border: 1px dashed var(--ln2); background: transparent; color: var(--mu);
    font-family: var(--f-mono); font-size: 11px; line-height: 18px; cursor: pointer;
  }
  .colb:hover:not(:disabled) { color: var(--tx); border-color: var(--mu); }
  .colb:disabled { opacity: .4; cursor: default; }
  .colb:focus-visible { outline: 2px solid var(--pr); outline-offset: 0; }
  .fo .wide { flex-basis: 100%; font-size: 11px; color: var(--wa); white-space: normal; }
  .fnote { padding: 6px 10px; border-top: 1px solid var(--ln); font-size: 11.5px; color: var(--mu); line-height: 1.6; }
  .fnote b { font-family: var(--f-mono); font-weight: 500; color: var(--tx2); font-size: 11px; line-height: 1; }
</style>
