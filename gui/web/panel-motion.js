// The panel in motion. What app.js shows is there, right, from the first frame: here is how what
// is below makes room for it, and from where a screen comes.
import { can, pressed, move, draw } from '/motion.js'

const px = (s) => parseFloat(s) || 0
const panel = () => document.getElementById('panel')
const lit = (el) => getComputedStyle(el).opacity

// ── what opens and closes ──
const busy = new WeakMap() // what a box is doing: { stop, ghost: the picture over it, under: the one in its place, kid: one of its contents }
/** What a box is doing ends at once: also for who opens it to go somewhere in it. */
export const cut = (el) => busy.get(el)?.stop()
const head = 'summary, .want' // of a box that closes, what stays

/** How tall it is seen; 0 when it is not. */
const tall = (el) => (el?.isConnected && !el.parentElement.closest('details:not([open])') ? el.getBoundingClientRect().height : 0)
/** It is there and takes no room: what is left of it, its margin and the gap beside it, a margin takes back. */
function nothing(el) {
  const s = getComputedStyle(el), up = getComputedStyle(el.parentElement)
  el.style.height = '0px' // its padding stays, and of a fieldset the legend too
  const bare = el.getBoundingClientRect().height
  el.style.height = ''
  return { height: `${bare}px`, marginBottom: `${-bare - px(s.marginTop) - (up.display === 'flex' ? px(up.rowGap) : 0)}px`, opacity: 0 }
}
/** A picture of it, only to be looked at: it answers to nobody, and has no name to be found by. */
function picture(el) {
  const copy = el.cloneNode(true)
  for (const k of [copy, ...copy.querySelectorAll('[id], [name]')]) { k.removeAttribute('id'); k.removeAttribute('name') }
  copy.inert = true
  copy.dataset.ghost = ''
  copy.setAttribute('aria-hidden', 'true')
  return copy
}
function seen(el) {
  const now = busy.get(el), it = now?.under ?? el, high = tall(it)
  if (!high) return null
  const s = getComputedStyle(it), up = it.parentElement
  return { up, past: it.getBoundingClientRect().bottom <= Math.max(0, panel().getBoundingClientRect().top), at: [...up.children].indexOf(it), high, look: { height: `${high}px`, marginBottom: s.marginBottom, opacity: s.opacity },
    inside: now && (now.ghost ?? now.kid) && lit(now.ghost ?? now.kid), copy: picture(it), reads: [...it.querySelectorAll('pre')].map((p) => p.scrollTop) }
}

/** What `change` opens, closes or makes taller among `boxes` does so under the eyes, and pushes what
    is below. A box that is there only before or after is given by a function. What `change` gives the
    focus to does not scroll by itself. */
export function unfold(boxes, change, may = pressed) {
  const all = [boxes].flat().filter(Boolean).map((b) => (typeof b === 'function' ? b : () => b))
  if (!may()) { for (const b of all) cut(b()); return change() }
  const was = all.map((b) => [b(), seen(b())]), at = document.activeElement
  const rolls = [document.scrollingElement, panel()].map((el) => [el, el.scrollTop])
  change()
  // what it opened for is out of sight, or under the button. The body: what was pressed is made again, and has the focus back in a moment
  const to = document.activeElement, end = Math.min(innerHeight, panel().getBoundingClientRect().bottom, panel().querySelector('.go')?.getBoundingClientRect().top ?? Infinity)
  const far = to !== at && to !== document.body && to.getBoundingClientRect().bottom > end
  for (const [el] of was) cut(el)
  const now = all.map((b) => [b(), tall(b())])
  let moves = false
  now.forEach(([el, high], i) => {
    const [old, before] = was[i]
    if (Math.abs(high - (before?.high ?? 0)) < 1 || before?.past) return // scrolled away above: the browser holds still what is seen
    moves = true
    if (high && far) for (const k of before ? el.children : [el]) move(k, [{ opacity: 0 }, {}], 200) // it is there, and the panel goes to it
    else if (high) fold(el, before, high)
    else if (before.up.isConnected) leave(old, before)
  })
  if (moves) for (const [el, top] of rolls) if (el.scrollTop !== top) el.scrollTop = top // measured while it was shorter, it had moved
  if (far) to.scrollIntoView({ block: 'center', behavior: 'smooth' })
}

