// Copyright 2026, Dario Casalinuovo.
// SPDX-License-Identifier: LGPL-2.1-or-later
'use strict';
// Runs renderAgentEvent of static/app.js on a transcript fixture, over a
// tiny DOM, and checks the rows and the nested subagent timeline.
const fs = require('fs');
const path = require('path');

class Node_ {
  constructor(tag) { this.tag = tag; this.kids = []; this.attrs = {}; this.className = ''; this._t = ''; this.parent = null; }
  appendChild(c) { c.parent = this; this.kids.push(c); return c; }
  insertBefore(c) { return this.appendChild(c); }
  remove() { if (this.parent) this.parent.kids = this.parent.kids.filter((k) => k !== this); }
  get classList() { const n = this; return { add(c) { n.className += ' ' + c; } }; }
  set textContent(v) { this.kids = []; this._t = String(v); }
  get textContent() { return this._t + this.kids.map((k) => k.textContent).join(''); }
  all(tag) { let r = []; for (const k of this.kids) { if (k.tag === tag) r.push(k); if (k.all) r = r.concat(k.all(tag)); } return r; }
}
class Text_ { constructor(t) { this._t = t; } get textContent() { return this._t; } }
global.document = { addEventListener() {}, getElementById: () => null, body: { getAttribute: () => null }, createElement: (t) => new Node_(t), createTextNode: (t) => new Text_(t) };

const { renderAgentEvent } = require(path.resolve(process.argv[2]));
const ul = new Node_('ul');
for (const l of fs.readFileSync(process.argv[3], 'utf8').split('\n')) if (l) renderAgentEvent(ul, JSON.parse(l));

function eq(a, b, m) { if (a !== b) { console.error('FAIL ' + m + ': ' + JSON.stringify(a) + ' != ' + JSON.stringify(b)); process.exit(1); } }
const rows = ul.kids.filter((k) => k.className === 'toolrow');
eq(rows.length, 2, 'top rows');
eq(rows[0].kids[0].textContent, '▸ spawn_agent: do it', 'spawn row');
const det = rows[0].kids.find((k) => k.className === 'subtl');
eq(!!det, true, 'sub details');
eq(det.open, true, 'open');
eq(det.kids[0].textContent, 'subagent s1: final, 2 steps', 'sub summary');
const child = det.kids[1].kids;
eq(child.length, 1, 'child rows');
eq(child[0].kids[0].textContent, '▸ bash: make', 'child row');
eq(child[0].all('summary')[0].textContent, 'exit: 0', 'child result');
eq(rows[1].kids[0].textContent, '▸ cell_exec: true', 'cell_exec arg');

// a reused call id starts a second row; ids-less results pair by tool name
const u2 = new Node_('ul');
const ev = (event, data) => renderAgentEvent(u2, { event, data });
for (let i = 0; i < 2; i++) {
  ev('tool_call', { id: 'call_0', name: 'write', args: { filePath: 'f' + i, content: 'x' } });
  ev('tool_result', { id: 'call_0', name: 'write', ok: true, summary: 'wrote f' + i });
}
eq(u2.kids.length, 2, 'reused id rows');
eq(u2.kids[1].kids[0].textContent, '▸ write: f1', 'generic arg');
console.log('ok');
