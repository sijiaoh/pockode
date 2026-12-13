# Responsive UI

A mini pad — a tablet held in portrait, wider than a phone and well short of a
desktop — could not delete a session, could not delete a worktree, and could not
open a file entry's `…` menu. Three separate places had asked how **wide** the
screen was and used the answer to decide what the user could **reach**.

The same screen also lost 288px to a sidebar it could neither drag nor collapse.
That is the other half of the same confusion: a layout threshold picked by
imagining a desktop, and resize code only a mouse could drive.

This document holds the rules that came out of fixing that. It covers the width
ladder, the two pointer gates, hover reveal, hit areas, which event primitive to
use for which job, and which box owns the scroll boundary. It does **not** cover
any single panel's shape: [sidebar-ui.md](sidebar-ui.md) owns what the two
sidebar panels share, including the visual weight rungs this file sizes hit
areas against and the narrow-width rule for what fits **inside** a 280px
container.

> **The dividing line with sidebar-ui.md:** if a number is a **viewport** width,
> it belongs here. If it is a **container** width, it belongs to that
> container's own document.

## The two axes

**Width decides where things go. Pointer decides whether they can be reached.**

- Width (`sm:` / `lg:` / `useIsExpanded()`) may decide **only**: layout shape
  (drawer vs. standing column, one column vs. two), spacing, type size, whether
  a label is folded away.
- Pointer (`pointer-fine:` / `pointer-coarse:` / `hasCoarsePointer()`) may decide
  **only**: reachability (whether something is revealed on hover), hit-area size,
  and drag- or hover-shaped interactions.
- **Width may never decide reachability. Pointer may never decide layout.**

