// What the page's motion shares. The state is always right without it: a motion is laid over
// what is there already, can be cut at any moment and leaves nothing behind.
export const ease = 'cubic-bezier(.16, 1, .3, 1)' // --ease-out of app.css
export const across = 'cubic-bezier(.45, .05, .3, 1)' // of a light that goes a long way: with the other it would be there before it is seen going

let hand = false // the last thing done here was done with a pointer, not with a key
globalThis.addEventListener?.('pointerdown', () => { hand = true }, true)
globalThis.addEventListener?.('keydown', () => { hand = false }, true)

/** Whether things may move now: somebody looks, and did not ask for stillness. */
export const can = () => !document.hidden && !!document.body.animate && !matchMedia('(prefers-reduced-motion: reduce)').matches
/** What answers a person moves for a pointer: from the keyboard it is there at once. */
export const pressed = () => hand && can()
/** An event of the run as it happens, not told again after a reload. */
export const live = (e) => can() && Date.now() - Date.parse(e.at) < 2000

/** el.animate with the page's curve. */
export const move = (el, frames, duration, more) => el.animate(frames, { duration, easing: ease, ...more })

/** Draws the lines of an icon, one after the other. */
export function draw(icon, ms) {
  const lines = [...icon.children], each = ms / (lines.length * 0.75 + 0.25) // each begins a little before the last has ended
  lines.forEach((p, i) => {
    const long = Math.ceil(p.getTotalLength()) + 3 // with some more: round ends would show as a dot
    move(p, [{ strokeDasharray: `${long} ${long}`, strokeDashoffset: long }, { strokeDasharray: `${long} ${long}`, strokeDashoffset: 0 }], each, { delay: i * each * 0.75, fill: 'backwards' })
  })
}
