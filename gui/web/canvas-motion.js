// The flow in motion. app.js draws it, right from the first frame; here is only how it gets
// there. A node is where its transform says: what slides is laid on top, with «translate».
import { can, pressed, live, move, draw, across as travel } from '/motion.js'

let drawn = null // the last drawing: { root, nodes, list, spots, across, edges }
let trip = null // the nodes on their way to a new place: { by: id → [dx, dy], all: their animations }
let said = null // when the run last changed the whole drawing, and whether it was happening then
let news = [] // steps that just ended, to be shown once they are drawn so
let making = false // room, for the log or for the drawing
let there = 0 // when who is on the way will have arrived
let end = null // how the run ended: { event, how, run }
const pops = new Set(), lights = new Set(), ghosts = new Map()
let beams = 0

/** What the run says, as it is heard; `here` when it is the run the flow draws. */
export function told(run, e, here) {
  if (here && ['plan', 'finish'].includes(e.kind)) said = { at: Date.now(), live: live(e) }
  if (here && e.kind === 'plan') end = null
  if (!live(e)) return
  if (!here) { if (e.kind === 'finish' && !e.problem && run.action === 'share') news.push({ ...e, kind: 'shared', step: 'door' }); return }
  if (['done', 'failed'].includes(e.kind)) news.push(e)
  if (run.action === 'install' ? e.kind === 'done' && e.step === 'open' : e.kind === 'finish' && !e.problem) {
    const how = { install: 'usable', upgrade: 'usable', start: 'usable', stop: 'off', uninstall: 'off' }[run.action]
    end = how && { event: e, how, run, now: ['install', 'upgrade'].includes(run.action) } // the others are drawn from the state, which is being asked again
  }
}

/** The log is about to take room, or to give it back: who is in the drawing slides. */
export const room = () => { making = pressed() }

/** Called before the drawing changes; what it returns, after: it draws the edges too. `still`: not an opening to be shown. */
export function flow(now, still) {
  const was = drawn, { root, nodes, spots } = drawn = now
  const changed = was && (making || was.spots.size !== spots.size || [...spots.keys()].some((id) => !was.spots.has(id)))
  const may = can() && (making || (said && Date.now() - said.at < 2000 ? said.live : pressed()))
  making = false
  const old = changed && may && at(was.spots) // where things are seen now, also half way
  const lines = old && new Map([...root.children].map((p) => [p.dataset.id, [p.getAttribute('d'), p.getAttribute('class')]]))
  const turned = old && was.across !== now.across // from across to downwards, or back: one drawing goes and the other comes
  if (old) for (const id of old.keys()) if (turned || !spots.has(id)) leave(id, nodes.get(id))
  if (changed || !can()) { trip?.all.forEach((a) => a.cancel()); trip = null; pops.forEach((a) => a.cancel()) }
  return () => {
    now.edges(spots)
    const what = news.filter(live), over = end
    // the light is for a node where it was: elsewhere it would be on nothing
    if (was && [...was.spots].some(([id, o]) => { const p = spots.get(id); return !p || o.x !== p.x || o.y !== p.y || o.w !== p.w })) lights.forEach((a) => a.cancel())
    news = []
    if (!can()) { end = null; return }
    for (const p of pops) if (p.effect.target.style.transform !== p.at) p.cancel() // the window became another
    if (!was) { if (!still) enter() } else if (old) change(old, lines, turned)
    for (const e of what) ended(e, over?.now && over.event === e)
    if (over && (over.now || over.run.seen)) {
      end = null
      const late = Date.now() - Date.parse(over.event.at) > 10e3, wait = Math.max(0, there - Date.now())
      if (!late && over.how === 'usable') wave(wait)
      else if (!late) off(was, wait)
    }
    if (trip) now.edges(at(spots)) // the last thing: a light goes along the edges as they will be
  }
}

// ── places ──
const left = () => (trip ? 1 - (trip.all[0].effect.getComputedTiming().progress ?? 1) : 0)
/** The places as they are seen now: the edges go by them. */
function at(spots) {
  const k = left()
  return k ? new Map([...spots].map(([id, p]) => { const [dx, dy] = trip.by.get(id) ?? [0, 0]; return [id, { ...p, x: p.x + dx * k, y: p.y + dy * k }] })) : spots
}
/** The column of each node, or its row when the flow goes down. */
function ranks() {
  const by = (p) => (drawn.across ? p.x : p.y), all = [...new Set([...drawn.spots.values()].map(by))].sort((a, b) => a - b)
  return { of: (id) => all.indexOf(by(drawn.spots.get(id))), last: Math.max(1, all.length - 1) }
}
const once = (a, done) => { a.onfinish = a.oncancel = done; return a }
const light = (a, done) => { lights.add(a); return once(a, () => { lights.delete(a); done() }) }

