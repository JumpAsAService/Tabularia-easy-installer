// The page without a browser: a document that knows as little as the page asks of it, a server
// that answers what each story wants, and a clock moved by hand. The state it starts from is
// read from the standard input: the real server's.
import assert from 'node:assert/strict'
import fs from 'node:fs'
import { pathToFileURL } from 'node:url'

const state = JSON.parse(fs.readFileSync(0, 'utf8')), T = state.text
const dir = process.argv[2] // each story has a copy of the script: it begins when it is read
for (const name of fs.readdirSync('web').filter((f) => f.endsWith('.js'))) {
  fs.writeFileSync(`${dir}/${name.replace(/js$/, 'mjs')}`, fs.readFileSync(`web/${name}`, 'utf8').replace(/from '\/([\w-]+)\.js'/g, "from './$1.mjs'"))
}
let copies = 0

class El {
  constructor(tag, text = '') { Object.assign(this, { tag, text, id: '', className: '', type: '', value: '', name: '', childNodes: [], parent: null, attrs: {}, on: {}, dataset: {}, hidden: false, disabled: false, checked: false, open: false, scrollTop: 0, clientWidth: 900, clientHeight: 600, style: { setProperty() {} } }) }
  get children() { return this.childNodes.filter((k) => k.tag !== '#text') }
  get childElementCount() { return this.children.length }
  get firstChild() { return this.childNodes[0] }
  get lastChild() { return this.childNodes.at(-1) }
  get content() { return this }
  set innerHTML(html) { const [, tag, cls] = html.match(/^<(\w+)[^>]*?class="([^"]*)"/); const k = new El(tag); k.className = cls; this.replaceChildren(k) }
  get textContent() { return this.text + this.childNodes.map((k) => k.textContent).join('') }
  set textContent(s) { if (this.tag === '#text') this.text = String(s); else this.replaceChildren(String(s)) }
  get classList() { return { add: (c) => { this.className += ` ${c}` }, toggle() {} } }
  append(...kids) { for (const k of kids) { const e = k instanceof El ? k : new El('#text', String(k)); e.remove(); e.parent = this; this.childNodes.push(e) } }
  insertBefore(e, k) { this.append(e); if (k) { this.childNodes.pop(); this.childNodes.splice(this.childNodes.indexOf(k), 0, e) } }
  replaceChildren(...kids) { for (const k of this.childNodes) k.parent = null; this.childNodes = []; this.append(...kids) }
  replaceWith(k) { this.parent.childNodes.splice(this.parent.childNodes.indexOf(this), 1, k); k.parent = this.parent; this.parent = null }
  remove() { if (this.parent) this.parent.childNodes = this.parent.childNodes.filter((k) => k !== this); this.parent = null }
  contains(k) { for (; k; k = k.parent) if (k === this) return true; return false }
  setAttribute(k, v) { this.attrs[k] = String(v) }
  getAttribute(k) { return this.attrs[k] ?? null }
  addEventListener(k, f) { (this.on[k] ??= []).push(f) }
  focus() { document.activeElement = this }
  is(one) { return one.match(/[#.]?[\w-]+|\[[^\]]+\]/g).every((p) => (p[0] === '#' ? this.id === p.slice(1) : p[0] === '.' ? this.className.split(' ').includes(p.slice(1)) : p[0] === '[' ? this.attrs[p.slice(1, -1).split('=')[0]] !== undefined : this.tag === p)) }
  *all() { for (const k of this.children) { yield k; yield* k.all() } }
  querySelector(path) { const [last, ...up] = path.split(' ').reverse(); for (const k of this.all()) { let p = k.parent; if (k.is(last) && up.every((u) => { while (p && !p.is(u)) p = p.parent; return p })) return k } return null }
  /** What a person sees: not what is hidden, nor what a closed «details» keeps. */
  get seen() { return this.hidden ? '' : this.text + (this.tag === 'details' && !this.open ? this.children.slice(0, 1) : this.childNodes).map((k) => k.seen).join(' ') }
  async do(what, more = {}) { for (const f of this.on[what] ?? []) await f({ preventDefault() {}, detail: 1, ...more }); await settle() }
}
const settle = async () => { for (let i = 0; i < 20; i++) await new Promise((done) => setImmediate(done)) }

/** A story: the page opened on a server that is as `is` says. */
async function open(is) {
  const server = { status: { phase: 'absent' }, checks: [], posted: [], refuse: () => 0, ...is }
  const ids = Object.fromEntries(['bar', 'canvas', 'edges', 'caption', 'log', 'panel', 'stage'].map((id) => [id, new El('div')]))
  const timers = []
  let now = 0, stream = null
  const root = new El('html'), body = new El('body')
  body.append(...Object.values(ids))
  Object.assign(globalThis, {
    document: { getElementById: (id) => ids[id] ?? body.querySelector(`#${id}`), createElement: (tag) => new El(tag), createElementNS: (_, tag) => new El(tag), documentElement: root, body, activeElement: body },
    localStorage: {}, matchMedia: () => ({ matches: false }), ResizeObserver: class { observe() {} }, window: {},
    requestAnimationFrame: (f) => { setImmediate(f); return 1 },
    setTimeout: (f, ms, ...a) => { timers.push({ at: now + ms, f: () => f(...a) }); return timers.at(-1) },
    clearTimeout: (x) => { if (x) x.f = () => {} },
    setInterval: (f, ms) => { const again = () => { timers.push({ at: now + ms, f: () => { again(); f() } }) }; again() },
    EventSource: class { constructor() { stream = this } close() {} },
    fetch: async (path, ask) => {
      const answer = (status, x) => ({ ok: status < 400, status, text: async () => (x === undefined ? '' : JSON.stringify(x)) })
      if (ask?.method === 'POST') { const body = JSON.parse(ask.body); server.posted.push([path, body]); const no = server.refuse(path, body); return answer(...(no ? [].concat(no) : [202, {}])) }
      if (path.startsWith('/api/checks')) {
        const found = server.checks
        if (server.slow) await new Promise((done) => setTimeout(done, server.slow))
        return answer(200, found)
      }
      if (path.startsWith('/api/state') && server.late) await new Promise((done) => setTimeout(done, server.late))
      if (path.startsWith('/api/keys')) return answer(200, { password: 'the-first-one' })
      return answer(200, { ...state, desktop: '', ...server.state, options: { ...state.options, ...server.options }, status: server.status })
    },
  })
  let copied = ''
  Object.defineProperty(globalThis.navigator, 'clipboard', { configurable: true, value: { writeText: async (s) => { copied = s } } })
  await import(`${pathToFileURL(dir)}/app.mjs?${++copies}`)
  await settle()
  return {
    server, panel: ids.panel, bar: ids.bar, sees: (text) => ids.panel.seen.includes(text), find: (path) => body.querySelector(path),
    button: (text, where = ids.panel) => [...where.all()].find((k) => k.tag === 'button' && (k.textContent.trim() === text || k.attrs['aria-label'] === text)),
    copied: () => copied,
    async pass(ms) { const end = now + ms; for (;;) { const next = timers.filter((x) => x.at <= end).sort((a, b) => a.at - b.at)[0]; if (!next) break; timers.splice(timers.indexOf(next), 1); now = next.at; next.f(); await settle() } now = end },
    async tell(...events) { for (const e of events) stream.onmessage({ data: JSON.stringify({ seq: server.seq = (server.seq ?? 0) + 1, at: new Date().toISOString(), ...e }) }); await settle() },
  }
}
const running = { phase: 'running', url: 'http://localhost:18099', email: 'ada@example.com', version: state.version, since: new Date().toISOString() }
const plan = { kind: 'plan', steps: state.plan }
const getting = { kind: 'plan', steps: [{ id: 'docker' }] }
const windows = { desktop: 'https://desktop.docker.com/x', needs: [{ id: 'wsl', command: 'wsl --install' }, { id: 'docker_windows', terms: 'https://example.com', bytes: 6e8 }] }
const lacking = (state) => ({ state, checks: [{ id: 'docker', level: 'fail', found: { key: 'found.docker_missing' }, problem: { code: 'docker_missing' } }] })

const stories = {
  async 'three questions, and the sample data is proposed'() {
    const p = await open({})
    assert(p.sees(T['ui.fine']) && p.sees(T['ui.samples_yes']) && !p.sees(T['ui.port']), p.panel.seen)
    p.find('#email').value = 'ada@example.com'
    await p.find('#email').do('input')
    await p.find('form').do('submit')
    const [path, order] = p.server.posted[0]
    assert.deepEqual([path, order.email, order.password, order.samples], ['/api/run', 'ada@example.com', '', 'small'])
  },
  async 'the size of the sample data is the one advised, until another is chosen'() {
    const check = (size) => [{ id: 'samples', level: 'ok', found: { key: 'found.samples', args: { size } }, size }]
    const p = await open({ checks: check('robust') })
    p.find('.more').open = true
    assert(p.sees(T['size.robust_time']) && p.sees(T['ui.samples_best']) && p.find('#size-robust').checked, p.panel.seen)
    await p.find('#size-medium').do('change')
    assert(p.sees(T['ui.samples_better'].split('{')[0]) && !p.sees(T['ui.samples_best']), p.panel.seen)
    p.find('#email').value = 'ada@example.com'
    await p.find('#email').do('input')
    await p.find('form').do('submit')
    assert.equal(p.server.posted[0][1].samples, 'medium')
    const q = await open({ checks: check('robust') })
    await q.find('form').do('submit')
    assert.equal(q.server.posted[0][1].samples, 'robust')
  },
  async 'a port that is taken is changed under the advanced options'() {
    const p = await open({ checks: [{ id: 'port', level: 'fail', found: { key: 'found.port_taken', args: { port: 1 } }, problem: { code: 'port_taken', args: { port: 1 } } }] })
    assert(p.sees(T['ui.port']), p.panel.seen)
  },
  async 'a billion rows on a PC are advised against where they are chosen'() {
    const p = await open({ checks: [{ id: 'samples', level: 'warn', found: { key: 'found.samples_massive' }, problem: { code: 'samples_massive' } }] })
    assert(p.sees(T['ui.fine']), p.panel.seen) // it is not of this computer
    p.find('.more').open = true
    assert(p.sees(T['problem.samples_massive.title']) && !p.find('.advice').hidden && !p.find('form').disabled, p.panel.seen)
    p.server.checks = []
    await p.find('#size-small').do('change')
    assert(p.find('.advice').hidden, p.panel.seen)
  },
  async 'a ClickHouse on this computer is advised against, and one elsewhere is not'() {
    const p = await open({})
    p.find('.more').open = true
    const advised = () => p.sees(T['problem.clickhouse_here.title'])
    assert(!advised(), p.panel.seen)
    p.find('#part-clickhouse').checked = true
    await p.find('#part-clickhouse').do('change')
    assert(advised() && !p.find('form').disabled, p.panel.seen)
    await p.find('#x-clickhouse-0-where-external').do('change')
    assert(!advised(), p.panel.seen)
    await p.find('#x-clickhouse-0-where-cluster').do('change')
    assert(advised(), p.panel.seen)
  },
  async 'too much memory for ClickHouse is said under its question'() {
    const p = await open({})
    p.find('.more').open = true
    p.find('#part-clickhouse').checked = true
    p.server.checks = [{ id: 'clickhouse', level: 'ok', found: { key: 'found.clickhouse', args: { bytes: 5 * 2 ** 30 } } }]
    await p.find('#part-clickhouse').do('change')
    assert(p.sees(T['extra.memory.cluster.about']) && p.sees(T['found.clickhouse'].replace('{bytes|gb}', '5 GB')), p.panel.seen)
    p.server.checks = [{ id: 'clickhouse', level: 'fail', found: { key: 'found.clickhouse', args: { bytes: 2 ** 36 } }, problem: { code: 'clickhouse_memory', args: { most: 12 * 2 ** 30, has: 15 * 2 ** 30 } } }]
    p.find('#x-clickhouse-0-memory').value = '64'
    await p.find('#x-clickhouse-0-memory').do('input')
    await p.find('#x-clickhouse-0-memory').do('change')
    assert(p.find('#x-clickhouse-0-memory-hint').textContent.includes('12 GB'), p.panel.seen)
    assert([...p.panel.all()].some((k) => k.tag === 'code' && k.textContent.includes('--clickhouse cluster --clickhouse-memory 64')), p.panel.textContent)
  },
  async 'the memory of the ClickHouse made here can change later'() {
    for (const [where, offered] of [['cluster', true], ['external', false]]) {
      const p = await open({ status: running, options: { extras: { clickhouse: [{ where, memory: '4' }] } } })
      await p.button(T['ui.extras_add']).do('click')
      assert.equal(!!p.find('#part-clickhouse'), offered, p.panel.seen)
      if (!offered) continue
      assert(p.sees(T['extra.clickhouse.there']), p.panel.seen)
      p.find('#part-clickhouse').checked = true
      await p.find('#part-clickhouse').do('change')
      const memory = p.find('#x-clickhouse-0-memory')
      assert(memory.value === '4' && !p.sees(T['extra.where.external']), p.panel.seen)
      memory.value = '9'
      await memory.do('input')
      await p.find('form').do('submit')
      assert.deepEqual(p.server.posted.at(-1)[1].extras, { clickhouse: [{ where: 'cluster', memory: '9' }] })
    }
  },
  async 'the questions come and go at once with what they hang on, and the answers stay with theirs'() {
    const p = await open({})
    p.find('.more').open = true
    const tick = async (id, on) => { p.find(id).checked = on; await p.find(id).do('change') }
    await tick('#part-clickhouse', true)
    await p.find('#x-clickhouse-0-where-external').do('change')
    assert(p.find('#x-clickhouse-0-host') && p.find('#part-servers'), p.panel.seen)
    await p.find('#x-clickhouse-0-where-cluster').do('change')
    assert(!p.find('#x-clickhouse-0-host'), p.panel.seen)
    await tick('#part-servers', true)
    await p.button(T['ui.server_more']).do('click')
    assert.equal(document.activeElement.id, 'x-servers-1-name')
    for (const [i, name] of ['one', 'two'].entries()) { p.find(`#x-servers-${i}-name`).value = name; await p.find(`#x-servers-${i}-name`).do('input') }
    await p.button(T['ui.server_less']).do('click') // the first of the two
    assert(p.find('#x-servers-0-name').value === 'two' && !p.find('#x-servers-1-name') && !p.button(T['ui.server_less']), p.panel.seen)
    await tick('#part-clickhouse', false)
    assert(!p.find('#x-clickhouse-0-memory') && !p.find('#x-servers-0-name') && !p.sees(T['extra.servers']), p.panel.seen)
  },
  async 'into a screen and back, the form is as it was left'() {
    const p = await open({})
    p.find('#email').value = 'ada@example.com'
    await p.find('#email').do('input')
    p.find('.more').open = true
    await p.find('.more').do('toggle')
    await p.button(T['ui.from_have']).do('click')
    await p.button(T['ui.extras_back']).do('click')
    assert(p.find('#email').value === 'ada@example.com' && p.find('.more').open && p.sees(T['ui.port']), p.panel.seen)
  },
  async 'without Docker nothing is asked, and the page goes on by itself'() {
    const p = await open(lacking(windows))
    assert(p.sees(T['need.wsl']) && p.sees(T['need.docker_windows.terms']) && p.sees(T['ui.needs_mine']) && !p.find('#email'), p.panel.seen)
    p.server.checks = []
    await p.pass(3000)
    assert(p.find('#email') && document.activeElement === p.find('#email'), p.panel.seen)
  },
  async 'what is missing is installed only once it is accepted'() {
    const p = await open(lacking(windows)), go = p.button(T['ui.needs_install'])
    assert(go.disabled && !p.find('#accept').checked)
    p.find('#accept').checked = true
    await p.find('#accept').do('change')
    await p.pass(3000) // the page is looking all the while, and does not forget it
    assert(!p.button(T['ui.needs_install']).disabled && p.find('#accept').checked)
    await p.button(T['ui.needs_install']).do('click')
    assert.deepEqual([p.server.posted[0][1].action, p.server.posted[0][1].accept], ['needs', true])
    await p.tell(getting, { kind: 'start', step: 'docker' }, { kind: 'progress', step: 'docker', current: 3e8, total: 6e8, unit: 'bytes' })
    assert(p.sees(T['doing.docker']) && p.sees('300') && p.button(T['ui.stop_run']), p.panel.seen)
    await p.tell({ kind: 'done', step: 'docker', msg: { key: 'done.docker_opened' } }, { kind: 'finish' })
    assert(p.sees(T['ui.docker_follow']) && p.sees(T['ui.docker_open']) && !p.find('#accept'), p.panel.seen)
    p.server.checks = []
    await p.pass(3000)
    assert(p.find('#email'), p.panel.seen)
  },
  async 'once the part of Windows is added, the computer is restarted'() {
    const p = await open(lacking(windows)), docker = (code) => [{ id: 'docker', level: 'fail', found: { key: 'found.docker_missing' }, problem: { code } }]
    p.find('#accept').checked = true
    await p.find('#accept').do('change')
    await p.button(T['ui.needs_install']).do('click')
    Object.assign(p.server, { checks: docker('docker_restart'), state: { ...windows, needs: null } })
    await p.tell({ kind: 'plan', steps: [{ id: 'wsl' }] }, { kind: 'start', step: 'wsl' }, { kind: 'done', step: 'wsl', msg: { key: 'done.wsl' } }, { kind: 'finish' })
    assert(p.sees(T['problem.docker_restart.fix']) && !p.sees(T['ui.docker_follow']) && !p.sees(T['ui.docker_wait']) && !p.find('#accept') && !p.button(T['ui.recheck']), p.panel.seen)
    const again = await open(lacking({ ...windows, needs: windows.needs.slice(1) })) // after it
    assert(again.sees(T['need.docker_windows']) && !again.sees(T['need.wsl']), again.panel.seen)
  },
  async 'where nothing can be installed from here, it is said who to ask'() {
    const p = await open({ state: { needs: null }, checks: [{ id: 'docker', level: 'fail', found: { key: 'found.docker_missing' }, problem: { code: 'docker_ask' } }] })
    const link = [...p.panel.all()].find((k) => k.tag === 'a' && k.textContent === 'docs.docker.com/engine/install')
    assert(link?.attrs.href === 'https://docs.docker.com/engine/install' && p.sees(T['ui.docker_wait']) && !p.find('#accept'), p.panel.seen)
  },
  async 'what could not be installed leaves the way by hand open'() {
    const linux = { needs: [{ id: 'docker_linux', terms: 'https://example.com', command: 'sudo sh -c x' }] }
    const p = await open(lacking(linux))
    assert(!p.sees('sudo sh -c x') && p.panel.textContent.includes('sudo sh -c x'), p.panel.seen) // among the details, before accepting
    p.find('#accept').checked = true
    await p.find('#accept').do('change')
    await p.button(T['ui.needs_install']).do('click')
    await p.tell(getting, { kind: 'start', step: 'docker' }, { kind: 'failed', step: 'docker', problem: { code: 'need_admin', detail: 'no' } }, { kind: 'finish', problem: { code: 'need_admin', detail: 'no' } })
    assert(p.sees(T['problem.need_admin.title']) && p.sees('sudo sh -c x') && p.button(T['ui.needs_install']).disabled, p.panel.seen)
    await p.button(T['ui.needs_mine']).do('click')
    assert(p.sees('docs.docker.com/engine/install') && p.sees(T['ui.docker_wait']) && !p.find('#accept'), p.panel.seen)
    // installed after all: only the user has to sign in again
    p.server.checks = [{ id: 'docker', level: 'fail', found: { key: 'found.docker_none' }, problem: { code: 'docker_signout' } }]
    await p.pass(3000)
    assert(p.sees(T['problem.docker_signout.title']) && p.button(T['ui.recheck']) && !p.sees(T['ui.docker_wait']), p.panel.seen)
  },
  async 'what went wrong can be reported, and nothing of it is in the address'() {
    const p = await open({ state: { failed: true, action: 'install' }, status: { phase: 'partial', open: true } })
    await p.tell(plan, { kind: 'start', step: 'images' }, { kind: 'failed', step: 'images', problem: { code: 'pull_failed', detail: 'secret.example.com' } }, { kind: 'finish', problem: { code: 'pull_failed', detail: 'secret.example.com' } })
    const link = [...p.panel.all()].find((k) => k.tag === 'a' && k.textContent === T['ui.help_report'])
    assert(link.attrs.href === state.help && p.panel.textContent.includes(T['ui.help_paste']), p.panel.textContent)
  },
  async 'it goes on also where a check takes ten seconds'() { // the network drops what goes straight to Docker Hub
    const p = await open({ slow: 10e3, checks: [{ id: 'docker', level: 'fail', found: { key: 'found.docker_none' }, problem: { code: 'docker_stopped' } }] })
    await p.pass(10e3)
    assert(p.sees(T['problem.docker_stopped.title']), p.panel.seen)
    p.server.checks = []
    await p.pass(30e3)
    assert(p.find('#email') && !p.sees(T['problem.docker_stopped.title']), p.panel.seen)
  },
  async 'the day after, with Docker closed'() {
    const p = await open({ state: { problem: { code: 'docker_stopped' } }, status: { phase: 'unknown' } })
    assert(p.sees(T['problem.docker_stopped.title']), p.panel.seen)
    Object.assign(p.server, { state: {}, status: running })
    await p.pass(3000)
    assert(p.sees(T['ui.running_now']) && p.sees('ada@example.com'), p.panel.seen)
  },
  async 'at work there is no way to close by mistake'() {
    const p = await open({ state: { running: true, action: 'install' } })
    await p.tell(plan, { kind: 'start', step: 'checks' })
    assert(p.sees(T['doing.checks']) && p.sees(T['ui.usual']) && p.sees(T['ui.stop_note']) && !p.button(T['ui.quit'], p.bar), p.panel.seen)
    await p.button(T['ui.stop_run']).do('click')
    assert(!p.sees(T['ui.stop_note']), p.panel.seen) // the work does not go on any more
    Object.assign(p.server, { late: 2000, status: { phase: 'partial', begun: true } })
    await p.tell({ kind: 'stopped', step: 'checks' }, { kind: 'finish', problem: { code: 'stopped' } })
    assert(p.sees(T['doing.checks']) && !p.sees(T['ui.stop_note']), p.panel.seen) // how things are now is not known yet
    await p.pass(2000)
    assert(p.sees(T['problem.stopped.title']), p.panel.seen)
  },
  async 'how to begin is said once'() {
    let p = await open({ state: { running: true, action: 'install' } })
    p.server.status = { ...running, samples: 'ready' }
    await p.tell(plan, { kind: 'start', step: 'open' }, { kind: 'done', step: 'open', msg: { key: 'done.open' } }, { kind: 'finish' })
    assert(p.sees(T['ui.installed_in']) && p.sees(T['ui.first_tour']), p.panel.seen)
    p = await open({ status: { ...running, samples: 'ready' } })
    assert(!p.sees(T['ui.first']) && p.sees(T['ui.tomorrow']), p.panel.seen)
  },
  async 'the last thing said while the sample data arrives is not another'() {
    const p = await open({ state: { running: true, action: 'install' } })
    await p.tell(plan, { kind: 'start', step: 'open' }, { kind: 'done', step: 'open', msg: { key: 'done.open' } }, { kind: 'start', step: 'samples' })
    assert(p.sees(T['ui.stop_note']) && !p.sees(T['ui.samples_wait']), p.panel.seen) // stopping would still leave it out
    await p.tell({ kind: 'note', step: 'samples', msg: { key: 'note.samples_alone' } })
    assert(p.sees(T['ui.samples_wait']) && p.button(T['ui.samples_leave']), p.panel.seen)
    Object.assign(p.server, { late: 2000, status: { ...running, samples: 'ready' } })
    await p.tell({ kind: 'done', step: 'samples', msg: { key: 'done.samples' } }, { kind: 'finish' })
    assert(p.sees(T['ui.samples_wait']) && !p.sees(T['ui.stop_run']), p.panel.seen)
    await p.pass(2000)
    assert(p.sees(T['ui.first_tour']) && !p.sees(T['ui.samples_wait']), p.panel.seen)
  },
  async 'the drawing shows what is there'() {
    const none = { checks: 0, keys: 0, cluster: 0, images: 0, app: 0, open: 0 }, all = Object.fromEntries(Object.keys(none).map((k) => [k, 1]))
    const some = { options: { samples: 'small' } }
    for (const [status, want, more] of [
      [{ ...running, samples: 'ready' }, { ...all, samples: 1 }, some], [{ ...running, samples: 'failed' }, { ...all, samples: 0 }, some], [running, { ...all, samples: 0 }, some],
      [{ phase: 'gone' }, none], [{ phase: 'partial', begun: true, open: true }, { ...none, checks: 1, keys: 1 }],
      [{ phase: 'partial', open: true }, { ...none, checks: 1, keys: 1, cluster: 1 }],
      [{ ...running, phase: 'starting' }, { ...all, open: 0 }], [running, all],
    ]) {
      await open({ status, ...more })
      const boxes = [...document.getElementById('canvas').children].filter((k) => k.className.startsWith('node '))
      const got = Object.fromEntries(Object.keys(want).map((id) => [id, +boxes.find((k) => k.textContent.startsWith(T[`step.${id}`])).className.includes(' done')]))
      assert.deepEqual(got, want, JSON.stringify(status))
    }
  },
  async 'a box that is looked at does not take the work out of sight'() {
    const p = await open({ state: { running: true, action: 'install' } })
    await p.tell(plan, { kind: 'start', step: 'checks' }, { kind: 'done', step: 'checks', msg: { key: 'done.checks' } }, { kind: 'start', step: 'images' })
    const box = [...document.getElementById('canvas').all()].find((k) => k.tag === 'button' && k.textContent.includes(T['step.checks']))
    await box.do('click')
    assert(p.sees(T['doing.images']) && p.sees(T['ui.usual']) && !p.sees(T['doing.checks']), p.panel.seen)
    assert.equal(document.getElementById('caption').textContent, T['about.checks'])
    p.server.status = { phase: 'stopped' }
    await p.tell({ kind: 'done', step: 'images', msg: { key: 'done.images' } }, { kind: 'finish' })
    await p.button(T['ui.start']).do('click')
    assert.equal(document.getElementById('caption').textContent, '') // another work, another drawing
  },
  async 'something was begun from another tab: it does not close'() {
    const p = await open({ status: running, refuse: (path) => path === '/api/quit' && 409 })
    p.server.state = { running: true, action: 'upgrade' }
    await p.button(T['ui.quit'], p.bar).do('click')
    await p.tell(plan, { kind: 'start', step: 'checks' })
    assert(p.sees(T['ui.stop_run']) && !p.sees(T['ui.lost']), p.panel.seen)
  },
  async 'Stop asks first, and a double click is not an answer'() {
    const p = await open({ status: running }), stop = p.button(T['ui.stop'])
    await stop.do('click')
    assert(p.sees(T['ui.stop_about']) && p.button(T['ui.stop_sure']) && !p.server.posted.length, p.panel.seen)
    await stop.do('click', { detail: 2 })
    assert.equal(p.server.posted.length, 0)
    await stop.do('click')
    assert.equal(p.server.posted[0]?.[1].action, 'stop')
  },
  async 'stopped, it says that the data is there, and then how long a start takes'() {
    const p = await open({ status: { phase: 'stopped' } })
    assert(p.sees(T['ui.asleep_about']), p.panel.seen)
    await p.button(T['ui.start']).do('click')
    await p.tell({ kind: 'plan', steps: [{ id: 'wake' }, { id: 'open', needs: ['wake'] }] }, { kind: 'start', step: 'wake' })
    assert(p.sees(T['doing.wake']) && p.sees(T['ui.usual_start']), p.panel.seen)
  },
  async 'closed, it says that Tabularia goes on'() {
    const p = await open({ status: running })
    await p.button(T['ui.quit'], p.bar).do('click')
    assert(p.sees(T['ui.lost_on']) && p.sees(running.url) && p.sees(T['ui.lost_fix']), p.panel.seen)
  },
  async 'the password of now is asked where it is needed'() {
    const p = await open({ status: { ...running, samples: 'failed' }, options: { samples: 'small' } })
    const again = async () => {
      p.server.seq = 0
      await p.tell(plan, { kind: 'start', step: 'samples' }, { kind: 'failed', step: 'samples', problem: { code: 'samples_sign_in' } }, { kind: 'finish', problem: { code: 'samples_sign_in' } })
    }
    await p.button(T['ui.again']).do('click')
    await again()
    p.find('#now').value = 'short'
    await p.find('#now').do('input')
    p.server.refuse = () => [422, { password: { code: 'short_password', args: { min: 12 } } }]
    await p.button(T['ui.again']).do('click')
    assert(p.sees(T['problem.short_password.title'].replace('{min}', 12)) && p.find('#now').value === 'short', p.panel.seen)
    assert.equal(p.server.posted.at(-1)[1].password, 'short')
  },
  async 'an upgrade that left the colleagues out says it'() {
    const p = await open({ status: { ...running, version: '1.0.0', upgrade: state.version } })
    await p.button(T['ui.upgrade'].replace('{version}', state.version)).do('click')
    p.server.status = running
    await p.tell({ ...plan, steps: [...state.plan, { id: 'share', needs: ['open'], optional: true }] }, { kind: 'start', step: 'share' },
      { kind: 'failed', step: 'share', problem: { code: 'share_closed', detail: 'port 8099' } }, { kind: 'finish', without: ['share'] })
    assert(p.sees(T['problem.share_closed.title']) && !p.sees(T['ui.extras_fix']), p.panel.seen)
    await p.button(T['ui.share_again']).do('click')
    assert.equal(p.server.posted.at(-1)[1].action, 'share')
    assert(!p.sees(T['problem.share_closed.title']), p.panel.seen)
  },
  async 'in another network the address of the colleagues is another, and the one of here is not'() {
    const p = await open({ status: { ...running, url: 'http://10.0.0.12:8085', shared: { url: 'http://10.0.0.12:8085', port: 8085, tell: ['ui.share_plain'] } }, options: { port: 18099 } })
    assert(p.sees(T['ui.tomorrow_engine'].replace('{url}', 'http://localhost:18099')), p.panel.seen)
    const all = p.panel.textContent
    assert(all.indexOf(T['ui.share_folder']) < all.indexOf(T['ui.share_copy']), all) // the message says they can sign in
  },
  async 'the connection of the colleagues is encrypted when they are let in, not after'() {
    const p = await open({ status: running, options: { https: { kind: 'off' } } })
    assert(!p.sees(T['ui.https_off_about']), 'nobody asked for it yet')
    p.find('#https-on').checked = true
    await p.find('#https-on').do('change')
    await p.find('#team').do('change')
    assert.deepEqual(p.server.posted.at(-1)[1].https, { kind: 'on' })
    p.server.status = { ...running, url: 'https://10.0.0.12:8085', shared: { url: 'https://10.0.0.12:8085', port: 8085, https: 'on', tell: ['ui.share_own'] } }
    await p.tell({ kind: 'plan', at: new Date(0).toISOString(), steps: [{ id: 'share' }] }, { kind: 'start', step: 'share' }, { kind: 'done', step: 'share', msg: { key: 'done.share', args: { port: 8085 } } }, { kind: 'finish' })
    assert(p.sees(T['ui.share_own']) && p.find('#team').checked, p.panel.seen)
    await p.button(T['ui.share_copy']).do('click')
    assert(p.copied().endsWith(T['ui.share_message_own']), p.copied())
  },
  async 'a certificate that will not do is said where it was chosen, and nobody is let in'() {
    const p = await open({ status: running, options: { https: { kind: 'off' } }, refuse: () => [422, { https: { code: 'https_which', args: { names: '*.example.com' } } }] })
    p.find('#https-on').checked = true
    await p.find('#https-on').do('change')
    p.find('#https-company').checked = true
    await p.find('#https-company').do('change', { target: { checked: true } })
    await p.find('#https-certificate').do('change', { target: { files: [{ size: 9, text: async () => 'the first' }] } })
    await p.find('#https-key').do('change', { target: { files: [{ size: 9e6, text: async () => assert.fail('it was read') }] } })
    await p.find('#team').do('change')
    assert.deepEqual(p.server.posted.at(-1)[1].https, { kind: 'company', certificate: 'the first', key: '-', address: '' })
    assert(p.sees(`${T['problem.https_which.title']} ${T['problem.https_which.fix'].split('{')[0]}`) && !p.find('#team').disabled && !p.find('#team').checked, p.panel.seen)
    assert.equal(document.activeElement.id, 'https-address')
    await p.find('#https-address').do('input', { target: { value: 'a.example.com' } })
    assert(!p.sees(T['problem.https_which.title']))
    p.server.refuse = () => 0
    await p.button(T['ui.https_apply_open']).do('click')
    assert.equal(p.server.posted.at(-1)[1].https.address, 'a.example.com')
    await p.tell({ kind: 'plan', at: new Date(0).toISOString(), steps: [{ id: 'share' }] }, { kind: 'finish' })
    assert(!p.sees(T['ui.https_company_about']), 'it is done with, and closed')
  },
  async 'what was chosen for the connection is not forgotten when letting them in fails'() {
    const p = await open({ status: running, options: { https: { kind: 'off' } } })
    p.find('#https-on').checked = true
    await p.find('#https-on').do('change')
    const fails = [{ kind: 'plan', at: new Date(0).toISOString(), steps: [{ id: 'door' }, { id: 'share', needs: ['door'] }] }, { kind: 'start', step: 'door' }, { kind: 'failed', step: 'door', problem: { code: 'share_asleep' } }, { kind: 'finish', problem: { code: 'share_asleep' } }]
    for (let i = 0; i < 2; i++) {
      await p.find('#team').do('change')
      assert.deepEqual(p.server.posted.at(-1)[1].https, { kind: 'on' })
      await p.tell(...fails)
    }
  },
  async 'the switch asks for nothing that was not chosen: the page may be older than the connection'() {
    const p = await open({ status: running, options: { https: { kind: 'off' } } })
    await p.find('#team').do('change')
    const [, order] = p.server.posted.at(-1)
    assert(order.action === 'share' && !('https' in order), JSON.stringify(order))
  },
  async 'going back in clear, what the colleagues have to do is said before'() {
    const shared = { url: 'https://10.0.0.12:8085', port: 8085, https: 'on', tell: ['ui.share_own'] }
    const p = await open({ status: { ...running, shared }, options: { https: { kind: 'on' } } })
    assert(p.panel.textContent.includes(T['ui.https_moves']) && !p.panel.textContent.includes(T['ui.https_back']))
    p.find('#https-off').checked = true
    await p.find('#https-off').do('change')
    assert(p.panel.textContent.includes(T['ui.https_back']))
  },
  async 'what keeps the colleagues out is said before the rest'() {
    const shared = { url: 'https://a.example.com:8085', port: 8085, ip: '10.0.0.12', name: 'a.example.com', https: 'company', until: '2027-01-02T00:00:00Z', lost: true, wrong: ['ui.share_astray'], tell: ['ui.share_company'] }
    const p = await open({ status: { ...running, shared }, options: { https: { kind: 'company', name: 'a.example.com' } } })
    const all = p.panel.textContent, astray = T['ui.share_astray'].replace('{name}', 'a.example.com').replace('{ip}', '10.0.0.12')
    assert(all.includes(astray) && all.indexOf(astray) < all.indexOf(T['ui.share_steps']), all)
    assert(all.includes(T['ui.https_kept']) && p.find('#https-address').value === 'a.example.com')
    await p.button(T['ui.https_apply']).do('click')
    assert.deepEqual(p.server.posted.at(-1)[1].https, { kind: 'company', certificate: '', key: '', address: 'a.example.com' })
  },
  async 'opened again after an upgrade that fell, the password is there'() {
    const p = await open({ state: { failed: true, action: 'upgrade' }, status: { ...running, version: '1.0.0', upgrade: state.version } })
    await p.tell(plan, { kind: 'start', step: 'images' }, { kind: 'failed', step: 'images', problem: { code: 'no_network' } }, { kind: 'finish', problem: { code: 'no_network' } })
    assert(p.sees(T['ui.still_running']) && p.button(T['ui.show']), p.panel.seen)
    await p.button(T['ui.show']).do('click')
    assert(p.sees('the-first-one'), p.panel.seen)
  },
  async 'the answers to change are those of the components, when there are'() {
    for (const extras of [undefined, { git: [{ kind: 'github' }] }]) {
      const p = await open({ state: { failed: true, action: 'install' }, status: { phase: 'partial', open: true }, options: { extras } })
      await p.tell(plan, { kind: 'start', step: 'images' }, { kind: 'failed', step: 'images', problem: { code: 'no_network' } }, { kind: 'finish', problem: { code: 'no_network' } })
      assert.equal(!!p.button(T['ui.extras_fix']), !!extras, p.panel.seen)
    }
  },
  async 'once it is removed there is nothing left to do'() {
    const p = await open({ status: running, options: { name: 'tabularia' } })
    await p.button(T['ui.uninstall']).do('click')
    p.find('#sure').value = ' Tabularia '
    await p.find('#sure').do('input')
    assert(!p.button(T['ui.remove_all']).disabled)
    await p.button(T['ui.remove_all']).do('click')
    assert.equal(p.find('h1').textContent, '') // what is done is not told yet, and it is not what is still drawn
    Object.assign(p.server, { status: { phase: 'absent' } })
    await p.tell({ ...plan, steps: [{ id: 'remove' }] }, { kind: 'start', step: 'remove' }, { kind: 'done', step: 'remove', msg: { key: 'done.removed' } }, { kind: 'finish' })
    assert(p.sees(T['ui.removed']) && p.sees(T['ui.removed_next']) && !p.find('#email'), p.panel.seen)
    await p.button(T['ui.install_again']).do('click')
    assert(p.find('#email') && p.sees(T['ui.fine']), p.panel.seen)
  },
  async 'an empty Tabularia can still have the sample data'() {
    const p = await open({ status: running, options: { samples: 'none' } })
    assert(p.sees(T['ui.this_page_closes']), p.panel.seen)
    await p.button(T['ui.samples_add']).do('click')
    assert.deepEqual([p.server.posted[0][1].action, p.server.posted[0][1].samples], ['install', 'small'])
  },
  async 'with a bucket of the person\'s, what stays out of a copy is said before'() {
    const p = await open({ status: running, options: { extras: { storage: [{ bucket: 'theirs', done: 'yes' }] } } })
    assert(p.sees(T['ui.save_about_outside'].replace('{bucket}', 'theirs')) && !p.sees(T['ui.save_about']), p.panel.seen)
  },
  async 'where something is wrong there is somewhere to ask'() {
    for (const phase of ['silent', 'gone', 'partial']) {
      const p = await open({ status: { ...running, phase } })
      assert(p.sees(T['ui.help_open']), `${phase}: ${p.panel.seen}`)
    }
  },
  async 'a copy is saved, and it says where it is and what to do with it'() {
    const p = await open({ status: running })
    assert(p.sees(T['ui.save_about']) && p.sees(T['ui.save_none']), p.panel.seen)
    await p.button(T['ui.save']).do('click')
    assert.equal(p.server.posted[0][1].action, 'save')
    await p.tell({ kind: 'plan', steps: [{ id: 'copy' }] }, { kind: 'start', step: 'copy' }, { kind: 'progress', step: 'copy', current: 5e6, total: 1e7, unit: 'bytes' })
    assert(p.sees(T['doing.copy']) && p.sees('5 of 10 MB') && p.button(T['ui.stop_run']), p.panel.seen)
    p.server.state = { copies: { dir: '/home/ada/Tabularia-copies', shows: true } }
    p.server.status = { ...running, copy: { file: '/home/ada/Tabularia-copies/a.tabularia', bytes: 12e6, made: '2026-12-27T10:00:00Z', bucket: 'theirs' } }
    await p.tell({ kind: 'done', step: 'copy', msg: { key: 'done.copy', args: { size: 12 } } }, { kind: 'finish' })
    for (const said of [T['ui.saved'], '/home/ada/Tabularia-copies/a.tabularia', '12 MB', T['ui.saved_away'], T['ui.saved_secret'], T['ui.saved_outside'].replace('{bucket}', 'theirs')]) assert(p.sees(said), `${said}: ${p.panel.seen}`)
    await p.button(T['ui.folder']).do('click')
    assert.equal(p.server.posted.at(-1)[0], '/api/folder')
  },
  async 'a copy that fails or is stopped leaves Tabularia as it was'() {
    for (const code of ['copy_space', 'stopped']) {
      const p = await open({ status: running })
      await p.button(T['ui.save']).do('click')
      await p.tell({ kind: 'plan', steps: [{ id: 'copy' }] }, { kind: 'start', step: 'copy' }, { kind: code === 'stopped' ? code : 'failed', step: 'copy', problem: { code, args: { dir: '/x', free: 1, want: 2 } } }, { kind: 'finish', problem: { code, args: { dir: '/x', free: 1, want: 2 } } })
      if (code !== 'stopped') {
        assert(p.sees(T['problem.copy_space.title']) && p.sees(running.url), p.panel.seen)
        await p.button(T['ui.extras_back']).do('click')
      }
      assert(p.sees(T['ui.running_now']) && p.button(T['ui.save']), p.panel.seen)
    }
  },
  async 'before uninstalling, a copy is offered'() {
    const p = await open({ status: running })
    await p.button(T['ui.uninstall']).do('click')
    assert(p.sees(T['ui.uninstall_save']), p.panel.seen)
    const inside = p.find('.sure')
    await p.button(T['ui.save'], inside).do('click')
    assert.equal(p.server.posted.at(-1)[1].action, 'save')
  },
  async 'starting from a copy is one choice and one button'() {
    const good = (file, made) => ({ file, bytes: 5e9, made, version: '1.0.0', email: 'bob@example.com' })
    const copies = { dir: '/c', shows: true, files: [good('/c/new.tabularia', '2026-12-27T10:00:00Z'), { ...good('/c/old.tabularia', '2026-12-01T10:00:00Z'), bucket: 'theirs' }, { file: '/c/bad.tabularia', bytes: 0, made: '0001-01-01T00:00:00Z', problem: { code: 'copy_broken', args: {} } }] }
    const p = await open({ state: { copies } })
    await p.button(T['ui.from_have']).do('click')
    assert(p.sees(T['ui.from_about']) && p.sees('bob@example.com') && p.sees('4.7 GB') && p.sees('bad.tabularia') && p.sees(T['problem.copy_broken.title']) && !p.find('#email'), p.panel.seen)
    const radio = (file) => [...p.panel.all()].find((k) => k.type === 'radio' && k.value === file)
    assert(radio('/c/new.tabularia').checked && radio('/c/bad.tabularia').disabled && !p.sees('theirs'))
    await radio('/c/old.tabularia').do('change')
    assert(p.sees(T['ui.from_outside'].replace('{bucket}', 'theirs')), p.panel.seen)
    copies.files.unshift(good('/c/newer.tabularia', '2026-12-28T10:00:00Z')) // put in the folder now
    await p.pass(3000)
    assert(radio('/c/newer.tabularia') && radio('/c/old.tabularia').checked && !radio('/c/newer.tabularia').checked, 'the choice stays')
    p.server.refuse = (path) => path === '/api/run' && [422, { from: { code: 'copy_newer', args: { here: '9', version: '1' } } }]
    await p.button(T['ui.from_go']).do('click')
    assert(p.sees(T['problem.copy_newer.title']) && !p.button(T['ui.from_go']).disabled, p.panel.seen)
    p.find('#path').value = ' /elsewhere/x.tabularia '
    await p.find('#path').do('input')
    assert(!p.sees(T['problem.copy_newer.title']), p.panel.seen)
    await p.pass(3000)
    p.server.refuse = () => 0
    await p.button(T['ui.from_go']).do('click')
    assert.deepEqual([p.server.posted.at(-1)[1].action, p.server.posted.at(-1)[1].from], ['install', '/elsewhere/x.tabularia'])
    Object.assign(p.server, { state: { copies: { ...copies, from: true } }, status: running })
    await p.tell({ ...plan, steps: [...state.plan, { id: 'refill', needs: ['storage'] }] }, { kind: 'start', step: 'refill' })
    assert(p.sees(T['doing.refill']), p.panel.seen)
    await p.tell({ kind: 'done', step: 'refill', msg: { key: 'done.refill' } }, { kind: 'start', step: 'open' }, { kind: 'done', step: 'open', msg: { key: 'done.open' } }, { kind: 'finish' })
    assert(p.sees(T['ui.installed_in']) && p.sees(T['ui.first_copy']) && p.sees(T['ui.password_now']), p.panel.seen)
  },
  async 'without copies the button waits for one'() {
    const p = await open({ state: { copies: { dir: '/c', shows: false, files: null } } })
    await p.button(T['ui.from_have']).do('click')
    assert(p.button(T['ui.from_go']).disabled && p.sees('/c') && !p.button(T['ui.folder']), p.panel.seen)
    await p.button(T['ui.extras_back']).do('click')
    assert(p.find('#email') && p.sees(T['ui.fine']), p.panel.seen)
  },
  async 'what is gone comes back from a copy, or from empty'() {
    const p = await open({ status: { phase: 'gone' } })
    assert(p.button(T['ui.start_empty']), p.panel.seen)
    await p.button(T['ui.from']).do('click')
    assert(p.button(T['ui.from_go']), p.panel.seen)
  },
  async 'the file went away half way: another can be chosen'() {
    const p = await open({ state: { failed: true, action: 'install' }, status: { phase: 'partial', open: true, from: '/usb/a.tabularia' } })
    const problem = { code: 'copy_missing', args: { file: '/usb/a.tabularia' } }
    await p.tell(plan, { kind: 'start', step: 'checks' }, { kind: 'failed', step: 'checks', problem }, { kind: 'finish', problem })
    assert(p.sees(T['problem.copy_missing.title']) && !p.button(T['ui.extras_fix']), p.panel.seen)
    await p.button(T['ui.again']).do('click')
    assert.equal(p.server.posted.at(-1)[1].from, '/usb/a.tabularia')
    p.server.seq = 0
    await p.tell(plan, { kind: 'start', step: 'checks' }, { kind: 'failed', step: 'checks', problem }, { kind: 'finish', problem })
    await p.button(T['ui.from']).do('click')
    assert(p.find('#path'), p.panel.seen)
  },
  async 'once the data is back, trying again is not starting from the copy'() {
    const p = await open({ state: { copies: { dir: '/c', shows: true, files: [{ file: '/c/a.tabularia', bytes: 5e6, made: '2026-12-27T10:00:00Z', version: '1.0.0', email: 'bob@example.com' }] } } })
    await p.button(T['ui.from_have']).do('click')
    await p.button(T['ui.from_go']).do('click')
    const from = { ...plan, steps: [...state.plan, { id: 'refill', needs: ['storage'] }] }
    const missing = { code: 'samples_sign_in' }
    p.server.status = { ...running, samples: 'failed' }
    await p.tell(from, { kind: 'start', step: 'refill' }, { kind: 'done', step: 'refill', msg: { key: 'done.refill' } }, { kind: 'start', step: 'samples' }, { kind: 'failed', step: 'samples', problem: missing }, { kind: 'finish', problem: missing })
    for (const [password, refuse] of [['short', () => [422, { password: { code: 'short_password', args: { min: 12 } } }]], ['the one of now', () => 0]]) {
      p.find('#now').value = password
      await p.find('#now').do('input')
      p.server.refuse = refuse
      await p.button(T['ui.again']).do('click')
      const order = p.server.posted.at(-1)[1]
      assert.deepEqual([order.action, order.from, order.password], ['install', undefined, password])
    }
    p.server.seq = 0
    p.server.status = { ...running, samples: 'ready' }
    await p.tell(plan, { kind: 'start', step: 'samples' }, { kind: 'done', step: 'samples', msg: { key: 'done.samples' } }, { kind: 'finish' })
    assert(p.sees(T['ui.running_now']) && p.sees(T['ui.password_now']), p.panel.seen) // the one kept here is the old one
  },
  async 'stopped at the checks and opened again, the copy is still the one'() {
    const problem = { code: 'little_memory', args: { found: 1, min: 2 } }
    for (const phase of ['absent', 'gone']) {
      const p = await open({ state: { failed: true, action: 'install', copies: { dir: '/c', shows: true, from: '/c/a.tabularia', files: null } }, status: { phase } })
      await p.tell({ ...plan, steps: [...state.plan, { id: 'refill', needs: ['storage'] }] }, { kind: 'start', step: 'checks' }, { kind: 'failed', step: 'checks', problem }, { kind: 'finish', problem })
      assert(!p.find('#email') && p.sees(T['problem.little_memory.title']) && p.button(T['ui.from']), p.panel.seen)
      assert([...p.panel.all()].some((k) => k.tag === 'code' && k.textContent.includes('install --from "/c/a.tabularia"')), p.panel.textContent)
      await p.button(T['ui.again']).do('click')
      assert.equal(p.server.posted.at(-1)[1].from, '/c/a.tabularia')
    }
  },
  async 'what is told again after a reload moves nothing, what happens now does'() {
    const moved = []
    El.prototype.animate = function () { if (this.className.startsWith('node ')) moved.push(this.className); return {} }
    try {
      const at = new Date(Date.now() - 5000).toISOString(), p = await open({ state: { running: true, action: 'install' } })
      await p.tell({ ...plan, at }, { kind: 'start', step: 'checks', at }, { kind: 'failed', step: 'checks', problem: { code: 'unexpected' }, at })
      assert.deepEqual(moved, [])
      await p.tell({ kind: 'failed', step: 'images', problem: { code: 'unexpected' } })
      assert.equal(moved.length, 1)
      assert(moved[0].startsWith('node failed'), 'the state is there before the motion')
    } finally { delete El.prototype.animate }
  },
  async 'what ended before the page was opened is not feasted'() {
    El.prototype.animate = () => ({})
    try {
      const at = new Date(Date.now() - 5000).toISOString(), p = await open({ state: { running: true, action: 'install' } })
      p.server.status = { ...running, samples: 'ready' }
      await p.tell({ ...plan, at }, { kind: 'start', step: 'open', at }, { kind: 'done', step: 'open', msg: { key: 'done.open' }, at }, { kind: 'finish', at })
      assert(p.sees(T['ui.installed_in']) && !p.find('.sweep') && !document.getElementById('canvas').querySelector('.glow'), p.panel.seen)
    } finally { delete El.prototype.animate }
  },
  async 'the log opens and closes, also while it is being written'() {
    const p = await open({ state: { running: true, action: 'install' } }), log = document.getElementById('log')
    await p.tell(plan, { kind: 'start', step: 'images' }, { kind: 'log', step: 'images', line: 'pulling one' })
    const is = () => [log.firstChild.attrs['aria-expanded'], log.querySelector('pre').hidden]
    assert.deepEqual(is(), ['false', true])
    await log.firstChild.do('click')
    await p.tell({ kind: 'log', step: 'images', line: 'pulling two' })
    assert(log.seen.includes('pulling one') && log.seen.includes('pulling two'), log.seen)
    assert.deepEqual(is(), ['true', false])
    await log.firstChild.do('click')
    assert.deepEqual(is(), ['false', true])
  },
  async 'between the order and its plan the drawing stays as it was chosen'() {
    const p = await open({}), drawn = () => [...document.getElementById('canvas').children].filter((k) => k.className.startsWith('node ')).length
    p.find('#part-clickhouse').checked = true
    await p.find('#part-clickhouse').do('change')
    const chosen = drawn(), order = state.plan.map((s) => T[`step.${s.id}`])
    const names = [...document.getElementById('canvas').children].filter((k) => k.className.startsWith('node ')).map((k) => order.findIndex((name) => k.textContent.startsWith(name)))
    assert.deepEqual(names, names.toSorted((a, b) => a - b), 'the keyboard goes through them as the flow does')
    await p.find('form').do('submit')
    assert(p.server.posted.length && !p.find('#email'), p.panel.seen)
    assert.equal(drawn(), chosen)
  },
}
const { log } = console
let bad = 0
for (const [name, tell] of Object.entries(stories)) await tell().catch((e) => { bad++; log(`${name}: ${e.message}\n${e.stack.split('\n').find((l) => l.includes('page.mjs')) ?? ''}`) })
process.exit(bad)
