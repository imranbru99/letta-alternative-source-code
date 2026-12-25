(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  $$('[data-toggle]').forEach(b => b.onclick = () => document.getElementById(b.dataset.toggle).classList.toggle('open'));
  $$('[data-submit]').forEach(s => s.onchange = () => s.form.submit());
  $$('[data-print]').forEach(b => b.onclick = () => print());
  document.addEventListener('submit', e => { const b = e.submitter; if (b && b.dataset.confirm && !confirm(b.dataset.confirm)) e.preventDefault(); });
  const links = $$('aside nav a').filter(a => location.pathname === a.pathname || (!['/app', '/admin'].includes(a.pathname) && location.pathname.startsWith(a.pathname + '/')));
  if (links.length) links.at(-1).classList.add('on');
  if (document.body.classList.contains('app')) {
    const es = new EventSource('/app/live'); window.live = es;
    addEventListener('pagehide', () => es.close()); addEventListener('pageshow', e => { if (e.persisted) location.reload(); });
    es.addEventListener('notification', e => {
      const d = JSON.parse(e.data), u = $('#unread'); u.hidden = false; u.textContent = +(u.textContent || 0) + 1;
      const t = document.createElement('a'); t.className = 'toast'; t.textContent = d.title; t.href = d.href || '/app/notifications'; document.body.append(t); setTimeout(() => t.remove(), 6000);
    });
  }
})();
(() => {
  const $ = s => document.querySelector(s), live = $('#live'), form = $('#ask'), area = form && form.text;
  const end = () => scrollTo(0, document.body.scrollHeight);
  // fetch the page again and take over conversation, strip and memory
  const fresh = async () => { const r = await fetch(location.href); if (!r.ok) return; const d = new DOMParser().parseFromString(await r.text(), 'text/html').querySelector('#live'); if (d) live.replaceChildren(...d.childNodes); };
  const count = $('[data-count]');
  if (count) { const show = () => { const n = [...count.value.replace(/\r\n/g, '\n').trim()].length, out = $('#count'); out.textContent = `${n} of ${count.dataset.count} characters`; out.classList.toggle('over', n > +count.dataset.count); }; count.oninput = show; show(); }
  if (!live) return;
  if ($('#lines .say')) end();
  let busy = false;
  if (window.live && window.live.addEventListener) window.live.addEventListener('memory', () => { if (!busy) fresh(); });
  if (!form) return;
  const grow = () => { area.style.height = 'auto'; area.style.height = area.scrollHeight + 2 + 'px'; };
  area.oninput = grow;
  area.onkeydown = e => { if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); form.requestSubmit(); } };
  const put = (cls, who, text) => { const d = document.createElement('div'), s = document.createElement('small'), p = document.createElement('p'); d.className = cls; s.textContent = who; p.className = 'pre'; p.textContent = text; d.append(s, p); $('#lines').append(d); return p; };
  let stop;
  form.onsubmit = async e => {
    e.preventDefault(); const go = $('#go');
    if (busy) { stop.abort(); return; }
    const text = area.value.trim(); if (!text) return;
    busy = true; stop = new AbortController(); go.textContent = 'Stop'; const first = $('#lines .first'); if (first) first.remove();
    const mine = put('say me', 'You', text); area.value = ''; grow(); let p = put('say', document.querySelector('.bar h1').textContent, ''), problem = ''; p.classList.add('wait'); end();
    try {
      const r = await fetch(form.action, { method: 'POST', body: new URLSearchParams({ text }), headers: { accept: 'text/event-stream' }, signal: stop.signal });
      if (!(r.headers.get('content-type') || '').includes('event-stream')) throw new Error('The server refused this message. Please reload the page.');
      const rd = r.body.pipeThrough(new TextDecoderStream()).getReader(); let buf = '';
      for (;;) {
        const { value, done } = await rd.read(); if (done) break; buf += value; let i;
        while ((i = buf.indexOf('\n\n')) >= 0) {
          const [a, d] = buf.slice(0, i).split('\ndata: '); buf = buf.slice(i + 2); const k = a.slice(7), v = JSON.parse(d);
          if (k === 'text') { p.textContent += v.text; end(); }
          if (k === 'status') p.previousSibling.textContent = v.text;
          if (k === 'tool') { const t = document.createElement('p'); t.className = 'did' + (v.ok ? '' : ' err'); t.textContent = (v.ok ? 'Used ' : 'Tried ') + v.name; p.classList.remove('wait'); if (!p.textContent) p.remove(); $('#lines').append(t); p = put('say', '', ''); p.classList.add('wait'); end(); }
          if (k === 'problem') problem = v.text;
        }
      }
    } catch (x) { problem = x.name === 'AbortError' ? '' : x.message; if (x.name === 'AbortError') await new Promise(f => setTimeout(f, 400)); }
    p.classList.remove('wait'); busy = false; go.textContent = 'Send'; await fresh().catch(() => {});
    if (problem) { const last = $('#lines').lastElementChild; if (!last || last.textContent !== problem) { const t = document.createElement('p'); t.className = 'did err'; t.textContent = problem; $('#lines').append(t); } if (![...document.querySelectorAll('.say.me p')].some(x => x.textContent.trim() === text)) { area.value = text; grow(); } }
    end(); area.focus();
  };
})();
