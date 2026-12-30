// The page of the installer. It keeps no truth of its own: what it draws is the state the
// server tells and the events of the run, from the first.
import { icons } from '/icons.js'
import { pressed, live } from '/motion.js'
import { flow, told, send, room } from '/canvas-motion.js'
import { unfold, cut, folds, rise, arrive, turned, checked, crown } from '/panel-motion.js'

const $ = (id) => document.getElementById(id)

/** h('button.primary', { onclick }, 'text', child…): an element. */
function h(tag, props, ...kids) {
  const [name, ...classes] = tag.split('.')
  const el = document.createElement(name)
  if (classes.length) el.className = classes.join(' ')
  for (const [k, v] of Object.entries(props ?? {})) {
    if (v == null || v === false) continue
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v)
    else if (k in el && k !== 'list') el[k] = v
    else el.setAttribute(k, v === true ? '' : v)
  }
  el.append(...kids.flat().filter((k) => k != null && k !== false))
  return el
}
const svg = (html, cls, box = '0 0 24 24') => {
  const t = document.createElement('template')
  t.innerHTML = `<svg xmlns="http://www.w3.org/2000/svg" class="${cls}" viewBox="${box}" fill="none" aria-hidden="true">${html}</svg>`
  return t.content.firstChild
}
const icon = (name) => svg(icons[name], 'i')
let marks = 0
// «order from noise», the reduced mark (brand/BRAND.md)
const mark = () => {
  const n = ++marks
  return svg(`<clipPath id="a${n}"><path d="M24 0V24H0V20.5C8 20.5 11 5 24 4Z"/></clipPath>
    <mask id="g${n}" maskUnits="userSpaceOnUse" x="0" y="0" width="24" height="24"><rect width="24" height="24" fill="#fff"/><path d="M2.5 19.5C9.5 19.5 12 5 21.5 4.5" stroke="#000" stroke-width="5.4"/></mask>
    <g mask="url(#g${n})"><g clip-path="url(#a${n})" class="g" stroke-width="2.2" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="4.5"/><path d="M12 3v18M3 12h18"/></g></g>
    <g class="n"><rect x="4" y="5" width="4.5" height="2.2" rx="1.1"/><rect x="3" y="10" width="3.4" height="2.2" rx="1.1"/></g>
    <path class="f" d="M2.5 19.5C9.5 19.5 12 5 21.5 4.5" stroke-width="2.8" stroke-linecap="round"/>`, 'mark')
}

