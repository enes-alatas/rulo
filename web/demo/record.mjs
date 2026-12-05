// Records control-room footage from the fixture hub (never the live fleet)
// for the README demo. Run via scripts/fixture-hub.sh.
//
// Playwright's own recordVideo encodes VP8 at a fixed 1 Mbps, which smears
// text; instead each clip is a run of 2x device-pixel screenshots, assembled
// into a near-lossless H.264 file with Remotion's bundled ffmpeg.
import { chromium } from 'playwright'
import { execFileSync } from 'node:child_process'
import { readFileSync, readdirSync, writeFileSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const require = createRequire(import.meta.url)
const base = process.env.RULO_URL
const password = readFileSync(process.env.RULO_DATA_DIR + '/fixture-user-password', 'utf8').trim()
const out = new URL('./public/', import.meta.url).pathname
mkdirSync(out, { recursive: true })
const size = { width: 1280, height: 720 }
// DEMO_DPR=1 records a quick draft: each screenshot costs a quarter of the
// pixels, so the clip gets several times the frames a second.
const DPR = Number(process.env.DEMO_DPR ?? 2)
const FPS = 30

// Remotion installs the compositors for the host's platform (on Linux both
// glibc and musl); the first serves, as in render.sh.
const remotion = new URL('./node_modules/@remotion/', import.meta.url).pathname
const compositor = join(
  remotion,
  readdirSync(remotion)
    .sort()
    .find((d) => d.startsWith('compositor-')),
)
// Its ffmpeg loads the libraries beside it: Linux looks for them on
// LD_LIBRARY_PATH, macOS on DYLD_LIBRARY_PATH.
const ffmpeg = (args) =>
  execFileSync(join(compositor, 'ffmpeg'), ['-hide_banner', '-loglevel', 'error', ...args], {
    env: { ...process.env, LD_LIBRARY_PATH: compositor, DYLD_LIBRARY_PATH: compositor },
    stdio: 'inherit',
  })

// The control room names system fonts; a bare Linux box resolves them to
// DejaVu. Pin the same faces the composition uses.
const face = (family, pkg, file, weight) => {
  const b64 = readFileSync(require.resolve(`${pkg}/files/${file}`)).toString('base64')
  return `@font-face{font-family:'${family}';font-weight:${weight};font-style:normal;src:url(data:font/woff2;base64,${b64}) format('woff2')}`
}
// Nor does it have an emoji face, and a reaction chip draws an empty box
// without one. This build of Noto Color Emoji is COLRv1, which Chromium
// paints; fontsource's build carries the colour only as an SVG table,
// which Chromium does not, and its glyphs came out blank. The subsets go
// by unicode-range and are served from disk on the hub's own origin (see
// take) rather than inlined into every page.
const EMOJI_PATH = '/__demo-emoji/'
const emojiDir = join(require.resolve('@infolektuell/noto-color-emoji/package.json'), '../files/')
function emojiCSS() {
  const css = readFileSync(join(emojiDir, '../index.css'), 'utf8')
  return css.replace(/url\(\.\/files\/([^)]+\.woff2)\)/g, (_, file) => `url(${EMOJI_PATH}${file})`)
}
const fontCSS = [
  ...[400, 500, 600, 700].map((w) => face('Inter', '@fontsource/inter', `inter-latin-${w}-normal.woff2`, w)),
  ...[400, 500, 700].map((w) =>
    face('JetBrains Mono', '@fontsource/jetbrains-mono', `jetbrains-mono-latin-${w}-normal.woff2`, w),
  ),
  emojiCSS(),
  // Inter's latin subset has no arrows, and the emoji face draws ↗ as a
  // blue tile; the arrows come from the host's DejaVu instead.
  "@font-face{font-family:'Arrows';src:local('DejaVu Sans');unicode-range:U+2190-21FF}",
  ":root{--sans:'Inter','Arrows','Noto Color Emoji',sans-serif !important;--mono:'JetBrains Mono','Arrows','Noto Color Emoji',monospace !important;font-feature-settings:'cv11','ss01'}",
].join('\n')
const injectFonts = (css) => {
  const add = () => {
    const el = document.createElement('style')
    el.textContent = css
    document.head.appendChild(el)
  }
  if (document.head) add()
  else document.addEventListener('DOMContentLoaded', add)
}

// Headless Chromium draws no pointer, so a click would land with nothing on
// screen moving toward it. Draw one: an arrow that follows the mouse and a
// ring that pulses where it presses.
const injectCursor = () => {
  const add = () => {
    const c = document.createElement('div')
    c.innerHTML =
      '<svg width="22" height="26" viewBox="0 0 22 26"><path d="M2 2 L2 21 L7 16.5 L10.5 24 L14 22.5 L10.6 15 L17 15 Z" fill="#f2f1ed" stroke="#050505" stroke-width="1.6" stroke-linejoin="round"/></svg>'
    Object.assign(c.style, {
      position: 'fixed',
      left: '-40px',
      top: '-40px',
      zIndex: 2147483647,
      pointerEvents: 'none',
    })
    const ring = document.createElement('div')
    Object.assign(ring.style, {
      position: 'fixed',
      width: '34px',
      height: '34px',
      margin: '-17px 0 0 -17px',
      borderRadius: '50%',
      border: '2px solid rgba(242,241,237,0.8)',
      opacity: 0,
      zIndex: 2147483646,
      pointerEvents: 'none',
      transition: 'opacity 0.5s, transform 0.5s',
    })
    // A modal dialog sits in the top layer, above any z-index, so the
    // pointer is a popover too, raised again over each dialog that opens.
    for (const el of [ring, c]) {
      el.popover = 'manual'
      Object.assign(el.style, {
        right: 'auto',
        bottom: 'auto',
        padding: 0,
        overflow: 'visible',
        background: 'transparent',
      })
    }
    // The ring keeps its own border and the margin that centres it.
    Object.assign(c.style, { margin: 0, border: 'none' })
    document.documentElement.append(ring, c)
    const raise = () => {
      for (const el of [ring, c]) {
        if (el.matches(':popover-open')) el.hidePopover()
        el.showPopover()
      }
    }
    raise()
    const showModal = window.HTMLDialogElement.prototype.showModal
    window.HTMLDialogElement.prototype.showModal = function () {
      showModal.call(this)
      raise()
    }
    // Nor does it paint a drag image, so a dragged loop would stay put while
    // the pointer left empty-handed. Carry a copy of it under the pointer
    // instead, lifted from where it was grabbed.
    let ghost = null
    let grab = { x: 0, y: 0 }
    addEventListener(
      'dragstart',
      (e) => {
        const box = e.target.getBoundingClientRect()
        grab = { x: e.clientX - box.left, y: e.clientY - box.top }
        ghost = e.target.cloneNode(true)
        ghost.popover = 'manual'
        Object.assign(ghost.style, {
          position: 'fixed',
          margin: 0,
          padding: 0,
          border: 'none',
          background: 'transparent',
          overflow: 'visible',
          width: box.width + 'px',
          height: box.height + 'px',
          left: box.left + 'px',
          top: box.top + 'px',
          right: 'auto',
          bottom: 'auto',
          opacity: 0.85,
          pointerEvents: 'none',
        })
        document.documentElement.append(ghost)
        ghost.showPopover()
        raise()
      },
      true,
    )
    const drop = () => {
      ghost?.remove()
      ghost = null
    }
    addEventListener('dragend', drop, true)
    addEventListener('drop', drop, true)
    // a drag fires dragover, not mousemove, while the button is down
    for (const type of ['mousemove', 'dragover'])
      addEventListener(
        type,
        (e) => {
          Object.assign(c.style, { left: e.clientX - 2 + 'px', top: e.clientY - 2 + 'px' })
          if (ghost)
            Object.assign(ghost.style, { left: e.clientX - grab.x + 'px', top: e.clientY - grab.y + 'px' })
        },
        true,
      )
    addEventListener(
      'mousedown',
      (e) => {
        Object.assign(ring.style, {
          left: e.clientX + 'px',
          top: e.clientY + 'px',
          transition: 'none',
          opacity: 1,
          transform: 'scale(0.4)',
        })
        requestAnimationFrame(() =>
          Object.assign(ring.style, {
            transition: 'opacity 0.5s, transform 0.5s',
            opacity: 0,
            transform: 'scale(1)',
          }),
        )
      },
      true,
    )
  }
  if (document.documentElement) add()
  else addEventListener('DOMContentLoaded', add)
}

