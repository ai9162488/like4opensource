<script lang="ts">
  import Logo from './Logo.svelte';
  import { api, errText, openURL, API_DOCS_URL, SIGNUP_URL } from '../lib/api';
  import type { Profile } from '../lib/api';
  import { fmtUSDC, currencyLabel } from '../lib/money';
  import { refused, route, refresh } from '../lib/store';

  let token = '';
  let show = false;
  let busy = false;
  let error = '';
  let done: Profile | null = null;
  let input: HTMLInputElement;

  // Editing the token after a success asks to connect again.
  let lastChecked = '';
  $: if (done && token !== lastChecked) done = null;
  $: if (error && token !== lastChecked) error = '';

  async function connect(): Promise<void> {
    if (busy) return;
    const t = token.trim();
    lastChecked = token;
    if (!t) {
      error = 'Paste your API token.';
      input?.focus();
      return;
    }
    busy = true;
    error = '';
    try {
      done = await api.connect(t);
    } catch (e) {
      done = null;
      error = errText(e);
    } finally {
      busy = false;
    }
  }

  async function next(): Promise<void> {
    token = '';
    lastChecked = '';
    route.set('main');
    refresh().catch(() => {});
  }

  function submit(): void {
    if (done) next();
    else connect();
  }

  function onKey(e: KeyboardEvent): void {
    if (e.key === 'Enter') {
      e.preventDefault();
      submit();
    }
  }

  function setType(node: HTMLInputElement, visible: boolean) {
    node.type = visible ? 'text' : 'password';
    return { update: (v: boolean) => (node.type = v ? 'text' : 'password') };
  }
</script>

<div class="connect">
  <div class="cc">
    <Logo size={56} />
    <h3>Connect your like4likes account</h3>
    <p>Your earnings go to this account. Your token stays on this computer.</p>
    <div class="field">
      <label for="tk">API token</label>
      <div class="inp" class:bad={!!error}>
        <input
          id="tk"
          bind:this={input}
          bind:value={token}
          use:setType={show}
          on:keydown={onKey}
          placeholder="Paste your API token"
          autocomplete="off"
          spellcheck="false"
          disabled={busy}
          aria-invalid={!!error}
        />
        <button class="eye" class:on={show} title={show ? 'Hide token' : 'Show token'} aria-label={show ? 'Hide token' : 'Show token'} on:click={() => (show = !show)}>👁</button>
      </div>
      {#if error}<div class="err" role="alert">{error}</div>
      {:else if $refused && !done}<div class="err" role="alert">Your like4likes token was refused. Paste a new one.</div>{/if}
    </div>
    {#if done}
      <div class="ok">✓<span>Connected as <b>{done.Username}</b> · balance <b>{fmtUSDC(done.Balance)} {currencyLabel(done.Currency)}</b></span></div>
    {/if}
    <button class="run" on:click={submit} disabled={busy}>{done ? 'Continue' : busy ? 'Connecting…' : 'Connect'}</button>
    <p>
      Find your token on like4likes → <a href={API_DOCS_URL} on:click|preventDefault={() => openURL(API_DOCS_URL)}>API</a>.
      No account yet? <a href={SIGNUP_URL} on:click|preventDefault={() => openURL(SIGNUP_URL)}>Sign up</a>
    </p>
  </div>
</div>

<style>
  .connect {
    flex: 1; min-height: 0; display: grid; place-items: center; overflow: auto;
    background-image: radial-gradient(500px 300px at 50% 30%, var(--prs), transparent 70%),
      linear-gradient(var(--grid) 1px, transparent 1px), linear-gradient(90deg, var(--grid) 1px, transparent 1px);
    background-size: auto, 28px 28px, 28px 28px;
  }
  .cc { width: 440px; display: flex; flex-direction: column; align-items: center; gap: 16px; text-align: center; }
  h3 { margin: 0; font-family: var(--f-display); font-size: 24px; font-weight: 600; letter-spacing: -.02em; }
  p { margin: 0; color: var(--mu); }
  .field { width: 100%; text-align: left; display: flex; flex-direction: column; gap: 6px; }
  label { font-weight: 600; font-size: 12.5px; }
  .inp {
    height: 44px; border-radius: 10px; border: 1px solid var(--ln2); background: var(--s1);
    display: flex; align-items: center; padding: 0 12px; font-family: var(--f-mono); font-size: 12px; color: var(--tx2); gap: 8px;
  }
  .inp:focus-within { border-color: var(--pr); box-shadow: 0 0 0 3px var(--prs); }
  .inp.bad { border-color: var(--da); box-shadow: 0 0 0 3px var(--das); }
  input {
    flex: 1; min-width: 0; height: 100%; border: 0; outline: 0; background: transparent;
    font-family: var(--f-mono); font-size: 12px; color: var(--tx2);
  }
  input::placeholder { color: var(--mu); }
  .eye { font-size: 13px; line-height: 1; opacity: .7; padding: 4px; border-radius: 6px; }
  .eye:hover, .eye.on { opacity: 1; }
  .err { color: var(--da); font-size: 12.5px; }
  .ok {
    display: flex; align-items: center; gap: 10px; width: 100%; padding: 10px 12px; border-radius: 10px;
    background: var(--oks); color: var(--ok); font-size: 12.5px; text-align: left;
  }
  .ok b { color: var(--tx); }
  .run { width: 100%; }
  a { color: var(--prt); font-weight: 600; text-decoration: none; }
  a:hover { text-decoration: underline; }
</style>
