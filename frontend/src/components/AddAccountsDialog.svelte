<script lang="ts">
  // "Add accounts" dialog (mockup §4). Opened by "+ Add accounts" (paste) or
  // "Import file" (shows the system file picker at once). Left: format,
  // paste box with coloured token / cookie / proxy, proxy choice. Right: the
  // backend's preview of every line. Add saves the accounts and sends their
  // ids to like4likes for review.
  import { onMount, tick } from 'svelte';
  import FormatPicker from './FormatPicker.svelte';
  import ImportPreview from './ImportPreview.svelte';
  import { api, errText } from '../lib/api';
  import type { AddSummary, PreviewLine } from '../lib/api';
  import { MAX_COLUMNS, analyseLine, columnCount, customOrder, guessRoles, normaliseNewlines, overlayHTML, textLines } from '../lib/intake';
  import type { Format, LineInfo, Role } from '../lib/intake';
  import { lineKind, willAdd } from '../lib/preview';
  import { openPopover, saveSettings, settings } from '../lib/store';
  import { addDialog, confirmRequest, say } from '../lib/ui';

  /** How the dialog was opened. */
  export let mode: 'paste' | 'file' = 'paste';

  type ProxyMode = 'line' | 'list' | 'none';
  const MAX_FILE = 5 * 1024 * 1024;
  const EMPTY_LIST = 'The proxy list is empty.';

  let text = '';
  let format: Format = 'auto';
  let custom: Role[] = [];
  let proxyMode: ProxyMode = 'line';
  let proxyList = '';

  let lines: PreviewLine[] = [];
  let dialogErr = ''; // a problem with the whole request (e.g. unknown proxy choice)
  let fileErr = '';
  let addErr = '';
  let selected: number | null = null;
  let busy = false; // a preview is on its way
  let dirty = false; // inputs changed since the shown preview
  let adding = false;
  let dragging = 0;

  let dlg: HTMLDivElement;
  let ta: HTMLTextAreaElement;

  $: fallback = $settings?.proxyFallback === 'list' ? 'list' : 'direct';
  $: needList = proxyMode === 'list' || (proxyMode === 'line' && fallback === 'list');

  // Custom order: one role per column. Shown columns = the widest pasted line
  // or the user's own count (+ column / −), whichever is more, 2 to
  // MAX_COLUMNS. A role the user picked stays theirs (also while the text
  // changes or the column is out of view); every other column follows the
  // guess from the first pasted line.
  $: allLines = textLines(text);
  $: pasted = columnCount(allLines);
  let userCols = 0;
  let picked: (Role | null)[] = Array<Role | null>(MAX_COLUMNS).fill(null);
  $: columns = Math.min(MAX_COLUMNS, Math.max(2, pasted, userCols));
  $: if (format === 'custom') setCustom(customOrder(guessRoles(allLines, columns), picked, columns));
  /** Assigns custom only when it changed, so no extra preview is asked for. */
  function setCustom(next: Role[]): void {
    if (next.length !== custom.length || next.some((r, i) => r !== custom[i])) custom = next;
  }
  $: canAddCol = columns < MAX_COLUMNS;
  $: canRemoveCol = columns > Math.max(2, Math.min(MAX_COLUMNS, pasted));
  function pickRole(i: number, role: Role): void {
    picked = picked.map((r, j) => (j === i ? role : r));
  }
  function addColumn(): void {
    if (canAddCol) userCols = columns + 1;
  }
  function removeColumn(): void {
    if (!canRemoveCol) return;
    userCols = columns - 1;
    picked = picked.map((r, j) => (j === columns - 1 ? null : r));
  }

  // ---- highlight overlay ----
  $: skippedNos = new Set(lines.filter((l) => !dirty && lineKind(l) === 'bad').map((l) => l.no));
  // Only the lines in view are drawn; the layer is moved under the textarea's scroll.
  // Line height is a whole pixel value so line N sits exactly at N × LINE_H in both.
  const LINE_H = 22;
  let scrollTop = 0;
  let scrollLeft = 0;
  let viewH = 92;
  $: first = Math.max(0, Math.floor(scrollTop / LINE_H) - 2);
  $: shownLines = allLines.slice(first, first + Math.ceil(viewH / LINE_H) + 5);
  $: overlay = overlayHTML(shownLines, first, format, custom, skippedNos);
  // The preview rows describe the inputs they were made from, not the text being edited.
  let shown: { text: string; format: Format; custom: Role[] } = { text: '', format: 'auto', custom: [] };
  $: info = lineInfo(textLines(shown.text), shown.format, shown.custom);
  /** What the paste box found in each line, computed once per line and input. */
  function lineInfo(ls: string[], f: Format, c: Role[]): (no: number) => LineInfo {
    const cache = new Map<number, LineInfo>();
    return (no) => {
      let v = cache.get(no);
      if (!v) {
        v = analyseLine(ls[no - 1] ?? '', f, c);
        cache.set(no, v);
      }
      return v;
    };
  }

  function syncScroll(): void {
    if (!ta) return;
    scrollTop = ta.scrollTop;
    scrollLeft = ta.scrollLeft;
    viewH = ta.clientHeight;
  }

  // ---- preview (debounced 400 ms, newest answer wins) ----
  let timer: ReturnType<typeof setTimeout> | undefined;
  let seq = 0;
  let fallbackSaved: Promise<void> = Promise.resolve();

  $: schedule(text, format, custom, proxyMode, proxyList, fallback);
  function schedule(..._deps: unknown[]): void {
    dirty = true;
    addErr = '';
    clearTimeout(timer);
    timer = setTimeout(runPreview, 400);
  }

  async function runPreview(): Promise<void> {
    const my = ++seq;
    if (text.trim() === '') {
      lines = [];
      dialogErr = '';
      busy = false;
      dirty = false;
      return;
    }
    busy = true;
    try {
      await fallbackSaved;
      const asked = { text, format, custom: format === 'custom' ? custom : [] };
      const res = await api.previewImport(asked.text, asked.format, asked.custom, proxyMode, proxyList);
      if (my !== seq) return;
      shown = asked;
      if (res.length === 1 && res[0].no === 0) {
        dialogErr = res[0].err;
        lines = [];
      } else {
        dialogErr = '';
        lines = res;
      }
      selected = followSelection(asked.text, res);
      dirty = false;
    } catch (e) {
      if (my !== seq) return;
      dialogErr = errText(e);
      lines = [];
      dirty = false;
    } finally {
      if (my === seq) busy = false;
    }
  }

  function setFallback(v: string): void {
    fallbackSaved = saveSettings({ proxyFallback: v === 'list' ? 'list' : 'direct' });
  }

  // ---- counts ----
  $: ready = lines.filter((l) => lineKind(l) === 'ready').length;
  $: warn = lines.filter((l) => lineKind(l) === 'warn').length;
  $: bad = lines.filter((l) => lineKind(l) === 'bad').length;
  $: already = lines.filter((l) => lineKind(l) === 'already').length;
  $: addN = lines.filter(willAdd).length;
  $: sendN = lines.filter((l) => willAdd(l) && !!l.uid).length;
  // AddImported refuses everything while a line waits for a list proxy and the list is empty.
  $: listEmpty = lines.some((l) => l.err === EMPTY_LIST);
  $: canAdd = addN > 0 && !dirty && !busy && !adding && !dialogErr && !listEmpty;

  // ---- text edits ----
  /** Adds file text to the paste box; false when the box would pass 5 MB. */
  function append(t: string): boolean {
    const add = normaliseNewlines(t).replace(/\n+$/, '');
    if (add === '') return true;
    if (utf8Size(text) + utf8Size(add) + 1 > MAX_FILE) {
      fileErr = 'The list would be larger than 5 MB. Add the accounts in smaller parts.';
      return false;
    }
    text = text === '' ? add : `${text.replace(/\n*$/, '')}\n${add}`;
    tick().then(() => ta?.focus());
    return true;
  }

  const utf8Size = (s: string): number => new Blob([s]).size;

  // The open fix box belongs to a line of text, not to a number: lines move
  // when the text above them changes.
  $: selectedRaw = rawOf(selected);
  function rawOf(no: number | null): string | null {
    return no === null ? null : (textLines(shown.text)[no - 1] ?? null);
  }

  /** Where the selected line is in a new preview (null: gone, moved ambiguously, or now fine). */
  function followSelection(newText: string, res: PreviewLine[]): number | null {
    if (selected === null || selectedRaw === null) return null;
    const ls = textLines(newText);
    let no: number | null = ls[selected - 1] === selectedRaw ? selected : null;
    if (no === null) {
      const at = ls.flatMap((l, i) => (l === selectedRaw ? [i + 1] : []));
      no = at.length === 1 ? at[0] : null;
    }
    const pl = res.find((l) => l.no === no);
    return pl && lineKind(pl) !== 'ready' && lineKind(pl) !== 'already' ? no : null;
  }

  function skip(no: number): void {
    const ls = textLines(text);
    // Edited since the preview: that number may now be another account.
    if (no !== selected || ls[no - 1] !== selectedRaw) {
      selected = null;
      return;
    }
    ls.splice(no - 1, 1);
    text = ls.join('\n');
    selected = null;
  }

  async function pickFile(): Promise<void> {
    fileErr = '';
    try {
      const t = await api.pickImportFile();
      if (t) append(t);
    } catch (e) {
      fileErr = errText(e);
    }
  }

  // ---- drag and drop (.txt / .csv) ----
  function hasFiles(e: DragEvent): boolean {
    return !!e.dataTransfer && [...e.dataTransfer.types].includes('Files');
  }

  function decode(buf: ArrayBuffer): string | null {
    const b = new Uint8Array(buf);
    if (b[0] === 0xff && b[1] === 0xfe) return new TextDecoder('utf-16le').decode(b.subarray(2));
    if (b[0] === 0xfe && b[1] === 0xff) return new TextDecoder('utf-16be').decode(b.subarray(2));
    if (b.includes(0)) return null;
    return new TextDecoder('utf-8').decode(b);
  }

  async function dropFiles(files: FileList): Promise<void> {
    fileErr = '';
    for (const f of [...files]) {
      if (!/\.(txt|csv)$/i.test(f.name)) {
        fileErr = `${f.name} was not added: only .txt and .csv files can be added.`;
        continue;
      }
      if (f.size > MAX_FILE) {
        fileErr = `${f.name} is larger than 5 MB. Split it into smaller files.`;
        continue;
      }
      try {
        const t = decode(await f.arrayBuffer());
        if (t === null) fileErr = `${f.name} is not a text file.`;
        else if (!append(t)) break;
      } catch {
        fileErr = `Could not read ${f.name}.`;
      }
    }
  }

  function onDragOver(e: DragEvent): void {
    // Always cancel: a file dropped anywhere must never replace the app page.
    e.preventDefault();
    if (e.dataTransfer) e.dataTransfer.dropEffect = hasFiles(e) ? 'copy' : 'none';
  }
  function onDragEnter(e: DragEvent): void {
    if (hasFiles(e)) dragging++;
  }
  function onDragLeave(e: DragEvent): void {
    if (hasFiles(e)) dragging = Math.max(0, dragging - 1);
  }
  function onDrop(e: DragEvent): void {
    e.preventDefault();
    dragging = 0;
    if (e.dataTransfer?.files?.length) dropFiles(e.dataTransfer.files);
  }

  // ---- add / close ----
  async function add(): Promise<void> {
    if (!canAdd) return;
    adding = true;
    addErr = '';
    try {
      const sum = await api.addImported(text, format, format === 'custom' ? custom : [], proxyMode, proxyList);
      close();
      say(summary(sum));
    } catch (e) {
      addErr = errText(e);
    } finally {
      adding = false;
    }
  }

  function summary(s: AddSummary): string {
    if (s.added === 0) return s.already > 0 ? 'Nothing new to add: those accounts are already in the list.' : 'No account was added.';
    const out = [`Added ${s.added}`];
    if (s.sent > 0) out.push(`sent ${s.sent} to like4likes for review`);
    const invalid = s.invalid?.length ?? 0;
    if (invalid > 0) out.push(`${invalid} not accepted by like4likes`);
    if (s.sendErr) out.push(`not sent yet: ${s.sendErr.replace(/\.$/, '')} (sent again when they run)`);
    let msg = out.join(' · ');
    if (s.frozen) msg += '. Your account is frozen — these accounts will be reviewed after your appeal is accepted.';
    return msg;
  }

  function close(): void {
    clearTimeout(timer);
    seq++;
    addDialog.set(null);
  }

  function cancel(): void {
    if (adding) return;
    if (text.trim() === '') {
      close();
      return;
    }
    confirmRequest.set({
      title: 'Discard pasted accounts?',
      text: 'The accounts you pasted are not added.',
      ok: 'Discard',
      danger: true,
      run: close,
    });
  }

  function key(e: KeyboardEvent): void {
    if ($confirmRequest) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      cancel();
    } else if (e.key === 'Tab' && dlg) {
      // Keep the focus inside the dialog.
      const items = [...dlg.querySelectorAll<HTMLElement>('button:not(:disabled), textarea, select, [tabindex="0"]')].filter(
        (el) => el.offsetParent !== null,
      );
      if (items.length === 0) return;
      const i = items.indexOf(document.activeElement as HTMLElement);
      const last = items.length - 1;
      if (i < 0 || (!e.shiftKey && i === last) || (e.shiftKey && i === 0)) {
        e.preventDefault();
        items[i < 0 ? 0 : e.shiftKey ? last : 0].focus();
      }
    }
  }

  onMount(() => {
    openPopover.set(null);
    if (mode === 'file') pickFile();
    else tick().then(() => ta?.focus());
    return () => clearTimeout(timer);
  });