**Height is not a third axis.** There is exactly one exception in the whole app:
the answer panel folds the session action bar and the composer away while the
user is answering on a short viewport, because a soft keyboard leaves its card
almost no room to put a question in
([answering-ui.md §3](answering-ui.md#room-on-a-short-viewport) holds the
conditions and what it costs). Its threshold deliberately does **not** live in
`packages/shared/src/utils/responsive.ts` beside the ladder, but in
`web/src/hooks/useShortViewport.ts` with the surface that needs it: a height gate
sitting in the source every surface reads is how an exception becomes an axis.
It is also web's alone — `web-cluster` has no answer panel — so it fails the
shared package's other test as well. Nothing else may read it, and a second
caller means this paragraph is wrong and the rule needs rewriting rather than
stretching — `web/tests/heightGate.test.ts` is what makes that a red test rather
than something a reviewer has to remember.

### Why width is not a proxy for pointer

It reads like one — small screens are usually touched, large ones usually have a
mouse — and it fails in **both** directions, on devices real users own:

|  | Fine pointer (mouse, trackpad) | Coarse pointer (finger) |
|---|---|---|
| **≥1024** | Desktop browser | Touchscreen all-in-one, iPad in landscape |
| **640–1023** | A desktop window dragged narrow, a split screen | **Mini pad — where this broke** |
| **<640** | A very narrow desktop window | Phone |

A width test gets the whole coarse column above 640 wrong and the whole fine
column below 1024 wrong. A wide touch device is handed hover-only controls it can
never reveal; a narrow desktop window has its keyboard affordances switched off.
Both kinds of device were in real users' hands before anyone noticed, because the
code had no name for either of them.

## The width ladder

Three tiers, two breakpoints. Tailwind ships five rungs; **`md:`, `xl:` and
`2xl:` are retired** — their tokens are set to `initial` in both stylesheets'
`@theme`, so a stray one compiles to nothing at all. Having optional rungs
around is how `md:` and `sm:` came to be mixed in the first place, each author
picking whichever matched the screen in front of them.

| Tier | Range | Prefix | What it means |
|---|---|---|---|
| **compact** | <640 | none | One column. Sidebar is an overlay drawer. Tightest spacing and type. |
| **regular** | 640–1023 | `sm:` | **Still one column, sidebar still a drawer.** Just room to breathe: spacing and type step up one notch. |
| **expanded** | ≥1024 | `lg:` | Two columns side by side. Sidebar becomes a resizable standing column that [collapses](#at-expanded-the-column-collapses). |

The tiers are named by **what fits**, not by device. A boolean that is true on an
iPad in landscape and is called `isDesktop` is exactly the lie that caused this
outage; `useIsDesktop` is gone and every call site now reads `isExpanded`.

**A mini pad lands in `regular`** — a phone's layout with a tablet's breathing
room, which is what a portrait tablet should be.

### Why the two-column threshold is 1024 and not 768

At 768px the old shell entered its desktop branch and gave the sidebar a
standing 288px column. That left the chat area **480px** — narrower than `sm`
(640). So the shell believed it was on a desktop while every component inside it
was below its own smallest breakpoint and rendered in the tightest tier
available. The shell and its contents reached opposite conclusions about the
same screen. That is not "a bit cramped", it is self-contradiction.

1024 is the smallest number that makes the contradiction go away: with the
sidebar at its [280px minimum](sidebar-ui.md#the-narrow-width-rule), the content
area gets 744px, and 704px beside its 320px default — both comfortably above
`sm`. (A user who then drags the sidebar out to 500px has made their own
trade-off; that is not the rule failing.)

Two mini-pad symptoms disappeared with the same change: the sidebar went back to
being a dismissable drawer, so its 288px stopped being unrecoverable, and
`Sheet` stopped turning bottom drawers into centred modals at 768 — on a portrait
tablet the bottom drawer is the thumb-reachable one.

### Below `expanded` the sidebar is a modal dialog

The drawer covers the chat, so it behaves as a modal: `role="dialog"`,
`aria-modal`, and while it is open `AppShell` puts `inert` on everything else in
the shell — the banners and `ChatPanel`, the answer panel included. There is no
hand-written focus trap. `inert` already keeps Tab and a screen reader inside the
drawer, and a trap would be one more piece that can disagree with it. The two
wrappers that carry the attribute are `display: contents`, so they do not change
the layout. In the expanded tier the column is part of the page, so nothing is
`inert` ([below](#at-expanded-the-column-collapses)).

Focus goes **in** to the panel itself, not to its first control, which is what a
`Sheet` does too: landing on the dialog announces its name. Focus goes **back**
to the opener on every way of closing. `AppShell` owns that, not `Sidebar`,
because the page goes `inert` in the same commit that opens the drawer, so the
opener has already lost focus before any effect inside `Sidebar` runs. The opener
is recorded in the press handler for that reason.

The backdrop's `Close sidebar` button sits **inside** the dialog on purpose. It is
the one close control `Sidebar` guarantees whatever content it is given — the
X in the tabbed sidebar's header belongs to that content, and an extension's
`SidebarContent` need not have one — and a touch screen reader has no Escape key.

### At `expanded` the column collapses

**The tier is not visibility.** The tier says *which* sidebar there is — a
drawer or a column — and nothing about whether it is on screen. `AppShell`
keeps the two forms' state apart, `drawerOpen` and `columnCollapsed`, and hands
everything below it only their consequence: `isOpen` is *on screen* in either
tier (the drawer open, or the column not collapsed), and the one `onClose` takes
it *off* screen (closes the drawer, or collapses the column). Anything that once
read `isExpanded` as "the sidebar is visible" reads `isOpen` now — the
[`git.changed` watch](git-ui.md#who-subscribes-to-gitchanged) is the case that
had to change. The `if (!isExpanded) onClose()` after picking a session, a file
or a Git tab row that opens a detail is the opposite case and stays: it means "close the drawer behind the
pick", and without the guard every pick on a wide screen would collapse the
column.

**Two buttons, never side by side.**

| | Collapse | Expand |
|---|---|---|
| Where | The worktree switcher row's end slot — the drawer's X, same slot and class ([sidebar-ui.md](sidebar-ui.md#the-top-of-the-sidebar)) | The header's leading button, where the drawer's opener is |
| Icon / name | `PanelLeftClose`, `Collapse sidebar` | `PanelLeftOpen`, `Expand sidebar` |
| State | `aria-expanded={true}` — it only exists expanded | `aria-expanded={false}` — it only exists collapsed |

The drawer's opener is the same header button as `Menu`, `Open sidebar`,
`aria-haspopup="dialog"` and no `aria-expanded`: it is `inert` behind the open
drawer, so "expanded" could never be read from it. Neither button carries
`aria-controls`, which would have to thread an id through an extension's
`HeaderContent`. The header button exists **only while the sidebar is off
screen** — `onOpenSidebar` is not handed down while the column is shown — with
one exception: the drawer's opener stays mounted under the open drawer, because
that is where focus goes back.

Nothing else collapses the column. Escape does not: the column is not an
overlay, and `Sidebar` listens only below `expanded`. Dragging the handle to its
minimum does not either: Home on the handle already means "minimum width", and a
drag that overshoots would become a collapse nobody meant. There is no keyboard
shortcut — `Ctrl+B` is Firefox's bookmarks sidebar.

**Focus moves only on a press.** Collapsing hides the button that was pressed,
so focus goes to the header's `Expand sidebar` through `sidebarToggleRef`, a ref
`AppShell` owns and hands to `MainContainer` — or to an extension's
`HeaderContent`, which attaches it itself. Expanding focuses the column itself,
`<aside aria-label="Sidebar" tabIndex={-1}>`, the way the drawer's panel is
focused on open; `Sidebar` does that when `isOpen` turns true *within* the
tier. Restoring the stored state on load and crossing tiers are not presses and
move nothing. (One consequence of the opener rule above: a drawer open while
the screen grows into `expanded` with the column collapsed hands focus back to
its opener, which is now `Expand sidebar`.)

**Hidden, not unmounted, and not animated.** The collapsed column is `hidden`,
for the same reason the closed drawer is: the open tab, its scroll position and
the file tree's expanded folders are still there when it comes back, and
`display: none` takes it out of the accessibility tree and the Tab order
besides. The width (`pockode:sidebar-width`) is neither read nor written, so it
comes back as wide; a drag in progress ends with the collapse, as it does on
leaving the tier, since the handle is gone before any `pointerup` can reach it.
The switch is instant: the drawer has no transition either, and animating the
column's width would relayout the chat beside it every frame.

**Persistence.** `localStorage["pockode:sidebar-collapsed"]`, `"true"` for
collapsed and anything else — absence included — for shown. Per device, not per
project or worktree; written only by the two buttons, read in the `useState`
initialiser so a reload does not flash the column; not synced across tabs, as
the width is not. It describes **only the column**: the drawer neither reads nor
writes it and starts closed on every load. Collapsed on a wide screen, then
narrow: the drawer is closed and opens as usual, and opening it changes nothing
stored. Wide again: still collapsed.

**The button wears the tabs' badges.** With the sidebar off screen, so are the
badges on its tabs, so the header button carries a `BadgeDot` in both tiers.
`useSidebarAttention` (`web/src/hooks/useSidebarAttention.ts`) is the single
source for it and for the Sessions, Files and Project tab dots — the button's
dot is those dots seen from outside, and two copies of the rule could light one
without the other. It is `warning` when a work is waiting on the user
([lifecycle-ui.md §4](lifecycle-ui.md#4-attention-dots)) and the accent
otherwise. The counts stay out — the Git tab's changes and the Project tab's
active stories: they are state, not something that happened. Nothing is lit when
an extension's `SidebarContent` replaces the tabs, since the dot would point at
badges that are not there.

### One source for the numbers

`BREAKPOINTS` in `packages/shared/src/utils/responsive.ts` is the only place the
values are written down. Both `web/src/index.css` and
`web-cluster/src/index.css` restate them in `@theme`, and
`web/tests/responsiveTokens.test.ts` reads both stylesheets as text and asserts
they still match the constants — so they stay *derived from* the source rather
than merely *resembling* it.

**In px, never rem.** Tailwind's defaults are rem, and a rem ladder shifts with
the root font size while `matchMedia` in JS does not. Under a non-default root
size the CSS prefix and the hook would switch at different widths — the same
split this whole module exists to remove. This is not hypothetical: `web-cluster`
was left on Tailwind's default `40rem` for a while and only its default font size
kept the two numbers equal.

**The same decision is never expressed twice.** Never a CSS prefix *and* a JS
hook for one thing. `Sheet` decided drawer-vs-modal with a hook **and** with
`md:items-center`; the hamburger button used `md:hidden` while the
sidebar picked its shape from a hook in another component. Either shape can be
edited alone, and then you have a sidebar with no switch, or a switch with no
sidebar. Where two components must agree, one of them reads the tier and the
other is given the *consequence* — `MainContainer` is simply not handed an
`onOpenSidebar` while the sidebar is already on screen, and is told the tier's
form as `sidebarKind` rather than reading `useIsExpanded` a second time, so the
disagreeing state cannot be written.

### Only one tier boundary has a JS reader

The JS side is deliberately asymmetric. There is **`useIsExpanded()` and nothing
else** — no `useLayoutTier()`, no `useIsCompact()`. The three tiers exist as CSS
prefixes; only the `expanded` boundary switches layout *shape* — a different
component tree, which a media query cannot swap. Spacing and type differences are
entirely `sm:`. An API for tiers nobody reads is an API nobody keeps correct: the
tier hooks were written, went unused, and were deleted. The tier names and their
reasoning live in the `BREAKPOINTS` jsdoc.

### The ladder is shared with web-cluster

`BREAKPOINTS` lives in `packages/shared`, and `web-cluster` compiles against it
too: both projects' overlays are the shared `Sheet`, which reads `useIsExpanded`
once and picks a centred modal or a bottom drawer at 1024. That was a decision,
not a side effect — the same reasoning applies, a portrait tablet wants the
bottom drawer. `web-cluster` used to make the same choice at the same width in a
fork of its own; the fork is gone, and with it the desktop form it had dropped
the anchoring from.

The **pointer gates are declared in both stylesheets**, and that is not optional
duplication: the two names shadow Tailwind built-ins
([below](#both-names-shadow-a-tailwind-built-in)), so a stylesheet
that has not redeclared them does not drop the classes — it compiles them to a
different query. `web-cluster` declares both even though it reveals nothing on
hover and has no `pointer-fine:` user yet. An unused `@custom-variant` emits
nothing, so the unused half costs zero bytes, while a missing half costs
correctness. `packages/shared` is why the parity matters: it compiles into
*both* stylesheets, so one shared component could otherwise be right in `web`
and wrong in `web-cluster`.

## The two pointer gates

| Gate | Media query | Governs | The question it asks |
|---|---|---|---|
| `pointer-fine:` | `(hover: hover) and (pointer: fine)` | hover reveal | Can the **primary** input device hover? |
| `pointer-coarse:` | `(any-pointer: coarse)` | hit-area size and spacing | Could **any** attached device poke this with a finger? |

### They are deliberately not complements

On a touchscreen laptop **both are true**, and that is correct, not a typo: it
has a trackpad, so hover reveal genuinely works there, and it has a touchscreen,
so thumb-sized targets are the safe direction to be wrong in. Any implementation
that writes these as `pointer-fine` / `not pointer-fine` is wrong.

This is the single most likely thing for a future reader to "correct". It has
been written as complements once already. Don't.

A third query exists: `hasCoarsePointer()` asks `(pointer: coarse)` — the
**primary** pointer only. It is for behaviour that follows the main input mode:
Enter-to-send, whether to show keyboard hints, whether to focus a textarea on
mount (a touchscreen laptop is trackpad-driven and has a physical keyboard, so it
*should* be focused; a tablet should not have its on-screen keyboard eat half the
screen). **It must never be used for hit-area sizing** — that laptop answers
false here while still being poked by fingers.

**A touchscreen laptop is the only device where all three gates give different
answers**, which is why the test that guards them reads all three in one probe:

```ts
`${useHasFinePointer()}/${useMediaQuery(MEDIA_QUERIES.anyCoarsePointer)}/${useHasCoarsePointer()}`
// a touchscreen laptop => "true/true/false"
```

(The middle one is read through `useMediaQuery` because the hit-area gate has no
named hook — every hit-area decision is a CSS variant. `MEDIA_QUERIES.anyCoarsePointer`
is the shared value the variant is pinned to, so reading it here is what a JS
call site would write if one ever appeared.)

On a phone, primary-coarse and any-coarse are both true, so a hook that asks the
wrong one of those two still answers correctly and slips through. Any single-gate
assertion on a phone environment proves nothing about which query it reads.

### Both names shadow a Tailwind built-in

`pointer-fine` and `pointer-coarse` are **Tailwind 4.1's own variant names**:
`(pointer: fine)` and `(pointer: coarse)` — the *primary* pointer, and no
`hover: hover`. The `@custom-variant` lines in the two stylesheets are
deliberate overrides, and the table above is the definition that holds only
because those lines are there.

Remove one and nothing breaks loudly. The classes still compile; they start
meaning the built-in:

- `pointer-coarse:` → `(pointer: coarse)`, the one query this document says must
  never size a hit area. A touchscreen laptop answers false to it, and its hit
  areas stop growing at all.
- `pointer-fine:` → `(pointer: fine)` without the `hover: hover` half, which
  hands hover reveal to a device that may not be able to hover.

Confirmed against built CSS rather than documentation: delete `web-cluster`'s
`@custom-variant pointer-coarse` and rebuild, and `.pointer-coarse\:min-h-11` is
still emitted — wrapped in `@media (pointer: coarse)` instead of
`@media (any-pointer: coarse)`.

Tailwind does ship `any-pointer-coarse:`, which is exactly what `pointer-coarse:`
is redefined as, so the override is a choice. It is made because these two names
are the two *rules* — one per axis of reachability — and because a name declared
here can be pinned to `MEDIA_QUERIES` in `packages/shared`, so the CSS variant
and any JS reader of the same question cannot drift. The fine gate has no
built-in equivalent in any case: nothing built in combines `hover: hover` with
`pointer: fine`.

Two consequences. Every stylesheet compiling a source root that uses these
classes has to redeclare both, which is what `ROOT_STYLESHEETS` in
`web/tests/sourceScan.ts` writes down. And `responsiveTokens.test.ts` pins both
queries in both stylesheets instead of merely asserting the variants exist —
"exists" is satisfied by falling back to the built-in.

**With "they are not complements", this is one of the two things a reader is
most likely to get wrong here**, and it is the quieter of the two: complements
are at least visible in the source, while a missing declaration looks like
nothing at all.

## Progressive disclosure (hover reveal)

### Hover can only ever *add*, never restore

> Any "hide with condition A, bring back on hover" pair is **permanent hiding**
> wherever hovering does not exist.

This is not a probabilistic claim. Tailwind 4 (4.1.18 through 4.3.5) compiles `hover:` and
`group-hover:` inside `@media (hover: hover)` — confirmed repeatedly against
built CSS, not from documentation — so on a touch screen the restoring half is
not merely never triggered, it is **absent from the stylesheet**. And even
without that wrapper, `:hover` on a touch screen is a sticky state produced only
*after* a tap, and that tap is consumed by the row itself.

`sm:hidden sm:group-hover:flex` is that shape, and it is how sessions and
worktrees became undeletable on every touch device wider than 640px.

### The one authorized form

```
pointer-fine:opacity-0 pointer-fine:group-hover:opacity-100 pointer-fine:group-focus-within:opacity-100
```

Both halves behind the **same** gate. On a coarse pointer neither applies, so the
control is simply visible — there is no fallback branch to get wrong. Built CSS
confirms the shape works as intended:

```css
@media (hover:hover) and (pointer:fine) {
  .pointer-fine\:opacity-0 { opacity:0 }
  .pointer-fine\:group-focus-within\:opacity-100:is(:where(.group):focus-within *) { opacity:1 }
  @media (hover:hover) {                    /* Tailwind's own wrapper for hover: */
    .pointer-fine\:group-hover\:opacity-100:is(:where(.group):hover *) { opacity:1 }
  }
}
```

Two things to read out of that: all three rules are nested inside the
fine-pointer gate, so a coarse pointer receives none of them and the control is
never hidden in the first place; and **the `group-focus-within` rule sits outside
the inner `hover` media**, which is what makes "fixed for touch without breaking
the keyboard" true at the stylesheet level rather than merely intended.

Two further constraints:

- **Hide with `opacity`, never `display`.** The row does not reflow when the
  control appears, and — more important — the element stays in the tab order and
  the accessibility tree, which is the only reason `group-focus-within` can hand
  it back to a keyboard user. `sm:hidden` removed it outright.
- **A `title` attribute never fires on a touch device**, so `title` may only
  restate something already on screen. Any information that exists *only* in a
  tooltip is unreachable for a finger. `ToggleChip` is the compliant case: its
  `title` expands a visible label (`Contents` → "Search inside file contents"),
  and the chip itself is always visible and pressable, so no operation is lost.

### What may be hidden: three levels

Graded by the consequence of not finding it.

| Level | Definition | The question | Reveal rule |
|---|---|---|---|
| **P0** primary | The reason this row or area exists — open the file, select the session, send | Remove it and is this UI pointless? | **Never hidden, never dimmed, under any pointer.** |
| **P1** necessary secondary | A state change with **no second path on this screen** — delete a session, a file entry's `…` menu | Delete this control from the DOM: can the user still do it **on this screen**? "No" → P1 | Only the paired `pointer-fine:` form above. **No `display` hiding, no width prefix anywhere in it.** |
| **P2** redundant convenience | A shortcut to a path that already exists — drag-to-reorder, the resize handle, a tooltip restating a visible label, keyboard hints | Same question, answer "yes" → P2 | May be **not rendered at all** on a coarse pointer, with no fallback needed |

Two P2s in the codebase show the shape:

- `CommandPalette` renders its keyboard hints only when `!hasCoarsePointer()`.
  They mean nothing to a touch user and no operation is lost. Textbook.
- The step editor's drag handle is gated on `useHasFinePointer()` and simply does
  not exist for a finger — HTML5 drag never fires there anyway, and the
  `touch-none` it needs for a stylus turned those 36px into a dead spot the list
  could not be scrolled from. **`Move up` / `Move down` buttons stand beside it
  permanently** (P1), so reordering is always reachable. That pairing is what P2
  is supposed to look like.

### Where a P1 goes when there is no hover

Pick the highest option that works; picking a lower one requires a written
reason.

1. **Always visible.** The default answer. A list row is already 44px tall and
   fits one icon-only action.
2. **Folded into a `…` menu opening a sheet.** For rows with ≥2 secondary
   actions, where always-visible icons would eat the title's room to truncate.
   [sidebar-ui.md's narrow-width rule](sidebar-ui.md#the-narrow-width-rule)
   decides when: two standing icons are enough to break a 280px row.
3. **A separate entry point** (long-press menu, swipe). **Only ever in addition
   to 1 or 2, never as the only path** — it is invisible, therefore
   undiscoverable.

Explicitly ruled out: rendering a second set of controls for touch (two DOM trees
drift apart — the opposite of DRY), and sniffing the device with `onTouchStart`
(a mouse can be plugged in mid-session; the media query follows, the sniff does
not).

## Hit areas and spacing

**The gate here is `pointer-coarse` (`any-pointer: coarse`), never width.** This
is where the whole rule set lands.

| Pointer | Minimum hit area | Between neighbouring hit areas |
|---|---|---|
| Coarse (a finger might land here) | **44 × 44 CSS px** | **≥ 8px** |
| Fine only | the control's visual rung — 36 × 36 for an inline icon action ([sidebar-ui.md L5](sidebar-ui.md#visual-weight)) | ≥ 4px |

The distinction that unlocks everything:

> **Visual size follows the weight rung. Hit area follows the pointer.**

They are not the same number and never were. An inline icon action is 36px of
visual weight and needs 44px of target under a thumb; those are two facts about
one control, not two competing heights.

### Which controls the floor is asked of

The floor is written against **every** interactive element — `<button>`, `<a>`,
anything with `role="button"` — but only two shapes of control can be held to it
as written, and those are the two the rule covers today:

- **An icon-only control owes a box on both axes.** Nothing else sizes it, so
  stating no box at all is a failure in its own right — that is how the sheet's
  close button stayed at 28px.
- **A control that writes down its own height is held to that number**, whatever
  it renders. `h-9` is 36px, which clears the fine floor and misses the coarse
  one; the send button was caught exactly there. Growing it behind
  `pointer-coarse:` or laying `touch-target` over it both satisfy the rule.

**A control with text that lets padding and a line box decide its height is
outside the rule today.** `px-3 py-1.5` around one line of `text-xs` is 28px,
and the check says nothing about it: a height the author never wrote down is
not a number the guard can hold anyone to. That is the edge of what is
*enforced*, not a claim that a thumb finds those controls any easier — and it is
no longer the edge of what is *known*. Padding plus a line box is arithmetic,
`impliedHeight` in `web/tests/touchTarget.ts` does it, and every control in this
shape is registered under
[Outside the floor today](#outside-the-floor-today) at the end of this section,
with its height and its count regenerated by the test rather than remembered.
What the scan still cannot resolve is a font size inherited from an ancestor in
another file; for those the height it reports is a ceiling rather than a
measurement.

### Which technique, and when

> **Default: grow the box behind `pointer-coarse:`. Use the pseudo-element
> overlay only when the container's height cannot change on a touch device
> either.**

Growing the box is safe precisely because it is gated: the fine-pointer weight
ladder does not move at all, so the old worry about "a bigger box pushing its
container out of its rung" only applies to *unconditional* growth. `ToggleChip`
is `min-h-[36px] pointer-coarse:min-h-11` — 36 under a mouse, 44 under a thumb.

The overlay (`touch-target`, defined in `web/src/index.css`) lays a centred
`::after` over a control without resizing it: **both** floors, 36 always and 44
where a finger may land. It only ever adds, so a box already at its rung is
untouched — the second number is the one it exists for, and the first is what
keeps a box *below* the rung (the code block's 26px copy button) from being left
under the mouse floor by the very utility meant to be its hit area. But it
**reaches outside the box**, so every use has to re-check **two** things:

1. **Horizontally**, 8px to the neighbour — two 36px boxes 4px apart end up with
   overlapping hit areas, and every tap near the seam is a coin flip.
2. **Vertically, whether it reaches into the adjacent row.** A 32px group header
   given a 44px overlay extends 6px into the row below — where the same button
   sits again. That invents a mis-tap band between the two controls a user
   presses most, which is worse than what it fixed.

`Sheet`'s close button is the right use: the header is `py-3` around a 36px box,
which is what makes it 48px, and a 44px box would grow it. The box stays 36, the
overlay does the reaching, and negative margins let it eat into the header's own
padding — which the header is tall enough to give. `DeleteButton` is the same, plus a
precondition: `WorktreeItem`'s row had to be brought up to `min-h-11` first,
because in a 40px row the 44px overlay would have reached into the neighbouring
row's Delete; `ConnectPanel`'s URL line meets that precondition from a
shared component, where the copy control beside the URL is the frontend's, so the
line itself is `min-h-9 pointer-coarse:min-h-11` — the floors any overlay
reaches to — and the overlay stays off the radio label above it
([connect-ui.md](connect-ui.md#the-rows)). `ConnectionStatus`'s retry button is a third: the app header is a
fixed `h-11 sm:h-12`, so growing that box would push the header open, while the
overlay reaches the floor inside it. (Below 640 its `Offline` label folds away
and it becomes an icon-only button — on a screen where reconnection has already
given up, so it is the only way out.) The header itself keeps its two clusters
`gap-2` apart, so a pressable heading — the session's title, a page's — stops
8px short of that retry, the port preview and Settings rather than running
into them.
A tool section's *Show N more lines* / *Show less* (`ClampedContent`), and the
*Full screen* beside them on a block with no header, is a fourth, and its container is a height *budget* rather
than a fixed box: two of them stand between a command and its output, and as
44px boxes they alone took an open `Bash` row past a phone's transcript
([tool-call-ui.md](tool-call-ui.md#budgets)). The box is a line of `text-xs`
plus `py-1`, 24px. Of the two checks, the horizontal one is the row's `gap-2`;
the vertical one met a foldable section title, whose own overlay reaches 10px
above its header — 20px of reach in a 12px gap — so a foldable section is moved
`pointer-coarse:pt-2.5` clear (`Chat/ToolSection.tsx`), as `WorktreeItem`'s row
was raised for `DeleteButton`. A huge block's *Open full output · 12,408 lines*
([tool-call-ui.md](tool-call-ui.md#huge-content)) meets the same check from the
other side: drawn between a header and the content read from its end, its long
label runs under the header's buttons, and the two overlays — 10px below the
header's 24px boxes, 10px above its own — are 20px of reach in the header's 4px
`pb-1`. It is moved `pointer-coarse:mt-4` (16px) clear, 20px with the `pb-1`.
The header's actions themselves — up to four 24px boxes, the wrap switch, copy,
Full screen and the pinned collapse — are the horizontal check four times
over: at `gap-2` their centres were 32px apart, and both the 36px and the 44px
overlays overlapped. The cluster is `gap-3 pointer-coarse:gap-5` (`BlockHeader`),
centres 36 and 44px apart, 156px wide at its widest under a thumb.
The full screen viewer's subject line is a `touch-target` button whose overlay
reaches 14px below it, onto the toolbar's buttons, so under a subject the
toolbar is moved `pointer-coarse:mt-2.5` clear
([tool-call-ui.md](tool-call-ui.md#full-screen)).
A tool section's header, pinned under an open row's bar, meets the vertical
check again, with the bar as the neighbour: flush against it, the header's 24px
copy and collapse buttons left their overlay's top under the bar — the row's
whole toggle — so a thumb a little high folded the row. A pinned header
(`section-bar`) keeps `--section-bar-clear` above its line, the overlay's reach
— 6px, 10px under a coarse pointer
([tool-call-ui.md](tool-call-ui.md#the-pinned-section-header)).

**A box written on an `<a>`, a `<span>` or a `<label>` needs a `display` beside
it.** Those tags are `inline` by default, and CSS drops `height`, `min-height`
and `width` on an inline box — so `min-h-11` there is a number that reads as
44px and renders as nothing. Write `inline-flex` (or `flex` / `block` / `grid`)
with it; `absolute` and `fixed` also count, since an out-of-flow box is
blockified whatever its `display` says. A flex parent blockifies its children
and would make the number true, but that is the parent's doing and can be undone
from another file, so the element states it itself. `<button>` and
`<div role="button">` need nothing extra — `inline-block` and `block` both take
a height. `touchTarget.test.ts` enforces this, and `touch-target` is exempt: its
overlay is an absolutely positioned pseudo-element and reaches its floors from
an inline parent.

**The overlay is the exception, and a batch using it zero times is the normal
outcome.** The first batch of raises below covered nine controls in five files
and reached for `touch-target` not once, because its precondition — *the
container's height cannot change on a touch device either* — held in none of
them: the containers there either scroll, or were already tall enough for
another reason, or are flowing banners free to grow. The one place a container
genuinely could not take 44px was a Retry sitting inside a line of `text-xs`
body copy, and the answer there was **to move the control onto its own line**,
not to reach for the overlay. If the overlay looks like the answer, check first
whether the control is in the wrong place.

**When you grow a box, align what sits beside it with `items-start`, not
`items-center`.** Under `items-center` the neighbour's *first line* moves
whenever the row's height changes, so any margin computed to chase it back into
alignment is only correct at one row height. `Git/ErrorBanner` took the long
way round to this. The approach first written down for it — centre the row,
then give the warning icon an `mt-2.5 pointer-coarse:mt-3.5` computed to follow
the summary down — is right only where the summary is exactly one line **and**
the details string is non-empty. The sync-failure messages in
`utils/gitSyncMessages.ts` are fixed strings that run to two or three lines at
phone width, and the component renders no Details button at all when the
details string is empty, so in three of the four cases that compensation
*mis*-aligns by 8px an icon that had been fine. `items-start` pins the first
line at top 0 and no neighbour has to move at all. Inside the button too:
`items-start` keeps the label at the top of its own box, so the 36 / 44px hit
area **grows downward**, into the banner's own free space under the label,
rather than upward out of its padding and into the row above it. What this
looks like in `ErrorBanner` is small either way: where Details shares the
summary's line, the label moves up about 3px, from sitting on the summary's
baseline to sitting on the top of its first line; where the summary is long
enough to take the whole line, Details was already on a line of its own and the
label does not move at all, the banner growing under it instead (the figures
are in batch 1's layout table below). The summary and the icon do not move by a
pixel in any of those cases.

### Where the rungs are defined

The shared definitions, so the common cases cannot drift apart:

- `web/src/components/ui/iconButtonClass.ts` — the inline icon action inside a
  list row, a group header or the slot beside a chat bubble (36 / coarse 44).
  Shared by the Files panel, the Git workspace and chat; it moved out of `Git/` once the file
  tree stopped writing its own copy. It takes `grow`, which picks **which of the
  two techniques above** pays for the coarse floor: growing the box by default,
  or `size-9 touch-target` when the box may not change size. Chat's `…` is the
  one caller of the second branch, because the width of its box is what the
  bubble beside it is measured against — a layout number, which a pointer may
  not decide — and because growing it would turn 44px of a phone's row into
  52px, on the axis the menu exists to give back
  ([session-fork-ui.md](session-fork-ui.md#the-slots-weight-and-what-it-costs-the-bubble)).
  Splitting it in two also cost the scan below its grip on this helper, which is
  why `web/tests/iconButtonClass.test.ts` now reads the branches directly.
- `web/src/components/common/MenuRow.tsx`'s `MenuRow` — a full-bleed row of a
  menu sheet (48, clear of the floor for either pointer). The file entry menu
  and the message menu are both built out of it
  ([session-fork-ui.md](session-fork-ui.md#entry-point)).
- `web/src/components/ui/ContentView.tsx`'s `actionIconButtonClass` — the
  bordered icon action in the bar under a file or a diff (36 / coarse 44). It was
  32px for everyone, under the floor for *either* pointer.
- `web/src/components/ui/ToggleIconButton.tsx` — the same bar's *sticky* icon
  action, the one that stays on once pressed. `actionIconButtonClass` is not
  reusable here: pressed fills the box with the accent, so border and background
  belong to the state rather than to the shape. It restates the same two
  numbers. It exists because that fill was on its way to a third hand-written
  copy.
- `web/src/components/Project/AgentRoleDetailOverlay.tsx`'s
  `stepActionButtonClass` — the step list's own reorder / delete trio. A local
  definition rather than a shared one, because it is not a sidebar list row; it
  states the same two numbers.
- `web/src/components/common/DeleteButton.tsx`'s `deleteButtonClass` — 36px box
  plus `touch-target`, for every list row's Delete. **Not overridable.** It was a
  prop until the reveal bug was fixed, and the one caller that passed it used the
  opening to reintroduce a hover reveal no touch device could undo. A contract
  that can be swapped out at the call site is not a contract; a row that needs a
  different delete affordance adds a prop *there*, so every caller gets the fix.

A control outside those cases writes its own pair inline —
`size-9 pointer-coarse:size-11` for a box that can grow, `touch-target` for one
that cannot. That is what `web/tests/touchTarget.test.ts`
enforces: the rule is the floor, not the helper, so a button that never reaches
for a helper still has to state a number.

### Deliberate exemptions

Two controls are kept under the floor on purpose, each for a reason of its own.
They are written down so the next reader does not "fix" them in passing.

#### The column resize handle

A column's resize handle stays **8px** and is not grown to 44. There is one
handle, `ui/ResizeHandle` driven by `hooks/useResizableWidth`, on the sidebar's
column — which at `expanded` holds the Git workspace's list too
([git-ui.md](git-ui.md#the-sidebars-list-and-the-detail)). Widening
it would lay a 44px drag strip down the right edge of every row in the column —
exactly where the sidebar's Delete and a Git row's `⋯` sit — and taps that
work today would become drags. A column's width is a preference (P2); Delete is an operation.

> **The floor exists to make operations reachable, not to make a preference
> easier at the cost of an operation.**

A keyboard does not need the strip to be wider either. The handle is a focusable
WAI-ARIA window splitter (`role="separator"` with its value): the arrow keys move
it a step at a time, and Home and End jump to its limits. Its focus
indicator is the same accent line that hover shows. A focus ring around an 8px
strip would be drawn over the column's own border.

#### A diff's line numbers

In the Git review and a commit's file diff a line's number cell selects the
line, for handing it to the agent or copying it
([git-changes-ui.md](git-changes-ui.md#selecting)). A cell
is one line of code tall, about 20px on a phone. Growing every line to 44px
would double the height of the code the review exists to read, and what a miss
costs is small: it selects the neighbouring line, which shows at once in the
highlight and in the selection bar's range, executes nothing, and is undone by
the next tap. The one neighbour that does execute something, the hunk bar's
Stage button, keeps the floor's spacing from the gutter. The cells are not
narrow: the unified column is at least 90px (the library sizes it to twice its
widest number), held at 44px where a phone narrows it to one number, and split
view's per-side cells, which the library sizes from 40px, get a 44px minimum width. These are
table cells rather than buttons, so the scan below does not see them; the
widths are in `index.css`, under the line selection rules.

### Outside the floor today

The shape the rule does not reach is not hypothetical, and it is not counted by
hand. `deferredControls` in `web/tests/touchTarget.ts` collects every control
that renders text, carries no `touch-target`, and states no height — neither a
number nor a token handing the height to its parent; `impliedHeight` adds each
one's vertical padding to its line box. (The ones that do hand it over are blind
spot 5 below, not this list.)

**The register below is generated.** `touchTarget.test.ts` rebuilds it on every
run and fails if this block has drifted, with the block that should replace it
on the expected side of the diff. **Nothing outside the block restates a count.**
That is not tidiness: this number spent four revisions being the previous one
plus one — 69, then 72, then 66, then 67 against a truth of 68 — in a section
that had written it down in four places, and each correction fixed the copies it
noticed. One representation with a test on it is the only thing that ends that.

<!-- census: rebuilt and compared by web/tests/touchTarget.test.ts. To update,
     paste the expected side of its diff. Do not edit by hand. -->

```text
46 controls render text, state no height of their own and carry no touch-target.

28 state their own font size, so the height below is exact: 16–40px.
18 inherit it, so the height below is an upper bound — the ancestor that
  sets it may well set a smaller one: 24–48px.

5 are under the 36px fine-pointer floor.
3 reach the 44px coarse floor, 0 of them on a read height.
0 state type this scan cannot read, listed as 0px and `unread`.

  16px  exact  web/src/components/Project/WorkDetailOverlay.tsx
  20px  exact  web/src/components/Worktree/WorktreeCreateSheet.tsx
  24px  bound  web/src/components/Settings/sections/AppearanceSections.tsx
  24px  bound  web/src/components/ui/MarkdownLink.tsx
  28px  bound  web/src/components/Chat/MessageItem.tsx
  36px  exact  packages/shared/src/components/ConfirmDialog.tsx ×2
  36px  exact  web/src/components/AppShell.tsx ×2
  36px  exact  web/src/components/Files/UploadConflictDialog.tsx ×3
  36px  exact  web/src/components/Settings/SettingsNav.tsx
  36px  exact  web/src/extensions/ExampleExtension/chatUI/CustomEmptyState.tsx
  40px  bound  web/src/components/Chat/ForkOriginBanner.tsx
  40px  bound  web/src/components/Chat/HelperPromptItem.tsx
  40px  bound  web/src/components/Chat/MessageItem.tsx ×4
  40px  bound  web/src/components/Chat/QuestionRecordItem.tsx
  40px  bound  web/src/components/Chat/ReviewerEventItem.tsx
  40px  bound  web/src/components/Chat/TaskItem.tsx ×2
  40px  bound  web/src/components/common/SidebarListItem.tsx
  40px  bound  web/src/extensions/ExampleExtension/settings/AboutSection.tsx
  40px  exact  web/src/components/Chat/ForkSessionSheet.tsx ×2
  40px  exact  web/src/components/Files/EntryNameDialog.tsx ×2
  40px  exact  web/src/components/Git/CommitSheet.tsx ×2
  40px  exact  web/src/components/Git/NewBranchSheet.tsx ×2
  40px  exact  web/src/components/PortPreview/PortPreviewSheet.tsx ×2
  40px  exact  web/src/components/Project/ProjectTab.tsx ×3
  40px  exact  web/src/components/Worktree/WorktreeCreateSheet.tsx ×3
  40px  exact  web/src/extensions/ExampleExtension/sidebarUI/CustomSidebarContent.tsx
  44px  bound  web/src/components/Worktree/WorktreeDropdown.tsx
  48px  bound  web/src/components/Auth/PasswordInput.tsx
  48px  bound  web/src/components/Chat/CommandPalette.tsx
```

Three things the numbers do not say on their own. Heights are `padding + line
box` with borders left out, so a bordered control renders a pixel or two taller
than it reads here — the error runs toward reading a control as too short, which
raises an alarm rather than excusing one. The same direction, much further: a
control whose height comes from a *child* is read as its own line box and
nothing else, because the scan measures the element that was written down and
not the subtree under it. The theme card in
`Settings/sections/AppearanceSections` reads as 24px while the label strip
inside it is `min-h-12` on its own. That one has been looked at: the strip
really is the 48px thing a thumb lands on, so read that row as a **known
over-report of this scan, not a defect waiting for someone to fix it**. A row
here is a reason to go and look, not a verdict. And `bound` means the font size
comes from an ancestor in another file:
neither app sets a root font size and preflight sets `line-height: 1.5` on
`html`, so the browser default puts that line box at 24px, while an ancestor
that sets a smaller size makes the real control shorter. An `exact` row is a
height; a `bound` row is a ceiling.

**Every `bound` row anyone has chased to its ancestor has come back shorter
than the register reported, without a single exception.** Of the ones still
listed above, the work-event card's Details reads 28 and is 20, being inside a
`text-xs` shell. Of the ones raised out of the register since — the permission
card's three buttons read 32 and were 24 for the same reason; the reconnect and
session-error banners set `text-sm` on the row, so their buttons read 24 and
were 20; the settings-error text is a `text-xs` paragraph, so its Retry read 24
and was 16. Not one came back taller,
and not one came back equal. So on the type axis `bound` does not mean
*possibly fine*: it means **worse than it looks**, and the ceiling is the
optimistic reading. The theme card runs the other way only because its height
comes from a child rather than from type — the correction above, not a
counterexample to this one.

The block above is the whole list. What the shortest of them *are*, since a file
name does not say what a control is for:

- **`Chat/MessageItem`** — the Details link out to a work item. (Allow, Always
  Allow and Deny on a permission request were here; they now state
  `min-h-9 pointer-coarse:min-h-11` and left the list.)
- **`Project/WorkDetailOverlay`** — the link up to the story or schedule the
  work belongs to, above the title of a task or a job. The app header's Back
  button on that same screen goes to the same place and is already 44
  (`headerIconButtonClass`, labelled "Back to parent story" or "Back to
  schedule"), so this is a second route rather than the route.
- **`Settings/sections/AppearanceSections`** — the theme card, which is the
  over-report described above and needs nothing done to it.
- **`Worktree/WorktreeCreateSheet`** — the link out of the setup-script note.

One more is worth naming although it clears the fine floor: `ConfirmDialog`'s
Cancel and confirm are 36px (`px-4 py-2` around `text-sm`), and every
destructive confirmation in both front ends goes through them.

**These are known and deliberately deferred, not a backlog nobody owns.**
Raising them all at once would change the phone layout in as many places, and
this repository cannot render a pixel to check the result, so they go up in
batches. The scan is what keeps that honest: it computes the
`padding + line box` shape, so the next such control shows up in the register on
the commit that writes it instead of being counted years later. The order the
batches go in is below.

### Which to raise first: R0 / R1 / R2

> **These levels are not the P0/P1/P2 of progressive disclosure above.** That
> grading asks *may this control be hidden from a finger?* This one asks *how
> much does missing it cost, so who goes first?* The two cross, and they cross
> badly. `Git/ErrorBanner`'s Details is **P1** there — delete it and there is no
> other route to the raw git output — and **R0** here, the first thing raised.
> The step editor's `Move up` / `Move down` are **P1** there and **R2** here,
> being 44px already with nothing left to raise. One name answering two
> questions is the mistake this file was written to undo when it took
> `isDesktop` apart: each reader takes it as the answer to the question they
> were asking.
>
> **`R` is for raise order, and the letter is chosen rather than left over.**
> `P` is spoken for by the grading above, and `L` by
> [sidebar-ui.md](sidebar-ui.md#visual-weight)'s **L1–L5** visual-weight rungs,
> which this file cites by that name a few sections up to size hit areas
> against. Three gradings, three letters: whichever one a reader meets, its
> letter already says which question it answers.

**R0 — the app is in a state the user did not choose, and this is the way out.**
Either of:

- **(a) The only exit.** Something the user did not ask for has failed — an
  upload, the socket, a settings snapshot, a git command — and this control is
  the only thing on the screen that leaves that state **without redoing work
  already done**. That last clause is load-bearing, and it is why the disclosure
  question is too loose to reuse here: delete `UploadQueue`'s Retry and the user
  "can still" press upload and pick the files again. Redoing is not a second
  path.
- **(b) A mis-tap that cannot be undone.** Missing costs more than a wasted tap
  — an authorization, a refusal, an overwrite, with nothing to undo it with.
  `MessageItem`'s Deny / Always Allow / Allow fail (a), since they are not an
  exit from an error, but they are the most expensive mis-tap in the app — they
  were 24px tall, side by side, and hitting Allow while aiming at Deny is a
  tool call that has already run. A rule that knew only about error exits would
  file them as R1, which is wrong.

**R1 — frequent navigation, where a mis-tap costs time and not work.** List
titles, jump links. Going back and tapping again is the whole
cost, **and** this screen or the one before it holds another route to the same
place.

**R2 — everything else.** A control whose same-screen twin already clears the
floor, an external link inside an explanatory note, and the register's own
over-reports.

**A batch raises a row, not a control.** Whatever shares a flex row with an R0
goes up with it. A 44px Retry beside a 20px Dismiss is easier to mis-tap than
two 20px buttons were: the large target pulls the thumb toward itself, and the
small one loses the near edge of its hit area to a neighbour that looks bigger
than it is. In batch 1 this pulled in exactly one extra control.

#### Batch 1, done — the banner-and-queue shape

Nine controls in five files, all now `min-h-9 pointer-coarse:min-h-11`:

| File | Controls | Level |
|---|---|---|
| `Files/UploadQueue` | Replace (Merge on a folder row), Keep both, Retry on a failed row | R0 (a) |
| `Files/UploadQueue` | Retry failed, in the queue header | R0 (a) |
| `Git/ErrorBanner` | Details | R0 (a) |
| `ReconnectBanner` (since promoted to `@pockode/shared`) | Retry now | R0 (a) |
| `ui/SettingsLoadError` | Retry | R0 (a) |
| `AppShell` | Retry in the session-error banner | R0 (a) |
| `AppShell` | Dismiss beside it | R1, in by the row rule |

**Why nine, rather than every one of them, and why the batch was cut by shape
rather than by level.** All five files are the *same shape* — a text button in
a banner or a queue row, inheriting its type or setting `text-xs`, inside a
container whose height is free to change. Solving one shape once leaves a
precedent to cite; taking every remaining shape in one go leaves one
improvisation per shape and no precedent at all. It also keeps the layout
consequences derivable: each of these either does not change height at all or
only occupies the extra pixels while something is failing, and since nothing
here can be rendered, the batch admits only places whose height can be computed
to the pixel without rendering them.

The chat-transcript controls were **R0 too and waited**, which is the point
of cutting by shape: bubble geometry belongs to
[session-fork-ui.md](session-fork-ui.md), and the permission card is a dense
`text-xs` card whose three buttons going from 24px to 44px re-spaced the whole
card vertically. They went up when the card itself was redesigned
([tool-call-ui.md](tool-call-ui.md#the-permission-card-takes-the-rows-place)):
one full-width row, `gap-2`, each box growing to the floor.

#### What is left, already graded

Written down so the next reader does not grade it again.

- **Batch 2 — R0, the chat transcript.** Done: `MessageItem`'s Deny, Always
  Allow and Allow, all R0 (b), went up with the permission card's redesign. The
  question card's Cancel and Submit were in this batch and are out of it:
  answering happens in the answer panel now, whose own controls clear the floor, and the card that replaced it holds no form at all
  ([answering-ui.md](answering-ui.md)).
- **Batch 3 — R1, text targets centred in a tall row.** `MessageItem`'s Details
  link: a 44px row using `items-center` to centre a 20px text target rather than
  stretch it. `ContentView`'s path button had the same cause and is out of it:
  a file or diff page's title now sits in the app header (`Layout/PageHeader`),
  where the pressable title box is the header's own `h-11 sm:h-12`.
  `WorkListOverlay`, `WorkDetailOverlay` and `AgentRoleListOverlay` were in this
  batch for their row titles and are out of it: the first two now list work
  through `WorkRow`, and the agent role list's row was rebuilt on the same
  idiom, so all three state their 44 instead of centring in it. What is left in
  the register under `WorkDetailOverlay` is the 16px link up to the parent work
  — a plain text link, not a centred row title, and graded below rather than
  here.
- **Nothing to raise.** `WorkDetailOverlay`'s parent link (**R2**: its
  same-screen twin, the header's Back button, already clears the floor and goes
  to the same work — the link is the one you tap when you are reading the title
  it is under, and missing it costs one tap on a 44px control four lines
  above), `WorktreeCreateSheet`'s setup-script link (R2), and the
  `AppearanceSections` theme card, which is the register's known over-report and
  not a defect.

#### What batch 1 did to the phone layout

Every number here is `padding + line box` **arithmetic, not measurement** — see
the honesty note below.

| Where | Before | After | When it is on screen |
|---|---|---|---|
| `UploadQueue` action row | 20px | 36 / 44px | while an upload is failing |
| `UploadQueue` failed row | 50px | 66 / 74px (single-line message) | same; the panel itself is capped by `max-h-[12rem]`, so the file tree does not move |
| `UploadQueue` header | 36 / 44px | unchanged | the row already held two `size-9 pointer-coarse:size-11` icon buttons |
| `Git/ErrorBanner` | 52 / 60px (short summary) | unchanged with a short summary; +20 / +28px once the summary wraps | the dismiss `X` was already 36 / 44, so Details lands inside the same `max()` — but only while it shares a line with the summary |
| `ReconnectBanner` (since promoted to `@pockode/shared`) | 28px | 44 / 52px (unwrapped) | only once the retry has escalated to an outage (`OUTAGE_AFTER_ATTEMPTS`); the ordinary "Reconnecting..." form carries no button and stays 28px |
| `AppShell` session-error banner | 28px | 44 / 52px (unwrapped) | only while a session-creation error is unacknowledged |
| `ui/SettingsLoadError` | 16px | 56 / 64px | only when a settings snapshot fails to load; with no error the component renders `null` |

The two banners' `28 → 44/52` is the **unwrapped** figure. Both wrap — the
session-error banner is `flex-wrap` with a span that does not shrink, so a long
server message already makes it taller than 28px today. **The figure that holds
whether or not it wraps is the increment: +16px on a fine pointer, +24px on a
coarse one.** `UploadQueue`'s `50 → 66/74` is a single-line figure in the same
way.

`ErrorBanner`'s *unchanged* carries a caveat of the same kind, and it is the
easier one to miss, because what wraps is not the text. The summary `<span>`
sets `min-w-0` but no `flex-1`, so what the `flex-wrap` row sizes it by is its
**max-content** width, and a summary wider than roughly 30 characters at 360px
puts Details on a flex line of its own. Once it is there it shares no `max()`
with the 36 / 44px dismiss button, so the line it occupies goes from a 16px line
box to 36 / 44 and the banner grows by +20px on a fine pointer, +28px on a
coarse one.
Which summaries do that is written down rather than open-ended: `Discard
failed.`, `Delete failed.` and the short sync outcomes stay beside Details; the
three long strings in `utils/gitSyncMessages.ts` — the diverged pull and the two
rejected pushes — do not.

One consequence is shared by all nine: the keyboard focus ring now outlines the
36px box rather than the text inside it. That is inherent to growing the box.

#### Not done: the coarse-pointer walkthrough

**Batch 1 was never looked at on a coarse pointer, or rendered at all.** At the
time this repository could not render: Playwright's `headless_shell` is missing
`libatk-1.0.so.0` and the other system libraries beside it, and installing them
needs `sudo`. It can now —
[`scripts/ui-walkthrough/`](../scripts/ui-walkthrough/README.md) unpacks those
libraries without root and drives the real server at phone sizes on a coarse
pointer — but it only walks the answering UI and the chat screen, and batch 1's
screens have not been through it. So every height, offset and clearance in this
section — and the two technique precedents this batch contributed above — is
arithmetic over `padding + line box`. What *is* machine-checked is the static
reading of the class lists in `touchTarget.test.ts` and the behavioural
assertions in the component suites. The walkthrough remains the acceptance
criterion, and it remains owed.

## Which event primitive

Choose by **what the code is doing**, not by a blanket rule.

- **Gesture tracking** (drag, swipe, resize) → `pointerdown` / `pointermove` /
  `pointerup` plus `setPointerCapture`. Mouse events on a touch screen are
  compatibility emulation the browser withholds while a gesture might still turn
  into a scroll, and they are never sent for a stylus at all. That is how the
  sidebar's resize handle came to be undraggable on a tablet.
- **Activation detection** ("did that land outside me?") → **`click`**.
  `pointerdown` fires the instant a finger touches the glass, before the browser
  knows whether this is a tap or a scroll — using it means **scrolling the page
  dismisses the overlay**. `click` is dispatched only once the gesture resolves
  to an activation, and it covers finger and stylus as well as mouse. The
  document listener must be attached **one task later**: a `click` still
  propagating picks up listeners added on its way, so the very click that opened
  the overlay would close it again.
- **The real exception:** `onMouseDown={e => e.preventDefault()}` to keep focus
  where it is. Pointer events have no equivalent — preventing a `pointerdown`
  does not stop the focus change — and the emulated event does arrive on touch,
  so this path works. `ToggleChip` is the one control that needs it. **Stated
  explicitly because a blanket "always use pointer events" would get focus
  behaviour broken.**

The guard is written around that exception: a JSX `onMouseDown` prop alone is not
flagged, while `onMouseMove` / `onMouseUp` / `onMouseEnter` / `onMouseLeave` and
any `addEventListener` for `mousemove`, `mouseup` or `mousedown` are. A drag
started from an `onMouseDown` is still caught, because it cannot be followed
without the move and the release. Two dialogs also use a bare `onMouseDown` to
stop propagation into what is behind them; that is event isolation, not pointer
tracking, and it is unaffected.

Both activation-detection hazards live once, in
`packages/shared/src/hooks/useOutsideClick.ts`, along with why its callback is
read through a ref. Call sites supply only their own definition of "inside" —
and, because only they know a click was a dismissal at all, whether to claim it
off the bubble path so one press dismisses one overlay (see
docs/answering-ui.md#who-owns-the-dismissing-click).

## Who owns the scroll boundary

**One box is the viewport, and it clips. Everything else takes its height from
its parent.** In `web` that box is the shell `AppShell` returns — `flex h-dvh
flex-col overflow-hidden` — and it should stay the only `h-dvh` in either front
end; today it is. Every other viewport-tall screen is written `min-h-dvh`, which
is a different claim: *this screen is the page, and the page may scroll.*

The rule is worth stating because the bug it prevents is invisible until it is
not. The expanded sidebar restated `h-dvh` on its column, but that column sits
in a row the shell had already shortened by whatever stood above it — the
reconnect banner, the create-session error. The column therefore ran past the
bottom of the row by exactly the banner's height, and with nothing clipping on
the way up, that overflow made the **document** a scroll container. Nothing on
screen said so: every panel in this layout does its own scrolling, so the page
has nowhere to go until a reader reaches the end of one of them. Then the wheel
chains out of the file-search results into the document and the whole screen
slides up by however much overflowed. With no banner there is no overflow at
all, which is why it read as intermittent rather than as a layout fault.

Two separate things were wrong, and both halves are the rule:

- **A child of the shell never restates the viewport height.** It takes its
  height from the row, the way the chat panel beside the sidebar always has.
  Repeating `h-dvh` inside a shell is a claim about the window made by a box
  that is no longer the window.
- **The shell clips.** That is the backstop rather than the fix for one column:
  it is exactly the viewport, so nothing inside it may grow the document, and
  the next component to state a height carelessly cannot resurrect this bug.
  Clipping the shell does not clip what covers the page: an overlay leaves it
  either by portalling out to the overlay root at the end of `body`
  (`useOverlayRoot`) — `Sheet` and `ConfirmDialog` do, and
  `ResponsivePanel` does in its mobile branch only, its desktop branch staying
  inline and *meant* to be clipped — or by being `position: fixed`, which an
  ancestor's `overflow` clips only when that ancestor is its containing block,
  and nothing on the way down to the drawer transforms. Which escape a new
  overlay takes is a property of the branch that renders, not of the component:
  `ResponsivePanel` is both.

**`overscroll-behavior` is not the answer to "the page moved".** It decides
where a scroll chain *ends*; it cannot decide whether the page should have been
scrollable in the first place. Once the shell clips, no chain reaches the page
however long it runs — so the property on whichever list a reader happened to
be in is not what holds the page still, and reaching for it there leaves the
scrollable ancestor in place for the next list to find. Where it does earn its
keep is a chain that legitimately reaches the page: the
`overscroll-behavior-y: contain` both stylesheets put on `html, body`, which
stops the browser's own pull-to-refresh from reloading the app mid-scroll. That is a browser
gesture, not a layout mistake. (`MessageList` carries `overscroll-y-contain`
too. It predates the clip and is harmless, but it is not what holds the
boundary, and copying it onto the next list would not hold one either.) So when
a wheel moves something you did not expect: find the ancestor that is
scrollable and should not be, rather than stopping the chain one level below
it.

One ancestor is scrollable on purpose: the Git list's column, in the sidebar's
Git tab. It scrolls only where even the
operation banner's header and actions and the list's floor do not fit — a
landscape phone, the soft keyboard up — so that none of them is clipped out of
reach, and at ordinary heights it never moves
([git-conflict-ui.md](git-conflict-ui.md#how-the-banner-gives-way)).

The screens that **are** the page keep scrolling, on purpose. Loading, error and
password each fill the window and own it; a server error of any length has to
stay reachable, and `min-h-dvh` is the spelling that says so. Pinning one of
these instead is not merely the wrong word for it: a centred box that cannot
grow puts the overflow on both sides at once, so a long enough error starts
*above* the top of the scrollable area, where no amount of scrolling reaches
its first line. All of `web-cluster` is of this kind — it has no shell at all,
and every one of its screens is `min-h-dvh`.

The spelling half of this — pin and contain, or say `min-h-*` — is held by
`viewportHeight.test.ts` in the gates below, which also records the two things a
source scan cannot see.

## The automated gates

These are more reliable than a checklist and are the real self-check for any PR
that touches layout or reachability. They are source **scans**, not rendering
tests, for a reason worth stating: jsdom applies no Tailwind, so a component with
a class list that never matches renders identically before and after the fix. A
per-component test cannot see any of these bugs. What has to hold is a property
of the source — and it has to hold for components nobody has written yet.

| Test | What it guards |
|---|---|
| `web/tests/responsiveTokens.test.ts` | Both stylesheets' `@theme` values **and** both their `@custom-variant` queries still match `packages/shared`; `md:` / `xl:` / `2xl:` stay retired in both; every scanned source root is mapped to a stylesheet that redeclares the two gates (the mapping is a written claim about the build, not read out of it — a line naming the wrong stylesheet would still pass); and `touch-target` really declares the two floors the scans credit it with — in **both** stylesheets, since the `Sheet` that reaches its floor through that overlay is compiled into both. Tailwind's font-size scale is untouched in both `@theme` blocks as well: the heights in [Outside the floor today](#outside-the-floor-today) are computed against a written copy of those defaults, so overriding a step — or adding one, which the scan would read as a colour — moves every height while the register goes on agreeing with itself |
| `web/tests/widthLadder.test.ts` | No retired rung (`md:` / `xl:` / `2xl:`, stacked or interpolated) appears in source. A retired rung compiles to nothing, which is silent; this makes it loud. Nor does any of Tailwind's default container sizes (`@sm:`, `@max-lg:`, `@3xs`…`@7xl`), which read like the ladder and are other numbers: a container query names its own size ([git-ui.md](git-ui.md#rows-follow-their-columns-width)) |
| `web/tests/hoverReveal.test.ts` | Hover-revealed visibility carries no width prefix; both halves share one gate; every reveal pair has a `group-focus-within` twin and does not hide with `display` |
| `web/tests/pointerEvents.test.ts` | Nothing tracks a gesture with mouse events (a bare `onMouseDown` prop is allowed — see the exception above) |
| `web/tests/touchTarget.test.ts` | Every interactive element — `<button>`, `<a>`, or anything with `role="button"` — is held to the floors as far as its source can be read ([scope](#which-controls-the-floor-is-asked-of)): an icon-only one states a box on both axes, one with text is held to whatever height it wrote down itself, and a tag that is inline by default has to blockify or the size it wrote does not count. Neighbouring controls sit ≥8px apart, over that same set of tags, wherever their container states a gap at all. A class helper with a conditional box is read one class list per branch and **every** branch has to clear the floors, since the scan does not evaluate the argument that picks one. The same run rebuilds the register of controls the floor does not reach and fails if [Outside the floor today](#outside-the-floor-today) has drifted from it |
| `web/tests/iconButtonClass.test.ts` | What the scan above still cannot say about this helper: the fixed branch's `size-9`, which is the visual rung rather than a hit area and is therefore excused by `touch-target`, and that `grow` defaults to the branch safe in a row with room to spare. The floors themselves are guarded at the call sites now |
| `web/src/components/AppShell.test.tsx` | The header's sidebar button and the sidebar's shape come from one source and can never disagree; the column's collapsed state survives a reload and a trip through the narrow tier, and stays apart from the drawer's |
| `web/src/components/ui/Sheet.test.tsx` | Drawer sits at the bottom, modal is centred, and both follow the one hook |
| `web/src/test/outsideClick.test.tsx` | A click outside dismisses and one inside does not; touch scrolling does not; the click that opened the overlay does not; the listener survives a host re-render |
| `web/src/test/responsive.test.tsx` | The ladder's absolute numbers; all three pointer gates read together on a touchscreen laptop; and that a gate is subscribed rather than sampled once, so a resize or a mouse plugged in mid-session re-renders |
| `web/tests/viewportHeight.test.ts` | Every box that pins its height to the viewport — `h-dvh` and its family, the arbitrary `h-[100dvh]` and `h-[calc(100vh-3rem)]` spellings, and any of them behind a variant prefix — keeps its own overflow to itself, or else is written `min-h-*`. `overflow-hidden` clips and `overflow-y-auto` scrolls internally, and both answer the rule just as squarely; what must not exist is the third thing, a viewport-tall box that neither contains its overflow nor admits it scrolls ([why](#who-owns-the-scroll-boundary)). Read one class list per branch, so an `overflow-hidden` in the other arm of a ternary cannot answer for the arm that pins |
| `web/tests/sourceScan.test.ts` | Each scanned root still resolves to files, so an absent-violation assertion cannot pass by reading nothing; and every root outside a project's own directory — `packages/shared`, reached through a workspace link that Tailwind's automatic source detection does not enter — is named by an `@source` in each stylesheet that claims to compile it |
| `web/tests/viewportMeta.test.ts` | Every frontend's `index.html` asks for `interactive-widget=resizes-content`, without which a soft keyboard covers the bottom of a `Sheet` and, in `web`, never flips the short-viewport gate ([why](../AGENTS.md#shared-code-pockodeshared)) |

Known blind spots, recorded as they are rather than as they should be:

1. **A control with text that never writes down a height is unguarded.** Its
   height is padding plus one line box and the check returns nothing for it,
   which is why the rule itself is scoped around this shape
   ([above](#which-controls-the-floor-is-asked-of)). The moment such a control
   does state a height, that number is read and held to both floors — which is
   where the send button's `h-9` was caught. Only a person reading the rendered
   page catches the other kind. What the scan does do is compute their heights
   and register every one of them, which turns *unguarded* into *listed* rather
   than into *checked* — the register, and the count, are in
   [Outside the floor today](#outside-the-floor-today).
2. **The spacing check only looks at containers that state a gap, and only at
   controls written literally inside them.** A row that declares no `gap-` at all
   is never examined, so two 36px buttons touching edge to edge pass — verified
   by mutation on a throwaway component with no gapped ancestor. And
   `SidebarListItem` takes its actions as a prop, so none of those tags appear in
   its own source and its `gap` is unguarded either way: packing it back to
   `gap-1` leaves the suite green. A row whose children are *components* is the
   same hole from the other side: the tags in it are capitalised, so none is
   recognised as a control and nothing is measured between them — the session
   action bar sat at `gap-1.5` (6px) between two selector components, green, until
   a third control was added and a reader noticed
   ([usage-display-ui.md](usage-display-ui.md)). All three kinds have to be read by
   a person. (A gapped *ancestor* catches some of the first kind by accident,
   measuring the inner controls against its own gap — accident, not coverage.)
3. **`sourceScan`'s per-root assertion cannot catch a root being deleted
   outright.** It catches a root pointing at a moved or renamed directory; one
   `it.each` case fewer is not a failure. Only a reviewer catches that.
4. **Only the coarse gap is checked, never the fine 4px one.** Anything clearing
   8px on a coarse pointer clears 4px on a fine one, so the hole is exactly one
   shape: a row that gets its 8px from a `pointer-coarse:` gap while its base gap
   is under 4px. There is no such row today.
5. **`self-stretch` / `h-full` / `inset-0` are believed unconditionally, and the
   parent they defer to is checked by nothing.** The tokens mean "this axis
   belongs to the layout", so the check credits the control with the full 44 and
   stops — but a container is not an interactive element, so no assertion ever
   reads its height. A `self-stretch` button in a 32px row is 32px with the suite
   green. Today's uses do hold, read one by one: `FileTreeNode`'s row and the
   Changes list's file and folder rows (`ChangedFileRow`, `ChangesSection`) are
   all `min-h-[44px]`. **No violation today, listed anyway** — the guard is green for
   a reason it cannot verify, and that is worth knowing before the third one is
   written. (`w-full` / `flex-1` are credited the same way on the width axis,
   where a control that fills its row is rarely the one a thumb misses.)
6. **A conditional class helper is read one class list per branch, and a call
   site is held to every one of them.** This is the closed half of what
   used to be a hole in the other direction: one `touch-target` anywhere in a
   helper's body cleared every caller, whichever branch they took, and
   `iconButtonClass`'s growing branch rode on the overlaying branch's word for
   eight call sites. The scan now enumerates one class list per branch and
   requires each to clear the floors. It still cannot evaluate the argument that
   picks a branch, so it asks all of them — which is the safe direction to be
   wrong in, but it means a helper whose branches are *deliberately* different
   sizes cannot be expressed and would have to be split into two helpers.
   Verified by mutation: stripping `pointer-coarse:` from the growing branch, and
   the overlay from the fixed branch, each turn the scan red and name the call
   sites; the first of those left the *old* scan green, which is the hole. The
   same run turned up a second one — reading a branch means scanning source, and
   an apostrophe in a comment (`can't`) read as an opening quote swallowed the
   class list whole, leaving the scan green through a mutation that had just
   deleted both floors. The scanner skips comments now.
7. **A declaration over 500 characters is no longer followed for the class
   helpers it names.** Splicing is by name and class tokens supply names —
   `items-start` yields `start` — so following every identifier out of a long
   body walked from one control's class list through eleven declarations into the
   WebSocket store, crediting the control with every class along the way. A body
   that long is a component or a function with logic, not a class helper. The
   short chains the arm exists for (`getActionIconButtonClass` → a constant → a
   constant) are all one-liners and are unaffected. The cost is the mirror of the
   old hole: a genuine class helper that both exceeds 500 characters *and* names
   its classes only indirectly would stop being followed, and its callers would
   be asked to state a box they already get from it. That fails loudly rather
   than quietly, and no such helper exists today.

8. **A token behind a pseudo-element variant is dropped before anything reads
   it.** Closed, and recorded because the hole it closed was invisible from
   both sides. Variant prefixes are stripped before a token is matched, which
   is right for a state or a media query — `hover:h-11` is a height this
   element can have — and wrong for `after:inset-0`, which sizes an `::after`
   overlay and says nothing about the button it hangs off. Crediting it was
   worse than generous: a stretch credits *both* axes under blind spot 5, so
   the control left the height check and the register in the same breath,
   silently. `before:` / `after:` / `placeholder:` / `marker:` / `selection:` /
   `backdrop:` / `file:` / `first-letter:` / `first-line:` tokens are now
   dropped at tokenisation, so the census and the line-box reader never see
   them either — a pseudo-element's padding or font size is no more the
   control's than its inset is. A pseudo-element overlay that really *is* the
   hit area is still expressible: it is spelled `touch-target`, which is read
   by name rather than by arithmetic. Verified by mutation: deleting
   `min-h-[44px]` from `WorkRow`'s title button, which lays an `after:inset-0`
   overlay over the whole row, left the old scan green with the register
   unchanged, and now puts that button back in the register at 20px.

9. **A control rendered by a component tag is not a control as far as the scan
   is concerned, and a reaching overlay can be clipped away by a caller.** The
   scan matches `<button>`, `<a>` and `role="button"` in source, so a router
   `<Link>` — capitalised, an `<a>` only at runtime — is never measured and
   never reaches the register. `WorktreeBadge` is today's one: `px-1.5 py-0.5`
   around `text-[11px]` is a 20px box, lifted to 44 by a transparent `before:`
   overlay. That overlay is absolutely positioned *inside* the badge, so any
   caller with `overflow` clipping between itself and the badge takes it back
   — and `WorkRow`'s meta line clips, because clipping its slots from the right
   is how the line truncates. The badge is ~26px in a work row for that reason
   (the box plus the line's padding), and it is left that way **deliberately**.
   The reason has changed once and is worth keeping straight. While work rows sat
   2px apart, 11px below the badge was 5px inside the *next* row, whose whole
   area is another work's tap target: restoring the reach would have invented a
   band where aiming at one work switches worktree, which is re-check 2 above
   answering *no*. Rows are 8px apart now (project-ui.md §2.3), so those 11px
   land in the gap and reach no other target — that argument has been retired
   rather than inherited. What still holds is the mechanical half (the clip is
   how the line truncates, and the overlay lives inside the clip) plus the
   graceful failure: a miss opens the work, which is where its worktree is
   written. **R2**: the header's worktree switcher is the same-screen route that
   clears the floor. On the work detail page nothing clips at that distance, so
   the badge is 44 there.

### The manual check that cannot be automated

**The coarse-pointer walkthrough.** Turn on touch emulation in DevTools (or blank
out the `pointer-fine` variant), and go screen by screen asking: **is every P0
and every P1 operation still possible?** One that is not is a bug. This is the
acceptance criterion for anything touching hover or hit areas.

## What went wrong

The twelve faults this document was written from. Kept because each rule above is
an answer to one of them, and because comments in the code refer to them by
number.

| # | Where | What it was | Symptom on a touch device |
|---|---|---|---|
| 1 | `common/DeleteButton` | `sm:hidden sm:group-hover:flex` | Sessions and worktrees **undeletable** above 640px |
| 2 | `Worktree/WorktreeItem` | Overrode #1's class with the same bug again | Same, written twice |
| 3 | `Files/FileTreeNode` | `md:opacity-0 md:group-hover:opacity-100` — intent correct, gate wrong | Entry `…` menu invisible; create / delete / rename all unreachable |
| 4 | `Layout/Sidebar` | Standing 288px column from 768 | Chat area 480px — narrower than `sm`, while its contents believed they were on a wide screen |
| 5 | `Layout/Sidebar` | Resize on `mousedown`/`mousemove`/`mouseup`; no collapse in the desktop branch | Those 288px could be neither dragged nor dismissed |
| 6 | `ui/Sheet` | One decision stated twice: `useIsDesktop()` **and** `md:items-center` | Bottom drawer became a centred modal at 768, out of thumb reach |
| 7 | `Layout/MainContainer` | Hamburger `md:hidden`, sidebar shape from a hook in another component | Edit either and you get a sidebar with no switch, or a switch with no sidebar |
| 8 | `Chat/InputBar` | `if (!isMobile()) textarea.focus()` — 640px standing in for "has a keyboard" | Entering a session raised the on-screen keyboard over half the display |
| 9 | `ui/Sheet` | Close button `p-1` + 20px icon = 28px | Every sheet was hard to close — under the floor for a *mouse*, let alone a thumb |
| 10 | `Project/AgentRoleDetailOverlay` | Three 36px buttons at `gap-0.5` (2px) | Move up / move down / delete packed together; Delete mis-tapped |
| 11 | `Project/AgentRoleDetailOverlay` | HTML5 `draggable` handle with `touch-none` | Could not be dragged *and* blocked scrolling there — a dead spot |
| 12 | `useIsDesktop` (768) vs. `breakpoints.ts` (640) | Two breakpoints that had never met | 640–767 was a nameless band nobody had designed for |

Two more emerged during the fixes and are worth the same billing: switching from
`mousedown` to `pointerdown` for outside-click made touch scrolling dismiss
overlays (hence `click`), and the drawer's open state survived a rotation into
`expanded` and back, so a drawer the user had never opened appeared by itself.

---

**Why this file lives here.** `docs/` holds per-feature design documents,
`docs/code/` explains a *core module*'s code, and `docs/projects/` the
project-management system. A rule set that cuts across every panel in both
front ends is none of those, so it sits beside [sidebar-ui.md](sidebar-ui.md),
which is here for the same reason. It holds only what no other document owns:
the 280px container floor stays in `sidebar-ui.md`, the 36px visual rung stays
in `sidebar-ui.md`, and only the 44px coarse hit-area floor is defined here.
