// Copyright 2026, Dario Casalinuovo. All rights reserved.
'use strict';

// Appends one agent transcript record to a timeline list; records with a
// sub field go under the spawn_agent row that owns that slot.
function renderAgentEvent(ul, x) {
  var li = document.createElement('li'), dd = x.data || {};
  var top = ul.st || (ul.st = {ul: ul, calls: {}, rows: [], subs: {}, typing: null, reasoning: null});
  var st = top;
  if (dd.sub) {
    st = top.subs[dd.sub];
    if (!st && x.event !== 'sub_start') {
      var s0 = {event: 'sub_start', data: {sub: dd.sub}};
      renderAgentEvent(ul, s0);
      st = top.subs[dd.sub];
    }
    if (!st) st = top;
  }
    function rich(el, s) {
      var segs = s.split('```');
      segs.forEach(function (seg, i) {
        if (i % 2 === 1) {
          var j = seg.indexOf('\n');
          if (j >= 0 && !/[ \t]/.test(seg.slice(0, j))) seg = seg.slice(j + 1);
          var pre = document.createElement('pre'), c = document.createElement('code');
          c.textContent = seg.replace(/^\n+|\n+$/g, '');
          pre.appendChild(c); el.appendChild(pre); return;
        }
        var parts = seg.split('`');
        parts.forEach(function (p, k) {
          if (k % 2 === 0) { el.appendChild(document.createTextNode(p)); return; }
          if (k === parts.length - 1 || p === '' || p.indexOf('\n') >= 0) { el.appendChild(document.createTextNode('`' + p)); return; }
          var c = document.createElement('code'); c.textContent = p; el.appendChild(c);
        });
      });
    }
    function bubble(cls, text) {
      var l = document.createElement('li'), bb = document.createElement('div');
      l.className = 'msg ' + cls; bb.className = 'bubble';
      rich(bb, text); l.appendChild(bb); return {li: l, bub: bb};
    }
    function short(v, n) {
      v = String(v || ''); var i = v.indexOf('\n');
      if (i >= 0) v = v.slice(0, i) + ' ...';
      return v.length > n ? v.slice(0, n) + '...' : v;
    }
    function row(id, fresh, name) {
      var ex = id ? st.calls[id] : null;
      if (!id && name !== undefined) {
        for (var q = st.rows.length - 1; q >= 0; q--) if (!st.rows[q].done && (!name || st.rows[q].name === name)) { ex = st.rows[q]; break; }
      }
      if (ex && !(fresh && ex.done)) return ex;
      var l = document.createElement('li'), t = document.createElement('span');
      l.className = 'toolrow'; t.className = 'tool'; l.appendChild(t);
      var r = {li: l, tool: t, badge: null, name: '', arg: '', done: false};
      if (id) st.calls[id] = r;
      st.rows.push(r);
      st.ul.appendChild(l); return r;
    }
    function paint(r) {
      r.tool.textContent = '▸ ' + r.name + (r.arg ? ': ' + r.arg : '');
      if (r.tool.firstChild) { /* name bold not needed live */ }
    }
    function num(n) { return n >= 1000 ? (n / 1000).toFixed(1) + 'k' : String(Math.round(n || 0)); }
    switch (x.event) {
    case 'sub_start':
      var owner = null;
      for (var q = top.rows.length - 1; q >= 0; q--) if (top.rows[q].name === 'spawn_agent' && !top.rows[q].done && !top.rows[q].sub) { owner = top.rows[q]; break; }
      if (!owner) { owner = row('', true); owner.name = 'spawn_agent'; paint(owner); }
      var dt2 = document.createElement('details'), sm3 = document.createElement('summary'), ul2 = document.createElement('ul');
      dt2.className = 'subtl'; dt2.open = true; ul2.className = 'list-unstyled';
      sm3.textContent = 'subagent ' + dd.sub;
      dt2.appendChild(sm3); dt2.appendChild(ul2); owner.li.appendChild(dt2);
      owner.sub = {sm: sm3, label: 'subagent ' + dd.sub};
      top.subs[dd.sub] = {ul: ul2, calls: {}, rows: [], typing: null, reasoning: null, owner: owner};
      return;
    case 'sub_end':
      if (st.owner && st.owner.sub) st.owner.sub.sm.textContent = st.owner.sub.label + ': ' + (dd.reason || 'done') + (dd.steps ? ', ' + dd.steps + ' steps' : '');
      return;
    case 'delta':
      if (!st.typing) { st.typing = bubble('assistant', ''); st.typing.bub.classList.add('typing'); st.typing.text = ''; st.ul.appendChild(st.typing.li); }
      st.typing.text += dd.text || '';
      st.typing.bub.textContent = ''; rich(st.typing.bub, st.typing.text);
      return;
    case 'turn_end': return;
    case 'user':
      st.reasoning = null; st.typing = null;
      st.ul.appendChild(bubble('user', dd.text || '').li); return;
    case 'assistant':
      if (st.typing) { st.typing.li.remove(); st.typing = null; }
      if ((dd.text || '').trim()) st.ul.appendChild(bubble('assistant', dd.text).li);
      return;
    case 'usage':
      li.className = 'usage';
      li.textContent = num(dd.prompt) + ' in' + (dd.cached > 0 ? ' (' + num(dd.cached) + ' cached)' : '') + ' · ' + num(dd.completion) + ' out' +
        (dd.total_prompt !== undefined ? ' · total ' + num(dd.total_prompt) + ' in, ' + num(dd.total_completion) + ' out' : '');
      st.ul.appendChild(li); return;
    case 'tool_call':
      var r = row(dd.id, true); r.name = dd.name || '';
      var a = dd.args || {}, keys = ['command', 'path', 'file_path', 'file', 'pattern', 'url', 'query'], v = '';
      keys.some(function (k) { if (typeof a[k] === 'string' && a[k]) { v = a[k]; return true; } });
      if (!v) Object.keys(a).sort().some(function (k) { if (typeof a[k] === 'string' && a[k] && k !== 'content' && k !== 'text') { v = a[k]; return true; } });
      if (typeof a.slot === 'string') r.slot = a.slot;
      r.arg = short(v, 100); paint(r); return;
    case 'approval':
    case 'decision':
      var r2 = row(dd.call, true);
      if (!r2.name) { r2.name = dd.tool || ''; r2.arg = short(dd.summary, 100); paint(r2); }
      if (!r2.badge) { r2.badge = document.createElement('span'); r2.badge.className = 'badge bg-secondary-lt tbadge'; r2.li.insertBefore(document.createTextNode(' '), null); r2.li.appendChild(r2.badge); }
      if (x.event === 'approval') { if (!r2.badge.textContent) r2.badge.textContent = 'awaiting approval'; return; }
      var by = dd.by || '';
      r2.badge.textContent = by === 'policy:allow' ? 'auto-allowed' : by.indexOf('policy') === 0 ? 'denied by policy' :
        dd.decision === 'deny' ? 'denied by ' + by : dd.decision === 'always' ? 'always allowed by ' + by : by ? 'approved by ' + by : 'approved';
      return;
    case 'tool_result':
      var r3 = row(dd.id, false, dd.name || ''), full = dd.output || dd.summary || '', note = '';
      if (!r3.name) { r3.name = dd.name || ''; paint(r3); }
      if (full.length > 20480) { full = full.slice(0, 20480); note = 'output truncated'; }
      var de = document.createElement('details'), sm = document.createElement('summary'), pr = document.createElement('pre');
      if (dd.ok === false) de.className = 'failed';
      sm.textContent = short(full, 160); pr.textContent = full;
      de.appendChild(sm); de.appendChild(pr);
      if (note) { var nd = document.createElement('div'); nd.className = 'text-secondary'; nd.textContent = note; de.appendChild(nd); }
      r3.li.appendChild(de); r3.done = true; return;
    case 'reasoning':
      var ms = dd.ms || 0, txt = dd.text || '', cur = st.reasoning;
      if (!cur) {
        li.className = 'reasoning';
        var dt = document.createElement('details'), sm2 = document.createElement('summary');
        dt.appendChild(sm2); li.appendChild(dt); st.ul.appendChild(li);
        cur = st.reasoning = {dt: dt, sm: sm2, ms: 0, pre: null};
      }
      cur.ms += ms;
      cur.sm.textContent = 'Reasoning (' + (cur.ms < 1000 ? Math.round(cur.ms) + 'ms' : Math.round(cur.ms / 1000) + 's') + ')';
      if (txt) {
        if (!cur.pre) { cur.pre = document.createElement('pre'); cur.dt.appendChild(cur.pre); }
        cur.pre.textContent += (cur.pre.textContent ? '\n\n' : '') + txt;
      }
      return;
    }
  var b = document.createElement('b');
  b.textContent = x.event;
  li.appendChild(b);
  li.appendChild(document.createTextNode(' ' + (dd.text || dd.summary || dd.name || dd.error || '')));
  st.ul.appendChild(li);
}