// The newest shown message in view, and the composer under it: the thread
// scrolls itself on Fleet, and the whole page scrolls on a loop's.
const showNewest = () => {
  window.__showNewest = (behavior) => {
    const shown = [...document.querySelectorAll('.knot')].filter((k) => k.style.display !== 'none')
    shown.at(-1)?.scrollIntoView({ block: 'nearest', behavior })
    document.querySelector('.composer')?.scrollIntoView({ block: 'end', behavior })
  }
}

// Where each page's mouse is, so a move can start from it.
const mouseAt = new WeakMap()
// Where the pointer rests when a clip starts, with no travel to get there.
async function park(page, x, y) {
  mouseAt.set(page, { x, y })
  await page.mouse.move(x, y)
}
// Carry the pointer to (x, y) over `travel` seconds, as a hand does: eased
// in and out, on a slight arc. The page draws the pointer where its mouse
// is, so the pointer, a hover and a drag all share the same frames.
const TRAVEL = 0.45
const STEPS = 16
async function moveTo(page, x, y, travel = TRAVEL) {
  const from = mouseAt.get(page)
  if (!from) return park(page, x, y)
  const dx = x - from.x
  const dy = y - from.y
  const len = Math.hypot(dx, dy) || 1
  const arc = Math.min(len * 0.08, 40)
  const ease = (u) => (u < 0.5 ? 4 * u ** 3 : 1 - (-2 * u + 2) ** 3 / 2)
  for (let i = 1; i <= STEPS; i++) {
    const u = ease(i / STEPS)
    const bow = Math.sin(Math.PI * u) * arc
    // the bow bends the run to its left, as a wrist swings
    const at = { x: from.x + dx * u - (dy / len) * bow, y: from.y + dy * u + (dx / len) * bow }
    mouseAt.set(page, at)
    await page.mouse.move(at.x, at.y)
    await sleep((travel * 1000) / STEPS)
  }
}
// Press and let go where the pointer is.
async function press(page) {
  await page.mouse.down()
  await page.mouse.up()
}
// Carry the pointer to an element, settle, then click it.
async function pointAt(page, locator) {
  const box = await locator.boundingBox()
  await moveTo(page, box.x + Math.min(box.width / 2, 60), box.y + box.height / 2)
  await page.waitForTimeout(200)
  await press(page)
  await page.waitForTimeout(200)
}
// Drag what is under the pointer's start to (x, y): pressed, carried at a
// drag's slower pace, let go.
async function dragTo(page, from, x, y) {
  const box = await from.boundingBox()
  await moveTo(page, box.x + box.width / 2, box.y + box.height / 2)
  await page.waitForTimeout(250)
  await page.mouse.down()
  await moveTo(page, x, y, 0.7)
  await page.waitForTimeout(250)
  await page.mouse.up()
}

// Scroll an element into the middle of the viewport the way a wheel would,
// not in one jump.
async function glideTo(page, locator) {
  await locator.evaluate((el) => el.scrollIntoView({ behavior: 'smooth', block: 'center' }))
  await page.waitForTimeout(1400)
}

const browser = await chromium.launch()

const login = await browser.newContext({ viewport: size })
const lp = await login.newPage()
await lp.goto(base + '/', { waitUntil: 'networkidle' })
if (await lp.isVisible('#username')) {
  await lp.fill('#username', 'admin')
  await lp.fill('#password', password)
  await lp.click('button[type=submit]')
  await lp.waitForSelector('.topbar')
}
const storageState = await login.storageState()
await login.close()

// take records one clip. The clock starts when fn is called; mark(label)
// notes the clip-relative second of a moment, and every mark lands in
// public/marks.json, which SpoolDemo.tsx cuts and pans on.
// times holds the clock a message shows in the room, by clip and mark, so
// the chat pane beside it stamps its bubble with the same minute.
// DEMO_TAKES, a comma-separated list such as "cloud", records only those
// clips and keeps every other clip's marks from the last run. The link clip
// needs the loop the create clip makes, so those two go together.
const only = process.env.DEMO_TAKES ? process.env.DEMO_TAKES.split(',') : null
const { times: lastTimes = {}, ...lastMarks } = only
  ? JSON.parse(readFileSync(out + 'marks.json', 'utf8'))
  : {}
const marks = lastMarks
const times = lastTimes
async function take(name, fn, viewport = size) {
  if (only && !only.includes(name)) return
  const ctx = await browser.newContext({ viewport, deviceScaleFactor: DPR, storageState })
  await ctx.addInitScript(injectFonts, fontCSS)
  await ctx.route(`**${EMOJI_PATH}*`, (route) =>
    route.fulfill({
      contentType: 'font/woff2',
      body: readFileSync(join(emojiDir, new URL(route.request().url()).pathname.slice(EMOJI_PATH.length))),
    }),
  )
  await ctx.addInitScript(injectCursor)
  await ctx.addInitScript(showNewest)
  const page = await ctx.newPage()
  await page.goto('about:blank')
  // A CDP screencast (or a raw CDP screenshot from a fresh session) comes
  // back at CSS pixels whatever the scale factor; Playwright's own
  // screenshot honours it, so grab those back to back.
  const frames = []
  let recording = true
  const grabbing = (async () => {
    while (recording) {
      const t = Date.now() / 1000
      const data = await page
        // a screenshot can hang on a page mid-navigation; one given up on
        // after 2s costs the clip a moment, not the whole take
        .screenshot({ type: 'jpeg', quality: 96, animations: 'allow', caret: 'initial', timeout: 2000 })
        .catch(() => null)
      if (data) frames.push({ data, t })
    }
  })()
  const t0 = Date.now() / 1000
  marks[name] = {}
  times[name] = {}
  const mark = (label) => (marks[name][label] = +(Date.now() / 1000 - t0).toFixed(2))
  mark.time = async (label, snippet) => (times[name][label] = await timeOf(page, snippet))
  await fn(page, mark)
  const tEnd = Date.now() / 1000
  recording = false
  await grabbing
  await ctx.close()

  // Drop the about:blank frames, then hold each frame until the next one
  // arrives: the concat demuxer's per-file durations give a variable-rate
  // stream that ffmpeg resamples to a constant FPS.
  const shown = frames.filter((f) => f.t >= t0)
  const dir = mkdtempSync(join(tmpdir(), `spool-demo-${name}-`))
  let list = ''
  shown.forEach((f, i) => {
    const file = join(dir, `${String(i).padStart(5, '0')}.jpg`)
    writeFileSync(file, f.data)
    const next = i + 1 < shown.length ? shown[i + 1].t : tEnd
    list += `file '${file}'\nduration ${Math.max(next - f.t, 0.001).toFixed(4)}\n`
  })
  list += `file '${join(dir, `${String(shown.length - 1).padStart(5, '0')}.jpg`)}'\n`
  writeFileSync(join(dir, 'list.txt'), list)
  ffmpeg([
    '-y',
    '-f',
    'concat',
    '-safe',
    '0',
    '-i',
    join(dir, 'list.txt'),
    '-fps_mode',
    'cfr',
    '-r',
    String(FPS),
    '-c:v',
    'libx264',
    '-preset',
    'slow',
    '-crf',
    '10',
    '-pix_fmt',
    'yuv420p',
    out + name + '.mp4',
  ])
  rmSync(dir, { recursive: true, force: true })
  console.log('recorded', name, `${shown.length} frames, ${(tEnd - t0).toFixed(1)}s`)
}

