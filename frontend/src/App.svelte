<script lang="ts">
  import { onMount } from 'svelte';
  import TitleBar from './components/TitleBar.svelte';
  import ConnectScreen from './components/ConnectScreen.svelte';
  import RunPanel from './components/RunPanel.svelte';
  import { errText } from './lib/api';
  import { accounts, initStore, route, settings } from './lib/store';

  let loadError = '';

  // The saved theme wins once the settings are loaded; dark until then.
  $: if ($settings) document.documentElement.dataset.theme = $settings.theme === 'light' ? 'light' : 'dark';

  onMount(() => {
    initStore().catch((e) => (loadError = errText(e)));
  });
</script>

<div class="app">
  <TitleBar full={$route === 'main'} />
  {#if $route === 'connect'}
    <ConnectScreen />
  {:else if $route === 'main'}
    <div class="body">
      <RunPanel />
      <section class="mid">
        <div class="mh"><h3>Accounts<span>{$accounts.length}</span></h3></div>
      </section>
      <aside class="right">
        <div class="rh"><h3>Live activity</h3><span>USDCoin · last 15 min</span></div>
      </aside>
    </div>
  {:else if loadError}
    <div class="fail" role="alert">{loadError}</div>
  {/if}
</div>

<style>
  .app { height: 100%; display: flex; flex-direction: column; }
  .body {
    flex: 1; min-height: 0; display: grid; grid-template-columns: 272px minmax(0, 1fr) 290px; grid-template-rows: minmax(0, 1fr);
    background-image: linear-gradient(var(--grid) 1px, transparent 1px), linear-gradient(90deg, var(--grid) 1px, transparent 1px);
    background-size: 28px 28px;
  }
  /* Placeholders: Task 14 fills the accounts list and the live activity column. */
  .mid { min-width: 0; min-height: 0; display: flex; flex-direction: column; gap: 14px; padding: 20px 20px 0; }
  .mh { display: flex; align-items: center; gap: 12px; }
  .mh h3, .rh h3 { margin: 0; font-family: var(--f-display); font-weight: 600; }
  .mh h3 { font-size: 18px; }
  .mh h3 span { color: var(--mu); font-weight: 500; margin-left: 4px; }
  .right { min-width: 0; min-height: 0; display: flex; flex-direction: column; border-left: 1px solid var(--ln); background: var(--bg); }
  .rh { padding: 18px 18px 12px; display: flex; align-items: center; justify-content: space-between; }
  .rh h3 { font-size: 15px; display: flex; align-items: center; gap: 8px; }
  .rh h3::before { content: ''; width: 8px; height: 8px; border-radius: 50%; background: var(--ok); box-shadow: 0 0 0 4px var(--oks); }
  .rh span { font-size: 12px; color: var(--mu); }
  .fail { flex: 1; display: grid; place-items: center; color: var(--da); padding: 20px; text-align: center; }
</style>
