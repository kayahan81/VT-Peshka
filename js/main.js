const $ = (s, r = document) => r.querySelector(s);
const el = (tag, props = {}, ...kids) => { const e = Object.assign(document.createElement(tag), props); e.append(...kids); return e; };
const clamp = (v, a, b) => Math.max(a, Math.min(b, v));
const uid = () => Math.random().toString(36).slice(2, 9);

const cv = $('#board'), ctx = cv.getContext('2d');
const fog = document.createElement('canvas'), fctx = fog.getContext('2d');
const cssColor = c => {
  const s = String(c || '').trim();
  const short = /^#([0-9a-fA-F]{3})$/.exec(s);
  if (short) return '#' + [...short[1]].map(ch => ch + ch).join('');
  return /^#[0-9a-fA-F]{6}$/.test(s) ? s : '#ee1111';
};
const readVol = () => {
  try {
    const n = parseFloat(localStorage.getItem('vol'));
    if (Number.isFinite(n)) return clamp(n, 0, 1);
  } catch { /* хранилище может быть закрыто */ }
  return 0.8;
};
const writeVol = v => { try { localStorage.setItem('vol', String(v)); } catch { /* останется до перезагрузки */ } };
const showVol = v => {
  const input = $('#vol');
  if (!input) return;
  input.value = String(v);
  const hint = $('#voltext');
  if (hint) hint.textContent = v <= 0 ? 'выключена, звука нет' : Math.round(v * 100) + '%';
};
const vol0 = readVol();
const audio = new Audio(); audio.loop = true; audio.volume = vol0;
showVol(vol0);

const S = { layer: 'map', tool: 'select', color: '#ee1111', width: 3, snap: false, showGrid: true, preview: false, panel: false,
  sel: null, draft: null, cur: null, drag: null, pending: null, space: false, mBoard: null, skew: 0, cams: {}, sigs: {}, t0: 0, hist: null, musicKey: null };
let G = null, me = null, ws = null, gotHello = false, fails = 0, ses = JSON.parse(localStorage.getItem('ses') || 'null');
const imgs = {};

// ---------- общее ----------
const isM = () => me?.master;
const myP = () => G.players.find(p => p.id === me.id);
const board = () => { if (!G) return null; const id = isM() ? S.mBoard : myP()?.board; return G.boards.find(b => b.id === id) || G.boards[0]; };
const cam = b => S.cams[b.id] ||= { x: 20, y: 60, k: .5 };
const send = (op, d = {}) => {
  if (ws?.readyState !== 1) return false;
  ws.send(JSON.stringify({ op, ...d }));
  return true;
};
const srvNow = () => Date.now() + S.skew;
const img = url => { if (!url) return null; if (!imgs[url]) { const i = new Image(); i.onload = draw; i.src = url; imgs[url] = i; } return imgs[url]; };
const ownerColor = id => G.players.find(p => p.id === id)?.color || '#555';
function toast(t) { const e = $('#toast'); e.textContent = t; e.hidden = false; clearTimeout(toast.h); toast.h = setTimeout(() => e.hidden = true, 3500); }
const sigged = (k, sig, fn) => { if (S.sigs[k] === sig) return false; S.sigs[k] = sig; fn(); return true; };
async function upload(file) {
  const r = await fetch(`/api/upload?room=${ses.room}`, { method: 'POST', headers: { 'X-Token': ses.token, 'Content-Type': file.type }, body: file });
  if (!r.ok) throw new Error((await r.text()).trim());
  return '/api/asset/' + (await r.json()).id;
}
const post = async (url, body) => {
  const r = await fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  if (!r.ok) throw new Error((await r.text()).trim());
  return r.json();
};

// ---------- геометрия / видимость ----------
const segsOf = b => {
  const s = [[[0, 0], [b.w, 0]], [[b.w, 0], [b.w, b.h]], [[b.w, b.h], [0, b.h]], [[0, b.h], [0, 0]]];
  b.walls.forEach(w => { for (let i = 0; i < w.pts.length - 1; i++) s.push([w.pts[i], w.pts[i + 1]]); });
  return s;
};
function ray(o, dx, dy, [a, b]) {
  const ex = b[0] - a[0], ey = b[1] - a[1], den = dx * ey - dy * ex;
  if (Math.abs(den) < 1e-9) return Infinity;
  const ox = a[0] - o[0], oy = a[1] - o[1];
  const t = (ox * ey - oy * ex) / den, u = (ox * dy - oy * dx) / den;
  return t >= 0 && u >= 0 && u <= 1 ? t : Infinity;
}
function visPoly(o, segs) {
  const angs = [];
  segs.forEach(s => s.forEach(p => { const a = Math.atan2(p[1] - o[1], p[0] - o[0]); angs.push(a - 1e-4, a, a + 1e-4); }));
  angs.sort((x, y) => x - y);
  const res = [];
  for (const a of angs) {
    const dx = Math.cos(a), dy = Math.sin(a);
    let best = Infinity;
    for (const s of segs) best = Math.min(best, ray(o, dx, dy, s));
    if (best < Infinity) res.push([o[0] + dx * best, o[1] + dy * best]);
  }
  return res;
}
const distSeg = (p, a, b) => {
  const ex = b[0] - a[0], ey = b[1] - a[1], l = ex * ex + ey * ey || 1;
  const t = clamp(((p[0] - a[0]) * ex + (p[1] - a[1]) * ey) / l, 0, 1);
  return Math.hypot(p[0] - a[0] - t * ex, p[1] - a[1] - t * ey);
};

