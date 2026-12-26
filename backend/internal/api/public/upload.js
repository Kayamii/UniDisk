'use strict';
// Sends files for an upload request in chunks, one file after the other. See
// public_uploads.go for the server's side. What's unfinished is remembered in
// this browser: choosing the same file again goes on where it stopped.
(() => {
  const $ = (id) => document.getElementById(id);
  const box = $('upload'), list = $('files'), picker = $('picker'), send = $('send'), status = $('status'), drop = $('drop');
  const maxBytes = Number(box.dataset.max), ext = box.dataset.ext ? box.dataset.ext.split(',') : [];
  const base = box.dataset.action + '/uploads';
  const memory = 'unidisk-sent:' + box.dataset.action;
  const items = []; // {file, li, bar, note, button, state: ready|sending|done|failed|bad, id, xhr}
  let busy = false, failures = 0;

  const recall = () => { try { return JSON.parse(localStorage.getItem(memory)) || {}; } catch { return {}; } };
  const remember = (item, id) => {
    try {
      const all = recall();
      if (id) all[item.key] = id; else delete all[item.key];
      if (Object.keys(all).length) localStorage.setItem(memory, JSON.stringify(all)); else localStorage.removeItem(memory);
    } catch { /* private window: no resuming after a reload */ }
  };
  const size = (n) => {
    let unit = 0;
    for (; n >= 1024 && unit < 5; unit++) n /= 1024;
    return n.toFixed(n >= 100 || !unit ? 0 : 1) + ' ' + ['B', 'KB', 'MB', 'GB', 'TB', 'PB'][unit];
  };
  const wait = (ms) => new Promise((done) => setTimeout(done, ms));
  const count = (state) => items.filter((i) => i.state === state).length;
  const files = (n) => n === 1 ? '1 file' : n + ' files';

  function request(item, method, url, body, headers, progress) {
    return new Promise((done) => {
      const xhr = new XMLHttpRequest();
      if (item) item.xhr = xhr;
      xhr.open(method, url);
      for (const h in headers) xhr.setRequestHeader(h, headers[h]);
      if (progress) xhr.upload.onprogress = (e) => progress(e.loaded);
      xhr.onloadend = () => {
        let data = {};
        try { data = JSON.parse(xhr.responseText) || {}; } catch { /* a proxy's page, or nothing */ }
        done({ status: xhr.status, data, after: Number(xhr.getResponseHeader('Retry-After')) || 0 });
      };
      xhr.send(body);
    });
  }

  function show(item, state, text, sent) {
    item.state = state;
    item.li.className = state;
    item.note.textContent = text;
    item.bar.hidden = state !== 'sending';
    if (sent !== undefined) item.bar.value = sent / item.file.size;
    item.button.hidden = state === 'done';
    item.button.textContent = state === 'sending' ? 'Cancel' : 'Remove';
    item.button.setAttribute('aria-label', item.button.textContent + ' ' + item.file.name);
    refresh();
  }

  function refresh() {
    const ready = count('ready'), failed = count('failed'), done = count('done');
    list.hidden = !items.length;
    send.hidden = busy || !(ready + failed);
    send.textContent = ready ? 'Send ' + files(ready + failed) : 'Try again';
    let text = '';
    if (busy) text = 'Sending. Keep this page open.';
    else if (failed) text = files(failed) + ' couldn’t be sent.';
    else if (done && !ready) text = 'Thank you. ' + files(done) + (done === 1 ? ' was' : ' were') + ' sent.';
    if (status.textContent !== text) status.textContent = text;
    status.className = failed && !busy ? 'bad' : done && !busy && !ready ? 'good' : '';
  }

  function add(chosen) {
    for (const file of chosen) {
      const key = [file.name, file.size, file.lastModified].join('|');
      if (items.some((i) => i.key === key && i.state !== 'done')) continue;
      const li = document.createElement('li'), name = document.createElement('span'), note = document.createElement('span');
      const bar = document.createElement('progress'), button = document.createElement('button');
      name.className = 'name'; name.textContent = file.name;
      note.className = 'size';
      bar.setAttribute('aria-label', 'Sending ' + file.name);
      button.type = 'button';
      li.append(name, note, button, bar);
      list.append(li);
      const item = { file, key, li, bar, note, button };
      items.push(item);
      button.onclick = () => remove(item);
      let problem = '';
      if (!file.size) problem = 'This is empty, or a folder';
      else if (file.size > maxBytes) problem = 'Too large: up to ' + size(maxBytes);
      else if (ext.length && !ext.some((e) => file.name.toLowerCase().endsWith(e))) problem = 'Only ' + ext.join(', ');
      show(item, problem ? 'bad' : 'ready', problem || size(file.size));
    }
    if (!busy) (send.hidden ? picker : send).focus();
  }

  function remove(item) {
    item.gone = true;
    if (item.xhr) item.xhr.abort();
    const id = item.id || recall()[item.key];
    if (id && item.state !== 'done') request(null, 'DELETE', base + '/' + id);
    remember(item);
    items.splice(items.indexOf(item), 1);
    item.li.remove();
    refresh();
    picker.focus();
  }

  // temporary: what's worth trying again.
  const temporary = (r) => !r.status || r.status === 408 || r.status === 429 || (r.status >= 500 && r.status !== 507);
  const pause = async (r) => { failures++; await wait(Math.max(r.after, Math.min(2 ** failures, 30)) * 1000); };
  const giveUp = 7; // about two minutes without getting any further

  // sendOne returns what went wrong, if anything.
  async function sendOne(item) {
    const { file } = item;
    let u = null;
    item.id = item.id || recall()[item.key];
    failures = 0;
    for (;;) {
      if (item.gone) return '';
      if (failures > giveUp) return 'The connection is lost';
      if (!u) {
        const r = item.id
          ? await request(item, 'GET', base + '/' + item.id)
          : await request(item, 'POST', base, JSON.stringify({ name: file.name, size: file.size,
            sender_name: $('sender').value, sender_email: $('email').value }), { 'Content-Type': 'application/json' });
        if (item.gone) { if (r.data.id) request(null, 'DELETE', base + '/' + r.data.id); return ''; }
        if (temporary(r)) { show(item, 'sending', 'Waiting for the connection…'); await pause(r); continue; }
        if (r.status === 401) return 'Reload this page and enter the password again';
        if (r.status === 404 && item.id) { // expired: begin again, unless the link is over
          item.id = undefined; remember(item); failures++; continue;
        }
        if (r.status >= 400) return said(r);
        u = r.data; item.id = u.id; remember(item, u.id);
      }
      if (u.status === 'completed') { remember(item); return ''; }
      if (u.status !== 'active') { item.id = undefined; remember(item); return said({ data: u }); }
      if (u.busy) { await wait(2000); u = null; continue; }
      const from = u.offset, to = Math.min(from + u.chunk_size, file.size);
      const progress = (n) => { const at = Math.min(from + n, to); show(item, 'sending', size(at) + ' of ' + size(file.size), at); };
      progress(0);
      const r = await request(item, 'PUT', base + '/' + u.id, file.slice(from, to),
        { 'Content-Range': 'bytes ' + from + '-' + (to - 1) + '/' + file.size, 'Content-Type': 'application/octet-stream' }, progress);
      if (item.gone) return '';
      if (r.status === 200 || r.status === 202) {
        if (r.data.offset > from || r.data.status === 'completed') failures = 0; else failures++;
        u = r.data;
        continue;
      }
      if (r.data.status === 'failed') { u = r.data; continue; }
      if (r.status === 401 || r.status === 413) { u = null; if (r.status === 413) return said(r); continue; }
      // A lost connection, or another idea of how far it got: ask.
      u = null;
      if (!r.status) show(item, 'sending', 'Waiting for the connection…');
      await pause(r);
    }
  }
  const said = (r) => { const t = r.data.error || 'This couldn’t be sent'; return t[0].toUpperCase() + t.slice(1); };

  async function sendAll() {
    if (busy) return;
    busy = true;
    for (const i of items) if (i.state === 'failed') show(i, 'ready', size(i.file.size));
    for (let item; (item = items.find((i) => i.state === 'ready'));) {
      show(item, 'sending', 'Starting…', 0);
      const problem = await sendOne(item);
      item.xhr = null;
      if (item.gone) continue;
      if (problem) show(item, 'failed', problem); else show(item, 'done', 'Sent');
    }
    busy = false;
    refresh();
  }

  $('form').onsubmit = (e) => { e.preventDefault(); sendAll(); };
  picker.onclick = () => $('input').click();
  $('input').onchange = (e) => { add(e.target.files); e.target.value = ''; };
  let over = 0;
  addEventListener('dragenter', (e) => { e.preventDefault(); over++; drop.classList.add('over'); });
  addEventListener('dragleave', () => { if (--over <= 0) { over = 0; drop.classList.remove('over'); } });
  addEventListener('dragover', (e) => e.preventDefault());
  addEventListener('drop', (e) => { e.preventDefault(); over = 0; drop.classList.remove('over'); add(e.dataTransfer.files); });
  addEventListener('beforeunload', (e) => { if (busy) e.preventDefault(); });
  if (Object.keys(recall()).length) $('resume').hidden = false;
  box.hidden = false;
})();