</script>

<svelte:window on:keydown={key} on:dragover={onDragOver} on:drop={onDrop} />

<div class="veil" data-keep-popover on:dragenter={onDragEnter} on:dragleave={onDragLeave}>
  <div bind:this={dlg} class="dlg" role="dialog" aria-modal="true" aria-labelledby="add-title">
    <div class="dh">
      <h3 id="add-title">Add accounts</h3>
      <button class="x" aria-label="Close" on:click={cancel}>✕</button>
    </div>
    <div class="db">
      <div class="left">
        <div class="row">
          <div class="lbl">Format</div>
          <button class="lnk" on:click={pickFile}>⇪ Import .txt / .csv</button>
        </div>
        <FormatPicker
          bind:format
          {custom}
          canAdd={canAddCol}
          canRemove={canRemoveCol}
          tooWide={pasted > MAX_COLUMNS ? pasted : 0}
          on:role={(e) => pickRole(e.detail.i, e.detail.role)}
          on:add={addColumn}
          on:remove={removeColumn}
        />
        <div class="lbl">Paste accounts · one per line</div>
        <div class="ta" class:drop={dragging > 0}>
          <div class="hl" aria-hidden="true"><div style:transform={`translate(${-scrollLeft}px, ${first * LINE_H - scrollTop}px)`}>{@html overlay}{'\n'}</div></div>
          <textarea
            bind:this={ta}
            bind:value={text}
            wrap="off"
            spellcheck="false"
            autocomplete="off"
            aria-label="Accounts, one per line"
            placeholder="Paste accounts here, or drop a .txt / .csv file"
            on:scroll={syncScroll}
            on:input={syncScroll}
          />
          {#if dragging > 0}<div class="dropnote">Drop to add the file's accounts</div>{/if}
        </div>
        {#if fileErr}
          <div class="hint err" role="alert">{fileErr}</div>
        {:else}
          <div class="hint">Colors show what we found: <b class="t">token</b> <b class="c">cookie</b> <b class="x">proxy</b>. Passwords, 2FA keys and emails are ignored.</div>
        {/if}
        <div class="lbl">Proxy</div>
        <div class="seg" role="radiogroup" aria-label="Proxy">
          <button role="radio" aria-checked={proxyMode === 'line'} class:on={proxyMode === 'line'} on:click={() => (proxyMode = 'line')}>From each line</button>
          <button role="radio" aria-checked={proxyMode === 'list'} class:on={proxyMode === 'list'} on:click={() => (proxyMode = 'list')}>One list for all</button>
          <button role="radio" aria-checked={proxyMode === 'none'} class:on={proxyMode === 'none'} on:click={() => (proxyMode = 'none')}>No proxy</button>
        </div>
        {#if proxyMode === 'line'}
          <div class="row">
            <span class="hint">Lines without a proxy</span>
            <span class="dd">
              <select aria-label="Lines without a proxy" value={fallback} on:change={(e) => setFallback(e.currentTarget.value)}>
                <option value="direct">Use my internet</option>
                <option value="list">Use the list</option>
              </select>
            </span>
          </div>
        {:else if proxyMode === 'none'}
          <div class="row"><span class="hint">Every account uses this computer's internet. Proxies in the lines are ignored.</span></div>
        {/if}
        {#if needList}
          <textarea
            class="plist"
            bind:value={proxyList}
            wrap="off"
            spellcheck="false"
            aria-label="Proxy list, one per line"
            placeholder={proxyMode === 'list' ? 'Proxy list, one per line — shared in turn by lines without their own proxy' : 'Proxy list, one per line'}
          />
        {/if}
      </div>
      <div class="right">
        <ImportPreview {lines} {info} {busy} hasText={text.trim() !== ''} stale={dirty || busy} bind:selected on:skip={(e) => skip(e.detail)} />
        {#if dialogErr}<div class="fixbox" role="alert">{dialogErr}</div>{/if}
        <div class="note">
          <span>ⓘ</span>
          <span>
            <b>like4likes reviews new accounts before sending jobs.</b>
            {#if sendN > 0}
              We send {sendN === 1 ? 'this account' : `these ${sendN} accounts`} for review now. They start earning as soon as they are approved.
            {:else}
              New accounts are sent for review when you add them. They start earning as soon as they are approved.
            {/if}
          </span>
        </div>
      </div>
    </div>
    <div class="df">
      <span class="sum">
        <span><b>{ready}</b> ready</span>
        {#if warn > 0}<span><b>{warn}</b> added with a problem</span>{/if}
        <span><b>{bad}</b> needs fixing</span>
        <span><b>{already}</b> already added</span>
      </span>
      <span class="sp" />
      {#if addErr}
        <span class="adderr" role="alert" title={addErr}>{addErr}</span>
      {:else if listEmpty && !dirty}
        <span class="adderr" role="status">Paste a proxy list first.</span>
      {/if}
      <button class="btn" on:click={cancel} disabled={adding}>Cancel</button>
      <button class="btn pri" on:click={add} disabled={!canAdd}>
        {adding ? 'Adding…' : addN > 0 ? `Add ${addN} ${addN === 1 ? 'account' : 'accounts'}` : 'Add accounts'}
      </button>
    </div>
  </div>
</div>

<style>
  .veil { position: fixed; inset: 48px 0 0 0; z-index: 70; background: var(--veil); display: grid; place-items: center; }
  .dlg {
    width: 1000px; max-height: calc(100vh - 56px); display: flex; flex-direction: column;
    border-radius: 16px; border: 1px solid var(--ln); background: var(--s1); box-shadow: 0 40px 90px -30px rgba(0, 0, 0, .7); overflow: hidden;
  }
  .dh { display: flex; align-items: center; justify-content: space-between; padding: 12px 22px; border-bottom: 1px solid var(--ln); flex: none; }
  .dh h3 { margin: 0; font-family: var(--f-display); font-size: 17px; font-weight: 600; }
  .dh .x { color: var(--mu); width: 24px; height: 24px; margin: -2px -6px -2px 0; border-radius: 7px; display: grid; place-items: center; }
  .dh .x:hover { color: var(--tx); background: var(--s2); }
  /* A flex row (not a grid): its height is definite once the dialog hits its max height, so the
     left column scrolls instead of being cut off. */
  .db { display: flex; min-height: 0; flex: 1 1 auto; }
  .left { flex: 0 0 430px; }
  .right { flex: 1 1 0; }
  .db > div { padding: 12px 22px; display: flex; flex-direction: column; gap: 7px; min-width: 0; min-height: 0; }
  /* Last resort on short windows (Custom order + proxy list): a thin bar shows there is more. */
  .left { overflow-y: auto; }
  .left::-webkit-scrollbar { width: 6px; }
  .left::-webkit-scrollbar-thumb { background: var(--ln2); border-radius: 3px; }
  .left::-webkit-scrollbar-track { background: transparent; }
  /* The preview never makes the dialog taller: it takes the left column's height and scrolls. */
  .right { border-left: 1px solid var(--ln); background: var(--bg); contain: size; }
  .row { display: flex; align-items: center; justify-content: space-between; gap: 10px; flex: none; }
  .lbl { flex: none; }
  .lnk { color: var(--prt); font-weight: 600; font-size: 12px; white-space: nowrap; }
  .lnk:hover { text-decoration: underline; }
  .hint { font-size: 12px; color: var(--mu); flex: none; }
  .hint.err { color: var(--da); }
  .hint b { font-weight: 600; padding: 0 4px; border-radius: 4px; }
  .hint b.t { background: var(--was); color: var(--wa); }
  .hint b.c { background: var(--cys); color: var(--cy); }
  .hint b.x { background: var(--oks); color: var(--ok); }

  /* Paste box: a transparent textarea over a highlighted copy of its text. */
  .ta {
    position: relative; height: 92px; flex: none; border-radius: 10px; border: 1px solid var(--ln2); background: var(--s3); overflow: hidden;
  }
  .ta:focus-within, .ta.drop { border-color: var(--pr); box-shadow: 0 0 0 3px var(--prs); }
  .ta .hl, .ta textarea {
    position: absolute; inset: 0; margin: 0; border: 0; padding: 10px 12px;
    font-family: var(--f-mono); font-size: 11.5px; line-height: 22px; letter-spacing: 0; tab-size: 4;
    font-variant-ligatures: none; font-feature-settings: 'liga' 0, 'calt' 0; white-space: pre; text-align: left;
  }
  .ta .hl { overflow: hidden; color: var(--tx2); pointer-events: none; }
  .ta .hl > div { will-change: transform; }
  .ta textarea {
    width: 100%; height: 100%; resize: none; outline: 0; background: transparent; color: transparent; caret-color: var(--tx);
    overflow: auto; user-select: text; scrollbar-width: thin; scrollbar-color: var(--ln2) transparent;
  }
  .ta textarea::placeholder { color: var(--mu); }
  .ta textarea::selection { background: color-mix(in srgb, var(--pr) 35%, transparent); }
  .ta :global(u) { text-decoration: none; border-radius: 4px; padding: 1px 0; }
  .ta :global(u.t) { background: var(--was); color: var(--wa); box-shadow: -3px 0 0 var(--was), 3px 0 0 var(--was); }
  .ta :global(u.c) { background: var(--cys); color: var(--cy); box-shadow: -3px 0 0 var(--cys), 3px 0 0 var(--cys); }
  .ta :global(u.x) { background: var(--oks); color: var(--ok); box-shadow: -3px 0 0 var(--oks), 3px 0 0 var(--oks); }
  .ta :global(.k) { color: var(--mu); }
  .dropnote {
    position: absolute; inset: 0; display: grid; place-items: center; background: color-mix(in srgb, var(--s3) 85%, transparent);
    color: var(--tx); font-weight: 600; font-size: 12.5px; pointer-events: none;
  }

  .dd { position: relative; display: inline-flex; flex: none; }
  .dd select {
    appearance: none; -webkit-appearance: none; height: 30px; padding: 0 24px 0 10px; border-radius: 8px; border: 1px solid var(--ln);
    background: var(--s1); color: var(--tx2); font: inherit; font-size: 12.5px; cursor: pointer;
  }
  .dd select:hover { border-color: var(--ln2); }
  .dd::after { content: '▾'; position: absolute; right: 10px; top: 50%; transform: translateY(-50%); color: var(--tx2); font-size: 12.5px; pointer-events: none; }
  .plist {
    flex: none; height: 54px; resize: none; border-radius: 8px; border: 1px solid var(--ln2); background: var(--s3); padding: 7px 10px;
    font-family: var(--f-mono); font-size: 11.5px; line-height: 1.7; color: var(--tx); outline: 0; user-select: text;
    scrollbar-width: thin; scrollbar-color: var(--ln2) transparent;
  }
  .plist:focus { border-color: var(--pr); box-shadow: 0 0 0 3px var(--prs); }
  .plist::placeholder { color: var(--mu); }

  .fixbox {
    font-size: 12px; color: var(--da); padding: 7px 12px; border-radius: 10px; flex: none;
    border: 1px solid color-mix(in srgb, var(--da) 45%, var(--ln)); background: var(--s1);
  }
  .note { display: flex; gap: 10px; padding: 7px 12px; border-radius: 10px; background: var(--s2); font-size: 12px; color: var(--tx2); flex: none; }
  .note b { color: var(--tx); }
  .df { display: flex; align-items: center; justify-content: flex-end; gap: 10px; padding: 10px 22px; border-top: 1px solid var(--ln); flex: none; }
  .sum { display: flex; gap: 14px; font-size: 12px; color: var(--mu); white-space: nowrap; }
  .sum b { color: var(--tx); }
  .adderr { color: var(--da); font-size: 12px; min-width: 0; max-width: 360px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

  /* Window shorter than the mockup's 720 px: tighter spacing so it fits at 680. */
  @media (max-height: 719px) {
    .dh { padding: 9px 22px; }
    .db > div { padding: 9px 22px; gap: 5px; }
    .left :global(.fo) { padding-top: 2px; padding-bottom: 2px; }
    .left :global(.fnote) { padding-top: 4px; padding-bottom: 4px; line-height: 1.5; }
    .df { padding: 8px 22px; }
  }
</style>
