'use strict';
// Sends files for an upload request in chunks, one file after the other. See
// public_uploads.go for the server's side. What's unfinished is remembered in
// this browser: choosing the same file again goes on where it stopped.
// Each file has a random key, so that beginning it again after a lost answer
// doesn't begin a second upload.
(() => {
  const $ = (id) => document.getElementById(id);
  const box = $('upload'), list = $('files'), picker = $('picker'), send = $('send'), status = $('status'), drop = $('drop');
  const maxBytes = Number(box.dataset.max), ext = box.dataset.ext ? box.dataset.ext.split(',') : [];
  const base = box.dataset.action + '/uploads';
  const memory = 'unidisk-sent:' + box.dataset.action;
  const items = []; // {file, li, bar, note, button, state: ready|sending|done|failed|bad, id, nonce, xhr, wake}
  const stalled = 60000; // a connection on which nothing has moved for so long is given up
  const longest = 6 * 864e5; // no upload can go on after 6 days
  let busy = false, failures = 0;

  const recall = () => {
    try {
      const all = JSON.parse(localStorage.getItem(memory)) || {};
      for (const key in all) if (!(all[key].at > Date.now() - longest)) delete all[key];
      return all;
    } catch { return {}; }
  };
  const recalled = (item) => (recall()[item.key] || {}).id;
  const remember = (item, id) => {
    try {
      const all = recall();
      if (id) all[item.key] = { id, at: (all[item.key] || {}).id === id ? all[item.key].at : Date.now() }; else delete all[item.key];
      if (Object.keys(all).length) localStorage.setItem(memory, JSON.stringify(all)); else localStorage.removeItem(memory);
    } catch { /* private window: no resuming after a reload */ }
  };
  const size = (n) => {
    let unit = 0;
    for (; n >= 1024 && unit < 5; unit++) n /= 1024;
    return n.toFixed(n >= 100 || !unit ? 0 : 1) + ' ' + ['B', 'KB', 'MB', 'GB', 'TB', 'PB'][unit];
  };
  const nonce = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
  // Removing the file ends the wait.
  const wait = (item, ms) => new Promise((done) => { item.wake = done; setTimeout(done, ms); });
  const count = (state) => items.filter((i) => i.state === state).length;
  const files = (n) => n === 1 ? '1 file' : n + ' files';

  function request(item, method, url, body, headers, progress) {
    return new Promise((done) => {
      const xhr = new XMLHttpRequest();
      // Beginning isn't broken off: else nobody would know what to cancel.
      if (item) item.xhr = method === 'POST' ? null : xhr;
      let timer;
      const moved = () => { clearTimeout(timer); timer = setTimeout(() => xhr.abort(), stalled); };
      xhr.open(method, url);
      for (const h in headers) xhr.setRequestHeader(h, headers[h]);
      xhr.upload.onprogress = (e) => { moved(); if (progress) progress(e.loaded); };
      xhr.upload.onload = moved;
      xhr.onloadend = () => {
        clearTimeout(timer);
        let data = {};
        try { data = JSON.parse(xhr.responseText) || {}; } catch { /* a proxy's page, or nothing */ }
        done({ status: xhr.status, data, after: Number(xhr.getResponseHeader('Retry-After')) || 0 });
      };
      moved();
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
    else if (failed === 1) { const i = items.find((x) => x.state === 'failed'); text = i.file.name + ' couldn’t be sent: ' + i.note.textContent; }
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
      const item = { file, key, li, bar, note, button, nonce: nonce() };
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
    if (item.wake) item.wake();
    const id = item.id || recalled(item);
    if (id && item.state !== 'done') request(null, 'DELETE', base + '/' + id);
    remember(item);
    items.splice(items.indexOf(item), 1);
    item.li.remove();
    refresh();
    picker.focus();
  }

  // temporary: what's worth trying again.
  const temporary = (r) => !r.status || r.status === 408 || r.status === 429 || (r.status >= 500 && r.status !== 507);
  // Waiting for its turn isn't a failure.
  const pause = async (item, r) => {
    if (r.status !== 429) failures++;
    if (temporary(r)) show(item, 'sending', r.status === 429 ? 'Waiting for its turn…' : 'Waiting for the connection…');
    await wait(item, Math.max(r.after, Math.min(2 ** Math.max(failures, 1), 30)) * 1000);
  };
  const giveUp = 7; // about two minutes without getting any further
  const forget = (item) => { item.id = undefined; item.nonce = nonce(); remember(item); };

  // sendOne returns what went wrong, if anything.
  async function sendOne(item) {
    const { file } = item;
    let u = null, reached = 0;
    item.id = item.id || recalled(item);
    failures = 0;
    for (;;) {
      if (item.gone) return '';
      if (failures > giveUp) return 'The connection is lost';
      if (!u) {
        const r = item.id
          ? await request(item, 'GET', base + '/' + item.id)
          : await request(item, 'POST', base, JSON.stringify({ name: file.name, size: file.size, key: item.nonce,
            sender_name: $('sender').value, sender_email: $('email').value }), { 'Content-Type': 'application/json' });
        if (item.gone) { if (r.data.id) request(null, 'DELETE', base + '/' + r.data.id); return ''; }
        if (temporary(r)) { await pause(item, r); continue; }
        if (r.status === 401) return 'Reload this page and enter the password again';
        if (r.status === 404 && item.id) { // expired: begin again, unless the link is over
          forget(item); reached = 0; failures++; continue;
        }
        if (r.status >= 400) return said(r);
        u = r.data; item.id = u.id; remember(item, u.id);
      }
      if (u.status === 'completed') { remember(item); return ''; }
      if (u.status !== 'active') { forget(item); return said({ data: u }); }
      // However it's learned, getting further means that it works.
      if (u.offset > reached) { reached = u.offset; failures = 0; }
      if (u.busy) { await wait(item, 2000); u = null; continue; }
      const from = u.offset, to = Math.min(from + u.chunk_size, file.size);
      const progress = (n) => { const at = Math.min(from + n, to); show(item, 'sending', size(at) + ' of ' + size(file.size), at); };
      progress(0);
      const r = await request(item, 'PUT', base + '/' + u.id, file.slice(from, to),
        { 'Content-Range': 'bytes ' + from + '-' + (to - 1) + '/' + file.size, 'Content-Type': 'application/octet-stream' }, progress);
      if (item.gone) return '';
      if (r.status === 200 || r.status === 202) {
        u = r.data;
        if (!u.busy && u.offset <= from && u.status === 'active') failures++;
        continue;
      }
      if (r.data.status === 'failed') { u = r.data; continue; }
      if (r.status === 401 || r.status === 413) { u = null; if (r.status === 413) return said(r); continue; }
      // A lost connection, or another idea of how far it got: ask.
      u = null;
      await pause(item, r);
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
      item.xhr = item.wake = null;
      if (item.gone) continue;
      if (problem) show(item, 'failed', problem); else show(item, 'done', 'Sent');
    }
    busy = false;
    refresh();
  }

  $('form').onsubmit = (e) => { e.preventDefault(); sendAll(); status.focus(); }; // the button is hidden now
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