// ── words ──
let S = null // what the server said last
const gb = (n) => {
  const g = n / 2 ** 30
  return (g < 9.95 && g % 1 ? g.toFixed(1) : g.toFixed(0)).replace('.', S.lang === 'it' ? ',' : '.') + ' GB'
}
function t(key, args = {}) {
  return (S.text[key] ?? key).replace(/\{(\w+)(\|\w+)?\}/g, (all, k, f) => (k in args ? (f === '|gb' ? gb(args[k]) : f === '|size' ? t(`size.${args[k]}`) : args[k]) : all))
}
const say = (m) => (m ? t(m.key, m.args) : '')
const title = (p) => t(`problem.${p.code}.title`, p.args)
const fix = (p) => t(`problem.${p.code}.fix`, p.args)
const whole = (p, how = fix(p)) => title(p).replace(/[^?!.]$/, '$&.') + ` ${how}` // on one line
/** The remedy, with the address it may name made to be followed. */
const remedy = (p) => fix(p).split(/(docs\.docker\.com[\w/-]*\w)/).map((x, i) => (i % 2 ? h('a', { href: `https://${x}`, target: '_blank', rel: 'noopener' }, x) : x))
const took = (ms) => {
  const s = Math.floor(ms / 1000)
  return s < 1 ? '' : s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, '0')}s`
}
const about = (ms) => (ms < 50e3 ? `${Math.max(10, Math.round(ms / 1e4) * 10)} s` : `${Math.round(ms / 6e4)} min`)

// ── the server ──
let lost = false
let closed = false // by who is at this page: nobody is waited for
const wait = (ms) => new Promise((done) => setTimeout(done, ms))
async function call(path, body, tries = 3) {
  try {
    const r = await fetch(path, body === undefined ? {} : { method: 'POST', body: JSON.stringify(body) })
    const text = await r.text()
    return { ok: r.ok, status: r.status, data: text ? JSON.parse(text) : null }
  } catch {
    // making the cluster changes this computer's networks, and the browser may drop a
    // question for it: what only asks is asked again
    if (body === undefined && tries > 1) { await wait(600); return call(path, body, tries - 1) }
    lost = true
    render()
    return { ok: false, status: 0, data: null }
  }
}

// ── the run ──
let run = null // { action, steps: Map, log: [], end, at }
let way = null // the same, of the switch that lets the colleagues in: it goes on inside the panel, and the rest of the page stays as it is
let picked = null
let checks = null
let keys = null
let source = null
let fell = null // why what was missing could not be installed
let opened = false // or Docker's own installation is open, for the person to go on
let byHand = false // they would rather install it themselves

const fresh = (action) => ({ action, steps: new Map(), log: [], end: null, at: Date.now(), last: 0 })

function take(run, e) {
  const s = run.steps.get(e.step)
  switch (e.kind) {
    case 'plan':
      run.at = Date.parse(e.at)
      for (const p of e.steps) run.steps.set(p.id, { ...p, needs: p.needs ?? [], state: 'waiting' })
      break
    case 'start': s.state = 'running'; s.at = Date.parse(e.at); break
    case 'note': s.note = e.msg; run.alone ||= e.msg.key === 'note.samples_alone'; break
    case 'progress':
      if (s.total !== e.total) { s.from = e.current ?? 0; s.since = Date.parse(e.at) }
      s.current = e.current ?? 0; s.total = e.total; s.unit = e.unit; s.seen = Date.parse(e.at)
      break
    case 'log': run.log.push([e.step, e.line]); if (run.log.length > 1500) run.log.splice(0, 500); break
    case 'done': s.state = 'done'; s.note = e.msg; s.ms = e.millis; break
    case 'failed': s.state = 'failed'; s.problem = e.problem; s.ms = e.millis; picked = null; break
    case 'stopped': s.state = 'stopped'; s.ms = e.millis; break
    case 'finish': run.end = e; break
  }
}

function follow(action) {
  const mine = fresh(action)
  picked = null // the drawing may be another
  if (['share', 'unshare'].includes(action)) way = mine
  else run = Object.assign(mine, { wasThere: S.status.phase === 'running', from: action === 'install' && S.copies.from }) // the copy it installs from
  listen(mine)
  render()
}
function listen(mine) {
  const old = () => mine !== run && mine !== way
  source?.close()
  const here = source = new EventSource('/api/events')
  here.onmessage = async (m) => {
    const e = JSON.parse(m.data)
    if (old() || e.seq <= mine.last) return // told again after a reconnection
    mine.last = e.seq
    const { action } = mine
    take(mine, e)
    told(mine, e, mine === run)
    later()
    if (e.kind === 'done' && e.step === 'open' && action === 'install') { // it can be used already
      keys = (await call('/api/keys')).data
      refresh()
    }
    if (e.kind !== 'finish') return
    here.close()
    if (action === 'needs') { // whether Docker is there, Docker itself says
      run = null
      fell = e.problem ?? null
      opened = !fell && !!S.desktop
      return recheck()
    }
    if (mine === way && action === 'share' && !e.problem) { secure = null; choosing = false } // not before: tried again, it is still what was chosen
    if (!e.problem && answers.extras) answers.extras = Object.fromEntries(Object.entries(answers.extras).filter(([id]) => e.without?.some((s) => part(s) === id)))
    keys = action === 'uninstall' && !e.problem ? null : (await call('/api/keys')).data // also after a problem: Tabularia may be there
    await refresh()
    if (action === 'save' && e.problem?.code === 'stopped') { run = null; render() } // there is nothing to go on with
    if (mine === way && document.activeElement === document.body) $('team')?.focus({ preventScroll: true }) // the panel is drawn again
    if (view() === 'setup') look() // the form is back, and it shows the checks
  }
  here.onerror = async () => {
    if (here !== source || old() || mine.end || lost) return
    here.close() // some browsers open it again by themselves, some give up for good
    const r = await call('/api/state')
    if (r.ok && here === source) setTimeout(() => here === source && listen(mine), 500)
  }
}

/** The installer may only have been out of reach for a while. */
let asking = false
setInterval(async () => {
  if (!lost || closed || asking) return
  asking = true
  const back = await fetch('/api/state').then((r) => r.ok, () => false)
  asking = false
  if (!back) return
  lost = false
  await refresh()
  const mine = [way, run].find((r) => r && !r.end) // it may be over by now: the end is told again too
  if (mine) listen(mine)
  else if (S.running) follow(S.action)
}, 3000)

let due = 0
const later = () => { due ||= requestAnimationFrame(() => { due = 0; render() }) }

async function refresh() {
  const r = await call(`/api/state?lang=${localStorage.lang ?? ''}`)
  if (!r.ok) return
  S = r.data
  for (const r of [run, way]) if (r?.end) r.seen = true
  document.documentElement.lang = S.lang
  document.title = t('ui.title')
  render()
  watch()
}
/** What is on its way is looked at until it is there. Docker too: somebody may be installing it, or opening it. */
let next
function watch() {
  clearTimeout(next)
  if (view() === 'docker') next = setTimeout(recheck, 3000)
  if (view() === 'copies') next = setTimeout(refresh, 3000) // one may be put in the folder now
  if (!['ready', 'silent'].includes(view())) return
  const every = ['starting', 'silent'].includes(S.status.phase) ? 3000 : S.status.samples === 'loading' ? 10000 : 0
  if (every) next = setTimeout(refresh, every)
}
async function recheck() {
  await refresh()
  if (!['docker', 'setup'].includes(view()) || S.problem) return
  clearTimeout(next) // the checks can take longer than that: asked again meanwhile, no answer would ever count
  look(true)
}
let looked = 0
async function look(quiet) {
  const mine = ++looked
  if (!quiet) { checks = null; render() }
  answers.extras ??= structuredClone(S.options.extras ?? {})
  const { data } = await call(`/api/checks?samples=${sized ? answers.samples : 'advised'}&port=${answers.port}&extras=${made()}`)
  if (mine !== looked) return // the answer to an earlier question
  checks = data
  if (!sized) answers.samples = advised() || answers.samples
  render()
  watch()
}
async function act(action, more = {}) {
  const r = await call('/api/run', { action, lang: S.lang, ...more })
  if (r.ok) { redo = adding = copying = false; refused = null; const from = more.from ?? (S.status.from || run?.from); follow(action); run && (run.from = action === 'install' && from) }
  else if (r.data?.from) { refused = r.data.from; copying = true; run = null; await refresh() } // that copy will not do: another may
  else if (r.status === 409) { await refresh(); if (S.running) follow(S.action) } // begun from another tab
  else if (action === 'needs') recheck() // it is there by now
  else if (r.status === 422 && !['setup', 'add'].includes(view()) && !r.data?.password && !r.data?.https) { run = null; redo = true; await refresh(); look() }
  return r
}

// ── the canvas ──
const looks = {
  checks: ['list-checks', '#38bdf8'], keys: ['key-round', '#a78bfa'], cluster: ['boxes', '#38bdf8'],
  images: ['package', '#f59e0b'], database: ['database', '#6ee7b7'], queue: ['list-ordered', '#6ee7b7'],
  storage: ['hard-drive', '#6ee7b7'], door: ['globe', '#38bdf8'], app: [null, '#4f8cff'], open: ['circle-check', '#fbbf24'], samples: ['table-properties', '#fbbf24'], backup: ['archive', '#6ee7b7'], copy: ['archive', '#6ee7b7'], refill: ['archive', '#6ee7b7'], clickhouse: ['database', '#f59e0b'],
  servers: ['server', '#f59e0b'], ai: ['sparkles', '#a78bfa'], git: ['git-branch', '#f59e0b'], registry: ['container', '#38bdf8'], scripts: ['file-code', '#a78bfa'], scripting: ['file-code', '#a78bfa'],
  docker: ['container', '#38bdf8'], wsl: ['boxes', '#a78bfa'], share: ['users', '#38bdf8'], stop: ['power', '#38bdf8'], wake: ['power', '#38bdf8'], remove: ['boxes', '#ff6b6b'], files: ['file-x', '#ff6b6b'],
}
const nodes = new Map()
let laid = null // the steps as they are drawn

/** The steps to draw: those of the run, or the plan with the state the installation is in. */
function steps() {
  if (run && !run.end && !run.steps.size && laid) return laid // the plan is about to be told: until then the drawing stays
  if (run && run.action !== 'uninstall' && run.steps.size && !(run.end && !run.end.problem)) return [...run.steps.values()]
  if (run?.action === 'uninstall' && !run.end) return [...run.steps.values()]
  if (['install', 'upgrade'].includes(run?.action) && run.end) return [...run.steps.values()]
  const up = ['running', 'starting'].includes(S.status.phase), asks = ['setup', 'add'].includes(view())
  const wants = (id) => {
    if (id === 'samples') { const size = view() === 'setup' ? answers.samples : S.options.samples; return size && size !== 'none' }
    return (view() !== 'setup' && there(part(id))) || (asks && answers.extras?.[part(id)]?.length > 0)
  }
  const plan = S.plan.filter((p) => !optional.includes(p.id) || wants(p.id))
  const drawn = new Set(plan.map((p) => p.id))
  const s = S.status, half = s.phase === 'partial' && view() === 'partial' && ['checks', 'keys', ...(s.begun ? [] : ['cluster', ...(s.open ? [] : ['images', 'database', 'queue', 'storage'])])] // of one not finished, what is there for sure
  const stands = (id) => (half ? half.includes(id) : up && !(id === 'open' && s.phase === 'starting') && (id === 'samples' ? s.samples === 'ready' : !optional.includes(id) || connected(part(id))))
  return plan.map((p) => ({ ...p, needs: (p.needs ?? []).filter((n) => drawn.has(n)), state: stands(p.id) ? 'done' : 'waiting', quiet: true }))
}

function depth(list) {
  const at = new Map()
  for (const s of list) at.set(s.id, Math.max(-1, ...s.needs.map((n) => at.get(n) ?? 0)) + 1)
  return at
}

function place(list, width, height) {
  const col = depth(list)
  const cols = Math.max(...col.values()) + 1
  const spots = new Map()
  const gap = Math.min(64, Math.max(26, width * 0.028)) * (cols > 6 ? 0.55 : 1)
  const w = Math.min(190, Math.floor((width - 40 - gap * (cols - 1)) / cols))
  if (w >= 108) { // under this the names do not fit
    const left = (width - w * cols - gap * (cols - 1)) / 2
    const H = 66, step = Math.min(98, Math.max(82, height / 6.4))
    const tall = Math.max(...[...col.values()].map((c) => list.filter((s) => col.get(s.id) === c).length))
    const full = Math.max(height, tall * step + 40)
    for (let c = 0; c < cols; c++) {
      const here = list.filter((s) => col.get(s.id) === c)
      here.forEach((s, i) => spots.set(s.id, { x: left + c * (w + gap), y: full / 2 + (i - (here.length - 1) / 2) * step - H / 2, w, h: H, gap, tight: w < 115 }))
    }
    // beside the storage it reads: in the middle, the edges of others would seem to end there
    if (spots.has('clickhouse') && spots.has('storage')) spots.get('clickhouse').y = spots.get('storage').y
    return { spots, height: full, across: true }
  }
  // downwards: a trunk on the left, and the steps that go on together as its branches
  const wide = Math.min(560, width - 32), x = (width - wide) / 2
  const H = 40, step = 50 // one line each: the whole flow is seen without scrolling
  let y = 18
  for (const s of list) {
    const branch = list.some((o) => o !== s && o.needs.length && o.needs.join() === s.needs.join())
    spots.set(s.id, { x: x + (branch ? 34 : 0), y, w: wide - (branch ? 34 : 0), h: H, branch })
    y += step
  }
  return { spots, height: y, across: false }
}

function drawCanvas() {
  const box = $('canvas'), list = steps()
  const narrow = matchMedia('(max-width: 900px)').matches
  const { spots, height, across } = place(list, box.clientWidth, narrow ? 0 : box.clientHeight)
  box.style.minHeight = narrow ? `${height}px` : ''
  laid = list
  const after = flow({ root: $('edges'), nodes, list, spots, across, edges: (at) => drawEdges(list, at, across, box.clientWidth, height) }, S.running)
  for (const [id, el] of nodes) if (!spots.has(id)) { el.remove(); nodes.delete(id) }
  for (const s of list) {
    let el = nodes.get(s.id)
    if (!el) {
      const [name, kind] = looks[s.id]
      el = h('button.node', { type: 'button', onclick: () => pick(s.id), onpointerenter: () => hover(s.id), onpointerleave: () => hover(null), onfocus: () => hover(s.id), onblur: () => hover(null) },
        h('div.head', {}, name ? icon(name) : mark(), h('span'), h('b.state-box')), h('div.body'), h('div.line', {}, h('i')))
      el.style.setProperty('--kind', kind)
      nodes.set(s.id, el)
      box.insertBefore(el, list.slice(list.indexOf(s) + 1).map((x) => nodes.get(x.id)).find(Boolean) ?? null) // the Tab key goes as the flow does
    }
    const p = spots.get(s.id)
    const at = `translate(${Math.round(p.x)}px, ${Math.round(p.y)}px)`
    el.style.setProperty('--at', at)
    el.style.transform = at
    el.style.width = `${p.w}px`
    el.className = `node ${s.state}${across ? '' : ' flat'}${p.tight ? ' tight' : ''}${picked === s.id ? ' picked' : ''}`
    el.querySelector('.head span').textContent = t(`step.${s.id}`)
    const slot = el.querySelector('.state-box')
    if (slot.dataset.is !== s.state) {
      slot.dataset.is = s.state
      const i = { done: 'check', failed: 'triangle-alert' }[s.state] ?? 'check'
      slot.replaceChildren(Object.assign(icon(i)))
      slot.firstChild.classList.add('state')
    }
    el.querySelector('.body').textContent = says(s)
    const line = el.querySelector('.line')
    line.hidden = !(s.state === 'running' && s.total)
    line.firstChild.style.transform = `scaleX(${s.total ? s.current / s.total : 0})`
  }
  after()
}

function says(s) {
  // a node is narrow: it names the thing, and the panel tells the story
  const brief = S.text[`brief.${s.id}`] && t(`brief.${s.id}`, { version: (!run && S.status.version) || S.version })
  if (s.state === 'failed') return t('ui.node_failed')
  if (s.state === 'stopped') return t('ui.node_stopped')
  if (s.state === 'waiting' && run && !run.end) return t('ui.waiting')
  if (brief && s.state !== 'running') return brief
  if (s.state === 'running' && s.unit === 'bytes') return `${mb(s.current)} / ${mb(s.total)} MB`
  if (s.state === 'running' && s.total) return s.unit === 'rows' ? count(s.current) : t('ui.of', { current: s.current, total: s.total })
  return say(s.note) || '\u00a0'
}
const count = (n) => n.toLocaleString(S.lang, { useGrouping: 'always' })
const mb = (n) => Math.round(n / 1e6)

function drawEdges(list, spots, across, width, height) {
  const root = $('edges')
  root.setAttribute('width', width)
  root.setAttribute('height', height)
  const by = new Map(list.map((s) => [s.id, s])), want = new Map()
  for (const s of list) for (const n of s.needs) {
    if (s.id === 'samples' && (n === 'door' || n === 'servers')) continue // the edge from Tabularia is enough
    if (s.id === 'app' && n === 'storage' && by.has('clickhouse')) continue // and here the one through ClickHouse
    if (by.has('refill') && ((s.id === 'app' && ['database', 'storage', 'scripts'].includes(n)) || (s.id === 'clickhouse' && n === 'storage'))) continue // or through what is put back
    const a = spots.get(n), b = spots.get(s.id)
    if (!a || !b) continue
    let d
    if (across) {
      const x1 = a.x + a.w, y1 = a.y + a.h / 2, x2 = b.x, y2 = b.y + b.h / 2
      // an edge that skips a column stays on its own row until it is past the nodes there
      const past = Math.max(x1, x2 - b.gap)
      const m = Math.max(0, x2 - past) / 2
      d = `M${x1} ${y1}H${past}C${past + m} ${y1} ${x2 - m} ${y2} ${x2} ${y2}`
    } else {
      const x = (a.branch ? a.x - 34 : a.x) + 15, y1 = a.y + a.h, y2 = b.y
      if (a.branch) { // back to the trunk: one line is enough for all of them
        if (list.findLast((o) => spots.get(o.id).branch)?.id !== n) continue
        const from = list.find((o) => !spots.get(o.id).branch && list.some((l) => spots.get(l.id).branch && l.needs.includes(o.id)))
        const f = spots.get(from.id)
        if (list.find((o) => o.needs.includes(n))?.id !== s.id) continue
        d = `M${x} ${f.y + f.h}V${y2}`
      } else if (b.branch) d = `M${x} ${y1}V${b.y + b.h / 2 - 12}q0 12 12 12H${b.x}`
      else d = `M${x} ${y1}V${y2}`
    }
    const from = by.get(n)
    const cls = s.state === 'running' ? 'work' : s.state === 'failed' ? 'fail' : from.state === 'done' && s.state === 'done' ? (s.quiet ? 'done quiet' : 'done') : ''
    want.set(`${n}-${s.id}`, [d, cls])
  }
  for (const p of [...root.children]) if (!want.has(p.dataset.id)) p.remove()
  for (const [id, [d, cls]] of want) {
    let p = root.querySelector(`[data-id="${id}"]`)
    if (!p) { p = document.createElementNS('http://www.w3.org/2000/svg', 'path'); p.dataset.id = id; root.append(p) }
    if (p.getAttribute('d') !== d) p.setAttribute('d', d)
    if (p.getAttribute('class') !== cls) p.setAttribute('class', cls)
  }
}

let over = null
const hover = (id) => { over = id; caption() }
const pick = (id) => { picked = picked === id ? null : id; render() }

/** The step the panel talks about: the one that has most to say. */
function active(list) {
  const running = list.filter((s) => s.state === 'running')
  return list.find((s) => s.state === 'failed') ?? running.find((s) => s.unit === 'bytes') ?? running[0] ?? null
}
function caption() {
  const id = over ?? picked ?? (run && !run.end ? active([...run.steps.values()])?.id : null)
  const known = id && S.text[`about.${id}`]
  $('caption').textContent = known ? t(`about.${id}`, { version: S.version }) : view() === 'setup' ? t('ui.tagline', { version: S.version }) : ''
}

// ── the log ──
let logOpen = false
let sheet = null // its lines: beside them there may be a picture of them, closing
function drawLog() {
  const box = $('log')
  box.hidden = !run
  if (!run) return
  if (!box.firstChild) {
    sheet = h('pre', { tabIndex: 0 })
    box.append(h('button', { type: 'button', onclick: () => rise(box, sheet, () => { logOpen = !logOpen; room(); render() }) }, icon('terminal'), h('b'), h('code'), icon('chevron-up')), sheet)
  }
  const button = box.firstChild, pre = sheet
  box.className = `log${logOpen ? ' open' : ''}`
  button.setAttribute('aria-expanded', logOpen)
  button.querySelector('b').textContent = t('ui.log')
  button.querySelector('code').textContent = logOpen ? '' : (run.log.at(-1)?.[1] ?? '')
  pre.hidden = !logOpen
  if (!logOpen) return
  const end = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 24
  if (pre.dataset.of !== String(run.at) || pre.childElementCount > run.log.length) { pre.replaceChildren(); pre.dataset.of = run.at }
  for (const [step, line] of run.log.slice(pre.childElementCount)) pre.append(h('div', {}, h('em', {}, t(`step.${step}`)), `  ${line}`))
  if (!run.log.length) pre.textContent = t('ui.log_empty')
  if (end) pre.scrollTop = pre.scrollHeight
}

// ── the panel ──
let shown = '' // the view on the screen: it is built again only when it changes
let inner = false // and it is one that is gone into, and come back from
let tick = null

/** Tabularia answers, and what is left goes on without us: until the page says that it is over. */
const onlySamples = () => !!run?.alone && !run.seen && !run.end?.problem && run.steps.get('open')?.state === 'done' && ['running', 'done'].includes(run.steps.get('samples')?.state)

let redo = false // the answers are being changed
let copying = false // the copy to start from is being chosen
let refused = null // why the one chosen will not do
const startable = () => ['absent', 'gone'].includes(S.status.phase) || S.status.begun || !!S.status.from
/** Without Docker there is nothing to ask: first it. */
const undocked = () => checks?.find((c) => c.id === 'docker' && c.level === 'fail')?.problem

function view() {
  if (lost) return 'lost'
  if (run && !run.seen) return 'working' // until what it left is known: the state from before would tell of a half installation
  if (adding && !S.problem && (S.status.phase === 'running' || (S.status.phase === 'partial' && S.status.open))) return 'add'
  if (run?.end?.problem && run.end.problem.code !== 'cluster_gone') return 'failed'
  if (S.problem) return 'docker'
  if (copying && startable()) return undocked() ? 'docker' : 'copies'
  switch (S.status.phase) {
    case 'partial': case 'gone': if (!redo || !S.status.begun) return 'partial' // or the form again
    case 'absent': return undocked() ? 'docker' : run?.action === 'uninstall' ? 'removed' : 'setup'
    case 'stopped': return 'asleep'
    case 'silent': return 'silent'
  }
  return 'ready'
}

function drawPanel() {
  if (run?.end) run.well ??= ['install', 'upgrade'].includes(run.action) && !run.end.problem && live(run.end) // what is drawn at the end is for who saw it come
  const v = view(), id = `${v}/${S.lang}/${run?.at ?? ''}/${(S.problem ?? undocked())?.code}/${fell?.code}/${opened}/${byHand}/${S.needs?.map((n) => n.id)}/${v === 'setup' || v === 'add' ? '' : S.status.phase + (S.status.version ?? '') + (S.status.samples ?? '')}/${(v !== 'working' || onlySamples()) && keys?.password}/${onlySamples()}/${JSON.stringify(S.status.shared)}/${way?.action}${way?.seen}`
  const box = $('panel')
  if (id !== shown) {
    const before = shown.split('/')[0], same = before === v, at = document.activeElement
    const deep = ['add', 'copies'].includes(v) || (v === 'docker' && (opened || byHand)), way = !before || ['working', 'lost'].includes(v) ? 0 : deep - inner
    const still = way && before !== 'working' ? !pressed() : same // gone there with the keyboard, one is there
    inner = deep
    const here = at?.tagName === 'H1' || (!same && (!at || at === document.body || box.contains(at)))
    shown = id
    tick = null
    box.replaceChildren(...views[v]().filter(Boolean))
    if (!same) box.scrollTop = 0
    if (!still) arrive([...box.children], way)
    if (v === 'ready' && run?.well) { run.well = false; if (S.status.phase === 'running') crown(box) }
    if (here) (box.querySelector('[autofocus]') ?? box.querySelector('h1')).focus({ preventScroll: true }) // who uses the keyboard goes on from here
  }
  tick?.()
}

const heading = (name, text, cls = '') => h('h1', { tabIndex: -1 }, h(`span${cls && '.' + cls}`, {}, icon(name)), text)
const command = (c) => h('details', {}, h('summary', {}, t('ui.command')), h('div.cmd', {}, h('code', {}, c), copy(() => c)))
const details = (p) => p.detail && p.detail !== 'stopped' && h('details', {}, h('summary', {}, t('ui.details')), h('pre', { tabIndex: 0 }, p.detail),
  h('div.row', {}, copy(() => `Tabularia ${S.version}, ${p.code}\n${p.detail}`, t('ui.copy_details')), away(S.help, t('ui.help_report'))), h('p.small', {}, t('ui.help_paste')))
const away = (url, text) => h('a', { href: url, target: '_blank', rel: 'noopener' }, text)
function copy(what, text) {
  const word = text ?? t('ui.copy')
  const b = h(text ? 'button.plain' : 'button.quiet.icon', { type: 'button', title: text ? null : word, onclick: async () => {
    await navigator.clipboard.writeText(what())
    draw('check', t('ui.copied'))
    setTimeout(draw, 1400, 'copy', word)
  } })
  const draw = (name, word) => { b.replaceChildren(icon(name), text ? word : ''); b.setAttribute('aria-label', word); turned(b, name === 'check') }
  draw('copy', word)
  return b
}
const flags = () => (S.options.name === 'tabularia' ? '' : ` --name ${S.options.name}`)
const button = (cls, name, text, onclick) => h(`button.${cls}`, { type: 'button', onclick }, name && icon(name), text)

/** One line when all is well: what is written is what there is to know. */
function checksList() {
  const line = (cls, name, ...what) => h('li', {}, h(`span.${cls}`, {}, icon(name)), h('div', {}, ...what))
  if (!checks) return h('ul.checks', { 'aria-label': t('ui.checking') }, h('li', {}, h('span'), h('div.bone')))
  const rest = checks.filter((c) => c.problem && !['samples', 'engine'].includes(c.id)) // which are said where they are chosen
  return h('ul.checks', {}, rest.length ? rest.map((c) => line(c.level === 'fail' ? 'bad' : 'warn', c.level === 'fail' ? 'circle-x' : 'triangle-alert', h('b', {}, title(c.problem)), h('p', {}, remedy(c.problem)))) : line('ok', 'check', t('ui.fine')))
}

// the answers, kept while the page changes around them
const answers = { email: '', password: '', port: '', samples: '', extras: null }
let sized = false // the size of the sample data was chosen, here or before: until then it is the one advised
let more = false // the advanced options are open
const advised = () => checks?.find((c) => c.id === 'samples')?.size

/** One question with its few answers in a row: the choice slides along it. */
function track(name, all, chosen, pick, about) {
  const to = (id) => row.style.setProperty('--at', all.findIndex(([x]) => x === id))
  const row = h('div.choice', {}, h('i'), all.map(([id, text, lang]) => h('label', {},
    h('input', { type: 'radio', name, id: `${name}-${id}`, value: id, checked: id === chosen, 'aria-describedby': about, onchange: () => { to(id); pick(id) } }), h('span', { lang }, text))))
  row.style.setProperty('--of', all.length)
  to(chosen)
  return row
}

function tongues() {
  const row = track('lang', S.languages.map((l) => [l.id, l.name, l.id]), S.lang, speak)
  row.setAttribute('role', 'radiogroup')
  row.setAttribute('aria-label', t('ui.language'))
  return row
}
async function speak(lang) {
  localStorage.lang = lang
  await refresh()
  $(`lang-${lang}`)?.focus() // the panel is drawn again
}

/** The sample data: yes or no, and among the advanced options how much of it. */
function samples(changed) {
  let size = answers.samples === 'none' ? advised() || S.sizes[0].id : answers.samples
  const hint = h('div.hint', { id: 'samples-hint', 'aria-live': 'polite' }), about = h('div.hint', { id: 'size-hint', 'aria-live': 'polite' }), advice = h('div.advice', { role: 'status', hidden: true })
  const set = (id) => { sized = true; answers.samples = id; tell(); changed(); render() }
  const much = h('fieldset.field', {}, h('legend', {}, t('ui.samples_much')), track('size', S.sizes.map((s) => [s.id, t(`size.${s.id}`)]), size, (id) => { size = id; set(id) }, about.id), about, advice)
  const tell = () => unfold([hint, much, about, advice], () => {
    if (!sized && size !== answers.samples) { // the checks have said which
      size = answers.samples
      much.querySelector(`#size-${size}`).checked = true
      much.querySelector('.choice').style.setProperty('--at', S.sizes.findIndex((x) => x.id === size))
    }
    const best = advised()
    const s = S.sizes.find((x) => x.id === size), none = answers.samples === 'none'
    hint.textContent = none ? t('size.none_about') : t(size === best ? 'ui.samples_about_advised' : 'ui.samples_about', { size, time: t(`size.${size}_time`) })
    much.hidden = none
    // said here too: the checks may be out of sight
    const wrong = checks?.find((c) => c.level === 'fail' && c.problem.code === 'little_disk_samples')?.problem
    const heavy = checks?.find((c) => c.id === 'samples')?.problem // it can be done, and it is better known before
    advice.hidden = !heavy || none
    advice.replaceChildren(...(heavy ? [icon('triangle-alert'), h('div', {}, h('b', {}, title(heavy)), h('p', {}, remedy(heavy)))] : []))
    about.className = `hint${wrong ? ' bad' : ''}`
    about.textContent = wrong ? whole(wrong) : t('ui.samples_size', { orders: count(s.orders), activities: count(s.activities), time: t(`size.${s.id}_time`), disk: s.disk }) + (best ? ` · ${t(best === size ? 'ui.samples_best' : 'ui.samples_better', { size: best })}` : '')
  })
  tell()
  const want = track('samples', [['yes', t('ui.samples_yes')], ['none', t('ui.samples_no')]], answers.samples === 'none' ? 'none' : 'yes', (id) => set(id === 'none' ? id : size), hint.id)
  return { want: h('fieldset.field', {}, h('legend', {}, t('ui.samples')), want, hint), much, tell }
}