// The first-run Loops card (#733): its New loop dialog creates scout, and
// the dialog stays to tick its first wake. The fixture hub has done its
// first run, so the onboarding answers stand in for one that has not, and
// the wake ticks on cue. The loop itself is created for real: the link
// clip gives it a bot.
await take('create', async (page, mark) => {
  let woken = false
  await page.route('**/api/onboarding', (route) =>
    route.fulfill({
      json: {
        completed: false,
        harness: { done: true, reason: 'a turn authenticated' },
        surface: { done: false, reason: 'no chat surface has carried a message yet' },
        loops: woken ? { done: true } : { done: false, reason: 'no loops' },
      },
    }),
  )
  await page.goto(base + '/', { waitUntil: 'networkidle' })
  await page.waitForSelector('.pillars')
  await park(page, size.width / 2, size.height - 80)
  mark('ready')
  await page.waitForTimeout(900)
  await pointAt(page, page.locator('.pillar').getByRole('button', { name: 'New loop', exact: true }))
  const dialog = page.locator('.loop-dialog')
  await dialog.locator('#nl-name').waitFor()
  mark('dialog')
  await page.waitForTimeout(500)
  await pointAt(page, dialog.locator('#nl-name'))
  await page.keyboard.type('scout', { delay: 110 })
  await page.waitForTimeout(300)
  await pointAt(page, dialog.locator('#nl-mission'))
  mark('mission')
  await page.keyboard.type('Keep main green: watch CI, find what broke, and tell me in plain words.', {
    delay: 32,
  })
  await page.waitForTimeout(600)
  const create = dialog.getByRole('button', { name: 'Create loop' })
  mark('scroll-create')
  await glideTo(page, create)
  mark('create-click')
  await pointAt(page, create)
  await dialog.getByText('Created @scout').waitFor()
  mark('created')
  await page.waitForTimeout(1800)
  woken = true
  await dialog.getByText('@scout has woken.').waitFor()
  mark('woken')
  await page.waitForTimeout(1200)
  // Done closes the dialog, and the Loops card's tick draws in.
  await pointAt(page, dialog.getByRole('button', { name: 'Done' }))
  mark('done')
  await page.waitForTimeout(2000)
  mark('end')
})

// The first-run Chat surface card (#733): attach scout's bot, get a link
// code, and see the link and the ownership land. The fixture hub has done
// its first run and has no Telegram, so its answers stand in for one that
// has not: the composition's chat pane plays the operator's side, and the
// phases below follow its clock. Only the message at the end is real: the
// operator writes to scout again, and its event refreshes the fleet list,
// which is how the dialog learns that the link made them scout's owner.
await take('link', async (page, mark) => {
  const now = Date.now()
  let attached = false
  let phase = 'none' // waiting → linked → owned
  const tgID = 4242001
  const view = (l) => {
    if (l.name !== 'scout') return l
    const bot = attached
      ? { surface: 'telegram', has_tg_token: true, tg_bot_username: 'scout_example_bot' }
      : {}
    const owner = phase === 'owned' ? { owner_tg_user_id: tgID, owner_user: 'admin' } : {}
    return { ...l, surface: '', has_tg_token: false, tg_bot_username: '', ...bot, ...owner }
  }
  await page.route('**/api/onboarding', (route) =>
    route.fulfill({
      json: {
        completed: false,
        harness: { done: true, reason: 'a turn authenticated' },
        surface: { done: false, reason: 'no message received from the operator on telegram yet' },
        loops: { done: true },
      },
    }),
  )
  // A first run has the one loop it just created, so the dialog opens on
  // scout rather than on a fixture loop that already has its bot.
  await page.route('**/api/loops', async (route) => {
    const loops = await (await route.fetch()).json()
    await route.fulfill({ json: loops.filter((l) => l.name === 'scout').map(view) })
  })
  await page.route('**/api/loops/scout', async (route) => {
    // A token save is answered as saved but never sent: the PATCH is turned
    // into a GET, so the typed token never reaches the hub and it keeps no bot.
    if (route.request().method() === 'PATCH') attached = true
    const res = await route.fetch({ method: 'GET' })
    return route.fulfill({ json: view(await res.json()) })
  })
  await page.route('**/api/me/links/code', (route) =>
    route.fulfill({ json: { code: 'link-demo4821', expires_at: now + 15 * 60 * 1000 } }),
  )
  const person = { surface: 'telegram', id: String(tgID), username: 'operator', display: 'Operator' }
  await page.route('**/api/me/links/waiting', (route) =>
    route.fulfill({
      json: phase === 'waiting' ? [{ ...person, loop: 'scout', expires_at: now + 15 * 60 * 1000 }] : [],
    }),
  )
  await page.route('**/api/me/links', (route) =>
    route.fulfill({ json: phase === 'linked' || phase === 'owned' ? [{ ...person, created_at: now }] : [] }),
  )

  await page.goto(base + '/', { waitUntil: 'networkidle' })
  await page.waitForSelector('.pillars')
  await park(page, size.width / 2, size.height - 80)
  mark('ready')
  await page.waitForTimeout(900)
  await pointAt(page, page.getByRole('button', { name: 'Attach a bot' }))
  const dialog = page.locator('.surface-dialog')
  await dialog.waitFor()
  await page.waitForTimeout(700)
  mark('attach-click')
  await pointAt(page, dialog.getByRole('button', { name: 'Attach Telegram' }))
  await page.waitForTimeout(300)
  await pointAt(page, dialog.locator('input[type=password]'))
  await page.keyboard.type('123456789:synthetic-demo-token', { delay: 30 })
  await page.waitForTimeout(400)
  await pointAt(page, dialog.getByRole('button', { name: 'Save' }))
  await dialog.getByRole('button', { name: 'Get a link code' }).waitFor()
  mark('attached')
  await page.waitForTimeout(1200)
  await pointAt(page, dialog.getByRole('button', { name: 'Get a link code' }))
  await dialog.locator('.otp-value').waitFor()
  mark('code')
  await page.waitForTimeout(2500)
  phase = 'waiting'
  mark('sent')
  await dialog.getByText('Reply YES there').waitFor()
  await page.waitForTimeout(2500)
  phase = 'linked'
  mark('yes')
  await dialog.getByText('Linked:').waitFor()
  await page.waitForTimeout(2000)
  phase = 'owned'
  mark('again')
  const said = await page.request.post(base + '/api/loops/scout/message', {
    data: { author: 'operator', text: 'hi scout' },
  })
  if (!said.ok()) throw new Error(`link: the message to scout was refused: ${said.status()}`)
  await dialog.getByText('You are its owner.').waitFor()
  mark('owner')
  await page.waitForTimeout(3000)
  mark('end')
})

// Every loop read back healthy and contained (#1472): the fixture's faults
// (a workstation down, turns failing, sends failing, undelivered messages,
// an uncontained loop) are there to exercise the room, and a hero video
// shows a fleet working. A take that routes /api/loops itself for its own
// story takes this one out of the way, as the last route added wins.
const CALM = ['asleep', 'waking', 'busy', 'idle', 'draining', 'paused']
const asHealthy = (l) => ({
  ...l,
  state: CALM.includes(l.state) ? l.state : 'asleep',
  runtime: l.runtime === 'cloud' ? 'cloud' : 'docker',
  problems: [],
  health: 'ok',
  undelivered: 0,
  workstation_up: true,
  workstation_detail: undefined,
  down_reason: '',
})
async function healthyLoops(page) {
  await page.route('**/api/loops', async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    const res = await route.fetch()
    return route.fulfill({ response: res, json: (await res.json()).map(asHealthy) })
  })
  await page.route(/\/api\/loops\/[a-z0-9-]+$/, async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    const res = await route.fetch()
    if (!res.ok()) return route.fulfill({ response: res })
    return route.fulfill({ response: res, json: asHealthy(await res.json()) })
  })
}

