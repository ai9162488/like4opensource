<script lang="ts">
  // Right side of the Add accounts dialog (mockup §4): one row per pasted
  // line (# · Account · Login · Proxy · Result); a line that is skipped or
  // added with a problem can be clicked, and the fix box under the table
  // explains it and offers "Skip this line".
  import { createEventDispatcher } from 'svelte';
  import { accounts } from '../lib/store';
  import { fixText, lineKind, shortReason } from '../lib/preview';
  import type { PreviewLine } from '../lib/api';
  import type { LineInfo } from '../lib/intake';

  export let lines: PreviewLine[] = [];
  /** What the paste box found in each line, by line number. */
  export let info: (no: number) => LineInfo;
  /** Line number whose fix box is open. */
  export let selected: number | null = null;
  export let busy = false;
  export let hasText = false;
  /** The text changed since this preview: Skip would hit the wrong line. */
  export let stale = false;

  const dispatch = createEventDispatcher<{ skip: number }>();

  $: names = new Map($accounts.map((a) => [a.uid, a.name]));
  $: rows = lines.map((l) => {
    const kind = lineKind(l);
    const li = info(l.no);
    const login = l.login || li.login;
    const name = l.name || (l.uid && names.get(l.uid)) || 'Unknown';
    const id = l.uid || (li.cUser ? `c_user=${li.cUser}` : li.tokenHead ? `${li.tokenHead}…` : '');
    const proxy = kind === 'bad' || kind === 'already' ? '' : l.proxyLabel;
    return { l, kind, login, name, id, proxy };
  });
  $: open = selected !== null ? lines.find((l) => l.no === selected && lineKind(l) !== 'ready' && lineKind(l) !== 'already') : undefined;

  function choose(no: number, kind: string): void {
    if (kind === 'ready' || kind === 'already') return;
    selected = selected === no ? null : no;
  }

  function key(e: KeyboardEvent, no: number, kind: string): void {
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      choose(no, kind);
    }
  }
</script>

<div class="row">
  <div class="lbl">Preview · {lines.length} {lines.length === 1 ? 'line' : 'lines'}</div>
  <span class="hint">{busy ? 'Checking…' : 'Click a line to fix it'}</span>
</div>
<div class="pt scroll-thin" class:busy>
  <div class="ph"><span>#</span><span>Account</span><span>Login</span><span>Proxy</span><span>Result</span></div>
  {#each rows as r (r.l.no)}
    {@const click = r.kind === 'bad' || r.kind === 'warn'}
    <!-- Only clickable rows (role button) take the focus. -->
    <!-- svelte-ignore a11y-no-noninteractive-tabindex -->
    <div
      class="pl"
      class:bad={r.kind === 'bad'}
      class:warn={r.kind === 'warn'}
      class:dim={r.kind === 'already'}
      class:on={selected === r.l.no && click}
      class:click
      role={click ? 'button' : undefined}
      tabindex={click ? 0 : undefined}
      on:click={() => choose(r.l.no, r.kind)}
      on:keydown={(e) => click && key(e, r.l.no, r.kind)}
    >
      <span>{r.l.no}</span>
      <span title={`${r.name}${r.id ? ' · ' + r.id : ''}`}><b>{r.name}</b><small>{r.id || '—'}</small></span>
      {#if r.login === 'cookie'}<span class="tag ck">COOKIE</span>{:else if r.login === 'token'}<span class="tag">TOKEN</span>{:else}<span class="mu2">—</span>{/if}
      {#if r.proxy && r.proxy !== 'Direct'}
        <span title={r.proxy}>{r.proxy}</span>
      {:else}
        <span class="mu2">{r.proxy || '—'}</span>
      {/if}
      {#if r.kind === 'ready'}
        <span class="ok2">✓ Ready</span>
      {:else if r.kind === 'already'}
        <span class="mu2">Already added</span>
      {:else}
        <span class:no2={r.kind === 'bad'} class:wa2={r.kind === 'warn'} title={r.l.err || r.l.note || r.l.result}>{shortReason(r.l)}</span>
      {/if}
    </div>
  {:else}
    <div class="empty">{hasText ? (busy ? 'Reading the lines…' : 'No account lines yet.') : 'Paste accounts on the left. Each line is checked here before anything is added.'}</div>
  {/each}
</div>
{#if open}
  <div class="fixbox" class:warn={lineKind(open) === 'warn'} role="status">
    <b>Line {open.no}:</b>
    {#each fixText(open) as p}{#if p.code}<code>{p.text}</code>{:else}{p.text}{/if}{/each}
    <button class="lnk" disabled={stale} title={stale ? 'Wait for the preview to catch up' : undefined} on:click={() => open && !stale && dispatch('skip', open.no)}>Skip this line</button>
  </div>
{/if}

<style>
  .row { display: flex; align-items: center; justify-content: space-between; gap: 10px; flex: none; }
  .hint { font-size: 12px; color: var(--mu); white-space: nowrap; }
  .pt {
    display: flex; flex-direction: column; border: 1px solid var(--ln); border-radius: 10px; background: var(--s1);
    flex: 0 1 auto; min-height: 0; overflow-y: auto; overflow-x: hidden;
  }
  .pt.busy .pl { opacity: .55; }
  .pt.busy .pl.dim { opacity: .35; }
  .ph, .pl {
    display: grid; grid-template-columns: 22px minmax(0, 1.4fr) 62px minmax(0, 1fr) 96px; gap: 8px; align-items: center;
    padding: 4px 10px; font-size: 12px; flex: none;
  }
  .ph {
    font-size: 10.5px; font-weight: 600; letter-spacing: .05em; text-transform: uppercase; color: var(--mu); background: var(--s2);
    position: sticky; top: 0; z-index: 1;
  }
  .pl + .pl { border-top: 1px solid var(--ln); }
  .pl > span:first-child { font-family: var(--f-mono); color: var(--mu); font-size: 11px; }
  .pl b { display: block; font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .pl small { display: block; font-family: var(--f-mono); font-size: 10.5px; line-height: 1.5; color: var(--mu); overflow: hidden; text-overflow: ellipsis; }
  .pl > span { min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .pl .tag { justify-self: start; }
  .pl.click { cursor: pointer; }
  .pl.click:focus-visible { outline: 2px solid var(--pr); outline-offset: -2px; }
  .pl.bad { background: var(--das); }
  .pl.bad.on { box-shadow: inset 3px 0 0 var(--da); }
  .pl.warn.on { box-shadow: inset 3px 0 0 var(--wa); background: var(--was); }
  .pl.dim { opacity: .6; }
  .ok2 { color: var(--ok); font-weight: 600; }
  .no2 { color: var(--da); font-weight: 600; }
  .wa2 { color: var(--wa); font-weight: 600; }
  .mu2 { color: var(--mu); }
  .empty { padding: 18px 12px; color: var(--mu); font-size: 12px; text-align: center; }
  .fixbox {
    font-size: 12px; color: var(--tx2); padding: 7px 12px; border-radius: 10px; flex: none;
    border: 1px solid color-mix(in srgb, var(--da) 45%, var(--ln)); background: var(--s1);
  }
  .fixbox.warn { border-color: color-mix(in srgb, var(--wa) 45%, var(--ln)); }
  .fixbox code { font-family: var(--f-mono); font-size: 11px; padding: 1px 5px; border-radius: 5px; background: var(--s2); }
  .lnk { color: var(--prt); font-weight: 600; font-size: 12px; white-space: nowrap; }
  .lnk:hover:not(:disabled) { text-decoration: underline; }
  .lnk:disabled { opacity: .45; }
</style>