// ── the optional components ──
// What there is to ask comes from the server (install.Components), so that the page and the
// terminal ask the same things. The answers, secrets among them, stay in this page's memory.
const optional = ['samples', 'clickhouse', 'servers', 'scripts', 'scripting', 'ai', 'git', 'registry']
const part = (step) => (step === 'scripting' ? 'scripts' : step) // its last step has a name of its own
const asked = (q, a) => !q.only || a.where === q.only || a.kind === q.only
const empty = (c) => Object.fromEntries(c.fields.filter((q) => q.default).map((q) => [q.id, q.default]))
const pending = (id) => !!S.status.pending?.includes(id) // asked for, and refused before Tabularia had it
const there = (id) => (S.options.extras?.[id] ?? []).some((a) => a.done !== 'no') // or still to be connected
const connected = (id) => (S.options.extras?.[id] ?? []).some((a) => a.done === 'yes' || (['storage', 'clickhouse'].includes(id) && !pending(id)))

function parts(adding, changed) {
  const mine = answers.extras, box = h('div.parts'), marks = new Map()
  // the ClickHouse that is there stays where it is. Of one made here the memory can still change
  const settled = (c) => adding && !S.status.open && c.id === 'clickhouse' && there('clickhouse') && !pending('clickhouse')
  const kept = S.options.extras?.clickhouse?.[0]
  const offered = S.components.filter((c) => !adding || S.status.open || !(c.first || (settled(c) && kept.where !== 'cluster')))
    .map((c) => (settled(c) ? { ...c, fields: c.fields.filter((q) => q.id === 'memory'), has: { where: kept.where, ...(kept.memory && { memory: kept.memory }) } } : c))
  const rows = new Map(offered.map((c) => [c.id, h('div.part')]))

  /** One question, as its kind wants it. */
  function question(c, i, q, redraw) {
    const a = mine[c.id][i], id = `x-${c.id}-${i}-${q.id}`, key = c.many ? `${c.id}.${i}.${q.id}` : `${c.id}.${q.id}`
    const own = (k) => S.text[`extra.${c.id}.${k}`] ?? S.text[`extra.${k}`] ?? '' // some components say it their way
    const name = own(q.id), about = () => {
      const hint = own(`${q.id}.${q.kind === 'choice' ? a[q.id] : a.where}.about`) || own(`${q.id}.about`)
      const found = q.id === 'memory' && a.where === 'cluster' && !c.many && checks?.find((x) => x.id === 'clickhouse' && !x.problem)?.found // what an empty answer comes to
      return found ? `${hint} ${t(found.key, found.args)}.` : hint
    }
    const note = h('div.hint', { id: `${id}-hint`, 'aria-live': 'polite' }, about())
    const say = (p) => {
      note.className = `hint${p ? ' bad' : ''}`
      note.textContent = p ? whole(p, p.code === 'extra_missing' ? t('problem.extra_missing.fix', { name }) : fix(p)) : about()
      note.hidden = !note.textContent
      box.querySelector(`#${id}`)?.setAttribute('aria-invalid', !!p)
    }
    marks.set(key, { say, focus: () => { const el = box.querySelector(`#${id}`) ?? box.querySelector(`[name="${id}"]`); const d = el?.closest('details'); if (d) { cut(d); d.open = true } el?.focus() } })
    note.hidden = !note.textContent
    if (q.kind === 'yes') {
      return h('div.field', {}, h('label.tick', {}, h('input', { type: 'checkbox', id, checked: a[q.id] === 'true', onchange: (e) => { a[q.id] = String(e.target.checked) } }), name), note)
    }
    if (q.kind === 'choice') {
      const here = q.id === 'where' && ['clickhouse', 'servers'].includes(c.id) && { code: 'clickhouse_here' } // it can be done, and it is better known before
      const advice = here && h('div.advice', { role: 'status', hidden: a.where !== 'cluster' }, icon('triangle-alert'), h('div', {}, h('b', {}, title(here)), h('p', {}, remedy(here))))
      const row = track(id, q.choices.map((v) => [v, own(`${q.id}.${v}`)]), a[q.id], (v) => { a[q.id] = v; unfold([note, advice], () => { if (advice) advice.hidden = v !== 'cluster'; say(null) }); redraw(); changed(); render() }, note.id)
      return h('fieldset.field', {}, h('legend', {}, name), row, note, advice)
    }
    const secret = q.kind === 'secret'
    const input = h('input', { id, type: secret ? 'password' : 'text', value: a[q.id] ?? '', placeholder: q.example ?? '', autocomplete: secret ? 'new-password' : 'off', spellcheck: false, inputMode: q.kind === 'number' ? 'numeric' : null,
      'aria-describedby': `${id}-hint`, oninput: () => { a[q.id] = input.value; say(null) }, onchange: q.id === 'memory' ? changed : null })
    return h('div.field', {}, h('label', { htmlFor: id }, name, q.optional && h('span', {}, ` · ${t('ui.extras_optional')}`)), input, note)
  }

  /** The questions of one server, provider, repository… Those that depend on a choice come and go with it. */
  function questions(c, i) {
    const a = mine[c.id][i], rest = h('div.asks')
    const free = (q) => !q.only, lead = c.fields.filter((q) => free(q) && !q.extra)
    const draw = () => {
      const more = c.fields.filter((q) => !free(q) && !q.extra && asked(q, a)), few = c.fields.filter((q) => q.extra && asked(q, a))
      unfold(rest, () => rest.replaceChildren(...more.map((q) => question(c, i, q, draw)), ...(few.length ? [h('details', {}, h('summary', {}, t('ui.extras_detail')), ...few.map((q) => question(c, i, q, draw)))] : [])))
    }
    draw()
    // a question that hangs on a choice stands under it, before the others
    const at = lead.findIndex((q) => q.kind === 'choice' && c.fields.some((x) => x.only && q.choices.includes(x.only))) + 1
    const first = lead.map((q) => question(c, i, q, draw))
    return h('div.asks', {}, ...(at ? [...first.slice(0, at), rest, ...first.slice(at)] : [...first, rest]))
  }

  function drawPart(c) {
    const row = rows.get(c.id), on = !!mine[c.id]?.length
    for (const k of [...marks.keys()]) if (k === c.id || k.startsWith(`${c.id}.`)) marks.delete(k)
    row.hidden = c.id === 'servers' && !on && !mine.clickhouse?.length && !there('clickhouse') // next to the first
    const wrong = h('div.hint.bad', { hidden: true })
    marks.set(c.id, { say: (p) => { wrong.hidden = !p; wrong.textContent = p ? whole(p) : '' }, focus: () => tick.focus() })
    const tick = h('input', { type: 'checkbox', id: `part-${c.id}`, checked: on, 'aria-describedby': `part-${c.id}-about`, onchange: () => {
      if (tick.checked) mine[c.id] = [c.has ? { ...c.has } : empty(c)]
      else { delete mine[c.id]; if (c.id === 'clickhouse' && !there('clickhouse')) delete mine.servers }
      unfold([row, c.id === 'clickhouse' && rows.get('servers')], () => {
        drawPart(c)
        if (c.id === 'clickhouse' && rows.has('servers')) drawPart(offered.find((x) => x.id === 'servers'))
      })
      box.querySelector(`#part-${c.id}`).focus()
      changed(); render()
    } })
    const one = (i) => () => [...row.children].filter((k) => k.className === 'one' && !('ghost' in k.dataset))[i] // now: they are made again each time
    const list = on ? mine[c.id].map((_, i) => {
      const less = c.many && mine[c.id].length > 1 && h('button.quiet', { type: 'button', onclick: () => { unfold(it, () => { mine[c.id].splice(i, 1); drawPart(c) }); changed(); render() } }, icon('trash-2'), t('ui.server_less'))
      const it = h('div.one', {}, questions(c, i), less)
      return it
    }) : []
    const left = c.many - (S.options.extras?.[c.id]?.length ?? 0) - (mine[c.id]?.length ?? 0)
    const plus = on && c.many && left > 0 && h('button.quiet', { type: 'button', onclick: () => { const n = mine[c.id].length; unfold(one(n), () => { mine[c.id].push(empty(c)); drawPart(c); box.querySelector(`#x-${c.id}-${n}-name`)?.focus({ preventScroll: pressed() }) }); changed(); render() } }, icon('plus'), t('ui.server_more'))
    row.className = `part${on ? ' on' : ''}`
    row.replaceChildren(h('label.want', {}, tick, icon(looks[c.id][0]), h('b', {}, t(`extra.${c.id}`), adding && connected(c.id) && h('em', {}, t('ui.extras_there'))), h('small', { id: `part-${c.id}-about` }, t(`extra.${c.id}.${c.has ? 'there' : 'about'}`))), wrong, ...list, plus || '')
  }
  for (const c of offered) { drawPart(c); box.append(rows.get(c.id)) }
  return {
    el: box,
    /** What the checks say of the memory asked for a server made here. */
    tell() {
      const p = checks?.find((c) => c.level === 'fail' && c.id === 'clickhouse')?.problem
      marks.get('clickhouse.memory')?.say(p ?? null)
    },
    /** Shows what the server found wrong; says whether any of it was here. */
    wrong(bad) {
      for (const [k, m] of marks) m.say(bad[k])
      if (bad.extras) (marks.get('clickhouse') ?? [...marks.values()][0])?.say(bad.extras)
      const first = [...marks].find(([k]) => bad[k])
      first?.[1].focus()
      return !!first
    },
  }
}
/** What the checks need to know: only what is to be made here takes room. */
const made = () => encodeURIComponent(JSON.stringify(Object.fromEntries(['clickhouse', 'servers', 'scripts'].filter((id) => answers.extras[id]).map((id) => [id, answers.extras[id].map(({ name, where, memory }) => ({ name, where, ...(/^\d+$/.test(memory ?? '') && { memory }) }))]))))

