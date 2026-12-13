<script lang="ts">
  // Earnings per hour for 12 hours of today: 8 hours before the current one,
  // the current hour (the only coloured bar) and 3 hours ahead (stubs).
  // The window is kept inside the day (00:00–23:00).
  export let byHour: number[] = [];
  export let now: Date = new Date();

  const SPAN = 12;
  const STUB = 6; // % height of empty and future hours
  const TOP = 94; // % height of the best hour

  $: cur = now.getHours();
  $: start = Math.min(Math.max(cur - 8, 0), 24 - SPAN);
  $: hours = Array.from({ length: SPAN }, (_, i) => start + i);
  $: max = Math.max(0, ...hours.filter((h) => h <= cur).map((h) => byHour[h] || 0));
  $: bars = hours.map((h) => {
    const v = h <= cur ? byHour[h] || 0 : 0;
    const pct = max > 0 && v > 0 ? Math.max(STUB, (v / max) * TOP) : STUB;
    return { h, pct, on: h === cur };
  });
  $: labels = [0, 4, 8, SPAN - 1].map((i) => String(start + i).padStart(2, '0') + ':00');
</script>

<div class="bars">
  {#each bars as b (b.h)}
    <i class:on={b.on} style="height:{b.pct}%" title="{String(b.h).padStart(2, '0')}:00" />
  {/each}
</div>
<div class="hrs">
  {#each labels as l}<span>{l}</span>{/each}
</div>

<style>
  .bars { display: flex; align-items: flex-end; gap: 4px; height: 46px; margin-top: 12px; }
  .bars i { flex: 1; border-radius: 3px 3px 1px 1px; background: var(--ln2); }
  .bars i.on { background: linear-gradient(180deg, var(--cy), var(--pr)); }
  .hrs { display: flex; justify-content: space-between; color: var(--mu); font-size: 10.5px; font-family: var(--f-mono); margin-top: 4px; }
</style>