// Team up (#1472): the fleet on its Teams view, with handbook's card and
// scout and watcher in no team. A new team, release, is made from + New
// team, its home channel with it, and the two circles are dragged into its
// card. handbook and its loops are made for real before the take's first
// mark; release is made by the take, and stays for the clips after it.
const HANDBOOK_TEAM = [
  'handbook',
  'Keeps the handbook true to what ships.',
  ['gardener', 'archivist', 'courier'],
]
const RELEASE = { name: 'release', description: 'Ships the weekly release.' }
await take('team-up', async (page, mark) => {
  const [name, description, loops] = HANDBOOK_TEAM
  await page.request.post(base + '/api/teams', { data: { name, description } })
  for (const loop of loops) await page.request.patch(`${base}/api/loops/${loop}`, { data: { team: name } })
  await healthyLoops(page)
  // with a team on the hub and no layout chosen, Fleet opens on Teams
  await page.goto(base + '/', { waitUntil: 'networkidle' })
  await page.waitForSelector('.team-card')
  await park(page, size.width / 2, size.height - 80)
  mark('ready')
  await page.waitForTimeout(1200)
  await pointAt(page, page.getByRole('button', { name: '+ New team' }))
  const dialog = page.getByRole('dialog', { name: 'New team' })
  await dialog.waitFor()
  mark('dialog')
  await page.waitForTimeout(500)
  // the home channel follows the name
  await pointAt(page, dialog.locator('#team-new-name'))
  await page.keyboard.type(RELEASE.name, { delay: 70 })
  await page.waitForTimeout(300)
  await pointAt(page, dialog.locator('#team-new-description'))
  await page.keyboard.type(RELEASE.description, { delay: 25 })
  await page.waitForTimeout(600)
  mark('create-click')
  await pointAt(page, dialog.getByRole('button', { name: 'Create', exact: true }))
  const card = page.locator('.team-card', { has: page.locator('h2', { hasText: RELEASE.name }) })
  await card.waitFor()
  mark('created')
  await page.waitForTimeout(900)
  for (const loop of ['scout', 'watcher']) {
    const target = await card.boundingBox()
    await dragTo(
      page,
      page.getByRole('button', { name: new RegExp(`^${loop}: `) }),
      target.x + target.width * 0.55,
      target.y + target.height * 0.62,
    )
    await card.getByRole('button', { name: new RegExp(`^${loop}: `) }).waitFor()
    mark(`moved-${loop}`)
    await page.waitForTimeout(700)
  }
  // the pointer moves off, and the cards rest with every loop in a team
  await moveTo(page, size.width * 0.72, size.height * 0.78)
  mark('teamed')
  await page.waitForTimeout(2600)
  mark('end')
})

// A thread staged to run live: the messages a chat pane will show arriving
// are hidden when the clip starts, and each comes back on cue, so the room
// and the drawn chat beside it move together. The fixture holds the
// messages already; this only decides when they appear.
const hide = (page, snippets) =>
  page.evaluate((snippets) => {
    for (const knot of document.querySelectorAll('.knot')) {
      if (snippets.some((t) => knot.textContent.includes(t))) knot.style.display = 'none'
    }
    window.__showNewest('instant')
  }, snippets)
// The clock on the message holding snippet, as its header shows it.
const timeOf = (page, snippet) =>
  page.evaluate((snippet) => {
    const knot = [...document.querySelectorAll('.knot')].find((k) => k.textContent.includes(snippet))
    return knot?.querySelector('.who')?.textContent.match(/\d\d:\d\d\s?[AP]M/)?.[0] ?? ''
  }, snippet)
const reveal = (page, snippet) =>
  page.evaluate((snippet) => {
    for (const knot of document.querySelectorAll('.knot')) {
      if (knot.textContent.includes(snippet)) knot.style.display = ''
    }
    window.__showNewest('smooth')
  }, snippet)
// The team's home channel (#1472), beside the Telegram group that carries
// it: the operator asks scout, scout asks watcher, watcher answers scout and
// scout answers the operator. The channel is the one team-up made; the
// exchange is served in place of its messages, a minute apart up to now,
// each revealed on the cue the composition's chat pane shows it. Recorded
// at the size of the window it plays in, so it shows at 1:1.
const THREAD = [
  { author: 'rana', text: "@scout is Friday's release still on?" },
  { author: 'scout', text: "@watcher is the nightly green? Friday's cut needs it." },
  { author: 'watcher', text: '@scout green since 9d0e77c, three nights running.' },
  { author: 'scout', text: '@rana yes, Friday is on: the calendar holds and the nightly is green.' },
]
await take(
  'release',
  async (page, mark) => {
    await healthyLoops(page)
    const ids = Object.fromEntries(
      (await (await page.request.get(base + '/api/loops')).json()).map((l) => [l.name, l.id]),
    )
    const now = Date.now()
    const messages = THREAD.map(({ author, text }, i) => ({
      id: 990100 + i,
      ts: now - (THREAD.length - i) * 60_000,
      ...(ids[author]
        ? { origin: 'loop', from_loop_id: ids[author] }
        : { origin: 'telegram-group', tg_chat_id: -1002000000003, tg_message_id: 5100 + i }),
      author,
      text,
      mentions: [],
      // each line is to the loop it names first, and reached it
      delivered_to: [ids[text.match(/^@(\S+)/)[1]]].filter(Boolean),
      conversation: 'group',
      channel: RELEASE.name,
      mirror: 'mirrored',
    })).reverse()
    await page.route(`**/api/channels/${RELEASE.name}/messages*`, (route) =>
      route.request().method() === 'GET' ? route.fulfill({ json: messages }) : route.continue(),
    )
    await page.goto(`${base}/channels/${RELEASE.name}`, { waitUntil: 'networkidle' })
    await page.waitForSelector('.knot')
    for (const [i, { text }] of THREAD.entries()) await mark.time(`line${i}`, text)
    await hide(
      page,
      THREAD.map((m) => m.text),
    )
    await page.waitForTimeout(400)
    mark('ready')
    for (const [i, { text }] of THREAD.entries()) {
      await page.waitForTimeout(i === 0 ? 900 : 2300)
      await reveal(page, text)
      mark(`line${i}`)
    }
    await page.waitForTimeout(2800)
    mark('end')
  },
  { width: 1098, height: 750 },
)