// ---------- отрисовка ----------
function resize() {
  const r = cv.parentElement.getBoundingClientRect(), d = devicePixelRatio;
  cv.width = fog.width = r.width * d; cv.height = fog.height = r.height * d;
  cv.style.width = r.width + 'px'; cv.style.height = r.height + 'px';
  draw();
}
function drawStroke(s, k, hl) {
  const path = () => { ctx.beginPath(); s.pts.forEach(([x, y], i) => i ? ctx.lineTo(x, y) : ctx.moveTo(x, y)); if (s.pts.length === 1) ctx.lineTo(s.pts[0][0] + .01, s.pts[0][1]); };
  ctx.lineCap = ctx.lineJoin = 'round';
  if (hl) { path(); ctx.strokeStyle = '#fc0'; ctx.lineWidth = s.w + 6 / k; ctx.stroke(); }
  path(); ctx.strokeStyle = s.c; ctx.lineWidth = s.w; ctx.stroke();
}
function drawToken(t, b, k) {
  const r = b.cell * .4, im = img(t.img), sel = S.sel?.kind === 'tok' && S.sel.id === t.id;
  ctx.save(); ctx.globalAlpha = t.hidden ? .4 : 1;
  ctx.beginPath(); ctx.arc(t.x, t.y, r, 0, 7);
  if (im?.complete && im.naturalWidth) {
    const m = Math.min(im.naturalWidth, im.naturalHeight);
    ctx.save(); ctx.clip();
    ctx.drawImage(im, (im.naturalWidth - m) / 2, (im.naturalHeight - m) / 2, m, m, t.x - r, t.y - r, r * 2, r * 2);
    ctx.restore();
  } else {
    ctx.fillStyle = ownerColor(t.owner); ctx.fill();
    ctx.fillStyle = '#fff'; ctx.font = `${r}px sans-serif`; ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
    ctx.fillText((t.name[0] || '?').toUpperCase(), t.x, t.y);
  }
  ctx.beginPath(); ctx.arc(t.x, t.y, r, 0, 7);
  ctx.lineWidth = (sel ? 4 : 3) / k; ctx.strokeStyle = sel ? '#fc0' : ownerColor(t.owner); ctx.stroke();
  ctx.restore();
}
function draw() {
  const b = board(); if (!b) return;
  const d = devicePixelRatio, c = cam(b), { x, y, k } = c;
  ctx.setTransform(1, 0, 0, 1, 0, 0); ctx.fillStyle = '#222'; ctx.fillRect(0, 0, cv.width, cv.height);
  ctx.setTransform(d * k, 0, 0, d * k, x * d, y * d);
  ctx.fillStyle = '#e8e2d0'; ctx.fillRect(0, 0, b.w, b.h);
  const bi = img(b.img); if (bi?.complete && bi.naturalWidth) ctx.drawImage(bi, 0, 0, b.w, b.h);
  if (S.showGrid && b.cell * k > 4) {
    ctx.beginPath();
    for (let i = 0; i <= b.w; i += b.cell) { ctx.moveTo(i, 0); ctx.lineTo(i, b.h); }
    for (let j = 0; j <= b.h; j += b.cell) { ctx.moveTo(0, j); ctx.lineTo(b.w, j); }
    ctx.strokeStyle = 'rgba(0,0,0,.28)'; ctx.lineWidth = 1 / k; ctx.stroke();
  }
  const sid = S.sel?.kind === 'strk' ? S.sel.id : null;
  b.notes.forEach(s => drawStroke(s, k, s.id === sid));
  if (isM()) { ctx.globalAlpha = .8; b.master.forEach(s => drawStroke(s, k, s.id === sid)); ctx.globalAlpha = 1; }
  if (S.drag?.t === 'draw') drawStroke(S.drag.s, k);
  b.tokens.forEach(t => drawToken(t, b, k));
  if (isM() && (S.layer === 'walls' || S.preview)) {
    const hs = 5 / k;
    [...b.walls, ...(S.draft ? [{ pts: [...S.draft, ...(S.cur ? [S.cur] : [])] }] : [])].forEach(w => {
      ctx.beginPath(); w.pts.forEach(([px, py], i) => i ? ctx.lineTo(px, py) : ctx.moveTo(px, py));
      ctx.strokeStyle = S.sel?.kind === 'wall' && S.sel.id === w.id ? '#fc0' : '#c0392b'; ctx.lineWidth = 3 / k; ctx.stroke();
      if (S.layer === 'walls') { ctx.fillStyle = '#fff'; w.pts.forEach(([px, py]) => { ctx.fillRect(px - hs, py - hs, hs * 2, hs * 2); ctx.strokeRect(px - hs, py - hs, hs * 2, hs * 2); }); }
    });
  }
  // туман: игрок видит только то, что видят токены под его управлением
  if (!isM() || S.preview) {
    const viewers = isM() ? b.tokens.filter(t => t.owner) : b.tokens.filter(t => t.owner === me.id);
    fctx.setTransform(1, 0, 0, 1, 0, 0); fctx.globalCompositeOperation = 'source-over';
    fctx.clearRect(0, 0, fog.width, fog.height); fctx.fillStyle = '#000'; fctx.fillRect(0, 0, fog.width, fog.height);
    fctx.globalCompositeOperation = 'destination-out'; fctx.setTransform(d * k, 0, 0, d * k, x * d, y * d);
    const segs = segsOf(b);
    viewers.forEach(t => {
      const poly = visPoly([t.x, t.y], segs); if (!poly.length) return;
      fctx.beginPath(); poly.forEach(([px, py], i) => i ? fctx.lineTo(px, py) : fctx.moveTo(px, py)); fctx.closePath(); fctx.fill();
    });
    ctx.setTransform(1, 0, 0, 1, 0, 0); ctx.globalAlpha = isM() ? .6 : 1; ctx.drawImage(fog, 0, 0); ctx.globalAlpha = 1;
  }
}