function enter(together) {
  const { of, last } = ranks(), step = together ? 0 : Math.min(drawn.across ? 35 : 18, 400 / last)
  for (const [id, el] of drawn.nodes) move(el, { opacity: [0, 1], translate: ['-8px 0', '0 0'] }, 200, { delay: of(id) * step, fill: 'backwards' })
  for (const p of drawn.root.children) trace(p, of(p.dataset.id.split('-')[1]) * step)
}

/** Other steps than before: who stays slides, who is new appears in its place. */
function change(old, lines, turned) {
  there = Date.now() + (turned ? 200 : 260)
  const { root, nodes, spots, across } = drawn, by = new Map(), all = []
  const gone = across || turned ? [...lines].filter(([id]) => turned || ![...root.children].some((p) => p.dataset.id === id)) : []
  for (const [, [d, cls]] of gone) { const p = line(d, cls); once(move(p, { opacity: [1, 0] }, 140), () => p.parentNode.remove()) }
  if (turned) return enter(true) // one drawing for the other: by rows, there would be nothing for a while
  for (const [id, p] of spots) {
    const o = old.get(id), el = nodes.get(id)
    if (!o) { arrive(id, el); continue }
    // the width changes at once, so it is the middle that slides
    const dx = o.x + o.w / 2 - p.x - p.w / 2, dy = o.y - p.y
    if (Math.abs(dx) + Math.abs(dy) < 1) continue
    by.set(id, [dx, dy])
    all.push(move(el, { translate: [`${dx}px ${dy}px`, '0 0'] }, 240))
  }
  // downwards many edges are one trunk: only the ones of who is new are to be seen coming
  for (const p of root.children) if (!lines.has(p.dataset.id) && (across || !old.has(p.dataset.id.split('-')[1]))) trace(p, 60)
  if (!all.length) return
  // nodes and edges by one clock, ours: left to the browser, the nodes would be a frame ahead
  const mine = trip = { by, all }, t0 = document.timeline.currentTime
  for (const a of all) a.pause()
  requestAnimationFrame(function follow() {
    if (trip !== mine) return
    const t = document.timeline.currentTime - t0
    for (const a of all) if (t < 240) a.currentTime = t; else a.finish()
    if (!left()) trip = null
    drawn.edges(at(drawn.spots))
    if (trip) requestAnimationFrame(follow)
  })
}

function arrive(id, el) {
  const ghost = ghosts.get(id), from = ghost ? getComputedStyle(ghost).opacity : 0, more = { delay: ghost ? 0 : 60, fill: 'backwards' }
  ghost?.remove()
  move(el, { opacity: [from, 1] }, 200, more)
  const place = el.style.transform, pop = move(el, { transform: [`${place} scale(.96)`, place] }, 200, more)
  pops.add(once(Object.assign(pop, { at: place }), () => pops.delete(pop)))
}

/** Taken away: a copy of it fades where it was, for the eyes only. */
function leave(id, el) {
  const ghost = el.cloneNode(true), { opacity, translate } = getComputedStyle(el)
  ghost.inert = true
  ghost.tabIndex = -1
  ghost.setAttribute('aria-hidden', true)
  Object.assign(ghost.style, { pointerEvents: 'none', translate })
  drawn.root.after(ghost)
  ghosts.set(id, ghost)
  once(move(ghost, { opacity: [opacity, 0] }, 140), () => { ghost.remove(); if (ghosts.get(id) === ghost) ghosts.delete(id) })
}

// ── light ──
/** An edge draws itself towards where it goes; one made of dots, or at work, has a dash of its own. */
function trace(p, delay) {
  const cls = p.getAttribute('class'), more = { delay, fill: 'backwards' }
  if (cls) return move(p, { opacity: [0, 1], ...(cls.startsWith('done') && { strokeDashoffset: [24.3, 0] }) }, 200, more)
  p.setAttribute('pathLength', 1) // whatever it is: its ends may be on their way
  const a = p.last = move(p, { strokeDasharray: ['1.02 1.02', '1.02 1.02'], strokeDashoffset: [1.02, 0] }, 200, more)
  return once(a, () => { if (p.last === a) p.removeAttribute('pathLength') })
}
/** A line of its own over the edges, for as long as it is needed. */
function line(d, cls) {
  const svg = drawn.root.cloneNode(false), p = document.createElementNS('http://www.w3.org/2000/svg', 'path')
  svg.removeAttribute('id')
  p.setAttribute('d', d)
  p.setAttribute('class', cls)
  svg.append(p)
  drawn.root.after(svg)
  return p
}
function beam(edge, ms, more) {
  const p = line(edge.getAttribute('d'), 'light'), long = p.getTotalLength(), n = Math.min(30, long / 2), dash = `${n} ${long + n}`
  beams++
  // from before its start to past its end, with no offset under zero: Safari has none
  light(move(p, { opacity: [1, 1], strokeDasharray: [dash, dash], strokeDashoffset: [long + 3 * n, 2 * n] }, ms, { easing: travel, ...more }), () => { beams--; p.parentNode.remove() })
}
function glow(id, ms = 500, cls = '', more) {
  const el = drawn.nodes.get(id)
  if (!el) return
  const g = document.createElement('div')
  g.className = `glow ${cls}`
  Object.assign(g.style, { transform: el.style.transform, width: `${el.offsetWidth}px`, height: `${el.offsetHeight}px` })
  drawn.root.parentNode.append(g)
  light(move(g, { opacity: [0, 1, 0], offset: [0, 0.2, 1] }, ms, { easing: 'linear', ...more }), () => g.remove())
}