// The report beat: watcher's own timeline, beside the Telegram DM it opens
// with its owner. The room does not draw an owner DM's text, so what shows
// here is the loop's side of it: the tick, its reasoning and the
// send_message call that asks, the owner's answer arriving, and the call
// that reacts to it. The fixture's watcher has no transcript, so the turn is
// served in place of its events.
const REPORT = {
  reason: 'Reverting is the owner',
  reply: 'Yes, revert at 09:00',
}
await take(
  'report',
  async (page, mark) => {
    const now = Date.now()
    const at = (sec) => now - 90_000 + sec * 1000
    const utc = new Date(now).toISOString().slice(0, 16).replace('T', ' ')
    const event = (id, sec, type, payload, turn) => ({
      id,
      loop_id: 'watcher',
      session_id: 'demo-session',
      turn_id: turn,
      ts: at(sec),
      type,
      subtype: '',
      payload: JSON.stringify(payload),
    })
    const assistant = (content) => ({ message: { content } })
    const send = (id, input) => ({ type: 'tool_use', name: 'mcp__spool__send_message', id, input })
    const result = (ms, cost, inTok, outTok) => ({
      total_cost_usd: cost,
      duration_ms: ms,
      is_error: false,
      usage: { input_tokens: inTok, output_tokens: outTok },
    })
    const events = [
      event(
        990001,
        0,
        'envelope',
        { trigger: 'tick', text: `[tick · ${utc} UTC · fixed]\n\nContinue working toward your mission.` },
        't1',
      ),
      event(
        990002,
        6,
        'assistant',
        assistant([
          {
            type: 'text',
            text: "Nightly broke again at the same fixture. The change it belongs to is still open and the operator is chasing its author. Reverting is the owner's call, so I am asking rather than reverting.",
          },
          send('toolu_demo_1', { destination: 'owner_dm', text: 'Nightly broke again at the same fixture…' }),
        ]),
        't1',
      ),
      event(990003, 7, 'result', result(7400, 0.0131, 5120, 214), 't1'),
      event(
        990004,
        40,
        'envelope',
        {
          trigger: 'message',
          text: `[message from @operator via telegram · owner_dm · ref:212 · ${utc} UTC]\n\nYes, revert at 09:00 if it is still red.`,
        },
        't2',
      ),
      event(
        990005,
        43,
        'assistant',
        assistant([send('toolu_demo_2', { destination: 'owner_dm', react: '👍', reply_to: 'ref:212' })]),
        't2',
      ),
      event(990006, 44, 'result', result(3100, 0.0174, 5390, 41), 't2'),
    ]
    await healthyLoops(page)
    await page.route('**/api/loops/watcher/events*', (route) => route.fulfill({ json: events }))
    await page.goto(base + '/loops/watcher', { waitUntil: 'networkidle' })
    await page.waitForSelector('.knot')
    const show = (ids, display) =>
      page.evaluate(
        ([ids, display]) => {
          for (const id of ids) {
            const knot = document.querySelector(`.knot[data-entry-id="${id}"]`)
            if (knot) knot.style.display = display
          }
        },
        [ids, display],
      )
    await mark.time('ask', REPORT.reason)
    await mark.time('reply', REPORT.reply)
    await show([990002, 990003, 990004, 990005, 990006], 'none')
    await page.waitForTimeout(400)
    mark('ready')
    await page.waitForTimeout(1600)
    await show([990002, 990003], '')
    mark('ask')
    await page.waitForTimeout(2800)
    await show([990004], '')
    mark('reply')
    await page.waitForTimeout(1200)
    await show([990005, 990006], '')
    mark('react')
    await page.waitForTimeout(3000)
  },
  { width: 1098, height: 750 },
)

// The cloud clip (#1126), a video of its own: New loop picks the cloud
// runtime, and the loop's page says where it runs as its first answer
// lands. The fixture hub has no cloud setup and can start no cloud session,
// so its answers stand in: Settings → Cloud reads green, and the loop is
// created on this hub as a bare one, so every card on its page has a hub
// behind it, then reads as cloud everywhere the page asks. Its first turn
// is served in place of its events, and its own stream is shut, so the
// fixture's fake turn never shows.
const CLOUD = {
  name: 'triage',
  mission:
    'Triage new issues on the handbook: label them, link duplicates, and tell me which need a decision.',
  answer: 'Four new issues since yesterday.',
}
// Settings → Cloud as a hub set up for cloud loops answers it, every step
// green, with synthetic values throughout.
const cloudSettings = (now) => ({
  listener: { on: true, addr: '127.0.0.1:8392', from_flag: false },
  address: 'https://spool.example.com',
  check: { state: 'ok', checked_at: now - 36e5 },
  account: { set: true, cli: true, check: { state: 'ok', checked_at: now - 36e5 } },
  environment: {
    id: 'env_01demo',
    name: 'spool-loops',
    allowlist: 'spool.example.com\ngithub.com',
    not_applied: [],
    digest: 'demo',
    confirmed: true,
    confirmed_at: now - 36e5,
  },
})
// The loop read back as the cloud loop it stands in for.
const asCloud = (l) =>
  l.name === CLOUD.name
    ? {
        ...l,
        runtime: 'cloud',
        workstation_up: true,
        down_reason: undefined,
        workstation_detail: undefined,
        cloud_session_url: 'https://claude.ai/code/session_01demo',
        problems: [],
      }
    : l