let adding = false // components, to an installation that is there
const add = () => { adding = true; answers.password = ''; run &&= { ...run, seen: true }; render() }
/** What could not be connected, and why. */
function without() {
  const ids = (run?.end?.without ?? []).filter((id) => id !== 'share' || !way), out = ids.includes('share') // once it was tried again, the switch says it
  const all = ids.map((id) => run.steps.get(id)?.problem).filter(Boolean)
  const list = all.filter((p, i) => all.findIndex((q) => title(q) === title(p)) === i) // one password stops them all
  if (!list.length) return null
  return h('div.offer.wrong', {}, h('b', {}, icon('triangle-alert'), t('ui.extras_without')),
    list.map((p) => h('div', {}, h('p', {}, h('strong', {}, `${title(p)}.`), ' ', remedy(p)), details(p))),
    h('div.row', {}, out && button('plain', null, t('ui.share_again'), () => act('share')), ids.some((id) => id !== 'share') && button('plain', null, t('ui.extras_fix'), add)))
}

const link = (url) => h('a.url', { href: url, target: '_blank', rel: 'noopener' }, url)
/** The address and how to sign in. */
function access(look = 'primary') {
  const s = S.status
  const rows = [h('dt', {}, t('ui.sign_in')), h('dd', {}, s.email), h('div.tools', {}, copy(() => s.email))]
  if (keys?.password) { // chosen, or made here
    const code = h('code', {}, '•'.repeat(16))
    let open = false
    const eye = h('button.quiet.icon', { type: 'button', 'aria-label': t('ui.show'), onclick: () => { open = !open; code.textContent = open ? keys.password : '•'.repeat(16); eye.replaceChildren(icon(open ? 'eye-off' : 'eye')); eye.setAttribute('aria-label', t(open ? 'ui.hide' : 'ui.show')) } }, icon('eye'))
    rows.push(h('dt', {}, t('ui.password')), h('dd', {}, code), h('div.tools', {}, eye, copy(() => keys.password)))
  }
  return [
    link(s.url),
    h('dl.pass', {}, rows),
    keys?.password && (run?.action !== 'install' || run.from) && h('p.small', {}, t('ui.password_now')),
    h(`button.${look}.wide`, { type: 'button', disabled: s.phase === 'starting', onclick: () => window.open(s.url, '_blank', 'noopener') }, t('ui.open'), icon('external-link')),
  ]
}