/** A step ended just now, and is drawn so. */
function ended(e, quiet) {
  const el = drawn.nodes.get(e.step), state = (id) => drawn.list.find((s) => s.id === id)?.state
  if (e.kind === 'shared') return glow(e.step, 700, 'wide')
  if (!el || state(e.step) !== e.kind) return // the drawing is already another
  if (e.kind === 'failed') return move(el, { translate: ['0 0', '-3px 0', '3px 0', '-3px 0', '3px 0', '0 0'] }, 240, { easing: 'linear' })
  draw(el.querySelector('.state'), 220)
  if (quiet) return
  glow(e.step)
  for (const p of [...drawn.root.children]) {
    const [from, to] = p.dataset.id.split('-')
    if (from === e.step && ['waiting', 'running'].includes(state(to)) && beams < 6) beam(p, 420)
  }
}

/** Tabularia can be used: one light through all that is there. */
function wave(wait) {
  const { of, last } = ranks(), step = 540 / last
  for (const s of drawn.list) {
    if (s.state !== 'done') continue
    const n = of(s.id), into = [...drawn.root.children].filter((p) => p.dataset.id.endsWith(`-${s.id}`))
    glow(s.id, 360, '', { delay: wait + n * step })
    // one edge for each node, the one from the nearest
    const p = into.sort((a, b) => of(b.dataset.id.split('-')[0]) - of(a.dataset.id.split('-')[0]))[0]
    if (p && drawn.across) beam(p, step + 60, { delay: wait + (n - 1) * step, easing: 'linear' })
  }
}

/** Stopped, or removed: off from the last to the first. */
function off(was, wait) {
  const on = new Set(was.list.filter((s) => s.state === 'done').map((s) => s.id))
  drawn.list.filter((s) => s.state === 'waiting' && on.has(s.id)).reverse().forEach((s, i) => {
    const el = drawn.nodes.get(s.id), more = { delay: wait + i * 40, fill: 'backwards' }
    move(el, { opacity: [1, 0.45, 1] }, 200, { delay: more.delay, easing: 'linear' }) // no fill: until then it is arriving
    move(el.querySelector('.state'), { opacity: [1, 0], transform: ['none', 'scale(.6)'] }, 200, more)
    move(el.querySelector('.head').firstChild, { opacity: [1, 0.6] }, 200, more)
  })
}

/** From what was pressed (its rectangle) a light goes to the first step, and lights it. */
export function send(from) {
  const first = drawn.list[0]?.id, to = drawn.nodes.get(first)?.getBoundingClientRect(), box = drawn.root.parentNode.getBoundingClientRect()
  const x1 = from.x + from.width / 2, y1 = from.y + from.height / 2, x2 = to?.x + to?.width / 2, y2 = to?.y + to?.height / 2
  const seen = (x, y) => x > 0 && y > 0 && x < innerWidth && y < innerHeight
  if (!can() || !to || !seen(x1, y1) || !seen(x2, y2) || x2 < box.left || x2 > box.right || y2 < box.top || y2 > box.bottom) return
  const cx = (x1 + x2) / 2, cy = Math.min(y1, y2) - Math.hypot(x2 - x1, y2 - y1) * 0.12
  const path = Array.from({ length: 17 }, (_, i) => { const k = i / 16, u = 1 - k; return `${u * u * x1 + 2 * u * k * cx + k * k * x2}px ${u * u * y1 + 2 * u * k * cy + k * k * y2}px` })
  for (const i of [2, 1, 0]) { // with a short tail
    const dot = document.createElement('i')
    dot.className = 'spark'
    document.body.append(dot)
    const a = move(dot, { translate: path, scale: path.map(() => 1 - i * 0.25), opacity: path.map(() => 1 - i * 0.3) }, 360, { delay: i * 8, easing: travel })
    once(a, () => dot.remove())
    if (!i) a.onfinish = () => { dot.remove(); glow(first, 500, 'blue') }
  }
}
