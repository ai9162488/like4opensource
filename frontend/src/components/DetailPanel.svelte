<script lang="ts">
  // Right column while an account is open: its own Start / Stop, status,
  // today's earnings, login, proxy, job types and its recent jobs.
  import type { AccountView } from '../lib/api';
  import {
    avatarColour, dotClass, fixMode, initials, isProblem, needsLogin, jobLine, kindLabel, hhmm, pillClass, pillText, proxyLong,
    statusLine, timeMs, NOT_ACCEPTED, PENDING,
  } from '../lib/accounts';
  import { startAccounts, stopAccounts } from '../lib/actions';
  import { KIND_CHIPS, chipOn } from '../lib/kinds';
  import { currencyLabel, fmtUSDC } from '../lib/money';
  import { feedEvents, focusUID, isRunnable, now, openPopover, profile, settings } from '../lib/store';
  import { togglePopover, waitNow } from '../lib/ui';
  import { updateLocked } from '../lib/update';

  export let a: AccountView;

  const RECENT = 8;

  let runBtn: HTMLButtonElement;
  let moreBtn: HTMLButtonElement;
  let loginBtn: HTMLButtonElement;
  let proxyBtn: HTMLButtonElement;
  let kindsBtn: HTMLButtonElement;
  let capBtn: HTMLButtonElement;

  $: cur = currencyLabel($profile.Currency);
  $: broken = isProblem(a);
  $: key = $openPopover?.key;
  $: limit = a.dailyCap ?? $settings?.dailyCap ?? 0;
  $: own = (a.kinds || []).length > 0;
  $: kindsText = own ? KIND_CHIPS.filter((c) => chipOn(c, a.kinds)).map((c) => c.label).join(', ') || 'Custom' : 'Same as run settings';
  $: recent = $feedEvents
    .filter((e) => e.UID === a.uid && (e.Type === 'done' || e.Type === 'failed' || e.Type === 'skipped'))
    .slice(0, RECENT);
  $: checked = timeMs(a.checkedAt);
  $: added = timeMs(a.addedAt);
  $: l4lState = a.state === PENDING ? 'Under review' : a.state === NOT_ACCEPTED ? 'Not accepted' : a.jobsToday > 0 ? 'Approved' : 'Added';

  // Popovers opened from this panel belong to the account shown; switching
  // to another account closes them.
  let shownUID = a.uid;
  $: if (a.uid !== shownUID) {
    shownUID = a.uid;
    if ($openPopover?.key.startsWith('detail:')) openPopover.set(null);
  }

  function ago(ms: number, nowMs: number): string {
    const m = Math.max(0, Math.round((nowMs - ms) / 60000));
    if (m < 1) return 'just now';
    if (m < 60) return `${m} min ago`;
    const h = Math.round(m / 60);
    if (h < 48) return `${h} h ago`;
    return `${Math.round(h / 24)} days ago`;
  }

  function day(ms: number): string {
    return new Date(ms).toLocaleDateString('en-GB', { day: 'numeric', month: 'short' });
  }

  function open(k: string, kind: 'menu' | 'fix' | 'proxy' | 'kinds' | 'cap', anchor: HTMLElement, mode?: 'login' | 'proxy' | 'accept'): void {
    togglePopover({ key: k, kind, anchor, uids: [a.uid], mode });
  }
</script>