/** Where Tabularia is on this computer, whatever network it is in. */
const local = () => `http://localhost:${S.options.port}`

/** What to do first, how to find it tomorrow, and that nothing here has to stay open. */
function whatNext() {
  const first = (run ? run.from && !run.wasThere : S.copies.from) ? 'ui.first_copy' : { ready: 'ui.first_tour', loading: 'ui.first_soon' }[S.status.samples] ?? 'ui.first_empty'
  const newly = run ? run.action === 'install' && !run.wasThere : S.action === 'install' // the days after they know
  return h('dl.next', {}, [(newly || S.status.samples === 'loading') && ['ui.first', first], ['ui.tomorrow', S.desktop ? 'ui.tomorrow_desktop' : 'ui.tomorrow_engine'], ['ui.this_page', 'ui.this_page_closes']]
    .filter(Boolean).map(([what, how]) => [h('dt', {}, t(what)), h('dd', {}, t(how, { url: local() }))]).flat())
}

let secure = null // how the colleagues' connection is to be, while it is chosen; null: as it is
let choosing = false // and it is open

const questions = {
  certificate: ['ui.https_certificate', 'ui.https_certificate_about'], key: ['ui.https_key', 'ui.https_key_about'], address: ['ui.https_address', 'ui.https_address_about'],
}

/** Their connection: encrypted or not, and with whose certificate. */
function connection(on) {
  const { kind, name = '' } = S.options.https, had = kind === 'company'
  const d = secure ?? { on: kind !== 'off', company: had, certificate: '', key: '', address: name }
  const set = (more) => { secure = Object.assign(d, more); draw() }
  const marks = {}
  function field(id, props, kept) {
    const [name, hints] = questions[id], about = kept ? 'ui.https_kept' : hints
    const input = h('input', { id: `https-${id}`, 'aria-describedby': `https-${id}-hint`, ...props }), hint = h('div.hint', { id: `https-${id}-hint`, 'aria-live': 'polite' })
    marks[id] = (p) => { hint.className = `hint${p ? ' bad' : ''}`; hint.textContent = p ? whole(p) : t(about); input.setAttribute('aria-invalid', !!p); if (p) input.focus() }
    marks[id](null)
    return h('div.field', {}, h('label', { htmlFor: `https-${id}` }, t(name)), input, hint)
  }
  const file = (id) => field(id, { type: 'file', onclick: (e) => { e.target.value = ''; secure = Object.assign(d, { [id]: '' }) }, onchange: async (e) => {
    const f = e.target.files[0]
    secure = Object.assign(d, { [id]: !f ? '' : f.size > 1e5 ? '-' : await f.text() }) // nothing so long is one
    marks[id]?.(null)
  } }, had || !!d[id])
  const hint = h('div.hint', { id: 'https-hint', 'aria-live': 'polite' }), more = h('div.asks', {}), theirs = h('div.asks', {})
  const own = h('div.field', {}, h('label.tick', {}, h('input', { type: 'checkbox', id: 'https-company', checked: d.company, onchange: (e) => set({ company: e.target.checked }) }), t('ui.https_company')))
  theirs.append(file('certificate'), file('key'), field('address', { type: 'text', value: d.address, autocomplete: 'off', spellcheck: false, oninput: (e) => { secure = Object.assign(d, { address: e.target.value }); marks.address(null) } }))
  more.append(own, theirs)
  const moves = h('p.small', {})
  const draw = () => unfold([hint, more, theirs, moves], () => { moves.textContent = t(!d.on && kind !== 'off' ? 'ui.https_back' : 'ui.https_moves'); more.hidden = !d.on; theirs.hidden = !d.company; hint.textContent = t(!d.on ? 'ui.https_off_about' : d.company ? 'ui.https_company_about' : 'ui.https_on_about') })
  draw()
  async function apply() {
    const how = d.on && d.company ? { kind: 'company', certificate: d.certificate, key: d.key, address: d.address } : { kind: d.on ? 'on' : 'off' }
    const r = await act('share', { https: how }), p = r.data?.https
    if (!p) return
    cut(box)
    box.open = choosing = true
    marks[{ https_key: 'key', https_no_key: 'key', https_locked: 'key', https_address: 'address', https_which: 'address' }[p.code] ?? 'certificate'](p)
  }
  // the click, not the toggle: that one also comes, late, from a box drawn open and since then to be closed
  const box = h('details', { open: choosing }, h('summary', { onclick: () => { choosing = !box.open } }, t('ui.https')), h('div.asks', {},
    h('fieldset.field', { 'aria-label': t('ui.https') }, track('https', [['off', t('ui.https_off')], ['on', t('ui.https_on')]], d.on ? 'on' : 'off', (id) => set({ on: id === 'on' }), hint.id), hint), more,
    h('button.plain', { type: 'button', onclick: apply }, t(on ? 'ui.https_apply' : 'ui.https_apply_open')), on && moves))
  return { box, apply }
}

/** The colleagues: a switch, and when it is on what they are told, what to do and what to know. */
function team() {
  const s = S.status, on = !!s.shared, busy = way && !way.seen, wrong = way?.end?.problem
  const args = { url: s.shared?.url, port: s.shared?.port, ip: s.shared?.ip, name: s.shared?.name, until: s.shared?.until && new Date(s.shared.until).toLocaleDateString(S.lang, { dateStyle: 'long' }) }
  const how = connection(on)
  const flip = h('input', { type: 'checkbox', role: 'switch', id: 'team', checked: busy ? way.action === 'share' : on, disabled: busy || s.phase === 'starting', 'aria-describedby': 'team-about',
    onchange: async () => { flip.disabled = true; await (on ? act('unshare') : secure ? how.apply() : act('share')); if (!way || way.seen) { flip.disabled = false; flip.checked = on } } }) // what was chosen for the connection was refused
  const tell = h('p.small', { id: 'team-about' }, on ? t(s.shared.url ? 'ui.share_on' : 'ui.share_lost', args) : t('ui.unshared'))
  if (busy) tick = () => { const now = [...way.steps.values()].find((x) => x.state === 'running'); if (now) tell.textContent = says(now) }
  return h('section.team', {}, h('label', { htmlFor: 'team' }, icon('users'), h('b', {}, t('ui.share')), flip), tell,
    !busy && wrong && h('div', {}, h('p.bad', {}, title(wrong)), h('p', {}, remedy(wrong)), details(wrong)),
    on && !busy && [
      ...(s.shared.wrong ?? []).map((k) => h('p.bad', {}, t(k, args))),
      // before the message, which says they can sign in
      h('details', { open: way?.action === 'share' }, h('summary', {}, t('ui.share_steps')), h('ol', {}, ['users', 'group', 'folder'].map((k) => h('li', {}, t(`ui.share_${k}`))))),
      s.shared.url && copy(() => t('ui.share_message', args) + (s.shared.https === 'on' ? `\n${t('ui.share_message_own')}` : ''), t('ui.share_copy')),
      h('ul', {}, s.shared.tell.map((k) => h('li', {}, t(k, args)))),
      connected('scripts') && h('p.small', {}, t('ui.share_notebooks', { url: local() })),
    ],
    !busy && how.box)
}