await take('cloud', async (page, mark) => {
  const now = Date.now()
  await page.route('**/api/settings/cloud', (route) =>
    route.request().method() === 'GET' ? route.fulfill({ json: cloudSettings(now) }) : route.continue(),
  )
  await page.route('**/api/loops', async (route) => {
    const req = route.request()
    if (req.method() === 'POST') {
      const body = JSON.parse(req.postData())
      const res = await route.fetch({ postData: JSON.stringify({ ...body, runtime: 'bare' }) })
      return route.fulfill({ response: res, json: asCloud(await res.json()) })
    }
    const res = await route.fetch()
    return route.fulfill({ response: res, json: (await res.json()).map(asCloud) })
  })
  await page.route(`**/api/loops/${CLOUD.name}`, async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    const res = await route.fetch()
    return route.fulfill({ response: res, json: asCloud(await res.json()) })
  })
  await page.route(`**/api/loops/${CLOUD.name}/stream*`, (route) => route.abort())
  const utc = new Date(now).toISOString().slice(0, 16).replace('T', ' ')
  const event = (id, sec, type, payload) => ({
    id,
    loop_id: CLOUD.name,
    session_id: 'demo-cloud-session',
    turn_id: 'c1',
    ts: now + sec * 1000,
    type,
    subtype: '',
    payload: JSON.stringify(payload),
  })
  const events = [
    event(991001, 0, 'envelope', {
      trigger: 'tick',
      text: `[tick · ${utc} UTC · first wake]\n\nContinue working toward your mission.`,
    }),
    event(991002, 20, 'assistant', {
      message: {
        content: [
          {
            type: 'text',
            text: `${CLOUD.answer} I labelled three and linked #212 as a duplicate of #198. #215 asks whether the install page should cover Windows: that one is your call.`,
          },
          {
            type: 'tool_use',
            name: 'mcp__spool__send_message',
            id: 'toolu_demo_cloud',
            input: { destination: 'control_room', text: `${CLOUD.answer}…` },
          },
        ],
      },
    }),
    event(991003, 22, 'result', {
      cost_estimated: true,
      turn_cost_usd: 0.0386,
      duration_ms: 21400,
      is_error: false,
      usage: { input_tokens: 6240, output_tokens: 318 },
    }),
  ]
  await page.route(`**/api/loops/${CLOUD.name}/events*`, (route) => route.fulfill({ json: events }))

  await page.goto(base + '/new', { waitUntil: 'networkidle' })
  await page.locator('#nl-name').waitFor()
  await park(page, size.width / 2, size.height - 80)
  mark('ready')
  await page.waitForTimeout(500)
  await pointAt(page, page.locator('#nl-name'))
  await page.keyboard.type(CLOUD.name, { delay: 110 })
  await page.waitForTimeout(300)
  await pointAt(page, page.locator('#nl-mission'))
  await page.keyboard.type(CLOUD.mission, { delay: 32 })
  await page.waitForTimeout(400)
  const runtime = page.getByLabel('Runtime')
  mark('scroll-runtime')
  await glideTo(page, runtime)
  await pointAt(page, runtime)
  await runtime.selectOption('cloud')
  mark('cloud')
  await page.waitForTimeout(2200)
  const create = page.getByRole('button', { name: 'Create loop' })
  await glideTo(page, create)
  mark('create-click')
  await pointAt(page, create)
  mark('created')
  // A new cloud loop's page opens on its setup walk (#1183). The clip is
  // about where the loop runs, not its setup, so the operator closes the
  // walk, and the video cuts from the click on Create to the page behind
  // it, 'created' to 'page' (#1329). The answer stays hidden till its beat.
  await page.waitForURL(new RegExp(`/loops/${CLOUD.name}(\\?setup=?)?$`))
  await page.waitForSelector('.knot')
  await page.evaluate(() => {
    for (const id of [991002, 991003]) {
      const knot = document.querySelector(`.knot[data-entry-id="${id}"]`)
      if (knot) knot.style.display = 'none'
    }
  })
  const walk = page.locator('dialog.cloud-setup')
  const walking = await walk
    .waitFor({ timeout: 3000 })
    .then(() => true)
    .catch(() => false)
  if (walking) {
    await pointAt(page, walk.locator('.panel-head').getByRole('button', { name: 'Close' }))
    await walk.waitFor({ state: 'hidden' })
    await moveTo(page, size.width / 2, size.height - 80)
  }
  mark('page')
  await page.waitForTimeout(1200)
  const card = page.locator('.side-panel', { has: page.getByRole('heading', { name: 'Workstation' }) })
  await card.evaluate((el) => el.scrollIntoView({ behavior: 'smooth', block: 'center' }))
  mark('workstation')
  await page.waitForTimeout(2400)
  await page.evaluate(() => {
    for (const id of [991002, 991003]) {
      const knot = document.querySelector(`.knot[data-entry-id="${id}"]`)
      if (knot) knot.style.display = ''
    }
  })
  mark('answer')
  await page.waitForTimeout(3500)
  mark('end')
})
// The cloud clip's second take: triage in a channel with a contained loop,
// handbook, on its own page, beside the Telegram group that carries it. The
// operator asks triage there, triage hands the page question to gardener,
// and gardener answers. The fixture has no such channel and no cloud loop,
// so the channel, its rooms and its messages are served; the messages take
// their shape from the fixture's docs channel. It needs the loop the cloud
// clip makes, so DEMO_TAKES names the two together.
const HANDBOOK = [
  'anything on the handbook that needs me',
  '#215 wants Windows on the install page',
  'add a Windows section today',
]
await take(
  'cloud-talk',
  async (page, mark) => {
    const now = Date.now()
    const withBot = (l) =>
      l.name === CLOUD.name
        ? { ...asCloud(l), surface: 'telegram', has_tg_token: true, tg_bot_username: 'triage_example_bot' }
        : l
    await page.route('**/api/settings/cloud', (route) =>
      route.request().method() === 'GET' ? route.fulfill({ json: cloudSettings(now) }) : route.continue(),
    )
    await page.route('**/api/loops', async (route) => {
      const res = await route.fetch()
      return route.fulfill({ response: res, json: (await res.json()).map(withBot) })
    })
    await page.route(`**/api/loops/${CLOUD.name}`, async (route) => {
      const res = await route.fetch()
      return route.fulfill({ response: res, json: withBot(await res.json()) })
    })
    await page.route(`**/api/loops/${CLOUD.name}/stream*`, (route) => route.abort())
    const room = {
      surface: 'telegram',
      room_id: '-1002000000003',
      title: 'Handbook',
      channel: 'handbook',
      first_seen_at: now - 864e5,
      bound_at: now - 864e5,
    }
    for (const loop of [CLOUD.name, 'gardener'])
      await page.route(`**/api/loops/${loop}/rooms`, (route) => route.fulfill({ json: [room] }))
    await page.route('**/api/channels', async (route) => {
      if (route.request().method() !== 'GET') return route.continue()
      const res = await route.fetch()
      const handbook = {
        name: 'handbook',
        description: 'The handbook repo: new issues, and who takes them.',
        created_at: now - 864e5,
        loops: ['gardener', CLOUD.name],
      }
      return route.fulfill({ response: res, json: [...(await res.json()), handbook] })
    })
    await page.route('**/api/channels/handbook/messages*', async (route) => {
      if (route.request().method() !== 'GET') return route.continue()
      const docs = await (await route.fetch({ url: base + '/api/channels/docs/messages?limit=100' })).json()
      const fromLoop = docs.find((m) => m.from_loop_id)
      const fromPerson = docs.find((m) => !m.from_loop_id)
      const at = (i) => now - (HANDBOOK.length - i) * 60_000
      // Only the fields every message has: a template's poll, reactions or
      // reply would ride along otherwise.
      const line = ({ origin, author, from_loop_id, mirror }, i, fields) => ({
        origin,
        author,
        from_loop_id,
        mirror,
        id: 992001 + i,
        ts: at(i),
        conversation: 'handbook',
        ...fields,
      })
      // Newest first, as the hub lists them.
      return route.fulfill({
        json: [
          line(fromPerson, 0, {
            origin: 'telegram-group',
            text: `@${CLOUD.name} ${HANDBOOK[0]}?`,
            mentions: [CLOUD.name],
            delivered_to: [CLOUD.name],
          }),
          line(fromLoop, 1, {
            origin: 'loop',
            author: CLOUD.name,
            from_loop_id: CLOUD.name,
            text: `One: ${HANDBOOK[1]}. @gardener is that page yours?`,
            mentions: ['gardener'],
            delivered_to: ['gardener'],
          }),
          line(fromLoop, 2, {
            origin: 'loop',
            author: 'gardener',
            from_loop_id: 'gardener',
            text: `Mine. I'll ${HANDBOOK[2]} and link it on #215.`,
            mentions: [],
            delivered_to: [],
          }),
        ].reverse(),
      })
    })
    await page.goto(base + `/loops/${CLOUD.name}?channel=handbook`, { waitUntil: 'networkidle' })
    await page.waitForSelector('.knot')
    for (const [i, snippet] of HANDBOOK.entries()) await mark.time(`line${i}`, snippet)
    await hide(page, HANDBOOK)
    await page.waitForTimeout(400)
    mark('ready')
    for (const [i, snippet] of HANDBOOK.entries()) {
      await page.waitForTimeout(i === 0 ? 800 : 2400)
      await reveal(page, snippet)
      mark(`line${i}`)
    }
    await page.waitForTimeout(3000)
  },
  { width: 1098, height: 750 },
)

// The prompts.chat import (#1326, ADR-0063): New loop takes a bot's page
// and fills its form, then a team's page and makes the team. The fixture
// hub can't reach prompts.chat, so the hub's drafts are served, after a
// pause as long as a fetch. They are the real bot and team at these
// addresses, as a hub answered them once (drafts/), so what the video
// pastes is an address a viewer can import. The team is the one the Find
// beat opens. It is created for real, so its channel and its loops are
// the hub's own; the fixture hub runs them bare, so Fleet reads them back
// as the contained loops a hub with docker would make. The fixture loops
// with a problem open, and its uncontained one, are left off Fleet here:
// their red rows belong to the main video's story, not this one.
const drafts = new URL('./drafts/', import.meta.url).pathname
const BOT = {
  url: 'https://prompts.chat/bots/cmw1v3sdl000iku08cwqfm4zu_dead-code-detector',
  draft: JSON.parse(readFileSync(drafts + 'dead-code-detector.json', 'utf8')),
}
const TEAM = {
  path: '/bots/teams/approval-gated-build',
  team: JSON.parse(readFileSync(drafts + 'approval-gated-build.json', 'utf8')),
}
TEAM.url = 'https://prompts.chat' + TEAM.path
// prompts.chat itself, where the bots and teams come from: its bot list,
// then its team list and one team's page. These takes are the live site,
// so they read as the site does on the day they are recorded. Its cookie
// notice is declined and its sponsored card taken out before a mark, since
// the video advertises nothing. A page of the site is settled before its
// mark: a frame grabbed while it loads is stamped when the grab began,
// not when the page it shows arrived.
async function settle(page) {
  await page
    .getByRole('button', { name: 'Reject' })
    .click({ timeout: 4000 })
    .catch(() => {})
  await page
    .getByRole('button', { name: 'Yes, reject' })
    .click({ timeout: 2000 })
    .catch(() => {})
  await page.evaluate(() => {
    for (const ad of document.querySelectorAll('.sf-widget')) ad.style.display = 'none'
  })
  await page.waitForTimeout(1500)
}
await take('prompts-chat-bots', async (page, mark) => {
  // The room is dark, and so is the site in a dark browser.
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.goto('https://prompts.chat/bots', { waitUntil: 'networkidle', timeout: 45000 })
  await settle(page)
  await park(page, size.width / 2, size.height - 80)
  mark('ready')
  await page.waitForTimeout(1200)
  await page.mouse.wheel(0, 120)
  await page.waitForTimeout(2200)
  mark('end')
})
await take('prompts-chat-teams', async (page, mark) => {
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.goto('https://prompts.chat/bots/teams', { waitUntil: 'networkidle', timeout: 45000 })
  await settle(page)
  await park(page, size.width / 2, size.height - 80)
  mark('ready')
  await page.waitForTimeout(900)
  // The team's name opens its page: the address the import takes.
  await pointAt(page, page.locator(`a.font-semibold[href="${TEAM.path}"]`))
  mark('click')
  await page.waitForURL('**/bots/teams/*')
  await page.waitForLoadState('networkidle')
  await settle(page)
  mark('team')
  await page.waitForTimeout(3000)
  mark('end')
})