// ---------- ввод ----------
const world = e => { const b = board(), c = cam(b), r = cv.getBoundingClientRect(); return [(e.clientX - r.left - c.x) / c.k, (e.clientY - r.top - c.y) / c.k]; };
const snapV = (b, p) => S.snap ? [Math.round(p[0] / b.cell) * b.cell, Math.round(p[1] / b.cell) * b.cell] : p;
const layerName = () => S.layer === 'master' ? 'master' : 'notes';
const layerStrokes = b => S.layer === 'master' ? b.master : b.notes;
const canMove = t => isM() || t.owner === me.id;
const canEdit = s => isM() || s.by === me.id;
const hitToken = (b, p) => [...b.tokens].reverse().find(t => Math.hypot(t.x - p[0], t.y - p[1]) < b.cell * .4);
const hitStroke = (b, p) => {
  const r = 8 / cam(b).k + 0;
  return [...layerStrokes(b)].reverse().find(s => s.pts.some((q, j) => Math.hypot(q[0] - p[0], q[1] - p[1]) < r + s.w / 2 || (j && distSeg(p, s.pts[j - 1], q) < r + s.w / 2)));
};
function erase(b, p, d) {
  const arr = layerStrokes(b), r = 8 / cam(b).k;
  for (let i = arr.length - 1; i >= 0; i--) {
    const s = arr[i];
    if (!canEdit(s) || d.done.has(s.id)) continue;
    if (s.pts.some((q, j) => Math.hypot(q[0] - p[0], q[1] - p[1]) < r + s.w / 2 || (j && distSeg(p, s.pts[j - 1], q) < r + s.w / 2))) {
      d.done.add(s.id); send('stroke.del', { board: b.id, layer: layerName(), id: s.id }); arr.splice(i, 1);
    }
  }
}
function finishWall() {
  const b = board(), d = S.draft;
  if (d) {
    while (d.length > 1 && Math.hypot(d.at(-1)[0] - d.at(-2)[0], d.at(-1)[1] - d.at(-2)[1]) < 1) d.pop();
    if (d.length > 1) { send('wall.add', { board: b.id, pts: d }); b.walls.push({ id: 'tmp' + uid(), pts: d }); }
  }
  S.draft = S.cur = null; draw();
}