/** The password of today, for what signs in to Tabularia: it may have been changed there. */
function today(about) {
  const input = h('input', { id: 'now', type: 'password', value: answers.password, autocomplete: 'current-password', 'aria-describedby': 'now-hint', oninput: () => { answers.password = input.value; wrong(null) } })
  const hint = h('div.hint', { id: 'now-hint', 'aria-live': 'polite' })
  const wrong = (p) => { hint.className = `hint${p ? ' bad' : ''}`; hint.textContent = p ? title(p) : about(); input.setAttribute('aria-invalid', !!p) }
  wrong(null)
  return { input, wrong, el: h('div.field', {}, h('label', { htmlFor: 'now' }, t('ui.password')), input, hint) }
}

const views = {
  setup() {
    answers.email ||= S.options.email; answers.port ||= S.options.port; sized ||= !!S.options.samples; answers.samples ||= S.options.samples || S.sizes[0].id; answers.extras ??= structuredClone(S.options.extras ?? {})
    const list = h('div'), found = h('p.small')
    const field = (id, type, hint, more = {}) => {
      const input = h('input', { id, name: id, type, value: answers[id], autocomplete: 'off', spellcheck: false, 'aria-describedby': `${id}-hint`, ...more })
      const note = h('div.hint', { id: `${id}-hint` }, hint())
      const wrong = (p) => { input.setAttribute('aria-invalid', !!p); note.className = `hint${p ? ' bad' : ''}`; note.textContent = p ? whole(p) : hint() }
      input.addEventListener('input', () => { answers[id] = input.value; wrong(null); terminal() })
      return { input, wrong, el: h('div.field', {}, h('label', { htmlFor: id }, t(`ui.${id}`)), input, note) }
    }
    const f = {
      email: field('email', 'email', () => t('ui.email_hint'), { placeholder: 'ada@example.com', autocomplete: 'email', autofocus: true }),
      password: field('password', 'password', () => t('ui.password_hint', { min: S.options.minPassword }), { placeholder: t('ui.password_made'), autocomplete: 'new-password' }),
      port: field('port', 'text', () => t('ui.port_hint', { url: `http://localhost:${answers.port || S.options.port}` }), { inputMode: 'numeric', maxLength: 5 }),
    }
    const eye = h('button.quiet.icon', { type: 'button', 'aria-label': t('ui.show'), onclick: () => {
      const hidden = f.password.input.type === 'password'
      f.password.input.type = hidden ? 'text' : 'password'
      eye.replaceChildren(icon(hidden ? 'eye-off' : 'eye')); eye.setAttribute('aria-label', t(hidden ? 'ui.hide' : 'ui.show'))
    } }, icon('eye'))
    const wrap = h('div.with'); f.password.input.replaceWith(wrap); wrap.append(f.password.input, eye)
    const go = h('button.primary.wide', { type: 'submit' }, t('ui.install'))
    const cmd = h('code')
    const terminal = () => { const wanted = Object.keys(answers.extras); cmd.textContent = `${S.program} install --email ${answers.email || 'ada@example.com'} --port ${answers.port || S.options.port} --samples ${answers.samples}${!wanted.length ? '' : wanted.join() === 'clickhouse' && answers.extras.clickhouse[0].where === 'cluster' ? ` --clickhouse cluster${answers.extras.clickhouse[0].memory ? ` --clickhouse-memory ${answers.extras.clickhouse[0].memory}` : ''}` : ' --components FILE'}${flags()}` }
    terminal()
    const again = () => { terminal(); look(true) }
    f.port.input.addEventListener('change', again)
    const data = samples(again), optionals = parts(false, again)
    const extra = h('details.more', { open: more || Object.keys(answers.extras).length > 0, ontoggle: () => { more = extra.open } }, h('summary', {}, t('ui.advanced')),
      f.port.el, data.much,
      h('section', {}, h('h2', {}, t('ui.extras')), h('p.small', {}, t('ui.extras_about')), optionals.el),
      h('section', {}, h('h2', {}, t('ui.command')), h('div.cmd', {}, cmd, copy(() => cmd.textContent))),
      h('section', {}, h('h2', {}, t('ui.checks_title')), found), company())
    const reveal = () => { cut(extra); extra.open = true }
    const stuck = () => checks?.some((c) => c.level === 'fail' && c.id !== 'port')
    tick = () => {
      const was = list.dataset.of, is = checks ? JSON.stringify(checks) + S.lang : ''
      if (was !== is) {
        const swap = () => list.replaceChildren(checksList())
        list.dataset.of = is; if (was === undefined) swap(); else checked(list, was === '', swap) // in a panel just made they are there already
        data.tell(); optionals.tell(); terminal() // which name the size
        found.textContent = (checks ?? []).map((c) => say(c.found)).join(' · ')
        if (checks?.some((c) => c.level === 'fail' && c.id === 'port')) reveal() // where it is changed
      }
      go.textContent = stuck() ? t('ui.recheck') : t('ui.install')
    }
    const form = h('form', { noValidate: true, onsubmit: async (e) => {
      e.preventDefault()
      if (stuck()) return look()
      go.disabled = true
      const from = pressed() && go.getBoundingClientRect() // the form is gone once it has begun
      const r = await act('install', { email: answers.email, password: answers.password, port: Number(answers.port) || 0, samples: answers.samples, extras: answers.extras })
      go.disabled = false
      if (r.ok && from) send(from)
      if (r.status === 422) {
        for (const [id, x] of Object.entries(f)) x.wrong(r.data[id])
        if (optionals.wrong(r.data) || r.data.port) reveal()
        Object.entries(f).find(([id]) => r.data[id])?.[1].input.focus()
      }
    } }, f.email.el, f.password.el, data.want, extra, h('div.go', {}, go), button('quiet.wide', 'archive', t('ui.from_have'), start))
    return [h('div.top', {}, h('h1', { tabIndex: -1 }, t('ui.setup_title')), tongues()), list, form]
  },

  add() {
    answers.extras ??= Object.fromEntries(Object.entries(structuredClone(S.options.extras ?? {})).filter(([id]) => S.status.open || pending(id)))
    const list = parts(true, () => look(true))
    tick = () => { const is = JSON.stringify(checks ?? null); if (list.el.dataset.of !== is) { list.el.dataset.of = is; list.tell() } }
    const known = !!keys?.password
    const mine = today(() => t(known ? 'ui.extras_password' : 'ui.extras_password_mine'))
    const go = h('button.primary.wide', { type: 'submit' }, t(S.status.open ? 'ui.resume' : 'ui.extras_apply'))
    const back = button('quiet.wide', null, t('ui.extras_back'), () => { adding = false; render() })
    return [heading('plus', t('ui.extras_adding')), h('p.lead', {}, t('ui.extras_about')), h('form', { noValidate: true, onsubmit: async (e) => {
      e.preventDefault()
      go.disabled = true
      const r = await act('install', { extras: answers.extras, password: answers.password })
      go.disabled = false
      if (r.status !== 422 || !r.data) return
      const seen = list.wrong(r.data)
      mine.wrong(r.data.password)
      if (r.data.password && !seen) mine.input.focus()
    } }, list.el, !S.status.open && mine.el, h('div.go', {}, go, back))]
  },

  /** The copies in their folder, and one button. The list follows the folder by itself. */
  copies() {
    const list = h('div.copies', { role: 'radiogroup', 'aria-label': t('ui.from_list') }), wrong = h('div', { 'aria-live': 'polite' }), outside = h('p'), cmd = h('code')
    const all = () => S.copies.files ?? [], first = () => all().find((c) => !c.problem)?.file ?? ''
    let from = '', rows = []
    const choose = (file) => { from = file; refused = null; render(); tell() }
    const path = h('input', { id: 'path', type: 'text', autocomplete: 'off', spellcheck: false, 'aria-describedby': 'path-hint', oninput: () => { for (const r of rows) r.checked = false; choose(path.value.trim()) } })
    const go = button('primary.wide', null, t('ui.from_go'), async () => { go.disabled = true; await act('install', { from }); go.disabled = !from; if (document.activeElement === document.body) go.focus() }) // disabled, it had lost it
    const tell = () => {
      const bucket = all().find((c) => c.file === from)?.bucket
      unfold(outside, () => { outside.hidden = !bucket; outside.textContent = bucket ? t('ui.from_outside', { bucket }) : '' })
      go.disabled = !from
      cmd.textContent = `${S.program} install --from "${from || 'FILE'}"${flags()}`
    }
    const draw = () => {
      const at = rows.find((r) => r === document.activeElement)?.value
      if (!path.value.trim() && !all().some((c) => c.file === from && !c.problem)) from = first()
      rows = all().map((c, i) => h('input', { type: 'radio', name: 'from', value: c.file, checked: c.file === from, disabled: !!c.problem, 'aria-describedby': `from-${i}`, onchange: () => { path.value = ''; choose(c.file) } }))
      list.replaceChildren(...all().map((c, i) => h(`label.saved${c.problem ? '.off' : ''}`, {}, rows[i], h('b', {}, c.problem ? c.file.split(/[\\/]/).at(-1) : day(c.made, 'short')),
        h('small', { id: `from-${i}` }, c.problem ? title(c.problem) : `${c.email} · Tabularia ${c.version} · ${size(c.bytes)}`))))
      list.hidden = !rows.length
      if (at) rows.find((r) => r.value === at)?.focus()
      tell()
    }
    tick = () => {
      const is = JSON.stringify(all()), no = JSON.stringify(refused)
      if (list.dataset.of !== is) { list.dataset.of = is; draw() }
      if (wrong.dataset.of !== no) { wrong.dataset.of = no; wrong.replaceChildren(...(refused ? [h('p.bad', {}, title(refused)), h('p', {}, remedy(refused)), details(refused)].filter(Boolean) : [])) }
    }
    return [heading('archive', t('ui.from')), h('p.lead', {}, t('ui.from_about')), list,
      h('div', {}, h('p.small', {}, t('ui.from_put')), h('code.path', {}, S.copies.dir), h('div.row.tight', {}, S.copies.shows ? button('plain', null, t('ui.folder'), () => call('/api/folder', {})) : copy(() => S.copies.dir))),
      h('details', {}, h('summary', {}, t('ui.from_other')), h('div.field', {}, h('label', { htmlFor: 'path' }, t('ui.from_path')), path, h('div.hint', { id: 'path-hint' }, t('ui.from_path_hint')))),
      outside, wrong, go, button('quiet.wide', null, t('ui.extras_back'), () => { copying = false; refused = null; render(); if (view() === 'setup') look() }),
      h('details', {}, h('summary', {}, t('ui.command')), h('div.cmd', {}, cmd, copy(() => cmd.textContent)))]
  },

  working() {
    const top = h('h1', { tabIndex: -1 }), lead = h('p.lead'), body = h('div.now'), clock = h('time.clock'), field = h('div'), figures = h('div.figures', {}, h('span'), h('span.small'))
    const note = h('p.small', {}, t('ui.stop_note'))
    const stop = button('wide', 'square', t('ui.stop_run'), async () => { stop.disabled = note.hidden = true; stop.lastChild.textContent = `${t('ui.stopping')}…`; await call('/api/stop', {}) })
    const bits = 32 * 7
    let cells = null
    tick = () => {
      // of the run, not of the drawing: before its plan and after its end that one tells of the installation
      const list = [...run.steps.values()], s = active(list) ?? list.findLast((x) => x.state !== 'waiting') // over, and how things are now is being asked
      if (!s) return
      if (top.dataset.of !== s.id) {
        top.dataset.of = s.id
        const [name] = looks[s.id]
        top.replaceChildren(name ? icon(name) : mark(), t(S.text[`doing.${s.id}`] ? `doing.${s.id}` : `step.${s.id}`), clock)
        top.querySelector('.mark')?.setAttribute('width', 20)
      }
      // how long it takes is what one asks oneself; what each step is stands under the drawing
      lead.textContent = onlySamples() ? t('ui.samples_wait') : run.action === 'install' && !run.wasThere ? t('ui.usual') : run.action === 'start' ? t('ui.usual_start') : S.text[`about.${s.id}`] ? t(`about.${s.id}`, { version: S.version }) : ''
      const bytes = s.unit === 'bytes', counts = s.total > 0 && (bytes || s.id === 'samples')
      const came = counts && field.hidden
      field.hidden = figures.hidden = !counts
      if (counts) {
        if (!cells) {
          cells = Array.from({ length: bits }, (_, i) => {
            const c = h('i'), r = (n) => { const v = Math.sin(i * 127.1 + n * 311.7) * 43758.5453; return v - Math.floor(v) }
            c.style.setProperty('--x', `${(r(1) - .5) * 11}px`); c.style.setProperty('--y', `${(r(2) - .5) * 13}px`)
            c.style.setProperty('--r', `${(r(3) - .5) * 70}deg`); c.style.setProperty('--s', .35 + r(4) * .5)
            return c
          })
          field.className = 'field-of'
          field.setAttribute('role', 'progressbar')
          field.append(...cells)
        }
        const n = Math.round((s.current / s.total) * bits)
        // by columns, so that order advances from the left as the flow does
        cells.forEach((c, i) => c.classList.toggle('in', Math.floor(i / 32) + (i % 32) * 7 < n))
        field.setAttribute('aria-valuenow', Math.round((s.current / s.total) * 100))
        figures.firstChild.textContent = t('ui.of', bytes ? { current: mb(s.current), total: `${mb(s.total)} MB` } : { current: count(s.current), total: count(s.total) })
        const spent = s.seen - s.since, got = s.current - s.from
        figures.lastChild.textContent = s.unit !== 'items' && spent > 6e3 && got > 0 && s.current < s.total ? t('ui.left', { time: about(((s.total - s.current) / got) * spent) }) : ''
        if (came) arrive([field, figures])
      }
      const going = list.filter((x) => x.state === 'running')
      const told = (x) => (x.total && x.unit !== 'bytes' && !(x === s && counts) ? `${t('ui.of', { current: count(x.current), total: count(x.total) })} · ${say(x.note)}` : say(x.note))
      body.replaceChildren(going.length === 1 && going[0] === s ? h('p', {}, told(s)) // the heading has its name
        : h('ul', {}, going.map((x) => h('li', {}, h('strong', {}, t(`step.${x.id}`)), h('time', {}, took(Date.now() - x.at)), h('span', {}, told(x))))))
      clock.textContent = took(Date.now() - run.at)
    }
    if (onlySamples()) {
      stop.replaceChildren(t('ui.samples_leave'))
      return [top, lead, field, figures, body, ...access('plain'), h('div.foot', {}, stop)]
    }
    return [top, lead, field, figures, body,
      ['install', 'upgrade', 'save', 'needs'].includes(run.action) && h('div.foot', {}, note, stop)]
  },

  failed() {
    const p = run.end.problem, again = run.action
    const back = run.steps.get('refill') // once it is done, the copy is not asked for again
    const from = again === 'install' && ((back && back.state !== 'done' && run.from) || S.status.from)
    const usable = S.status.phase === 'running' && ['install', 'upgrade', 'save'].includes(again) // the sample data is missing, or the version is the one of before
    const mine = p.code === 'samples_sign_in' ? today(() => t('ui.extras_password_mine')) : null
    const go = button(usable && !mine ? 'plain.wide' : 'primary.wide', 'play', t(p.code === 'stopped' ? 'ui.resume' : 'ui.again'), async () => {
      const r = await act(again, again === 'uninstall' ? { name: S.options.name } : again === 'save' ? {} : from ? { from, password: answers.password } : { email: answers.email, password: answers.password, port: Number(answers.port) || S.options.port })
      if (r.status === 422 && mine) mine.wrong(r.data?.password)
    })
    mine?.input.addEventListener('keydown', (e) => e.key === 'Enter' && go.click())
    const other = from ? startable() && button('quiet.wide', 'archive', t('ui.from'), start) : again === 'save' ? button('quiet.wide', null, t('ui.extras_back'), () => { run = null; render() }) : again === 'install' && (S.status.phase === 'absent' || S.status.begun ? change() : (S.status.phase === 'partial' && S.status.open || S.status.pending?.length > 0) && Object.keys(S.options.extras ?? {}).length > 0 && button('plain.wide', null, t('ui.extras_fix'), add)) // of the components: there are no others to change
    return [heading(p.code === 'stopped' ? 'square' : 'triangle-alert', title(p), p.code === 'stopped' ? 'dim' : 'bad'), h('p', {}, remedy(p)),
      again === 'upgrade' && h('p', {}, t('ui.data_there'), usable && ` ${t('ui.still_running')}`), mine?.el, go, other, ...(mine ? [link(S.status.url)] : usable ? access() : []), // the password kept here is the old one
      again === 'upgrade' && saved(), details(p) || (p.code !== 'stopped' && help()),
      command(`${S.program} ${again}${from ? ` --from "${from}"` : ''}${flags()}`)]
  },

  docker() {
    const p = S.problem ?? undocked(), missing = p.code === 'docker_missing' && S.needs, top = heading('triangle-alert', title(p), 'warn')
    // who was just let use Docker signs in again, and this program was started before
    const goesOn = p.code.startsWith('docker_') && !['docker_permission', 'docker_signout'].includes(p.code)
    const waits = p.code === 'docker_restart' ? null : goesOn ? h('p.wait', {}, icon('refresh-cw'), t('ui.docker_wait')) : button('primary.wide', 'refresh-cw', t('ui.recheck'), recheck)
    const back = (text) => button('quiet.wide', null, t(text), () => { opened = byHand = false; render() })
    if (!missing) return [top, h('p', {}, remedy(p)), waits, details(p) || help()]
    if (opened) return [heading('download', t('ui.needs_opened')), h('ol.steps', {}, h('li', {}, t('ui.docker_follow')), h('li', {}, t('ui.docker_open'))), waits, help(), back('ui.needs_reopen')]

    const orders = missing.map((n) => n.command).filter(Boolean).join('\n')
    const exactly = (open) => orders && h('details', { open }, h('summary', {}, t('ui.needs_exactly')), h('div.cmd', {}, h('code', {}, orders), copy(() => orders)))
    if (byHand) return [top, S.desktop ? h('ol.steps', {},
      h('li', {}, button('primary', 'download', t('ui.docker_get'), () => window.open(S.desktop, '_blank', 'noopener'))),
      h('li', {}, t('ui.docker_run')), h('li', {}, t('ui.docker_open'))) : h('p', {}, remedy(p)), exactly(), waits, help(), back('ui.extras_back')]

    const go = h('button.primary.wide', { type: 'button', disabled: true, onclick: async () => { go.disabled = true; await act('needs', { accept: true }); go.disabled = !yes.checked } }, icon('download'), t('ui.needs_install'))
    const yes = h('input', { type: 'checkbox', id: 'accept', onchange: () => { go.disabled = !yes.checked } })
    const calm = fell?.code === 'stopped'
    return [...(fell ? [heading(calm ? 'square' : 'triangle-alert', title(fell), calm ? 'dim' : 'bad'), h('p', {}, remedy(fell)), details(fell)] : [top, h('p', {}, t('ui.needs_about'))]),
      h('ul.needs', {}, missing.map((n) => h('li', {}, h('b', {}, t(`need.${n.id}`)), h('p', {}, t(`need.${n.id}.about`), n.bytes && ` ${t('ui.needs_size', { size: mb(n.bytes) })}`),
        n.terms && h('p', {}, t(`need.${n.id}.terms`), ' ', away(n.terms, t('ui.needs_terms'))), h('p', {}, t(`need.${n.id}.changes`))))),
      exactly(fell?.code === 'need_admin'), h('p.small', {}, t('ui.needs_then')), !(fell && details(fell)) && help(),
      h('div.go', {}, h('div.field', {}, h('label.tick', {}, yes, t('ui.needs_accept'))), go, button('quiet.wide', null, t('ui.needs_mine'), () => { byHand = true; render() }))]
  },

  partial() {
    const from = S.status.from // the end of a copy was not reached
    if (S.status.phase === 'gone') return [heading('triangle-alert', title({ code: 'cluster_gone' }), 'warn'), h('p', {}, t('ui.gone_fix')), ...(from ? [button('primary.wide', 'play', t('ui.resume'), () => act('install')), button('plain.wide', 'archive', t('ui.from'), start)]
      : [button('primary.wide', 'archive', t('ui.from'), start), button('plain.wide', 'play', t('ui.start_empty'), () => act('install'))]), saved(), h('details', {}, h('summary', {}, t('ui.details')), h('p.small', {}, t('ui.gone_other'))), help(), removal()]
    if (S.status.upgrade) return [heading('triangle-alert', t('ui.upgrade_partial'), 'warn'), h('p', {}, t('ui.upgrade_partial_fix')), button('primary.wide', 'play', t('ui.resume'), () => act('upgrade')), saved(), help(), removal()]
    return [heading('triangle-alert', t('ui.partial'), 'warn'), h('p', {}, remedy({ code: 'not_finished' })), button('primary.wide', 'play', t('ui.resume'), () => act('install')), from ? button('quiet.wide', 'archive', t('ui.from'), start) : S.status.begun && change(), help(), removal()]
  },

  /** It is over: the form here would make somebody install again with an Enter too many. */
  removed() {
    return [heading('check', t('ui.removed'), 'ok'), h('p', {}, t('ui.removed_next')), button('quiet.wide', null, t('ui.install_again'), () => { run = null; look() })]
  },

  asleep() {
    return [heading('power', t('ui.asleep'), 'dim'), h('p', {}, t('ui.asleep_about')), button('primary.wide', 'play', t('ui.start'), () => act('start')), h('p.small', {}, t('cli.not_running_note', { node: S.node })), upgrade(), facts(), removal()]
  },

  silent() {
    return [heading('triangle-alert', t('ui.silent'), 'warn'), h('p', {}, t('ui.silent_fix')), ...halt('primary.wide'), facts(), help()]
  },

  ready() {
    const s = S.status, stop = halt('plain'), waking = s.phase === 'starting'
    const now = run?.action === 'install' && run.end, wasThere = run?.wasThere, newer = run?.action === 'upgrade' && run.end
    return [
      heading(waking ? 'refresh-cw' : 'circle-check', t(waking ? 'ui.waking' : now && wasThere ? 'ui.running_now' : now ? 'ui.installed_in' : newer ? 'ui.upgraded' : 'ui.running_now', { version: S.version }), waking ? 'dim' : 'ok'),
      ...access(), waking && h('p', {}, t('ui.waking_wait')),
      copied(), without(), upgrade(), newer && saved(), newer && news(),
      !waking && whatNext(), now && run.from && S.options.extras?.storage && h('p.small', {}, t('ui.from_outside', { bucket: S.options.extras.storage[0].bucket })),
      !waking && keep(), team(),
      s.samples === 'failed' && h('p', {}, t('samples.failed')),
      s.samples === 'failed' && !s.upgrade && button('plain', 'refresh-cw', t('ui.again'), () => act('install')),
      !s.samples && !waking && !s.upgrade && button('plain', 'table-properties', t('ui.samples_add'), () => act('install', { samples: S.sizes[0].id })),
      h('p.small', {}, t('ui.facts', { node: S.node })),
      h('details.more', {}, h('summary', {}, t('ui.for_it')), h('p.small', {}, t(connected('scripts') ? 'ui.more_scripts' : 'ui.more')), facts(),
        !s.upgrade && !waking && button('plain', 'plus', t('ui.extras_add'), () => { if (!run?.end?.without) answers.extras = null; add() })),
      ...stop,
      company(), removal(),
    ]
  },

  lost() {
    const s = S.status, cut = [run, way].some((r) => r && (!r.end || r.end.problem)) && !onlySamples()
    return [heading('power', t('ui.lost'), 'dim'),
      s.phase === 'running' && h('p', {}, t('ui.lost_on'), ' ', h('a', { href: s.url, target: '_blank', rel: 'noopener' }, s.url)),
      h('p', {}, t(cut ? 'ui.lost_cut' : 'ui.lost_fix'))]
  },
}