// The hub's answer to an import, a moment late, as a fetch from prompts.chat is.
const served = (json) => async (route) => {
  await sleep(1100)
  return route.fulfill({ json })
}
// Opens the import, pastes address into it and presses Import.
async function importFrom(page, mark, address) {
  await page.waitForTimeout(700)
  await pointAt(page, page.locator('.import-open'))
  await page.locator('#nl-import').waitFor()
  mark('open')
  await page.waitForTimeout(700)
  // Pasted in one go, as an operator copies it from the site.
  await page.keyboard.insertText(address)
  await page.waitForTimeout(1100)
  await pointAt(page, page.getByRole('button', { name: 'Import', exact: true }))
  mark('import')
}
await take('import-bot', async (page, mark) => {
  await page.route('**/api/import/prompts-chat?*', served(BOT.draft))
  // The fixture hub's default login is signed out; a hub that runs loops has it signed in.
  await page.route('**/api/claude-logins', async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    const res = await route.fetch()
    const { logins } = await res.json()
    return route.fulfill({ response: res, json: { logins: logins.map((l) => ({ ...l, signed_in: true })) } })
  })
  // The bot leaves its runtime to the hub, and a hub with docker defaults to it.
  await page.route('**/api/settings', async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    const res = await route.fetch()
    return route.fulfill({ response: res, json: { ...(await res.json()), default_runtime: 'docker' } })
  })
  await page.goto(base + '/new', { waitUntil: 'networkidle' })
  await page.locator('.import-open').waitFor()
  await park(page, size.width / 2, size.height - 80)
  mark('ready')
  await importFrom(page, mark, BOT.url)
  await page.waitForFunction((name) => document.querySelector('#nl-name')?.value === name, BOT.draft.name)
  mark('filled')
  await page.waitForTimeout(2200)
  const hints = page.locator('.egress-hints')
  await glideTo(page, hints)
  mark('egress')
  await page.waitForTimeout(800)
  // The bot's last connector is added: its row turns to allowed.
  const hint = hints.locator('li').last()
  await pointAt(page, hint.getByRole('button', { name: 'Add' }))
  await hint.locator('.egress-hint-allowed').waitFor()
  mark('added')
  await page.waitForTimeout(2000)
  mark('end')
})
await take('import-team', async (page, mark) => {
  await page.route('**/api/import/prompts-chat/team?*', served(TEAM.team))
  const names = TEAM.team.loops.map((l) => l.name)
  const contained = (l) =>
    names.includes(l.name)
      ? { ...l, runtime: 'docker', workstation_up: true, down_reason: undefined, problems: [] }
      : l
  await page.route('**/api/loops', async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    const res = await route.fetch()
    const healthy = (l) =>
      names.includes(l.name) || (l.problems.length === 0 && !l.undelivered && l.runtime !== 'bare')
    return route.fulfill({ response: res, json: (await res.json()).filter(healthy).map(contained) })
  })
  await page.goto(base + '/new', { waitUntil: 'networkidle' })
  await page.locator('.import-open').waitFor()
  await park(page, size.width / 2, size.height - 80)
  mark('ready')
  await importFrom(page, mark, TEAM.url)
  await page.locator('.team-preview').waitFor()
  mark('preview')
  await page.waitForTimeout(2400)
  await pointAt(page, page.locator('.team-loop-mission summary').nth(1))
  mark('mission')
  await page.waitForTimeout(2600)
  const create = page.getByRole('button', { name: /^Create the team and its 3 loops/ })
  await glideTo(page, create)
  mark('create-click')
  await pointAt(page, create)
  // Create lands on Fleet's Teams view, on the new team's card (#1559);
  // 'channel' marks the landing, as it did when Create opened the channel.
  const card = page.locator('.team-card', { has: page.locator('h2', { hasText: TEAM.team.channel }) })
  await card.waitFor()
  await moveTo(page, size.width - 120, size.height / 2)
  mark('channel')
  await page.waitForTimeout(3200)
  mark('fleet')
  await page.waitForTimeout(900)
  await glideTo(page, card.locator('.orb').first())
  await page.waitForTimeout(2600)
  mark('end')
})

// The docs site's home page (#1693): one team at work on its Teams view,
// each loop's circle opened in turn to what it is doing, then back to the
// team. The loops read back busy on one release, as a team mid-task does;
// the clip runs muted and loops beside the home page's opening text.
const SLOW = Number(process.env.DEMO_SLOW ?? 1)
const AT_WORK = {
  gardener: { state: 'busy', doing: 'updating the install page for 0.9' },
  archivist: { state: 'busy', doing: 'writing the 0.9 changelog from merged PRs' },
  courier: { state: 'asleep', doing: 'waiting on the install page to announce 0.9' },
}
const atWork = (l) => ({ ...asHealthy(l), status: 'active', ...(AT_WORK[l.name] ?? {}) })
await take('home', async (page, mark) => {
  const [name, description, loops] = HANDBOOK_TEAM
  await page.request.post(base + '/api/teams', { data: { name, description } })
  for (const loop of loops) await page.request.patch(`${base}/api/loops/${loop}`, { data: { team: name } })
  await page.route('**/api/loops', async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    const res = await route.fetch()
    // only the team, so the view is its card alone
    const team = (await res.json()).filter((l) => loops.includes(l.name))
    return route.fulfill({ response: res, json: team.map(atWork) })
  })
  await page.goto(base + '/', { waitUntil: 'networkidle' })
  // The circle's open and close glides run slower and evenly here: at the
  // room's own pace they are a few frames of a looping clip, a jump rather
  // than a move. Closing eases out as well as in, so it settles into place.
  //
  // The open circle sits in the middle of the clip, not of the window:
  // scripts/site-video.sh crops 820×520 at (100, 60), centred on (510, 320).
  // The glide measures from the window's middle, so that reads the same.
  await page.addStyleTag({ content: '.orb-focus .orb-big { translate: -130px -40px }' })
  await page.evaluate(() => {
    Object.defineProperty(window, 'innerWidth', { get: () => 1020 })
    Object.defineProperty(window, 'innerHeight', { get: () => 640 })
    const animate = window.Element.prototype.animate
    window.Element.prototype.animate = function (frames, options) {
      if (!this.closest('dialog.orb-focus') || typeof options !== 'object')
        return animate.call(this, frames, options)
      const closing = options.fill === 'forwards'
      return animate.call(this, frames, {
        ...options,
        duration: options.duration * 2.2,
        ...(closing && { easing: 'cubic-bezier(0.45, 0, 0.25, 1)' }),
      })
    }
  })
  // DEMO_SLOW=n plays the take n times slower than life, animations, pointer
  // and pauses alike, so a capture that manages a few frames a second
  // still gets n times the frames of every move; scripts/site-video.sh
  // plays it back n times faster. The marks are the slowed clock's.
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('Animation.enable')
  await cdp.send('Animation.setPlaybackRate', { playbackRate: 1 / SLOW })
  const wait = (ms) => page.waitForTimeout(ms * SLOW)
  await page.getByRole('button', { name: 'Teams', exact: true }).click()
  const card = page.locator('.team-card', { has: page.locator('h2', { hasText: name }) })
  await card.waitFor()
  await park(page, size.width * 0.8, size.height - 60)
  mark('ready')
  await wait(1600)
  for (const loop of loops) {
    const box = await card.getByRole('button', { name: new RegExp(`^${loop}: `) }).boundingBox()
    await moveTo(page, box.x + box.width / 2, box.y + box.height / 2, TRAVEL * SLOW)
    await wait(200)
    await press(page)
    await page.locator('dialog.orb-focus').waitFor()
    await wait(200)
    await moveTo(page, size.width * 0.8, size.height - 60, 0.5 * SLOW)
    mark(`focus-${loop}`)
    await wait(2600)
    // Closed by a click beside it, where the pointer waits: an Escape close
    // hands focus back to the circle as a keyboard focus, which grows it to
    // its name peek just as it lands.
    await page.mouse.click(size.width * 0.8, size.height - 60)
    await page.locator('dialog.orb-focus').waitFor({ state: 'detached' })
    await page.evaluate(() => document.activeElement?.blur())
    await wait(700)
  }
  mark('end')
})