function begin(el, all, more) {
  const mine = { ...more, stop() {
    for (const a of all) a.cancel()
    more.ghost?.remove(); more.under?.remove(); more.end?.()
    if (busy.get(el) === mine) { busy.delete(el); el.removeAttribute('data-folds') }
  } }
  busy.set(el, mine)
  return mine
}
function fold(el, was, high) {
  const kids = [...el.children].filter((k) => !k.matches(`${head}, .hint`)), less = high < (was?.high ?? 0), ms = less ? 150 : 200
  const all = [move(el, [was?.look ?? nothing(el), { height: `${high}px` }], ms)]
  let ghost
  if (less && el.querySelector(`:scope > :is(${head})`)) { // what was inside is seen while it goes, over the box
    ghost = was.copy
    Object.assign(ghost.style, { position: 'absolute', margin: 0, top: `${el.offsetTop}px`, left: `${el.offsetLeft}px`, width: `${el.offsetWidth}px` })
    el.after(ghost)
    ghost.querySelectorAll('pre').forEach((p, i) => { p.scrollTop = was.reads[i] })
    all.push(move(ghost, [{ height: was.look.height, opacity: was.inside ?? 1 }, { height: `${high}px`, opacity: 0 }], ms))
  } else if (was) for (const k of kids) all.push(move(k, [{ opacity: was.inside ?? 0 }, {}], ms))
  el.setAttribute('data-folds', '')
  all[0].onfinish = begin(el, all, { ghost, kid: was && kids[0] }).stop
}
/** What is no longer there closes in its place. */
function leave(el, was) {
  const under = was.copy, next = was.up.children[was.at] ?? null, high = next?.offsetHeight
  was.up.insertBefore(under, next)
  const end = nothing(under)
  if (next) end.marginBottom = `${px(end.marginBottom) - next.offsetHeight + high}px` // the first of a list looks another way
  const going = move(under, [was.look, end], 150)
  going.onfinish = begin(el, [going], { under }).stop
}

/** Every «details» there will be, for who presses it with a pointer: the browser does the rest. */
export const folds = (all) => all.addEventListener('click', (e) => {
  const box = e.target.closest?.('summary')?.parentElement
  if (!box || e.defaultPrevented) return
  if (!pressed()) return cut(box)
  e.preventDefault()
  unfold(box, () => { box.open = !box.open })
})

/** The log comes up from the edge below, and what stands on it with it: its room is made at once. */
export function rise(log, sheet, change) {
  if (matchMedia('(max-width: 900px)').matches) return unfold(sheet, change) // there it is the page that grows
  const stage = log.parentElement, all = [log, log.previousElementSibling]
  const was = pressed() && { top: log.getBoundingClientRect().top, copy: !sheet.hidden && picture(sheet), at: sheet.scrollTop }
  cut(log)
  change()
  if (!was) return
  const by = was.top - log.getBoundingClientRect().top, ms = by > 0 ? 200 : 150
  if (!by) return
  const ghost = by < 0 && was.copy
  if (ghost) { log.append(ghost); ghost.scrollTop = was.at }
  stage.setAttribute('data-cut', '')
  const going = all.map((el) => move(el, [{ transform: `translateY(${by}px)` }, { transform: 'none' }], ms))
  going[0].onfinish = begin(log, going, { ghost: ghost || null, end: () => stage.removeAttribute('data-cut') }).stop
}

// ── the screens ──
/** The parts of a new screen, or some that join it, one after the other: from the right going into it, from the left coming back, or else from below. */
export function arrive(parts, way) {
  if (!can()) return
  const from = way ? `translateX(${way * 14}px)` : 'translateY(6px)'
  parts.filter((el) => !el.hidden).forEach((el, i) => move(el, [{ opacity: 0, transform: from }, { opacity: 1, transform: 'none' }], way ? 200 : 220, { delay: Math.min(i, 5) * 28, fill: 'backwards' }))
}

// ── the ticks ──
/** The face of a button changed for a moment, or went back. */
export function turned(button, done) {
  if (!button.isConnected || !pressed()) return
  if (done) draw(button.firstChild, 160)
  else move(button.firstChild, [{ opacity: 0, transform: 'scale(.8)' }, {}], 160)
}
/** The checks came: from the bones to the lines. */
export function checked(list, first, change) {
  unfold(list, change, first ? can : pressed)
  if (!first || !can()) return
  ;[...list.querySelectorAll('li')].forEach((li, i) => move(li, [{ opacity: 0, transform: 'translateY(4px)' }, {}], 200, { delay: i * 28, fill: 'backwards' }))
  const ok = list.querySelector('.ok svg')
  if (ok) draw(ok, 220)
}

/** It is over, and it went well: the tick is drawn, then a light goes over the address. */
export function crown(box) {
  if (!can()) return
  draw(box.querySelector('h1 svg'), 400)
  const link = box.querySelector('.url'), text = link.textContent
  // a window that moves on, over letters that stay
  const pane = document.createElement('span'), words = document.createElement('span')
  pane.className = 'sweep'
  pane.setAttribute('aria-hidden', 'true')
  words.textContent = text
  pane.append(words)
  const range = document.createRange()
  range.selectNodeContents(link)
  const end = range.getBoundingClientRect().width
  link.append(pane)
  const go = (el, k) => move(el, [{ transform: `translateX(${-48 * k}px)` }, { transform: `translateX(${end * k}px)` }], 500, { delay: 400, fill: 'backwards', easing: 'linear' })
  go(words, -1)
  go(pane, 1).onfinish = () => pane.remove()
}
