<script lang="ts">
  import HourBars from './HourBars.svelte';
  import { api, errText } from '../lib/api';
  import { say } from '../lib/ui';
  import { plural, restartCount, updateLocked } from '../lib/update';
  import { fmtUSDC, currencyLabel } from '../lib/money';
  import { fitText } from '../lib/fit';
  import { KIND_CHIPS, chipOn, toggleChip } from '../lib/kinds';
  import { canCapDown as capDownOK, canCapUp as capUpOK, nextCap } from '../lib/cap';
  import type { KindChip } from '../lib/kinds';
  import {
    accounts, connected, globalBlock, isRunnable, now, profile, running, runningSince, saveSettings, settings, settingsError, today,
    updateState,
  } from '../lib/store';

  // Job delay steps through these ranges (seconds); a saved range that is not
  // in the list steps to the nearest one below or above.
  const DELAYS: [number, number][] = [[3, 6], [5, 10], [8, 15], [10, 20], [15, 30], [20, 40], [30, 60], [60, 120]];

  $: ready = $accounts.filter(isRunnable).length;
  $: activeN = $accounts.filter((a) => a.active).length;
  $: cur = currencyLabel($profile.Currency);
  $: earned = fmtUSDC($today.total, true);

  // Stop all lets jobs in hand finish (up to 20 s); keep the button busy meanwhile.
  let stopping = false;
  let stopTimer: ReturnType<typeof setTimeout> | undefined;
  $: if (!$running && stopping) endStopping();

  function endStopping(): void {
    stopping = false;
    clearTimeout(stopTimer);
  }

  async function runAll(): Promise<void> {
    try {
      await api.runAll();
    } catch (e) {
      say(errText(e)); // e.g. refused while the tool updates
    }
  }

  async function stopAll(): Promise<void> {
    stopping = true;
    clearTimeout(stopTimer);
    stopTimer = setTimeout(endStopping, 25000);
    await api.stopAll();
  }

  function duration(since: number | null, at: Date): string {
    if (since == null) return '0m';
    const mins = Math.max(0, Math.floor((at.getTime() - since) / 60000));
    const h = Math.floor(mins / 60);
    return h > 0 ? `${h}h ${mins % 60}m` : `${mins}m`;
  }

  const BLOCKS: Record<string, [string, string]> = {
    DENIED: ['Token refused', 'like4likes refused your API token. Connect again with a new token.'],
    ACCOUNT_LOCKED: ['Account locked', 'Your like4likes account is locked. Contact like4likes support.'],
    BUSY: ['like4likes is busy', 'like4likes is busy. Jobs resume in a minute.'],
  };
  $: block = BLOCKS[$globalBlock];

  // ---- run settings ----
  $: s = $settings;

  function cmp(a: [number, number], b: [number, number]): number {
    return a[0] - b[0] || a[1] - b[1];
  }

  function stepDelay(dir: -1 | 1): void {
    if (!s) return;
    const v: [number, number] = [s.delayMinSec, s.delayMaxSec];
    const next = dir < 0 ? [...DELAYS].reverse().find((d) => cmp(d, v) < 0) : DELAYS.find((d) => cmp(d, v) > 0);
    if (next) saveSettings({ delayMinSec: next[0], delayMaxSec: next[1] });
  }
  $: canDelayDown = !!s && DELAYS.some((d) => cmp(d, [s.delayMinSec, s.delayMaxSec]) < 0);
  $: canDelayUp = !!s && DELAYS.some((d) => cmp(d, [s.delayMinSec, s.delayMaxSec]) > 0);

  function stepParallel(dir: -1 | 1): void {
    if (s) saveSettings({ parallel: Math.min(Math.max(s.parallel + dir, 1), 50) });
  }

  function stepCap(dir: -1 | 1): void {
    if (s) saveSettings({ dailyCap: nextCap(s.dailyCap, dir) });
  }
  $: canCapDown = !!s && capDownOK(s.dailyCap);
  $: canCapUp = !!s && capUpOK(s.dailyCap);

  function toggle(chip: KindChip): void {
    if (!s) return;
    const on = chipOn(chip, s.kinds);
    // Keep at least one chip on: with no job types the accounts only wait.
    if (on && KIND_CHIPS.filter((c) => chipOn(c, s.kinds)).length <= 1) return;
    saveSettings({ kinds: toggleChip(chip, s.kinds, !on) });
  }