cv.addEventListener('contextmenu', e => e.preventDefault());
cv.addEventListener('pointerdown', e => {
  if (!G) return;
  cv.setPointerCapture(e.pointerId);
  const b = board(), c = cam(b), p = world(e), pan = { t: 'pan', sx: e.clientX, sy: e.clientY, cx: c.x, cy: c.y };
  if (e.button !== 0 || S.space) { S.drag = pan; return; }
  if (S.layer === 'walls' && isM()) {
    if (S.tool === 'wall') { (S.draft ||= []).push(snapV(b, p)); S.cur = null; draw(); return; }
    const v = 8 / c.k;
    for (const w of b.walls) {
      const i = w.pts.findIndex(q => Math.hypot(q[0] - p[0], q[1] - p[1]) < v);
      if (i >= 0) { S.sel = { kind: 'wall', id: w.id }; S.drag = { t: 'vtx', w, i }; draw(); return; }
    }
    for (const w of b.walls) for (let i = 1; i < w.pts.length; i++)
      if (distSeg(p, w.pts[i - 1], w.pts[i]) < 6 / c.k) { S.sel = { kind: 'wall', id: w.id }; S.drag = { t: 'wall', w, last: p }; draw(); return; }
    S.sel = null; S.drag = pan; draw(); return;
  }
  if (S.tool === 'draw') { S.drag = { t: 'draw', s: { pts: [p], c: cssColor(S.color), w: S.width } }; draw(); return; }
  if (S.tool === 'erase') { S.drag = { t: 'erase', done: new Set() }; erase(b, p, S.drag); draw(); return; }
  const t = S.layer === 'map' ? hitToken(b, p) : null;
  if (t) { S.sel = { kind: 'tok', id: t.id }; S.drag = canMove(t) ? { t: 'tok', o: t, dx: t.x - p[0], dy: t.y - p[1] } : pan; draw(); return; }
  const s = hitStroke(b, p);
  if (s) { S.sel = { kind: 'strk', id: s.id, layer: layerName() }; S.drag = canEdit(s) ? { t: 'strk', o: s, last: p } : pan; draw(); return; }
  S.sel = null; S.drag = pan; draw();
});
cv.addEventListener('pointermove', e => {
  if (!G) return;
  const b = board(), c = cam(b), p = world(e), d = S.drag;
  if (S.draft) { S.cur = snapV(b, p); draw(); }
  if (!d) return;
  const now = performance.now(), tick = now - S.t0 > 60; if (tick) S.t0 = now;
  if (d.t === 'pan') { c.x = d.cx + e.clientX - d.sx; c.y = d.cy + e.clientY - d.sy; }
  else if (d.t === 'draw') { const l = d.s.pts.at(-1); if (Math.hypot(p[0] - l[0], p[1] - l[1]) > 2 / c.k) d.s.pts.push(p.map(v => Math.round(v * 10) / 10)); }
  else if (d.t === 'erase') erase(b, p, d);
  else if (d.t === 'tok') { d.o.x = clamp(p[0] + d.dx, 0, b.w); d.o.y = clamp(p[1] + d.dy, 0, b.h); if (tick) send('token.move', { board: b.id, id: d.o.id, x: d.o.x, y: d.o.y }); }
  else if (d.t === 'strk') {
    const dx = p[0] - d.last[0], dy = p[1] - d.last[1]; d.o.pts.forEach(q => { q[0] += dx; q[1] += dy; }); d.last = p;
    if (tick) send('stroke.set', { board: b.id, layer: S.sel.layer, id: d.o.id, pts: d.o.pts });
  }
  else if (d.t === 'vtx') { d.w.pts[d.i] = snapV(b, p); if (tick) send('wall.set', { board: b.id, id: d.w.id, pts: d.w.pts }); }
  else if (d.t === 'wall') {
    const dx = p[0] - d.last[0], dy = p[1] - d.last[1]; d.w.pts.forEach(q => { q[0] += dx; q[1] += dy; }); d.last = p;
    if (tick) send('wall.set', { board: b.id, id: d.w.id, pts: d.w.pts });
  }
  draw();
});
function endDrag() {
  const b = board(), d = S.drag; S.drag = null;
  if (b && d) {
    if (d.t === 'draw') { const s = { ...d.s, id: 'tmp' + uid(), by: me.id }; layerStrokes(b).push(s); send('stroke.add', { board: b.id, layer: layerName(), stroke: d.s }); }
    else if (d.t === 'tok') {
      if (S.snap) { d.o.x = (Math.floor(d.o.x / b.cell) + .5) * b.cell; d.o.y = (Math.floor(d.o.y / b.cell) + .5) * b.cell; }
      send('token.move', { board: b.id, id: d.o.id, x: d.o.x, y: d.o.y });
    }
    else if (d.t === 'strk') send('stroke.set', { board: b.id, layer: S.sel.layer, id: d.o.id, pts: d.o.pts });
    else if (d.t === 'vtx') send('wall.set', { board: b.id, id: d.w.id, pts: d.w.pts });
    else if (d.t === 'wall') send('wall.set', { board: b.id, id: d.w.id, pts: d.w.pts });
  }
  if (S.pending) { const m = S.pending; S.pending = null; applyState(m); } else draw();
}
cv.addEventListener('pointerup', endDrag);
cv.addEventListener('pointercancel', endDrag);
cv.addEventListener('dblclick', e => {
  if (S.draft) return finishWall();
  const b = board(), t = hitToken(b, world(e));
  if (t && isM()) send('token.hide', { board: b.id, id: t.id, on: !t.hidden });
});
cv.addEventListener('wheel', e => {
  e.preventDefault(); if (!G) return;
  const b = board(), c = cam(b), r = cv.getBoundingClientRect(), sx = e.clientX - r.left, sy = e.clientY - r.top;
  const k0 = c.k, k1 = clamp(k0 * (e.deltaY < 0 ? 1.1 : 1 / 1.1), .1, 5);
  c.x = sx - (sx - c.x) * k1 / k0; c.y = sy - (sy - c.y) * k1 / k0; c.k = k1; draw();
}, { passive: false });
addEventListener('keydown', e => {
  if (/INPUT|TEXTAREA|SELECT/.test(e.target.tagName) || !G) return;
  if (e.code === 'Space') { S.space = true; e.preventDefault(); }
  if (e.key === 'Enter' || e.key === 'Escape') finishWall();
  if (e.key === 'Delete' && S.sel) {
    const b = board(), s = S.sel;
    if (s.kind === 'tok' && isM()) { send('token.del', { board: b.id, id: s.id }); b.tokens = b.tokens.filter(t => t.id !== s.id); }
    else if (s.kind === 'wall' && isM()) { send('wall.del', { board: b.id, id: s.id }); b.walls = b.walls.filter(w => w.id !== s.id); }
    else if (s.kind === 'strk') {
      const arr = s.layer === 'master' ? b.master : b.notes, o = arr.find(x => x.id === s.id);
      if (o && canEdit(o)) { send('stroke.del', { board: b.id, layer: s.layer, id: s.id }); arr.splice(arr.indexOf(o), 1); }
    }
    S.sel = null; draw();
  }
});
addEventListener('keyup', e => { if (e.code === 'Space') S.space = false; });
addEventListener('resize', resize);

