const $ = (s, r = document) => r.querySelector(s);
const el = (tag, props = {}, ...kids) => { const e = Object.assign(document.createElement(tag), props); e.append(...kids); return e; };
const uid = () => Math.random().toString(36).slice(2, 9);
const clamp = (v, a, b) => Math.max(a, Math.min(b, v));

const cv = $('#board'), ctx = cv.getContext('2d');
const fog = document.createElement('canvas'), fctx = fog.getContext('2d');

const mkBoard = name => ({ id: uid(), name, cell: 50, w: 2000, h: 1500, imgEl: null,
  notes: [], master: [], walls: [], tokens: [], cam: { x: 20, y: 60, k: 0.5 } });
const mkToken = (b, p) => ({ id: uid(), x: b.w / 2, y: b.h / 2, color: p ? p.color : '#555',
  name: p ? p.name : 'Токен', owner: p ? p.id : null, hidden: false });

const S = {
  boards: [mkBoard('Доска 1')], players: [], as: 'master', mBoard: null,
  layer: 'notes', tool: 'draw', color: '#e11', width: 3,
  snap: false, showGrid: true, preview: false, sel: null, draft: null, cur: null, drag: null, space: false, newOwner: ''
};
S.mBoard = S.boards[0].id;
['#d33', '#27a'].forEach((c, i) => S.players.push({ id: uid(), name: 'Игрок ' + (i + 1), color: c, board: S.mBoard, allowed: [S.mBoard] }));
S.players.forEach(p => S.boards[0].tokens.push(mkToken(S.boards[0], p)));