</script>

<div class="left">
  <div class="earn">
    <div class="lbl">Earned today</div>
    <!-- A longer number gets a smaller font so the unit always fits (+1.2840 keeps 40 px). -->
    <div class="big" use:fitText={{ key: `${earned} ${cur}`, min: 18 }}>{earned}<small>{cur}</small></div>
    <HourBars byHour={$today.byHour} now={$now} />
  </div>

  <div class="stats">
    <div class="g"><b>{$today.done}</b><span>Done</span></div>
    <div class="r"><b>{$today.failed}</b><span>Failed</span></div>
    <div><b>{$today.skipped}</b><span>Skipped</span></div>
  </div>

  {#if $updateLocked}
    <!-- The update holds the accounts: they start again after it. -->
    <button class="run dis" disabled title="Updating">▶&nbsp; Run all</button>
  {:else if $running || stopping}
    <button class="run stop" on:click={stopAll} disabled={stopping}>{stopping ? 'Stopping…' : '■  Stop all'}</button>
  {:else}
    <button class="run" on:click={runAll} disabled={!$connected || ready === 0}>▶&nbsp; Run all ({ready})</button>
  {/if}
  <div class="runmeta">
    {#if $updateLocked && $updateState}
      {#if $updateState.phase === 'finishing' && $updateState.inFlight === 0}
        <!-- Short label: "Updating to 0.1.2" + this does not fit in the 232 px column. -->
        <span>Updating</span>
        <b class="wb">Stopping the accounts…</b>
      {:else if $updateState.phase === 'finishing'}
        <span>Updating to {$updateState.version}</span>
        <b class="wb">{plural($updateState.inFlight, 'task', 'tasks')} left</b>
      {:else}
        <span>Paused for the update</span>
        <b class="wb">{$restartCount} will restart</b>
      {/if}
    {:else}
    {#if block}
      <span class="warn" title={block[1]}>{block[0]}</span>
    {:else if $running}
      <span>Running {duration($runningSince, $now)}</span>
    {:else}
      <span>Stopped</span>
    {/if}
    {#if $running}
      <b>{activeN} / {$accounts.length} active</b>
    {:else}
      <b>{ready} {ready === 1 ? 'account' : 'accounts'} ready</b>
    {/if}
    {/if}
  </div>

  <div class="opt">
    <div class="lbl">Run settings</div>
    <div class="row">
      <span>Accounts at once</span>
      <div class="step">
        <button aria-label="Fewer accounts at once" disabled={!s || s.parallel <= 1} on:click={() => stepParallel(-1)}>−</button>
        <b>{s ? s.parallel : '–'}</b>
        <button aria-label="More accounts at once" disabled={!s || s.parallel >= 50} on:click={() => stepParallel(1)}>+</button>
      </div>
    </div>
    <div class="row">
      <span>Job delay</span>
      <div class="step" title="Random pause between two jobs of one account">
        <button aria-label="Shorter delay" disabled={!canDelayDown} on:click={() => stepDelay(-1)}>−</button>
        <b>{s ? `${s.delayMinSec}–${s.delayMaxSec}s` : '–'}</b>
        <button aria-label="Longer delay" disabled={!canDelayUp} on:click={() => stepDelay(1)}>+</button>
      </div>
    </div>
    <div class="row">
      <span>Jobs per account</span>
      <div class="step" title="Jobs per account each day">
        <button aria-label="Fewer jobs per account" disabled={!canCapDown} on:click={() => stepCap(-1)}>−</button>
        <b title={s && s.dailyCap === 0 ? 'No limit' : ''}>{s ? (s.dailyCap === 0 ? '∞' : s.dailyCap) : '–'}</b>
        <button aria-label="More jobs per account" disabled={!canCapUp} on:click={() => stepCap(1)}>+</button>
      </div>
    </div>
    <div class="lbl" style="margin-top:6px">Job types</div>
    <div class="kinds">
      {#each KIND_CHIPS as chip (chip.label)}
        <button class="chip" class:on={!!s && chipOn(chip, s.kinds)} aria-pressed={!!s && chipOn(chip, s.kinds)} disabled={!s} on:click={() => toggle(chip)}>{chip.label}</button>
      {/each}
    </div>
    {#if $settingsError}<div class="err" role="alert">{$settingsError}</div>{/if}
  </div>
</div>

<style>
  .left {
    min-width: 0; min-height: 0; display: flex; flex-direction: column; gap: 18px; padding: 20px;
    border-right: 1px solid var(--ln); background: var(--bg); overflow-y: auto; scrollbar-width: none;
  }
  .left::-webkit-scrollbar { width: 0; }
  .left > * { flex: none; }
  .earn .big { font-family: var(--f-display); font-size: 40px; font-weight: 600; letter-spacing: -.03em; line-height: 1.1; margin-top: 4px; }
  .earn .big small { font-size: 15px; font-weight: 500; color: var(--mu); letter-spacing: 0; margin-left: 6px; }
  .earn .big { white-space: nowrap; }
  /* Only past the smallest size (a number far above 99999): the unit goes under it. */
  .earn .big:global(.wrap) { white-space: normal; overflow-wrap: anywhere; }
  .earn .big:global(.wrap) small { display: block; margin-left: 0; }
  .stats { display: grid; grid-template-columns: repeat(3, 1fr); border: 1px solid var(--ln); border-radius: 10px; background: var(--s1); }
  .stats div { padding: 10px 12px; }
  .stats div + div { border-left: 1px solid var(--ln); }
  .stats b { display: block; font-family: var(--f-display); font-size: 18px; font-weight: 600; }
  /* Block, so the line box is the label's own height (the mockup page renders in quirks mode). */
  .stats span { display: block; font-size: 11.5px; color: var(--mu); }
  .stats .g b { color: var(--ok); }
  .stats .r b { color: var(--da); }
  .runmeta { display: flex; justify-content: space-between; color: var(--mu); font-size: 12px; margin-top: -8px; }
  .runmeta > * { white-space: nowrap; }
  .runmeta b { color: var(--ok); font-weight: 600; }
  .runmeta .warn { color: var(--wa); font-weight: 600; }
  .runmeta .wb { color: var(--wa); }
  .run.dis { opacity: .4; cursor: not-allowed; }
  .opt { display: flex; flex-direction: column; gap: 10px; }
  .row { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
  .row > span { color: var(--tx2); white-space: nowrap; }
  .step { display: flex; align-items: center; border: 1px solid var(--ln); border-radius: 8px; background: var(--s1); height: 30px; }
  .step button { width: 28px; height: 100%; text-align: center; color: var(--mu); border-radius: 7px; }
  .step button:hover:not(:disabled) { color: var(--tx); background: var(--s2); }
  .step button:disabled { opacity: .4; }
  .step b { min-width: 46px; text-align: center; font-family: var(--f-mono); font-weight: 500; border-inline: 1px solid var(--ln); line-height: 28px; }
  .kinds { display: flex; flex-wrap: wrap; gap: 6px; }
  .chip {
    height: 28px; padding: 0 11px; border-radius: 999px; border: 1px solid var(--ln); display: inline-flex; align-items: center; gap: 6px;
    color: var(--tx2); background: var(--s1); font-size: 12.5px;
  }
  .chip:hover { border-color: var(--ln2); }
  .chip.on { border-color: var(--pr); background: var(--prs); color: var(--tx); }
  .chip.on::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: var(--prt); }
  .err { color: var(--da); font-size: 12px; }
  /* Below the mockup's 720 px window height (min 680), tighten the gaps so nothing is cut. */
  @media (max-height: 719px) {
    .left { gap: 12px; }
    .runmeta { margin-top: -4px; }
    .opt { gap: 8px; }
  }
</style>