// ---------- панель инструментов ----------
function setLayer(id) { S.layer = id; S.tool = id === 'walls' ? 'wall' : id === 'map' ? 'select' : 'draw'; S.draft = S.cur = null; S.sel = null; }
function setTool(t) { S.tool = t; S.draft = S.cur = null; renderToolbar(); }
function renderToolbar() {
  if (!me) return;
  const t = $('#toolbar'); t.replaceChildren();
  const btn = (txt, on, fn, title = '') => el('button', { textContent: txt, className: on ? 'on' : '', title, onclick: fn });
  const sep = () => el('span', { className: 'sep' });
  [['map', 'Карта'], ['notes', 'Пометки'], ...(isM() ? [['master', 'Мастер'], ['walls', 'Стены']] : [])]
    .forEach(([id, n]) => t.append(btn(n, S.layer === id, () => { setLayer(id); renderToolbar(); draw(); })));
  t.append(sep(), btn('Выбор', S.tool === 'select', () => setTool('select'), 'Двигать пешки и пометки, Delete — удалить'));
  if (S.layer === 'walls') t.append(btn('Новая стена', S.tool === 'wall', () => setTool('wall')), el('span', { className: 'hint', textContent: 'клики — вершины, Enter/двойной клик — готово' }));
  else t.append(btn('Кисть', S.tool === 'draw', () => setTool('draw')), btn('Ластик', S.tool === 'erase', () => setTool('erase')),
    el('input', { type: 'color', value: cssColor(S.color), oninput: e => S.color = cssColor(e.target.value) }),
    el('input', { type: 'range', min: 1, max: 40, value: S.width, oninput: e => S.width = +e.target.value }));
  t.append(sep(), el('span', { textContent: me.name + (isM() ? ' (мастер)' : '') }), btn('Выйти', false, logout));
}