/** «Stop» asks once more: other people may be at work. */
function halt(look) {
  const note = h('p.small', { hidden: true, 'aria-live': 'polite' }, t('ui.stop_about'))
  const b = button(look, 'power', t('ui.stop'), (e) => {
    if (e.detail > 1) return // a double click has not read the question
    if (!note.hidden) return act('stop')
    unfold(note, () => { note.hidden = false })
    b.lastChild.textContent = t('ui.stop_sure')
  })
  return [b, note]
}

/** Everything in one file: what for, and the button. */
function keep() {
  if (run?.action === 'save' && run.end) return null // it was just done
  const c = S.status.copy, outside = S.options.extras?.storage?.[0]
  return h('section.keep', {}, h('p.small', {}, outside ? t('ui.save_about_outside', { bucket: outside.bucket }) : t('ui.save_about'), ' ', h('b', {}, c ? t('ui.save_last', { date: day(c.made) }) : t('ui.save_none'))),
    button('plain.wide', 'archive', t('ui.save'), () => act('save')))
}
/** The copy just saved: where it is, and what to do with it. */
function copied() {
  const c = S.status.copy
  if (run?.action !== 'save' || !run.end || run.end.problem || !c) return null
  return h('div.offer', {}, h('b', {}, icon('circle-check'), t('ui.saved')), h('div', {}, h('code.path', {}, c.file), h('span.small', {}, size(c.bytes))),
    h('div.row.tight', {}, S.copies.shows && button('plain', null, t('ui.folder'), () => call('/api/folder', {})), copy(() => c.file)),
    h('p', {}, t('ui.saved_away')), h('p', {}, t('ui.saved_secret')), c.bucket && h('p', {}, t('ui.saved_outside', { bucket: c.bucket })))
}
const start = () => { copying = true; refused = null; run = null; render(); watch() }
const day = (at, time) => new Date(at).toLocaleString(S.lang, { dateStyle: 'long', ...(time && { timeStyle: time }) })
const size = (n) => (n < 1e9 ? `${Math.max(1, mb(n))} MB` : gb(n))

