# ADR-0027: Colour means something, or it is white

Date: 2026-09-16 · Status: accepted · Amended: 2026-09-17 (§9, units; §6 and §10, rendering); 2026-09-19 (§11, disabled controls); 2026-09-27 (§9, fleet state column); 2026-11-11 (§1, glass and the glow; §3 and §5, the ring; §6, the type scale; §7, the muted value on glass; §12, buttons; §13, a loop is its ring); 2026-11-12 (§1, the glass edge; §14, a field's height); 2026-12-04 (§6, the wordmark's word and sizes)

## Context

The control room shipped with a "night-shift mill" palette: indigo surfaces,
linen text, an amber accent. The accent did four unrelated jobs at once — it
was the brand, the primary button, the selected navigation item, *and* the
signal that a loop was working. An operator scanning the room could not tell,
from colour alone, whether amber meant "this is Spool" or "this loop is busy",
because it meant both.

Underneath that, styling was per-component. Each page picked its own borders,
radii and card shells, so the visual system existed only as a habit. Removing
chrome page by page would have produced drift rather than a smaller system
(#70, under #68).

The operator's actual job here is watching a fleet: most of what is on screen
is inventory, and the small part that matters is *state*. A palette that
spends colour on identity has nothing distinctive left for the few things that
need the operator to look.

## Decision

1. **One near-black canvas.** `#050505`, with a single raised value `#0c0c0e`
   for row hover and input wells. There is no second surface colour and no
   outer dashboard shell; structure comes from hairlines, spacing and
   alignment.
   **Amendment (2026-11-11, #1518):** a second layer, glass, which the Teams
   view (#1411, #1445) brought in on purpose and #1489 adopts for the whole
   room. A raised container that holds one thing (a card, a side panel, a
   strip) is glass: a 1px white edge at 9%, a 12px radius, a 160° white
   gradient from 5.5% to 1.5%, an 18px backdrop blur, an inset top highlight
   and a soft drop shadow, declared once as tokens. §7's floor holds on it:
   see the amendment there. Glass is never nested:
   rows inside a glass container still divide by hairlines, and the raised
   value above stays for row hover and input wells. Behind the glass, on
   every page, the canvas carries a glow: three blurred radial gradients in
   cool neutrals that never carry a state hue, so it remains decoration in
   the Consequences' sense below. A list that is rows rather than cards
   (Connections) stays on hairlines.
   **Amendment (2026-11-12, #1539):** the glass edge is 1px on every side.
   The inset top highlight above is dropped: under the 1px edge it drew a
   2px, soft top that read as blurred beside the crisp sides. Glass keeps
   the edge, radius, gradient, blur and drop shadow.
2. **White owns identity, primary text, primary action, and selection.** The
   Spool mark, the `+ New loop` button and the selected destination are all
   `#f2f1ed`. Colour never says "this is us" or "you are here".
3. **Colour is reserved for system state**, and each hue means one thing:
   - `#ff8a1f` — work happening now, or attention wanted soon (a busy loop, a
     running power control, a wake that is due, a context window filling).
   - `#3fe39a` — healthy, ready.
   - `#ff4567` — an error, a destructive action, a boundary already reached,
     or a standing unsafe condition.
4. **A deliberate state is not a fault, but a deliberate risk is still a
   risk.** Paused, asleep and powered-off are the operator's own decisions and
   render neutral — outline and muted grey, never red. That is the visual half
   of the rule ADR-0021 established for `workstation_off`. Red is not reserved
   for what went wrong; it is for what is wrong *or unsafe*, whether or not
   anyone chose it. So a bare loop keeps the red `uncontained` badge: those
   deliberate states all *remove* exposure, while running with no wall around
   the loop (ADR-0017) *adds* it, and it persists until someone changes it.
   Being chosen is what makes the badge worth drawing, not what excuses it.
5. **Filling and progress are data, not alarm.** Meters draw in the text
   colour at low opacity, and only take colour as they approach a limit.
   **Amendment (2026-11-11, #1518):** one recorded exception, to this item
   and to §3 together: the loop's ring (§13). Its outer arc, the context
   window's fill, is drawn in three steps: `--ready` (`#3fe39a`) under 40%,
   `--orb-context-mid` (`#8fe3c8`) from 40%, `--orb-context-high`
   (`#cfd8ff`) from 70%. So on the ring, green means a window with room
   rather than §3's healthy and ready, the two pale hues are outside §3's
   three, and a filling window goes calmer rather than to §3's orange. That
   is deliberate (#1411): the ring sits beside a loop's red fault halo and
   orange in-a-turn dash, and an orange arc would read as either. It sorts
   loops by fill at a glance and does not warn. The warning stays where §3
   puts it: the loop page's context meter turns orange once rotation is
   armed and solid orange past the ceiling. The inner arc, the loop's share
   of the day's spend, stays in the text colour, and the halo and dash keep
   §3's meanings. Every other meter, the plan strip's and Rules' budget
   among them, follows this item as written.
6. **Typography carries the hierarchy.** System sans for titles, prose,
   missions and navigation; system mono for the operational register — loop
   names, states, costs, times, branches, paths. No network fonts.
   **Amendment (2026-09-17, #132):** the sans stack asks for `'Segoe UI Variable
   Text'` before `system-ui`. Still a system face and still no download —
   `system-ui` resolves to Segoe UI on Windows, the 2012 design, while
   Windows 11 ships a newer one drawn with optical sizes that `system-ui`
   does not select. Machines without it fall through to exactly what they
   had.
   **Amendment (2026-09-30, #456):** one exception, the wordmark. The word
   "spool" in the topbar and on the login card is set in Nunito, the README
   banner's face, at the operator's request, so the product's name reads the
   same in both places. The face is a 16 KB latin subset served by the hub
   itself from `web/public/fonts/`, with its SIL OFL 1.1 licence alongside.
   Nothing comes from a third-party host, so a hub without internet access
   renders the same. It applies to that one word only: titles, prose and the
   operational register stay on the system stacks above, and the wordmark
   falls back to the sans stack if the file fails to load. This supersedes the
   operator's call of 2026-09-24 on #316, which kept the wordmark in the UI
   font.
   **Amendment (2026-11-11, #1518):** one type scale. Every font size is one
   of nine steps, as tokens: 0.625rem (labels), 0.6875rem, 0.75rem,
   0.8125rem (body), 0.875rem, 1rem (card titles), 1.125rem (page titles),
   1.25rem (figures) and 1.5rem (display); the wordmark keeps its own size.
   There is one label style, 0.625rem mono caps at 0.14em in the muted
   colour, and letter-spacing is otherwise 0. Weights are 400, 500 for
   titles and names, and 600 for emphasis and the primary button. The
   stylesheet had 23 sizes and 9 spacings, picked one rule at a time; a
   size outside the scale now needs a reason written beside it.
   **Amendment (2026-12-04, #1787):** the wordmark's word is "rulo", the
   product's new name (#1785). The glyph, the face and the colours stay;
   the sizes change, since "rulo" has no descender and one letter fewer
   than "spool" and read light beside the old glyph. The operator's pick:
   the glyph at 30px, the word at 1.25rem and 6px between them, with the
   top of the "l" below the top of the glyph's ring. Vertically, the word
   sits a fifth of the way from the middle of its "o" on the glyph's
   centre to the whole word, the "l" included, centred on it, measured on
   rendered pixels; `make ui-align` reports how far it is from that spot.
   Its line box is a whole number of pixels, so the word lands on the
   same pixel row wherever the wordmark sits.
7. **Contrast is a floor, not a preference.** Every text token clears 4.5:1
   against every background it can land on. The approved muted grey
   `#77777c` measures 4.58:1 on the canvas but 4.39:1 on the hover fill, so
   the token ships as `#7a7a7f` — 4.77:1 and 4.58:1, visually indistinguishable
   and above the floor on both.
   **Amendment (2026-11-11, #1518):** glass (§1) and the glow behind it are
   backgrounds text lands on, and `#7a7a7f` does not clear the floor on
   them: 4.36:1 on glass's top stop over the bare canvas, and about 4.1:1
   where that stop sits over the glow, the brightest background the
   mockups render (about `#191a1d`, sampled from the shots on #1519). The
   muted token moves to `#86868b`: 4.8:1 there, 5.6:1 on the canvas, and
   still 3.2:1 below `--text`, so muted text keeps reading as secondary.
   This is the third palette value moved for a measured reason, recorded
   here rather than folded in quietly. The Teams view's cards already sit on
   that background, so the move also covers the Fleet page as it ships.
8. **Focus is an outline, and information survives without motion.** Keyboard
   focus is a crisp high-contrast outline, never a glow. Anything animated —
   the busy glyph, the streaming cursor — still carries its meaning when
   `prefers-reduced-motion` stops it.

9. **Type is relative, spacing is not** (added 2026-09-17, #107). Every
   `font-size` is a `rem`, so a reader's browser font-size preference scales
   the whole control room; gaps, padding, radii and hairlines stay in `px`,
   because they are not text and a 2px hairline is a 2px hairline at any text
   size. Dimensions that exist to *hold* text — a column track, a bar's
   height, the clearance above a fixed bottom bar — follow the text, since a
   fixed box around growing text clips it. Two places cap deliberately rather
   than scale without limit, and each says so where it is written: the bottom
   destination bar's labels, where five of them share the viewport's width,
   and the fleet row's state column, where an identifier would otherwise
   squeeze the loop name to nothing.
   **Amendment (2026-09-27, #394):** the fleet row's state column no longer
   caps. Its track follows the text like the three number tracks beside it,
   and what keeps the identifiers from squeezing the loop name is the row
   restacking to its narrow composition once the list is too narrow for the
   loop column beside all four tracks. The list's own width decides that, not
   the viewport's, because the page stops widening while the text keeps
   growing. The bottom destination bar's labels are the one deliberate cap.

10. **A hairline is specified in CSS and drawn in device pixels, and the two
    are not the same thing** (added 2026-09-17, #132). At a fractional display
    scale a 1px rule cannot land on a whole device pixel: at 125% — the
    operator's own monitor — Chrome splits it across two rows at 78% and 56%
    strength, so a token measured at 1.19:1 arrives at 1.12:1 and the room's
    whole structure reads soft. Nothing in CSS controls the sub-pixel offset a
    row's edge lands on; a 0.8px border, exactly one device pixel there,
    measures identically. So the token carries the difference: `--hairline` is
    `#24242a`, chosen so the split rendering at 125% reaches the weight the
    design has at 100%, and it is a touch stronger than necessary at whole
    scales rather than absent at fractional ones.

11. **A control that is not accepting input mutes its text** (added
    2026-09-19, #171). The signal is the text: `--text` to `--text-muted`,
    3.78:1 against itself, on every control in every context. Not the
    `opacity: 0.45` the buttons use — opacity manufactures a colour nobody
    measured (`--text` at 45% lands on `#706f6d`, 4.06:1 on the canvas and
    4.13:1 on a panel, under §7's floor), and a field holds data an operator
    reads rather than a label they know by shape. The room already splits on
    this line, since `.btn.primary:disabled` swaps tokens rather than fading
    for want of a fill that can afford it.

    The rule also drops §1's well, `--surface` back to `--canvas`, and that
    part is reinforcement, not signal: the two values are 1.043:1 apart, so it
    reads only where the control sits on a raised panel and is a literal no-op
    for a variant whose enabled well is already `--canvas`. Withdrawing the
    well is right for a control that cannot be typed into; it is not what tells
    the operator so. The hairline stays — §1 gives structure to hairlines
    rather than to fills, and muting it would make an inert control quieter
    than the room around it.

    This is measured because nothing here would have caught it: §7 is a floor
    for *text* tokens, and the room has no rule about non-text contrast at all.
    A future treatment that leans on a fill change owes itself the same
    arithmetic.

12. **One button system** (added 2026-11-11, #1518). A button is filled (the
    primary action), outlined (everything else, with danger as a tone of it)
    or text-only (a quiet action inside prose or a list), each at one of two
    heights, 32px or 26px, with its label centred. Toggles and pickers share
    one 26px segment pill in the sans face; icon buttons are one 28px square.
    The heights are what a rem-based minimum height (`2rem`, `1.625rem`)
    comes to at the default text size, not fixed boxes: a button and a pill
    hold a label, so by §9 they grow with the reader's text size. The icon
    square holds a glyph, not text, and stays in px.
    The loop page's round controls stay as they are, a deliberate exception:
    they are the loop's power and pace, and read as hardware. A new button
    takes one of these kinds rather than a style of its own; the room had
    about twenty.

13. **A loop is its ring wherever it stands for itself** (added 2026-11-11,
    #1518). The Teams view draws each loop as a ring (#1411): the outer arc
    its context, the inner its share of the day's spend, a red halo when
    something is wrong with it, a dashed orange arc while it is in a turn.
    The same ring stands for the loop on its own page's header, on Activity
    and in a channel's loops, so a loop looks the same wherever it is named.
    People are not loops and keep their letter avatars.

14. **A field is the height of a button** (added 2026-11-12, #1547). A text
    field or dropdown takes §12's two heights, `2rem` beside a regular button
    and `1.625rem` beside a compact one, so controls in one row share a
    height and their labels a line. Padding sets only its width. A textarea
    and a select drawn as a list hold many lines and keep their padding.

## Consequences

- **The accent stops being decoration.** Orange on screen now always answers
  "what is happening", which is only useful because it no longer also answers
  "what is this". Every existing use had to be sorted into identity or state;
  the four that were identity became white.
- **Glow is enhancement, never information.** A state that glows is also a
  state that differs in fill or outline, so a display, a screenshot or a
  colour-blind operator loses nothing when the glow does not land.
- **Tokens are semantic, so misuse is visible in review.** `--canvas`,
  `--surface`, `--hairline`, `--text`, `--text-muted`, `--active`, `--ready`,
  `--danger`. A rule that reaches for `--danger` to draw something neither
  wrong nor unsafe now reads as wrong in the diff, which the old `--rust` did
  not — `--rust` drew the `uncontained` badge and `state-paused` alike, so it
  could not tell an operator's choice from a hazard.
- **Cards are on notice, not gone.** This ADR sets the tokens; panels keep a
  hairline and the raised fill until #69 and #71 replace the shell and Fleet
  with rows. That interim is deliberate — the alternative was one unreviewable
  change.
  **Amendment (2026-11-11, #1518):** the cards came back as glass. §1's
  amendment makes a glass container the room's raised layer for anything
  that holds one thing, and `--surface` keeps only row hover and input
  wells; a list of rows stays on hairlines.
- **A second palette value moved, and for the same kind of reason.**
  `--hairline` went from `#1b1b1e` to `#24242a` (§10). The first move was a
  contrast floor, this one a rasterisation floor; both are cases of a value
  chosen on a screen rather than in the abstract, and both are recorded here
  rather than folded in quietly.
- **A palette value moved.** #70 approved `#77777c`; §7 ships `#7a7a7f`. The
  design intent is unchanged and the reason is measured, but it is a
  deviation from an approved value and is called out here rather than folded
  in quietly.
- **Enlargement has a ceiling in two places, and it is visible.** A bar with
  five labels across a 320px viewport cannot honour a doubled text size and
  still fit; capping there is a real limit on the accommodation, so it is
  written at the rule rather than left for someone to discover. Browser zoom
  is unaffected either way — it scales CSS pixels, so nothing about it is
  capped.
- **Actionable warnings keep their boundary.** Dialogs, destructive
  confirmations and alerts keep a tinted edge and wash, because removing their
  container would remove the thing that makes them read as a boundary.