// ---------- доски ----------
function renderBoardbar() {
  const cur = board(), bar = $('#boardbar');
  sigged('bb', JSON.stringify([G.boards.map(b => [b.id, b.name]), cur.id, isM(), S.panel]), () => {
    bar.replaceChildren(...G.boards.map(b => el('button', {
      textContent: b.name, className: b.id === cur.id ? 'on' : '',
      onclick: () => { if (isM()) { S.mBoard = b.id; S.sel = null; S.draft = null; S.sigs = {}; renderUI(); draw(); } else send('player.board', { board: b.id }); }
    })));
    if (isM()) bar.append(
      el('button', { textContent: '＋ Новая доска', onclick: () => send('board.add', { name: '' }) }),
      el('button', { textContent: '⚙ Настройки доски', className: S.panel ? 'on' : '', onclick: () => { S.panel = !S.panel; S.sigs = {}; renderUI(); } }));
  });
}
function renderPanel() {
  const pn = $('#boardpanel'); pn.hidden = !(isM() && S.panel); if (pn.hidden) return;
  const b = board();
  sigged('bp', JSON.stringify([b.id, b.name, b.cell, b.w, b.h, b.img, G.boards.map(x => [x.id, x.name]), G.players, S.snap, S.showGrid, S.preview]), () => {
    const num = (l, id, v, min) => el('label', { textContent: l + ' ' }, el('input', { id, type: 'number', min, value: v, style: 'width:70px' }));
    const chk = (l, v, fn) => el('label', {}, el('input', { type: 'checkbox', checked: v, onchange: e => { fn(e.target.checked); draw(); } }), ' ' + l);
    const tb = el('table', {}, el('tr', {}, el('th'), ...G.boards.map(x => el('th', { textContent: x.name })), el('th', { textContent: 'Сейчас на' }), el('th')));
    G.players.forEach(pl => tb.append(el('tr', {}, el('td', { textContent: pl.name }),
      ...G.boards.map(x => el('td', {}, el('input', { type: 'checkbox', checked: pl.allowed.includes(x.id), title: 'Разрешить доску',
        onchange: e => send('player.allow', { id: pl.id, board: x.id, on: e.target.checked }) }))),
      el('td', { textContent: G.boards.find(x => x.id === pl.board)?.name || '' }),
      el('td', {}, el('button', { textContent: '→ сюда', title: 'Принудительно переместить игрока на эту доску', onclick: () => send('player.go', { id: pl.id, board: b.id }) })))));
    pn.replaceChildren(
      el('h4', { textContent: 'Название доски' }),
      el('div', { className: 'row' }, el('input', { id: 'bp-name', value: b.name }),
        el('button', { textContent: 'Переименовать', onclick: () => send('board.rename', { board: b.id, name: $('#bp-name').value }) })),
      el('h4', { textContent: 'Размеры и сетка' }),
      num('Клетка (px)', 'bp-cell', b.cell, 10), num('Ширина', 'bp-w', b.w, 100), num('Высота', 'bp-h', b.h, 100),
      el('div', { className: 'row' }, el('button', { textContent: 'Применить', onclick: () => send('board.set', { board: b.id, cell: +$('#bp-cell').value, w: +$('#bp-w').value, h: +$('#bp-h').value, img: b.img }) })),
      chk('Показывать сетку', S.showGrid, v => S.showGrid = v), chk('Привязка к сетке', S.snap, v => S.snap = v),
      chk('Предпросмотр зрения игроков', S.preview, v => S.preview = v),
      el('h4', { textContent: 'Картинка карты' }),
      el('input', { type: 'file', accept: 'image/png,image/jpeg,image/gif,image/webp', onchange: async e => {
        const f = e.target.files[0]; if (!f) return;
        try {
          const url = await upload(f), im = new Image();
          im.onload = () => send('board.set', { board: b.id, cell: b.cell, w: im.naturalWidth, h: im.naturalHeight, img: url });
          im.src = url;
        } catch (err) { toast(err.message); }
      } }),
      el('button', { textContent: 'Убрать картинку', onclick: () => send('board.set', { board: b.id, cell: b.cell, w: b.w, h: b.h, img: '' }) }),
      el('h4', { textContent: 'Доступ игроков' }), G.players.length ? tb : el('div', { textContent: 'Игроков пока нет' }),
      el('h4', { textContent: 'Комната' }),
      el('div', { textContent: `Код: ${ses.room}` + (ses.key ? `  Мастер-ключ: ${ses.key}` : '') }),
      el('h4', { textContent: 'Опасная зона' }),
      el('button', { textContent: 'Удалить эту доску', disabled: G.boards.length < 2, onclick: () => { if (confirm(`Удалить «${b.name}» со всем содержимым?`)) send('board.del', { board: b.id }); } }));
  });
}