const change = () => button('quiet.wide', null, t('ui.change'), () => { run = null; redo = true; look() })

/** What an older installation is offered. */
function upgrade() {
  if (!S.status.upgrade || (run?.action === 'upgrade' && run.end)) return null // done: the state is being read again
  return h('div.offer', {}, h('b', {}, icon('circle-arrow-up'), t('ui.upgrade_new', { version: S.version })), h('p', {}, t('ui.upgrade_about')),
    h('div.row', {}, button('plain', null, t('ui.upgrade', { version: S.version }), () => act('upgrade')), news()))
}
const news = () => h('a.small', { href: S.news, target: '_blank', rel: 'noopener' }, t('ui.whats_new'))
const saved = () => S.status.backup && h('div.small', {}, t('ui.copy_at'), h('code.path', {}, S.status.backup), h('a', { href: S.restore, target: '_blank', rel: 'noopener' }, t('ui.copy_how')))

function facts() {
  const s = S.status
  return h('p.small.facts', {}, [`Tabularia ${s.version}`, t('ui.since', { date: new Date(s.since).toLocaleDateString(S.lang, { dateStyle: 'long' }) }), s.memory && t('ui.memory_used', { memory: s.memory })].filter(Boolean).join(' · '))
}
const help = () => h('p.small', {}, t('ui.help'), ' ', away(S.help, t('ui.help_open')), `. ${t('ui.help_public')}`)
const company = () => h('div.foot', {}, help(), h('p.small', {}, t('ui.company'), ' ', away(S.guides, t('ui.guides')), ' · ', away('/licenses', t('ui.licenses'))))

/** Uninstalling asks for the name, here and not in a window over everything. */
function removal() {
  const name = S.options.name
  const box = h('div')
  const closed = () => unfold(box, () => box.replaceChildren(button('quiet.danger', 'trash-2', t('ui.uninstall'), open)))
  const open = () => {
    const go = h('button.danger', { type: 'button', disabled: true, onclick: () => act('uninstall', { name }) }, t('ui.remove_all'))
    const input = h('input', { id: 'sure', autocomplete: 'off', spellcheck: false, oninput: () => { go.disabled = input.value.trim().toLowerCase() !== name }, onkeydown: (e) => { if (e.key === 'Enter' && !go.disabled) go.click(); if (e.key === 'Escape') { closed(); box.firstChild.focus() } } })
    unfold(box, () => { box.replaceChildren(h('div.sure', {}, h('p', {}, t('ui.uninstall_sure')), ['running', 'stopped'].includes(S.status.phase) && h('p', {}, t('ui.uninstall_save')), S.status.phase === 'running' && button('plain', 'archive', t('ui.save'), () => act('save')), S.options.extras?.storage && h('p', {}, t('ui.uninstall_storage', { bucket: S.options.extras.storage[0].bucket })), h('div.field', {}, h('label', { htmlFor: 'sure' }, t('ui.uninstall_type', { name })), input), h('div.row', {}, button('plain', null, t('ui.keep'), closed), go))); input.focus({ preventScroll: pressed() }) })
  }
  closed()
  return box
}

// ── the bar ──
function drawBar() {
  const asks = view() === 'setup' // it has the choice of its own
  const busy = [run, way].some((r) => r && !r.end) // «Stop here» is the way then
  const id = `${S.lang}/${document.documentElement.dataset.theme}/${asks}/${busy}/${lost}`
  const bar = $('bar')
  if (bar.dataset.of === id) return
  bar.dataset.of = id
  const light = document.documentElement.dataset.theme === 'light'
  const next = S.languages[(S.languages.findIndex((l) => l.id === S.lang) + 1) % S.languages.length]
  bar.replaceChildren(mark(), h('b', {}, 'Tabularia'), h('span.ver', {}, S.version), h('span.gap'),
    asks ? '' : h('button.quiet', { type: 'button', title: t('ui.language'), 'aria-label': `${t('ui.language')}: ${next.name}`, onclick: () => speak(next.id) }, next.id.toUpperCase()),
    h('button.quiet.icon', { type: 'button', title: t('ui.theme'), 'aria-label': t('ui.theme'), onclick: () => { theme(light ? 'dark' : 'light'); drawBar() } }, icon(light ? 'moon' : 'sun')),
    busy || lost ? '' : h('button.quiet.icon', { type: 'button', title: t('ui.quit'), 'aria-label': t('ui.quit'), onclick: quit }, icon('x')))
}
async function quit() {
  closed = true
  const r = await call('/api/quit', {})
  if (r.status === 409) { closed = false; await refresh(); if (S.running) follow(S.action); return } // something was begun from another tab
  source?.close()
  lost = true
  render()
}
function theme(name) {
  localStorage.theme = name
  document.documentElement.dataset.theme = name
}

function render() {
  if (!S) return
  drawBar(); drawPanel(); drawLog(); drawCanvas(); caption()
}

theme(localStorage.theme ?? (matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark'))
new ResizeObserver(later).observe($('stage'))
folds($('panel'))
setInterval(() => { if (run && !run.end && !lost) later() }, 1000)
await refresh()
if (S) {
  // why it stopped is not lost with the tab, until it is put right
  if (S.running || (S.failed && (S.status.phase === 'partial' || (S.action === 'upgrade' && S.status.upgrade) || (S.action === 'install' && S.copies.from && startable())))) follow(S.action)
  if (!run) {
    if (S.status.phase !== 'absent') keys = (await call('/api/keys')).data
    render()
    if (view() === 'setup') look()
  }
}
