<script lang="ts">
  // Fix or edit one account in place: a new token / cookie, a new proxy
  // (with a Test button), or sending a refused account for review again.
  import { onMount } from 'svelte';
  import type { AccountView, ProbeResult } from '../lib/api';
  import { api, errText } from '../lib/api';
  import { needsLogin, statusLine, WRONG_ACCOUNT } from '../lib/accounts';
  import { recheck } from '../lib/actions';
  import { openPopover } from '../lib/store';

  export let a: AccountView;
  export let mode: 'login' | 'proxy' | 'accept' = 'login';

  let value = '';
  let busy = false;
  let err = '';
  let testing = false;
  let tested: { ok: true; text: string } | { ok: false; text: string } | null = null;
  let field: HTMLInputElement | HTMLTextAreaElement;

  // Fixing a broken account saves and starts it; editing a healthy one saves.
  $: fixing = mode === 'proxy' ? a.state === 'Proxy failed' : needsLogin(a) || a.unverified;
  $: name = a.name || a.uid;
  $: title =
    mode === 'accept' ? `Not accepted · ${name}` : mode === 'proxy' ? `${fixing ? 'Fix proxy' : 'Proxy'} · ${name}` : `${fixing ? 'Fix login' : 'Login'} · ${name}`;
  $: text = describe(a, mode, fixing);

  function describe(a: AccountView, mode: string, fixing: boolean): string {
    if (mode === 'accept') return 'like4likes did not accept this account. Check it again to send it for review once more.';
    if (mode === 'proxy') {
      if (fixing) return `${statusLine(a).replace(/\.$/, '')}. Paste a new one.`;
      return 'Paste the proxy for this account, or leave it empty to use your own internet.';
    }
    if (a.state === WRONG_ACCOUNT) return `${statusLine(a).replace(/\.$/, '')}. Paste the token or cookie of this account.`;
    if (a.state === 'Checkpoint') return 'Facebook asks to confirm this account. Confirm it in a browser, then paste a fresh token or cookie.';
    if (fixing) return `Facebook no longer accepts this ${a.login === 'cookie' ? 'cookie' : 'token'}. Paste a new token or cookie.`;
    return 'Paste a new token or cookie for this account.';
  }

  onMount(() => field?.focus());

  function close(): void {
    openPopover.set(null);
  }

  function countryName(code: string): string {
    if (!code) return '';
    try {
      return new Intl.DisplayNames(['en'], { type: 'region' }).of(code.toUpperCase()) || code;
    } catch {
      return code;
    }
  }

  async function test(): Promise<void> {
    testing = true;
    tested = null;
    try {
      const r: ProbeResult = await api.checkProxy(value.trim());
      const ms = Math.round((r.Latency || 0) / 1e6);
      const parts = ['✓ Works', countryName(r.Country), `${ms} ms`].filter(Boolean);
      tested = { ok: true, text: parts.join(' · ') + (value.trim() ? '' : ' · no proxy') };
    } catch (e) {
      tested = { ok: false, text: errText(e) };
    } finally {
      testing = false;
    }
  }

  async function save(): Promise<void> {
    err = '';
    busy = true;
    try {
      if (mode === 'accept') {
        close();
        await recheck([a.uid]);
        return;
      }
      if (mode === 'proxy') {
        const v = value.trim();
        await (v ? api.setProxy([a.uid], 'same', v) : api.setProxy([a.uid], 'remove', ''));
      } else {
        await api.updateSecret(a.uid, value);
      }
      close();
    } catch (e) {
      err = errText(e);
    } finally {
      busy = false;
    }
  }

  function keys(e: KeyboardEvent): void {
    if (e.key === 'Enter' && (mode === 'proxy' || e.ctrlKey)) {
      e.preventDefault();
      if (!busy) save();
    }
  }

  $: canSave = !busy && (mode !== 'login' || value.trim() !== '');
  $: saveLabel = busy ? (mode === 'accept' ? 'Checking…' : 'Saving…') : mode === 'accept' ? 'Check again' : fixing ? 'Save and start' : 'Save';
  // A new value makes an old test result meaningless.
  $: value, (tested = null);
</script>

<div class="pop-body">
  <h4>{title}</h4>
  <span>{text}</span>
  {#if mode === 'proxy'}
    <div class="pin">
      <input
        bind:this={field}
        bind:value
        on:keydown={keys}
        placeholder="ip:port or ip:port:user:pass"
        spellcheck="false"
        aria-label="Proxy"
      />
      <button class="test" disabled={testing} on:click={test}>{testing ? 'Testing…' : 'Test'}</button>
    </div>
    {#if tested}<span class={tested.ok ? 'okl' : 'bad'}>{tested.text}</span>{/if}
  {:else if mode === 'login'}
    <textarea
      bind:this={field}
      bind:value
      on:keydown={keys}
      class="pta"
      rows="3"
      placeholder="Token (EAA…) or cookie (c_user=…; xs=…)"
      spellcheck="false"
      aria-label="Token or cookie"
    />
  {/if}
  {#if err}<span class="bad" role="alert">{err}</span>{/if}
  <div class="pf">
    <button class="btn" on:click={close}>Cancel</button>
    <button class="btn pri" disabled={!canSave} on:click={save}>{saveLabel}</button>
  </div>
</div>