// ---------- персонажи и токены ----------
const center = t => { const c = cam(board()); c.x = cv.clientWidth / 2 - t.x * c.k; c.y = cv.clientHeight / 2 - t.y * c.k; draw(); };
const thumb = (u, n) => u ? el('img', { className: 'thumb', src: u }) : el('div', { className: 'avatar thumb', textContent: (n[0] || '?').toUpperCase() });
function renderChars() {
  const b = board(), pl = G.players;
  sigged('c', JSON.stringify([G.chars, pl.map(p => [p.id, p.name]), b.id, b.name, b.tokens.map(t => [t.id, t.name, t.owner, t.hidden]), isM()]), () => {
    const ow = $('#cowner'), v = ow.value;
    ow.replaceChildren(el('option', { value: '', textContent: 'Никто (NPC)' }), ...pl.map(p => el('option', { value: p.id, textContent: p.name }))); ow.value = v;
    $('#cownerrow').hidden = !isM();
    const nm = id => pl.find(p => p.id === id)?.name || 'NPC', box = $('#charlist');
    box.replaceChildren(el('h4', { textContent: 'Персонажи' }));
    G.chars.forEach(ch => box.append(el('div', { className: 'row' }, thumb(ch.img, ch.name), el('span', { textContent: `${ch.name} (${nm(ch.owner)})` }),
      ...((isM() || ch.owner === me.id) ? [
        el('button', { textContent: 'На доску', title: 'Поставить токен в центр экрана', onclick: () => { const c0 = cam(b); send('token.spawn', { board: b.id, char: ch.id, x: (cv.clientWidth / 2 - c0.x) / c0.k, y: (cv.clientHeight / 2 - c0.y) / c0.k }); } }),
        el('button', { textContent: '✕', title: 'Удалить персонажа', onclick: () => send('char.del', { id: ch.id }) })] : []))));
    box.append(el('h4', { textContent: `Токены на доске «${b.name}»` }));
    b.tokens.forEach(t => {
      const row = el('div', { className: 'row' }, thumb(t.img, t.name), el('span', { textContent: t.name }), el('button', { textContent: 'Центр', onclick: () => center(t) }));
      if (isM()) {
        const sel = el('select', { title: 'Кто управляет токеном', onchange: e => send('token.owner', { board: b.id, id: t.id, owner: e.target.value }) },
          el('option', { value: '', textContent: 'Никто' }), ...pl.map(p => el('option', { value: p.id, textContent: p.name }))); sel.value = t.owner;
        row.append(sel, el('label', {}, el('input', { type: 'checkbox', checked: t.hidden, onchange: e => send('token.hide', { board: b.id, id: t.id, on: e.target.checked }) }), ' скрыт'),
          el('button', { textContent: '✕', title: 'Удалить токен', onclick: () => send('token.del', { board: b.id, id: t.id }) }));
      }
      box.append(row);
    });
  });
}
$('#mkchar').onclick = async () => {
  const name = $('#cname').value.trim(); if (!name) return toast('Введите имя');
  try {
    const f = $('#cimg').files[0], img = f ? await upload(f) : '';
    send('char.add', { name, img, owner: isM() ? $('#cowner').value : '' });
    $('#cname').value = ''; $('#cimg').value = '';
  } catch (e) { toast(e.message); }
};

// ---------- музыка ----------
function syncAudio() {
  const m = G.music, t = G.tracks.find(x => x.id === m.track);
  if (!t) { audio.pause(); return; }
  if (audio.dataset.id !== t.id) { audio.dataset.id = t.id; audio.src = t.src; }
  const key = [m.track, m.playing, m.since, m.pos].join();
  if (key === S.musicKey) return; S.musicKey = key;
  const go = () => {
    const tg = m.playing ? m.pos + (srvNow() - m.since) / 1000 : m.pos;
    audio.currentTime = audio.duration ? tg % audio.duration : tg;
    m.playing ? audio.play().catch(() => {}) : audio.pause();
  };
  audio.readyState > 0 ? go() : audio.addEventListener('loadedmetadata', go, { once: true });
}
addEventListener('pointerdown', () => { if (G?.music.playing && audio.paused) { S.musicKey = null; syncAudio(); } });
function renderMusic() {
  const m = G.music, cur = G.tracks.find(t => t.id === m.track);
  $('#nowplaying').textContent = cur ? `${m.playing ? '▶' : '⏸'} ${cur.name}` : 'Ничего не выбрано';
  $('#mpp').textContent = m.playing ? '⏸ Пауза' : '▶ Играть';
  sigged('m', JSON.stringify([G.tracks, m.track, isM()]), () => {
    $('#tracklist').replaceChildren(el('h4', { textContent: 'Треки' }), ...G.tracks.map(t => el('div', { className: 'row' },
      el('button', { textContent: '▶', title: 'Включить у всех', onclick: () => send('music.play', { id: t.id }) }),
      el('span', { textContent: t.name + (t.id === m.track ? ' ←' : '') }),
      ...(isM() ? [el('button', { textContent: '✕', title: 'Удалить трек', onclick: () => send('music.del', { id: t.id }) })] : []))));
  });
}
$('#mpp').onclick = () => G.music.playing ? send('music.pause') : send('music.play', { id: '' });
$('#vol').oninput = e => {
  const v = clamp(+e.target.value, 0, 1);
  audio.volume = v; writeVol(v); showVol(v);
};
$('#addtrack').onclick = async () => {
  const name = $('#tname').value.trim(), url = $('#turl').value.trim(), f = $('#tfile').files[0];
  if (!name || (!url && !f)) return toast('Нужны название и ссылка или файл');
  try { send('music.add', { name, src: url || await upload(f) }); $('#tname').value = $('#turl').value = $('#tfile').value = ''; }
  catch (e) { toast(e.message); }
};