<aside class="right">
  <div class="dp">
    <div class="dph">
      <div class="pic {dotClass(a)}" style="background:{avatarColour(a.uid)}">{initials(a.name || a.uid)}</div>
      <div class="nm"><b title={a.name}>{a.name || 'Unknown account'}</b><span>{a.unverified ? 'ID unknown' : a.uid}</span></div>
      <button class="x" title="Back to live activity" aria-label="Close the account details" on:click={() => focusUID.set(null)}>✕</button>
    </div>
    <div class="dpa">
      {#if a.active}
        <button class="run stop" on:click={() => stopAccounts([a.uid])}>■&nbsp; Stop this account</button>
      {:else if broken}
        <button bind:this={runBtn} class="run stop" class:open={key === 'detail:fix'} on:click={() => open('detail:fix', 'fix', runBtn, fixMode(a))}>Fix this account</button>
      {:else if a.state === PENDING}
        <button class="run" disabled title="like4likes is reviewing this account">⏳&nbsp; Under review</button>
      {:else}
        <button class="run" disabled={!isRunnable(a) || $updateLocked} title={$updateLocked ? 'Updating' : undefined} on:click={() => startAccounts([a.uid])}>▶&nbsp; Start this account</button>
      {/if}
      <button bind:this={moreBtn} class="more" class:open={key === 'detail:more'} title="More" aria-label="More actions" on:click={() => open('detail:more', 'menu', moreBtn)}>⋯</button>
    </div>
    <dl class="kv">
      <div>
        <dt>Status</dt>
        <dd>
          <span class="pill {pillClass(a)}">{pillText(a, $waitNow)}</span>
          <small>{a.state === 'Running' && a.currentKind ? `${kindLabel(a.currentKind)} job` : statusLine(a)}</small>
        </dd>
      </div>
      <div>
        <dt>Earned</dt>
        <dd><span class="num">{fmtUSDC(a.earnedToday, true)}</span> <small class="nw">{cur} today</small></dd>
      </div>
      <div>
        <dt>Jobs today</dt>
        <dd>
          <span class="num">{a.jobsToday}</span> <small>done · {limit > 0 ? `limit ${limit}` : 'no limit'}</small>
          <button bind:this={capBtn} class="fix" class:open={key === 'detail:cap'} on:click={() => open('detail:cap', 'cap', capBtn)}>Change</button>
        </dd>
      </div>
      <div>
        <dt>Login</dt>
        <dd>
          <span class="tag" class:ck={a.login === 'cookie'}>{a.login === 'cookie' ? 'COOKIE' : 'TOKEN'}</span>
          {#if needsLogin(a)}<small class="bad">{a.state.toLowerCase()}</small>
          {:else if checked}<small>works · checked {ago(checked, $now.getTime())}</small>
          {:else}<small>not checked yet</small>{/if}
          <button bind:this={loginBtn} class="fix" class:open={key === 'detail:login'} on:click={() => open('detail:login', 'fix', loginBtn, 'login')}>Update</button>
        </dd>
      </div>
      <div>
        <dt>Proxy</dt>
        <dd>
          <span class="pxv">{proxyLong(a)}</span>
          <button bind:this={proxyBtn} class="fix" class:open={key === 'detail:proxy'} on:click={() => open('detail:proxy', 'proxy', proxyBtn)}>Change</button>
        </dd>
      </div>
      <div>
        <dt>Job types</dt>
        <dd>
          {kindsText}
          <button bind:this={kindsBtn} class="fix" class:open={key === 'detail:kinds'} on:click={() => open('detail:kinds', 'kinds', kindsBtn)}>Customize</button>
        </dd>
      </div>
      <div>
        <dt>like4likes</dt>
        <dd>{l4lState} {#if added}<small>· added {day(added)}</small>{/if}</dd>
      </div>
    </dl>
    <div class="mini">
      <div class="lbl">Recent jobs · {cur}</div>
      {#each recent as e, i (i)}
        <div class="job">
          <time>{hhmm(e.At)}</time>
          <span title={jobLine(e)}>{jobLine(e)}</span>
          {#if e.Type === 'done'}<em>{fmtUSDC(e.Amount, true)}</em>{:else}<em class="no">{e.Type}</em>{/if}
        </div>
      {:else}
        <div class="none">No jobs in this session yet.</div>
      {/each}
    </div>
  </div>
</aside>

<style>
  .right { min-width: 0; min-height: 0; display: flex; flex-direction: column; border-left: 1px solid var(--ln); background: var(--bg); }
  .dp { display: flex; flex-direction: column; height: 100%; min-height: 0; }
  .dph { display: flex; align-items: center; gap: 10px; padding: 16px 16px 12px; box-shadow: inset 0 3px 0 var(--pr); flex: none; }
  .dph .nm b { font-size: 14px; }
  .dph .x { margin-left: auto; color: var(--mu); padding: 2px 4px; border-radius: 6px; }
  .dph .x:hover { color: var(--tx); background: var(--s2); }
  .dpa { display: flex; gap: 8px; padding: 0 16px 14px; border-bottom: 1px solid var(--ln); flex: none; }
  .dpa .run { height: 40px; font-size: 14px; flex: 1; border-radius: 10px; }
  .dpa .run.stop.open { background: var(--da); color: #fff; }
  .dpa .more { width: 40px; height: 40px; border-radius: 10px; }
  /* The mockup's <dl> keeps the browser's 1em margin above and below. */
  .kv { display: flex; flex-direction: column; padding: 6px 16px; border-bottom: 1px solid var(--ln); margin: 13px 0; flex: none; }
  .kv div { display: grid; grid-template-columns: 88px 1fr; gap: 8px; padding: 7px 0; font-size: 12.5px; align-items: baseline; }
  .kv div + div { border-top: 1px dashed var(--ln); }
  .kv dt { color: var(--mu); }
  .kv dd { margin: 0; min-width: 0; color: var(--tx); }
  .kv dd small { color: var(--mu); }
  /* A long amount moves "USDCoin today" to the next line in one piece. */
  .kv dd small.nw { white-space: nowrap; }
  .kv dd small.bad { color: var(--da); }
  .kv dd .fix { margin-left: 6px; }
  .kv .num { font-family: var(--f-mono); font-weight: 500; }
  .kv .pill { display: inline-block; }
  .kv .tag { display: inline-block; }
  .mini { padding: 10px 16px; display: flex; flex-direction: column; gap: 6px; overflow: hidden; min-height: 0; flex: 1; }
  .mini .lbl { display: block; }
  .job { display: grid; grid-template-columns: 40px 1fr auto; gap: 8px; font-size: 12px; flex: none; }
  .job span { min-width: 0; overflow-wrap: anywhere; }
  .job time { font-family: var(--f-mono); font-size: 11px; color: var(--mu); }
  .job em { font-style: normal; font-family: var(--f-mono); color: var(--ok); }
  .job em.no { color: var(--da); }
  .none { font-size: 12px; color: var(--mu); }
</style>