// The docs site's Quick start (#1698): the setup page's three cards done in
// turn, in one clip beside steps 3 to 5. The fixture hub has done its first
// run and is bare, so its answers stand in for a docker hub that has not:
// no Claude login, then one; no loops, then the one the take creates; no
// bot, then a token saved. Only the loop is created for real. It is named
// lookout, since a full `make demo` already has the create take's scout, and
// it is deleted at the end, so the hub is left as it was found. DEMO_SLOW
// paces it as it does the home clip.
await take('setup', async (page, mark) => {
  const now = Date.now()
  let signedIn = false
  let loops = 'none' // first-turn → done
  let attached = false
  let linked = false
  await page.route('**/api/settings', async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    const settings = await (await route.fetch()).json()
    await route.fulfill({ json: { ...settings, default_runtime: 'docker', claude_token_set: signedIn } })
  })
  await page.route('**/api/claude-logins', (route) =>
    route.fulfill({
      json: { logins: [{ name: 'default', signed_in: signedIn, default: true, created_at: now }] },
    }),
  )
  await page.route('**/api/onboarding', (route) =>
    route.fulfill({
      json: {
        completed: false,
        harness: signedIn
          ? { done: true, reason: 'a turn authenticated' }
          : { done: false, reason: 'no Claude login or setup-token in Settings' },
        loops: {
          none: { done: false, reason: 'no loops' },
          'first-turn': {
            done: false,
            reason: 'no loop has woken',
            progress: 'first_turn',
            progress_loop: 'lookout',
          },
          done: { done: true },
        }[loops],
        surface: linked
          ? { done: true }
          : { done: false, reason: 'no message received from the operator on telegram yet' },
      },
    }),
  )
  const view = (l) => ({
    ...l,
    surface: '',
    has_tg_token: false,
    tg_bot_username: '',
    ...(attached && { surface: 'telegram', has_tg_token: true, tg_bot_username: 'lookout_example_bot' }),
  })
  await page.route('**/api/loops', async (route) => {
    // The dialog asks for a container, as on a docker hub; this one has no
    // Docker, so the loop it creates is made bare.
    if (route.request().method() === 'POST')
      return route.continue({ postData: { ...route.request().postDataJSON(), runtime: 'bare' } })
    if (route.request().method() !== 'GET') return route.continue()
    const all = await (await route.fetch()).json()
    await route.fulfill({ json: all.filter((l) => l.name === 'lookout').map(view) })
  })
  await page.route('**/api/loops/lookout', async (route) => {
    // A token save is answered as saved but never sent: the PATCH is turned
    // into a GET, so the typed token never reaches the hub and it keeps no bot.
    if (route.request().method() === 'PATCH') attached = true
    const res = await route.fetch({ method: 'GET' })
    return route.fulfill({ json: view(await res.json()) })
  })
  await page.route('**/api/me/links/code', (route) =>
    route.fulfill({ json: { code: 'link-demo4821', expires_at: now + 15 * 60 * 1000 } }),
  )

  await page.goto(base + '/', { waitUntil: 'networkidle' })
  await page.waitForSelector('.pillars')
  const cdp = await page.context().newCDPSession(page)
  await cdp.send('Animation.enable')
  await cdp.send('Animation.setPlaybackRate', { playbackRate: 1 / SLOW })
  const wait = (ms) => page.waitForTimeout(ms * SLOW)
  const point = async (locator) => {
    const box = await locator.boundingBox()
    await moveTo(page, box.x + Math.min(box.width / 2, 60), box.y + box.height / 2, TRAVEL * SLOW)
    await wait(200)
    await press(page)
    await wait(200)
  }
  const type = (text, delay) => page.keyboard.type(text, { delay: delay * SLOW })
  // The page polls every 4s; a card a step has just done reads back at once,
  // as it does when the reader comes back to the tab (TanStack Query hears
  // visibilitychange on the window).
  const recheck = () => page.evaluate(() => window.dispatchEvent(new window.Event('visibilitychange')))
  const pillar = (name) => page.locator('.pillar', { has: page.getByRole('heading', { name }) })
  await park(page, size.width / 2, size.height - 60)
  mark('ready')
  await wait(1000)

  // Harness: the sign-in dialog, and the card done once the login is in.
  await point(pillar('Harness').getByRole('button', { name: 'Sign in with Claude' }))
  const signIn = page.locator('.step-dialog')
  await signIn.waitFor()
  mark('harness')
  await wait(1100)
  signedIn = true
  await recheck()
  await point(signIn.locator('button[aria-label="Close"]'))
  await signIn.waitFor({ state: 'detached' })
  await page.getByText('1 of 3 done').waitFor()
  await wait(800)

  // Loops: a name and a mission, created, on its first turn, then done.
  await point(pillar('Loops').getByRole('button', { name: 'New loop', exact: true }))
  const create = page.locator('.loop-dialog')
  await create.locator('#nl-name').waitFor()
  mark('loops')
  await wait(300)
  await point(create.locator('#nl-name'))
  await type('lookout', 70)
  await point(create.locator('#nl-mission'))
  await type('Keep main green.', 30)
  await wait(400)
  const submit = create.getByRole('button', { name: 'Create loop' })
  await submit.scrollIntoViewIfNeeded()
  await point(submit)
  await create.getByText('Created @lookout').waitFor()
  loops = 'first-turn'
  await recheck()
  await wait(800)
  await point(create.locator('button[aria-label="Close"]'))
  await create.waitFor({ state: 'detached' })
  await page.getByText('@lookout is on its first turn').waitFor()
  await wait(1800)
  loops = 'done'
  await recheck()
  await page.getByText('2 of 3 done').waitFor()
  await wait(800)

  // Chat surface: a bot's token, a link code, and the card done once the
  // operator's message reaches the loop.
  await point(pillar('Chat surface').getByRole('button', { name: 'Attach a bot' }))
  const surface = page.locator('.surface-dialog')
  await surface.waitFor()
  mark('surface')
  await wait(400)
  await point(surface.getByRole('button', { name: 'Attach Telegram' }))
  await point(surface.locator('input[type=password]'))
  await type('123456789:synthetic-demo-token', 12)
  await wait(300)
  await point(surface.getByRole('button', { name: 'Save' }))
  await surface.getByRole('button', { name: 'Get a link code' }).waitFor()
  await wait(600)
  await point(surface.getByRole('button', { name: 'Get a link code' }))
  await surface.locator('.otp-value').waitFor()
  await wait(1700)
  linked = true
  await recheck()
  await point(surface.locator('button[aria-label="Close"]'))
  await surface.waitFor({ state: 'detached' })
  await page.getByText('3 of 3 done').waitFor()
  await wait(2800)
  mark('end')
  const gone = await page.request.delete(base + '/api/loops/lookout?remove_worktree=1')
  if (!gone.ok()) throw new Error(`setup: lookout was not deleted: ${gone.status()}`)
})

await browser.close()
writeFileSync(out + 'marks.json', JSON.stringify({ ...marks, times }, null, 2) + '\n')
console.log(marks)