// ---------- чат ----------
const feed = $('.messagefeed');
function addMsg(m) {
  const stick = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 64;
  const pl = G.players.find(p => p.id === m.author);
  const av = el('div', { className: 'avatar', textContent: (m.name[0] || '?').toUpperCase() }); av.style.background = pl ? pl.color : '#b8860b';
  const box = el('div', { className: 'messagebox' + (m.roll ? ' roll' : '') },
    el('div', { className: 'usericonbox' }, av),
    el('div', { className: 'username', textContent: `${m.name} · ${new Date(m.ts).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}` }),
    ...((isM() || m.author === me.id) ? [el('button', { className: 'reactbtn', textContent: '✕', title: 'Удалить сообщение', onclick: () => send('chat.del', { n: m.id }) })] : []),
    el('div', { className: 'messagetext', textContent: m.text }));
  box.dataset.id = m.id; feed.append(box);
  if (stick) feed.scrollTop = feed.scrollHeight;
}
function say() {
  const ta = $('.usertext'), text = ta.value.trim(); if (!text) return;
  if (new TextEncoder().encode(text).length > 2000) return toast('Сообщение длиннее 2000 байт — сократите текст');
  if (!send('chat', { text })) return toast('Нет соединения, текст сохранён в поле');
  ta.value = '';
}
$('.sendbtn').onclick = say;
$('.usertext').addEventListener('keydown', e => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); say(); } });
const pages = ['#tab-chat', '#tab-chars', '#tab-music'];
document.querySelectorAll('.tabsbtns').forEach((b, i) => b.onclick = () => {
  pages.forEach((s, j) => $(s).hidden = i !== j);
  document.querySelectorAll('.tabsbtns').forEach((x, j) => x.classList.toggle('on', i === j));
});

// ---------- состояние и соединение ----------
function renderUI() { renderBoardbar(); renderPanel(); renderChars(); renderMusic(); }
function applyState(m) {
  G = m.s; S.skew = m.now - Date.now();
  G.boards.forEach(b => { b.notes ||= []; b.master ||= []; b.walls ||= []; b.tokens ||= []; b.cell ||= 50; b.w ||= 2000; b.h ||= 1500; });
  G.players ||= []; G.chars ||= []; G.tracks ||= [];
  if (isM() && !G.boards.some(b => b.id === S.mBoard)) S.mBoard = G.boards[0].id;
  if (S.hist) { S.hist.forEach(addMsg); S.hist = null; }
  renderUI(); draw(); syncAudio();
}
function connect() {
  ws = new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/ws?room=${ses.room}&token=${ses.token}`);
  ws.onmessage = ev => {
    const m = JSON.parse(ev.data);
    if (m.t === 'hello') {
      gotHello = true; fails = 0; me = m.me; S.hist = m.chat || []; feed.replaceChildren();
      $('#myname').textContent = me.name; $('#myavatar').textContent = (me.name[0] || '?').toUpperCase();
      if (!G) { setLayer('map'); renderToolbar(); }
    }
    else if (m.t === 'state') { if (S.drag) S.pending = m; else applyState(m); }
    else if (m.t === 'chat') addMsg(m.m);
    else if (m.t === 'chatdel') $(`.messagebox[data-id="${m.id}"]`)?.remove();
    else if (m.t === 'err') toast(m.e);
  };
  ws.onclose = () => {
    if (!ses) return;
    if (!gotHello && ++fails > 2) return logout();
    gotHello = false; setTimeout(connect, 2000);
  };
}
function start(s) {
  ses = s; localStorage.setItem('ses', JSON.stringify(s)); $('#login').hidden = true; connect(); resize();
}
function logout() { localStorage.removeItem('ses'); location.reload(); }
$('#btn-create').onclick = async () => {
  try { const r = await post('/api/rooms', { name: $('#l-name').value }); start({ room: r.room, token: r.token, key: r.key }); }
  catch (e) { toast(e.message); }
};
$('#btn-join').onclick = async () => {
  const room = $('#l-room').value.trim(), key = $('#l-key').value.trim();
  try { const r = await post('/api/join', { room, name: $('#l-name').value, key }); start({ room, token: r.token, key }); }
  catch (e) { toast(e.message); }
};

if (ses) { $('#login').hidden = true; connect(); }
resize();