const isM = () => S.as === 'master';
const me = () => S.players.find(p => p.id === S.as);
const board = () => S.boards.find(b => b.id === (isM() ? S.mBoard : me().board));
const canMove = t => isM() || t.owner === S.as;
const strokes = b => (S.layer === 'master' && isM() ? b.master : b.notes);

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
function drawStroke(s, k) {
  ctx.beginPath(); s.pts.forEach(([x, y], i) => i ? ctx.lineTo(x, y) : ctx.moveTo(x, y));
  if (s.pts.length === 1) ctx.lineTo(s.pts[0][0] + .01, s.pts[0][1]);
  ctx.strokeStyle = s.c; ctx.lineWidth = s.w / k; ctx.lineCap = ctx.lineJoin = 'round'; ctx.stroke();
}
function draw() {
  const b = board(); if (!b) return;
  const d = devicePixelRatio, { x, y, k } = b.cam;
  ctx.setTransform(1, 0, 0, 1, 0, 0); ctx.fillStyle = '#222'; ctx.fillRect(0, 0, cv.width, cv.height);
  ctx.setTransform(d * k, 0, 0, d * k, x * d, y * d);
  ctx.fillStyle = '#e8e2d0'; ctx.fillRect(0, 0, b.w, b.h);
  if (b.imgEl && b.imgEl.complete) ctx.drawImage(b.imgEl, 0, 0, b.w, b.h);
  if (S.showGrid && b.cell * k > 4) {
    ctx.beginPath();
    for (let i = 0; i <= b.w; i += b.cell) { ctx.moveTo(i, 0); ctx.lineTo(i, b.h); }
    for (let j = 0; j <= b.h; j += b.cell) { ctx.moveTo(0, j); ctx.lineTo(b.w, j); }
    ctx.strokeStyle = 'rgba(0,0,0,.28)'; ctx.lineWidth = 1 / k; ctx.stroke();
  }
  b.notes.forEach(s => drawStroke(s, k));
  if (isM()) { ctx.globalAlpha = .8; b.master.forEach(s => drawStroke(s, k)); ctx.globalAlpha = 1; }
  b.tokens.forEach(t => {
    if (t.hidden && !isM()) return;
    const r = b.cell * .4;
    ctx.globalAlpha = t.hidden ? .4 : 1;
    ctx.beginPath(); ctx.arc(t.x, t.y, r, 0, 7); ctx.fillStyle = t.color; ctx.fill();
    ctx.lineWidth = (S.sel?.ref === t ? 4 : 2) / k; ctx.strokeStyle = S.sel?.ref === t ? '#fc0' : '#000'; ctx.stroke();
    ctx.fillStyle = '#fff'; ctx.font = `${r}px sans-serif`; ctx.textAlign = 'center'; ctx.textBaseline = 'middle';
    ctx.fillText(t.name[0] || '?', t.x, t.y); ctx.globalAlpha = 1;
  });
  if (isM() && (S.layer === 'walls' || S.preview)) {
    const hs = 5 / k;
    [...b.walls, ...(S.draft ? [{ pts: [...S.draft, ...(S.cur ? [S.cur] : [])] }] : [])].forEach(w => {
      ctx.beginPath(); w.pts.forEach(([px, py], i) => i ? ctx.lineTo(px, py) : ctx.moveTo(px, py));
      ctx.strokeStyle = S.sel?.ref === w ? '#fc0' : '#c0392b'; ctx.lineWidth = 3 / k; ctx.stroke();
      if (S.layer === 'walls') { ctx.fillStyle = '#fff'; w.pts.forEach(([px, py]) => { ctx.fillRect(px - hs, py - hs, hs * 2, hs * 2); ctx.strokeRect(px - hs, py - hs, hs * 2, hs * 2); }); }
    });
  }
  // туман войны: игрок видит только то, что видят его пешки; мастер — по желанию
  const viewers = isM() ? (S.preview ? b.tokens.filter(t => t.owner) : []) : b.tokens.filter(t => t.owner === S.as);
  if (!isM() || S.preview) {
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
const world = e => { const b = board(), r = cv.getBoundingClientRect(); return [(e.clientX - r.left - b.cam.x) / b.cam.k, (e.clientY - r.top - b.cam.y) / b.cam.k]; };
const snapV = (b, p) => S.snap ? [Math.round(p[0] / b.cell) * b.cell, Math.round(p[1] / b.cell) * b.cell] : p;
const hitToken = (b, p) => [...b.tokens].reverse().find(t => (!t.hidden || isM()) && Math.hypot(t.x - p[0], t.y - p[1]) < b.cell * .4);

function finishWall() {
  const b = board();
  if (S.draft) {
    const d = S.draft; if (d.length > 1 && Math.hypot(...d.at(-1).map((v, i) => v - d.at(-2)[i])) < 1) d.pop();
    if (d.length > 1) b.walls.push({ pts: d });
  }
  S.draft = S.cur = null; draw();
}
function erase(b, p) {
  const arr = strokes(b), r = 10 / b.cam.k;
  for (let i = arr.length - 1; i >= 0; i--) {
    const pts = arr[i].pts;
    if (pts.some((q, j) => Math.hypot(q[0] - p[0], q[1] - p[1]) < r || (j && distSeg(p, pts[j - 1], q) < r))) arr.splice(i, 1);
  }
}

cv.addEventListener('contextmenu', e => e.preventDefault());
cv.addEventListener('pointerdown', e => {
  cv.setPointerCapture(e.pointerId);
  const b = board(), p = world(e), pan = { t: 'pan', sx: e.clientX, sy: e.clientY, cx: b.cam.x, cy: b.cam.y };
  if (e.button !== 0 || S.space) { S.drag = pan; return; }
  if (S.tool === 'wall' && isM()) { (S.draft ||= []).push(snapV(b, p)); S.cur = null; draw(); return; }
  if (S.tool === 'draw') { const s = { pts: [p], c: S.color, w: S.width }; strokes(b).push(s); S.drag = { t: 'draw', s }; draw(); return; }
  if (S.tool === 'erase') { S.drag = { t: 'erase' }; erase(b, p); draw(); return; }
  if (S.layer === 'walls' && isM()) {
    const v = 8 / b.cam.k;
    for (const w of b.walls) {
      const i = w.pts.findIndex(q => Math.hypot(q[0] - p[0], q[1] - p[1]) < v);
      if (i >= 0) { S.sel = { kind: 'wall', ref: w }; S.drag = { t: 'vtx', w, i }; draw(); return; }
    }
    for (const w of b.walls) for (let i = 1; i < w.pts.length; i++)
      if (distSeg(p, w.pts[i - 1], w.pts[i]) < 6 / b.cam.k) { S.sel = { kind: 'wall', ref: w }; S.drag = { t: 'wall', w, last: p }; draw(); return; }
    S.sel = null; S.drag = pan; draw(); return;
  }
  const t = hitToken(b, p);
  if (t && canMove(t)) { S.sel = { kind: 'tok', ref: t }; S.drag = { t: 'tok', tok: t, dx: t.x - p[0], dy: t.y - p[1] }; }
  else { S.sel = t ? { kind: 'tok', ref: t } : null; S.drag = pan; }
  draw();
});
cv.addEventListener('pointermove', e => {
  const b = board(), p = world(e), d = S.drag;
  if (S.draft) { S.cur = snapV(b, p); draw(); }
  if (!d) return;
  if (d.t === 'pan') { b.cam.x = d.cx + e.clientX - d.sx; b.cam.y = d.cy + e.clientY - d.sy; }
  else if (d.t === 'draw') d.s.pts.push(p);
  else if (d.t === 'erase') erase(b, p);
  else if (d.t === 'tok') { d.tok.x = clamp(p[0] + d.dx, 0, b.w); d.tok.y = clamp(p[1] + d.dy, 0, b.h); }
  else if (d.t === 'vtx') d.w.pts[d.i] = snapV(b, p);
  else if (d.t === 'wall') { const dx = p[0] - d.last[0], dy = p[1] - d.last[1]; d.w.pts.forEach(q => { q[0] += dx; q[1] += dy; }); d.last = p; }
  draw();
});
cv.addEventListener('pointerup', () => {
  const b = board(), d = S.drag; S.drag = null;
  if (d?.t === 'tok' && S.snap) { d.tok.x = (Math.floor(d.tok.x / b.cell) + .5) * b.cell; d.tok.y = (Math.floor(d.tok.y / b.cell) + .5) * b.cell; }
  draw();
});
cv.addEventListener('dblclick', e => {
  if (S.draft) return finishWall();
  const t = hitToken(board(), world(e));
  if (t && isM()) { t.hidden = !t.hidden; draw(); }
});
cv.addEventListener('wheel', e => {
  e.preventDefault();
  const b = board(), r = cv.getBoundingClientRect(), sx = e.clientX - r.left, sy = e.clientY - r.top;
  const k0 = b.cam.k, k1 = clamp(k0 * (e.deltaY < 0 ? 1.1 : 1 / 1.1), .1, 5);
  b.cam.x = sx - (sx - b.cam.x) * k1 / k0; b.cam.y = sy - (sy - b.cam.y) * k1 / k0; b.cam.k = k1; draw();
}, { passive: false });
addEventListener('keydown', e => {
  if (/INPUT|TEXTAREA|SELECT/.test(e.target.tagName)) return;
  const b = board();
  if (e.code === 'Space') { S.space = true; e.preventDefault(); }
  if (e.key === 'Enter' || e.key === 'Escape') finishWall();
  if (e.key === 'Delete' && S.sel && isM()) {
    const arr = S.sel.kind === 'wall' ? b.walls : b.tokens; arr.splice(arr.indexOf(S.sel.ref), 1); S.sel = null; draw();
  }
});
addEventListener('keyup', e => { if (e.code === 'Space') S.space = false; });
addEventListener('resize', resize);

// ---------- доски и доступ ----------
function force(p, bid) {
  const b = S.boards.find(x => x.id === bid);
  if (!p.allowed.includes(bid)) p.allowed.push(bid);
  p.board = bid;
  if (!b.tokens.some(t => t.owner === p.id)) b.tokens.push(mkToken(b, p));
}
function fixView() {
  if (!isM() && !['map', 'notes'].includes(S.layer)) setLayer('notes');
}
function setLayer(id) {
  S.layer = id; S.tool = id === 'walls' ? 'wall' : id === 'map' ? 'select' : 'draw'; S.draft = S.cur = null; S.sel = null;
}

// ---------- интерфейс ----------
function renderToolbar() {
  const t = $('#toolbar'); t.replaceChildren();
  const btn = (txt, on, fn) => el('button', { textContent: txt, className: on ? 'on' : '', onclick: fn });
  const as = el('select', { onchange: e => { S.as = e.target.value; S.sel = null; S.draft = null; fixView(); renderAll(); } },
    el('option', { value: 'master', textContent: 'Вид: Мастер' }), ...S.players.map(p => el('option', { value: p.id, textContent: 'Вид: ' + p.name })));
  as.value = S.as; t.append(as, el('span', { className: 'sep' }));
  [['map', 'Карта'], ['notes', 'Пометки'], ...(isM() ? [['master', 'Мастер'], ['walls', 'Стены']] : [])]
    .forEach(([id, n]) => t.append(btn(n, S.layer === id, () => { setLayer(id); renderAll(); })));
  t.append(el('span', { className: 'sep' }), btn('Выбор', S.tool === 'select', () => { S.tool = 'select'; S.draft = null; renderToolbar(); }));
  if (S.layer === 'walls') t.append(btn('Новая стена', S.tool === 'wall', () => { S.tool = 'wall'; renderToolbar(); }));
  if (S.layer === 'notes' || S.layer === 'master') {
    t.append(btn('Кисть', S.tool === 'draw', () => { S.tool = 'draw'; renderToolbar(); }),
      btn('Ластик', S.tool === 'erase', () => { S.tool = 'erase'; renderToolbar(); }),
      el('input', { type: 'color', value: S.color, oninput: e => S.color = e.target.value }),
      el('input', { type: 'range', min: 1, max: 20, value: S.width, oninput: e => S.width = +e.target.value }));
  }
  if (isM()) t.append(el('span', { className: 'sep' }), btn('+ Пешка', false, () => {
    const b = board(), p = S.players.find(x => x.id === S.newOwner); b.tokens.push(mkToken(b, p)); draw();
  }));
}
function renderBoardbar() {
  const bar = $('#boardbar'); bar.replaceChildren();
  const cur = board().id;
  const list = isM() ? S.boards : S.boards.filter(b => me().allowed.includes(b.id));
  list.forEach(b => bar.append(el('button', {
    textContent: b.name, className: b.id === cur ? 'on' : '',
    onclick: () => { if (isM()) S.mBoard = b.id; else me().board = b.id; S.sel = null; S.draft = null; renderAll(); }
  })));
  if (isM()) bar.append(el('button', { textContent: '+', onclick: () => { const b = mkBoard('Доска ' + (S.boards.length + 1)); S.boards.push(b); S.mBoard = b.id; renderAll(); } }));
}
function renderPanels() {
  const p1 = $('#panel-1'), p2 = $('#panel-2'); p1.replaceChildren(); p2.replaceChildren();
  const b = board();
  if (!isM()) {
    p1.append(el('p', { textContent: 'Доски доступны через панель внизу карты. Список досок и доступ настраивает мастер.' }));
    p2.append(el('p', { textContent: 'Настройки доски доступны мастеру.' }));
    return;
  }
  // доски
  p1.append(el('h4', { textContent: 'Доски' }));
  S.boards.forEach(x => p1.append(el('div', {},
    el('input', { value: x.name, onchange: e => { x.name = e.target.value; renderAll(); } }),
    el('button', { textContent: '✕', disabled: S.boards.length < 2, onclick: () => {
      S.boards = S.boards.filter(y => y !== x); const f = S.boards[0].id;
      if (S.mBoard === x.id) S.mBoard = f;
      S.players.forEach(p => { p.allowed = p.allowed.filter(i => i !== x.id); if (!p.allowed.length) p.allowed.push(f); if (p.board === x.id) p.board = p.allowed[0]; });
      renderAll();
    } }))));
  p1.append(el('h4', { textContent: 'Доступ игроков' }));
  const tb = el('table', {}, el('tr', {}, el('th'), ...S.boards.map(x => el('th', { textContent: x.name })), el('th', { textContent: 'Сейчас' }), el('th')));
  S.players.forEach(pl => tb.append(el('tr', {}, el('td', { textContent: pl.name }),
    ...S.boards.map(x => el('td', {}, el('input', { type: 'checkbox', checked: pl.allowed.includes(x.id), onchange: e => {
      if (e.target.checked) pl.allowed.push(x.id);
      else if (pl.allowed.length > 1) { pl.allowed = pl.allowed.filter(i => i !== x.id); if (pl.board === x.id) pl.board = pl.allowed[0]; }
      renderAll();
    } }))),
    el('td', { textContent: S.boards.find(x => x.id === pl.board).name }),
    el('td', {}, el('button', { textContent: '→ на текущую', title: 'Принудительно переместить игрока на открытую доску', onclick: () => { force(pl, b.id); renderAll(); } })))));
  p1.append(tb);
  // настройки
  const num = (label, val, fn, min = 10) => el('label', { textContent: label + ' ' }, el('input', { type: 'number', min, value: val, onchange: e => { fn(Math.max(min, +e.target.value || min)); draw(); } }));
  const chk = (label, val, fn) => el('label', {}, el('input', { type: 'checkbox', checked: val, onchange: e => { fn(e.target.checked); draw(); } }), ' ' + label);
  p2.append(el('h4', { textContent: 'Доска: ' + b.name }),
    num('Размер клетки (px)', b.cell, v => b.cell = v, 10),
    num('Ширина', b.w, v => b.w = v, 100), num('Высота', b.h, v => b.h = v, 100),
    chk('Показывать сетку', S.showGrid, v => S.showGrid = v),
    chk('Привязка к сетке', S.snap, v => S.snap = v),
    chk('Показать зрение игроков (предпросмотр)', S.preview, v => S.preview = v),
    el('label', { textContent: 'Картинка карты ' }, el('input', { type: 'file', accept: 'image/*', onchange: e => {
      const f = e.target.files[0]; if (!f) return;
      const img = new Image(); img.onload = () => { b.imgEl = img; b.w = img.naturalWidth; b.h = img.naturalHeight; renderAll(); }; img.src = URL.createObjectURL(f);
    } })),
    el('label', { textContent: 'Владелец новой пешки ' }, el('select', { onchange: e => S.newOwner = e.target.value },
      el('option', { value: '', textContent: 'Никто (NPC)' }), ...S.players.map(p => el('option', { value: p.id, textContent: p.name, selected: p.id === S.newOwner })))));
}
function renderAll() { renderToolbar(); renderBoardbar(); renderPanels(); draw(); }

// ---------- чат ----------
const showTab = i => {
  ['.messagefeed', '.sendmessagebox'].forEach(s => $(s).hidden = i !== 0);
  $('#panel-1').hidden = i !== 1; $('#panel-2').hidden = i !== 2;
};
document.querySelectorAll('.tabsbtns').forEach((b, i) => b.onclick = () => showTab(i));
function say() {
  const ta = $('.usertext'), txt = ta.value.trim(); if (!txt) return;
  const feed = $('.messagefeed');
  feed.append(el('div', { className: 'messagebox' },
    el('div', { className: 'usericonbox' }, el('img', { className: 'usericon', src: $('.sendmessagebox .usericon').src })),
    el('div', { className: 'username', textContent: $('.sendmessagebox .username').value }),
    el('button', { className: 'reactbtn', textContent: ':' }),
    el('div', { className: 'messagetext', textContent: txt })));
  ta.value = ''; feed.scrollTop = feed.scrollHeight;
}
$('.sendbtn').onclick = say;
$('.usertext').addEventListener('keydown', e => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); say(); } });

resize(); renderAll();