if (typeof document !== 'undefined') document.addEventListener('submit', function (ev) {
  var m = ev.target.getAttribute && ev.target.getAttribute('data-confirm');
  if (m && !window.confirm(m)) ev.preventDefault();
});

// After a failed form post the error alert is at the top of the page, often
// off-screen; focus it so the browser scrolls the cause into view.
(function () {
  if (typeof document === 'undefined') return;
  var e = document.getElementById('page-error');
  if (e) e.focus();
})();

(function () {
  if (typeof document === 'undefined') return;
  var b = document.getElementById('theme-toggle');
  if (!b) return;
  b.addEventListener('click', function () {
    var h = document.documentElement;
    var t = h.getAttribute('data-bs-theme') === 'dark' ? 'light' : 'dark';
    h.setAttribute('data-bs-theme', t);
    try { window.localStorage.setItem('theme', t); } catch (e) {}
  });
})();

(function () {
  if (typeof document === 'undefined') return;
  var run = document.body.getAttribute('data-run');
  if (!run || !window.EventSource) return;
  // The stream replays a run's past events first; a finished run needs no
  // stream, and only a real state change may reload the page.
  var rs = document.querySelector('[data-run-state]');
  var final = {succeeded: 1, failed: 1, cancelled: 1, interrupted: 1};
  if (rs && final[rs.textContent.trim()]) return;
  var reloading = false;
  function reload(ms) {
    if (reloading) return;
    reloading = true;
    window.setTimeout(function () { window.location.reload(); }, ms);
  }
  var es = new EventSource('/runs/' + encodeURIComponent(run) + '/events');
  function sel(attr, v) {
    var all = document.querySelectorAll('[' + attr + ']');
    for (var i = 0; i < all.length; i++) if (all[i].getAttribute(attr) === v) return all[i];
    return null;
  }
  var tones = {succeeded: 'green', failed: 'red', interrupted: 'red', running: 'blue', waiting: 'yellow'};
  function badge(el, state) {
    if (!el) return;
    el.textContent = state;
    el.className = 'badge bg-' + (tones[state] || 'secondary') + '-lt';
  }
  function dot(step, state) {
    var d = sel('data-dot-of', step);
    if (d) d.className = 'status-dot bg-' + (tones[state] || 'secondary') + (state === 'running' ? ' status-dot-animated' : '');
  }
  es.addEventListener('log', function (e) {
    var d = JSON.parse(e.data), pre = sel('data-log-of', d.step);
    if (pre) pre.appendChild(document.createTextNode(d.data));
  });
  es.addEventListener('agent', function (e) {
    var d = JSON.parse(e.data), ul = sel('data-transcript-of', d.step);
    if (!ul) return;
    var x = JSON.parse(d.data), th = sel('data-thinking-of', d.step);
    if (x.event === 'thinking') { if (th) th.hidden = false; return; }
    if (th) th.hidden = true;
    renderAgentEvent(ul, x);
  });
  es.addEventListener('step', function (e) {
    var d = JSON.parse(e.data);
    var el = sel('data-state-of', d.step), was = el ? el.textContent.trim() : '';
    badge(el, d.state);
    dot(d.step, d.state);
    if (was !== d.state && (d.state === 'waiting' || d.state === 'succeeded' || d.state === 'failed')) reload(300);
  });
  es.addEventListener('run', function (e) {
    badge(document.querySelector('[data-run-state]'), JSON.parse(e.data).state);
  });
  es.addEventListener('event', function (e) {
    var d = JSON.parse(e.data), li = document.createElement('li');
    li.textContent = (d.step ? '[' + d.step + '] ' : '') + d.data;
    var ul = document.getElementById('events');
    if (ul) ul.appendChild(li);
  });
  es.addEventListener('done', function () {
    es.close();
    reload(400);
  });
})();

if (typeof module !== 'undefined') module.exports = {renderAgentEvent: renderAgentEvent};
