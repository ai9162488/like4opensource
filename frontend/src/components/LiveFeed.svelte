<script lang="ts">
  // Right column: what the accounts did in the last 15 minutes, newest
  // first, and a footer that says what happens next.
  import { feedLine, hhmm, secondsLeft, timeMs } from '../lib/accounts';
  import { fmtUSDC, currencyLabel } from '../lib/money';
  import { accounts, blockUntil, feedEvents, globalBlock, now, profile, running, updateState } from '../lib/store';
  import { narrow, waitNow } from '../lib/ui';
  import { feedRow, plural, restartCount, retryLeft, updateLocked } from '../lib/update';

  const WINDOW_MS = 15 * 60 * 1000;
  const MAX_LINES = 60;

  $: cur = currencyLabel($profile.Currency);
  $: since = Math.max($now.getTime(), $waitNow) - WINDOW_MS;
  $: lines = $feedEvents
    .filter((e) => timeMs(e.At) >= since)
    .slice(0, MAX_LINES)
    .map((e) => feedLine(e, (n) => fmtUSDC(n, true)));

  // Next fetch: the soonest waiting account. The ring shows how much of that
  // wait has passed (measured from when the wait was first seen).
  const firstSeen = new Map<number, number>();
  $: nextWait = $accounts
    .filter((a) => a.active && a.state === 'Waiting')
    .map((a) => timeMs(a.waitUntil))
    .filter((t) => t > $waitNow)
    .sort((x, y) => x - y)[0];
  $: ring = ringPart(nextWait, $waitNow);
  $: busyLeft = $globalBlock === 'BUSY' ? secondsLeft($blockUntil, $waitNow) : 0;
  $: working = $accounts.filter((a) => a.state === 'Running').length;
  // The update under way is the newest line while it lasts.
  $: upd = $updateState;
  $: updLine = upd ? { time: hhmm(new Date(upd.phaseAt).toISOString()), ...feedRow(upd, $updateLocked, $retryLeft, $restartCount) } : null;

  function ringPart(until: number | undefined, nowMs: number): number {
    if (!until) return 0;
    if (!firstSeen.has(until)) {
      firstSeen.set(until, nowMs);
      if (firstSeen.size > 200) firstSeen.delete(firstSeen.keys().next().value as number);
    }
    const start = firstSeen.get(until) || nowMs;
    const total = Math.max(1, until - start);
    return Math.min(1, Math.max(0, (nowMs - start) / total));
  }
</script>

<aside class="right">
  <div class="rh"><h3>Live activity</h3><span>{cur} · last 15 min</span></div>
  <div class="feed" aria-live="polite">
    {#if updLine}
      <div class="ev">
        <time>{updLine.time}</time>
        <p><b>{updLine.what}</b><span title={updLine.sub}>{updLine.sub}</span></p>
        <em class={updLine.cls}>{updLine.amount}</em>
      </div>
    {/if}
    {#each lines as l, i (i)}
      <div class="ev">
        <time>{l.time}</time>
        <p><b>{l.who}</b> {l.what}{#if l.sub}<span title={l.sub}>{l.sub}</span>{/if}</p>
        <em class={l.cls}>{l.amount}</em>
      </div>
    {:else}
      {#if !updLine}<div class="none">{$running ? 'Waiting for the first jobs…' : 'Nothing in the last 15 minutes.'}</div>{/if}
    {/each}
  </div>
  <div class="foot">
    {#if upd && $updateLocked && upd.phase === 'finishing'}
      <div class="ring spin" style="--p:62%" />{upd.inFlight === 0 ? 'No new tasks · stopping the accounts' : $narrow ? `No new tasks · ${upd.inFlight} finishing` : `No new tasks · waiting for ${upd.inFlight} to finish`}
    {:else if upd && $updateLocked}
      {$restartCount === 0 ? 'Paused for the update' : $narrow ? `Paused · ${$restartCount} restart after the update` : `Paused · ${plural($restartCount, 'account restarts', 'accounts restart')} after the update`}
    {:else if $globalBlock === 'DENIED'}
      Stopped · like4likes refused your API token
    {:else if $globalBlock === 'ACCOUNT_LOCKED'}
      Stopped · your like4likes account is locked
    {:else if $globalBlock === 'UPDATE_REQUIRED'}
      <!-- like4likes asked for a newer tool; the tool is checking (not an error). -->
      <div class="ring" style="--p:0%" />Checking for a tool update…
    {:else if busyLeft > 0}
      <div class="ring" style="--p:0%" />like4likes is busy · retrying in {busyLeft}s
    {:else if !$running}
      Stopped · press Run all to start
    {:else if nextWait}
      <div class="ring" style="--p:{Math.round(ring * 100)}%" />Next check for new jobs in {Math.max(0, Math.ceil((nextWait - $waitNow) / 1000))}s
    {:else}
      <div class="ring" style="--p:100%" />{working} {working === 1 ? 'job' : 'jobs'} in progress
    {/if}
  </div>
</aside>

<style>
  .right { min-width: 0; min-height: 0; display: flex; flex-direction: column; border-left: 1px solid var(--ln); background: var(--bg); }
  .rh { padding: 18px 18px 12px; display: flex; align-items: center; justify-content: space-between; flex: none; }
  .rh h3 { margin: 0; font-family: var(--f-display); font-size: 15px; font-weight: 600; display: flex; align-items: center; gap: 8px; }
  .rh h3::before { content: ''; width: 8px; height: 8px; border-radius: 50%; background: var(--ok); box-shadow: 0 0 0 4px var(--oks); }
  .rh span { font-size: 12px; color: var(--mu); }
  .feed { display: flex; flex-direction: column; padding: 0 10px; gap: 2px; overflow: hidden; flex: 1; min-height: 0; }
  .ev { display: grid; grid-template-columns: 44px 1fr auto; gap: 8px; padding: 8px; border-radius: 9px; align-items: start; flex: none; }
  .ev:first-child { background: var(--s1); }
  .ev time { font-family: var(--f-mono); font-size: 11px; color: var(--mu); padding-top: 1px; }
  .ev p { margin: 0; font-size: 12.5px; line-height: 1.4; min-width: 0; }
  .ev p b { font-weight: 600; }
  .ev p span { display: block; color: var(--mu); font-size: 11.5px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .ev em { font-style: normal; font-family: var(--f-mono); font-size: 12px; font-weight: 500; color: var(--ok); white-space: nowrap; }
  .ev em.no { color: var(--da); }
  .ev em.wt { color: var(--mu); }
  .none { padding: 8px; color: var(--mu); font-size: 12.5px; }
  .foot { border-top: 1px solid var(--ln); padding: 12px 18px; display: flex; align-items: center; gap: 10px; color: var(--mu); font-size: 12px; flex: none; min-height: 47px; white-space: nowrap; overflow: hidden; }
  .ring { width: 22px; height: 22px; border-radius: 50%; background: conic-gradient(var(--cy) 0 var(--p), var(--s2) var(--p) 100%); display: grid; place-items: center; flex: none; }
  .ring::after { content: ''; width: 14px; height: 14px; border-radius: 50%; background: var(--bg); }
  .ring.spin { animation: spin 1.6s linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }
  @media (prefers-reduced-motion: reduce) { .ring.spin { animation: none; } }
</style>
