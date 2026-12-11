# Shell UI

How the web app draws a [Shell](shell.md): the Shells in the sidebar, the page
a Shell is read and typed into, the input box and its modes, and what the user
is told when something cannot be done. The server side — the process, the
markers, the records and the RPC contract — is [shell.md](shell.md), and this
document consumes that contract as written.

| Piece | Where |
|---|---|
| The Shell page (header, history, input) | `web/src/components/Shell/` — `ShellPage` (with `ShellPathText`, a path cut from the left), `ShellHistory` (the scroller, paging, the other records, the empty Shell), `ShellBlock` (a finished, running or queued block, its clamp and its `⋯`), `ShellOutput` (the lines), `shellBlocks.ts` (outcomes, the copy and viewer text), `shellCopy.ts` (the Delete confirmation's words, which the row and the page share), `ShellInput` (the controls row, the box in its three modes, the lines saying what was not done) |
| The Shells in the sidebar | `web/src/components/Session/SessionsTab.tsx` draws `ShellSection` (`Shell/ShellSection.tsx`: the header with its toggle and the New shell button from `Shell/NewShell.tsx`, and the rows, `Shell/ShellItem.tsx`) under the session list's scroller; whether it is open is `shellStore`'s `sectionExpanded` (remembered) and `sectionClosedOn` (this visit) |
| The two subscriptions and the RPCs | `web/src/types/shell.ts` (the contract's types), `web/src/lib/rpc/shell.ts` (the requests), the two subscriptions in `wsStore` beside the other watchers, `hooks/useShellListSubscription.ts` (mounted once by `AppShell`) and `hooks/useShellSubscription.ts` (the page's), and `web/src/lib/shellStore.ts`: the list of the current worktree, the Shell on screen, each Shell's command draft, the command history every Shell's box shares (`shellCommandHistory`, a `memoryHistory` from `lib/inputHistory.ts`), the input area's lines, the Shells with a `shell.run` out, the client's own checks of a command and of input (`commandProblem`, `inputProblem`), and the ids being deleted by this client. The store was approved as [web/AGENTS.md](../web/AGENTS.md) asks for a new global one |
| The route | `web/src/lib/routes.ts` — `shell: "/shell/$shellId"` and its `/w/$worktree` twin; an `OverlayState` of type `shell` (`types/overlay.ts`) |
| Paths | `web/src/lib/shellPath.ts` — `shellDir`, a directory relative to the worktree's root ([Paths](#paths)) |
| SGR colours | `web/src/lib/sgr.ts` reads a line's SGR into styled runs; `web/src/index.css` holds the `--th-ansi-*` palette and the `.ansi-*` classes both it and `ansi_up` emit ([Colour](#colour)) |

## The rules

1. **A Shell is a place, like a session.** It is a row in the sidebar under
   the sessions, it has a URL, and opening it is a push that Back retraces
   ([project-ui.md §5.1](project-ui.md#51-back-up-and-replace)).
2. **Blocks are the record; the input box is the present.** Everything above the
   input box is history the server sent — records as written, and the one
   running block as live state. Nothing the box shows is read back out of a
   record, and nothing the box decides is written into one
   ("Events are events, state is state", [AGENTS.md](../AGENTS.md)).
3. **The box's mode is the Shell's live state.** Command, input to a program,
   or a masked field: which one is read from `live.process` and
   `live.masked_input` as the server sends them. The client never guesses a
   password prompt from the output's words. The one exception is the user's:
   they may hide their own input by hand ([Modes](#modes)) — the client may hide
   more than the server says, never less.
4. **Nothing typed into a running program outlives the press that sent it** —
   not in a draft, not in a store, not in `localStorage`. The server never stores
   it ([shell.md](shell.md#masked-input)), and the client is the last place it
   could be written down.
5. **Every refusal is said where the press was made.** A command not taken, an
   input that arrived after its program ended, a start that failed: each is a
   line at the input box or in the history, never a silent no-op. The one
   exception is a control pressed after its command ended, where what the user
   asked for has already happened ([below](#ctrl-c-ctrl-d-and-kill)).
6. **One vertical scroll surface.** The history is the page's only vertical
   scroller; a long block is clamped and opens in place or in the full-screen
   viewer, never in a box of its own
   ([tool-call-ui.md](tool-call-ui.md#one-vertical-scroll-surface)).
7. **Nothing new where something exists.** `Sheet`, `ConfirmDialog`,
   `SidebarListItem`, `ClampedContent`, the full-screen viewer, the
   transcript's scroll (`useTranscriptScroll`) and its paging reserve,
   `ResponsivePanel`, the `th-*` tokens and lucide icons. The one new visual
   vocabulary is the ANSI palette, which the app was already missing
   ([Colour](#colour)); the one new piece of code beside it is the small SGR
   reader the history draws colour with, because `ansi_up` only ever answers
   with an HTML string.

## A Shell's name

A Shell has no stored name. What tells one Shell from another is what is in
it, so its name is **read from its live state** every time it is drawn:

| Shell state (`ShellListItem`) | Name | Drawn in |
|---|---|---|
| `busy`, with `command`, for at least a second on screen | the command, whole: `npm run dev` | `font-mono` |
| any other state — `none` (never started or ended), `starting`, `ready`, `busy` without `command` (a line Pockode did not write), `busy` for under a second | the last component of `cwd` | the body font |

The feature keeps the name **Shell** — the button, the section header, the
dialogs say "shell" — because "Terminal" would promise full-screen programs a
Shell cannot draw. What is read from a Shell's state is the name of one
Shell.

- **The directory's last component**, never its path: `web/src` is `src`. The
  worktree root is the root's own folder name — `pockode`, or the worktree's
  folder, as [Paths](#paths) names it. Outside the worktree it is the last
  component of the absolute path; `/` is `/`. A Shell that has never started
  has the `cwd` the server will start it in, which is the root.
- **The command is written as it was typed**, never parsed for a "program
  name": `sudo vim`, `FOO=1 npm test` and `cd web && make` are each their own
  name, for the full-screen notice's reason
  ([The running block](#the-running-block)).
- **A busy Shell takes its command's name only after it has been busy for a
  second**, and gives it back as soon as the command ends. Every `ls` makes its
  Shell busy for a few milliseconds; a name that followed it would flash in the sidebar
  and the header on every command, and would put a quick `export TOKEN=…` on
  screen in the largest text the page has. A second is the running block's own
  grace ([Before S](#the-running-block)). The second is counted once per
  Shell, not per element: `shellStore` notes when this client saw the list
  item turn `busy` with a command (a `shell.list.changed` `update`), so the
  row and the header — mounted at different moments — switch together. A
  Shell already busy when the list first reports it (the subscribe's answer,
  a resubscribe) takes the command at once: it has been running for at least
  as long. An `update` with a different command starts the count again. The
  accent dot is not delayed: it says a command is in the foreground, which it
  is.
- **Long names are cut by the element, at the end** (`truncate`), never in the
  string: the start of a command says what it is, unlike a path, whose end
  does. The whole name is the element's `title` and its accessible text.
- **Several Shells may have the same name** — two in the root, both called
  `pockode`. Nothing is added to tell them apart: a counter says nothing
  about what is in a Shell, and it would renumber as Shells come and go. What
  tells them apart is what tells two sessions with the same title apart: their
  place in the list, which is creation order and never moves
  ([The body](#the-body)), and the lit row. Once one runs
  something, its name is its command.
- **No sentence carries the name.** A dialog's title, a menu's heading, a
  region's accessible name say "this shell", "Shell" or nothing: each is
  reached from the Shell it is about, and a name that may be a 16 KiB command
  does not fit in a sentence. Accessible
  names that must tell one row's control from another's (the row's delete
  button) carry the name whole.

One helper, `shellName(item, showCommand)` in
`components/Shell/shellName.ts`, gives the name and whether it is a command; a
hook beside it, `useShellName(item)`, reads the store's busy-since for the
Shell, ticks once at the second, and calls it. The row and the header both
use the hook, so they never disagree, and draw its answer with
`ShellNameText` (the `font-mono` for a command, the whole name as `title`).
A Shell the list has no busy-since for — one known only from the page's
snapshot, busy before the list said so — is named after its command at once.

| Where | Shows |
|---|---|
| Sidebar row title | the name ([The row](#the-row)) |
| Page header title | the name ([The header](#the-header)) |
| Header `⋯` button | "Shell actions" |
| Header `⋯` panel heading | `Shell` |
| Row delete button | "Delete shell *name*" |
| Delete dialog title | "Delete this shell?" ([Deleting a Shell](#deleting-a-shell)) |
| Clear dialog title | "Clear this shell's history?" ([Clear history](#clear-history)) |
| Full-screen viewer title | `Shell · npm test` — the block's command, not the Shell's current name, which may be another command by now; `Shell` for a block without a command ([Long output](#long-output)) |
| Empty Shell heading | `>_ New shell` ([Loading, paging and the empty Shell](#loading-paging-and-the-empty-shell)) |
| History region | "Shell history" |

The document title is the project's and stays so; no Shell name reaches it.

### What the UI reads from the server

The name and the [ended notice](#shell-ended) are drawn from these parts of
the contract ([shell.md](shell.md#rpc-contract)):

| Field | Where | Used for |
|---|---|---|
| `command`, `process` | `ShellListItem` | the name while busy |
| `cwd` | `ShellListItem` (as `ShellLive.cwd`; a change is a `shell.list.changed` `update`) | the name otherwise — the list item's, so the sidebar can name a Shell nobody is subscribed to |
| `ended` | `ShellLive` and `ShellListItem` | the [ended notice](#shell-ended), from `live.ended`. The list item carries the same value so the two never disagree; the sidebar does not draw it |

What `ended` means, and what sets it, is in
[shell.md](shell.md#when-the-process-ends); the server stores and sends no name
([shell.md](shell.md#what-a-shell-is)).

`cwd` and `ended` are live state, owned by the Store, and neither is read out of
a record — whether a `restart` record exists says nothing once the history is
cleared or capped, and `cwd` on a block is where that block ran.

## In the sidebar

Shells belong to a worktree, and so does the Sessions tab's live list, so they
share the tab — but not the list. The sessions are what the tab is for; a Shell
is the way in for the moment a command has to be run by hand. So the Shells
are a **section pinned to the bottom of the tab**, under the session list's
scroller, collapsed to one quiet row until it is wanted.

```
collapsed (the default)                expanded
┌──────────────────────────────┐       ┌──────────────────────────────┐
│ main ⌄                     ✕ │       │ main ⌄                     ✕ │  worktree switcher
│ Sessions   Files   Git       │       │ Sessions   Files   Git       │  tab bar
│ [     + New Chat     ]   ⚲   │       │ [     + New Chat     ]   ⚲   │  New Chat · filter
│ Fix the login redirect     … │       │ Fix the login redirect     … │
│ Add the Git tab            … │       │ Add the Git tab            … │  the session list,
│ …                            │       │ …                            │  its own scroller
│                              │       ├──────────────────────────────┤
├──────────────────────────────┤       │ ⌄ >_ ◉ 1                  +  │  the header
│ › >_ ◉ 1                  +  │       │ >_ npm run dev         ●     │  the body: ~3½ rows,
└──────────────────────────────┘       │    pockode/web               │  then it scrolls
                                       │▌>_ pockode                   │
                                       │ >_ src  (muted: no process)  │
                                       └──────────────────────────────┘
```

The section replaced a group above the sessions, inside their scroller, built
on the premise that a worktree rarely has more than three Shells. It does not
hold: a Shell keeps its history through an exit or a restart and goes only
when it is deleted ([shell.md](shell.md#when-the-process-ends)), and nobody
tidies them, so they accumulate — and above the sessions every one of them
pushed the tab's subject down. Below the list they cannot: the section's height
is its own, and the list takes the rest.

### The section

`SessionsTab` is a column: the New Chat row, the filter's context line when one
shows, the session list's scroller (`min-h-0 flex-1 overflow-y-auto`, as now),
then the section (`ShellSection`, `Shell/ShellSection.tsx`), `shrink-0`, with a
`border-t border-th-border` and no fill of its own — the sidebar's surface, as
the rows above it.

- **Outside the session list's scroller.** The list pages forever
  ([list-paging-ui.md](list-paging-ui.md#3-the-session-sidebar--infinite-scroll)),
  so anything placed after its rows inside it could never be reached. The
  section is a sibling under it and the list's paging is untouched.
- **Always shown**, with no Shell at all, so the place a Shell is created is
  the same place it is found. With none it is the header alone: the section's
  icon and the New shell button, one L3 row — the whole cost of the feature to
  someone who never uses it ([Visual weight](sidebar-ui.md#visual-weight)).
- **Shown under every session filter.** The section is not part of the list,
  so a filter showing another worktree's sessions, or all of them, does not
  take it away: the Shells are still the current worktree's, as the worktree
  switcher above says, and reached over its connection
  ([shell.md](shell.md#what-a-shell-is)). Hiding it would make the bottom of
  the tab jump each time the filter changes.
- **Not drawn until the list has answered**, and not at all on
  [Windows](#windows): on Windows it would otherwise appear and vanish.
- **`inert` while the list is stale** (`isStale`: a worktree switch, a reload),
  for New Chat's reason — a Shell opened or created then belongs to whichever
  worktree the connection happens to be bound to. It stays drawn, at its
  height, so nothing under the thumb moves when the switch lands.

### The header

One row. The toggle takes it all but the New shell button:

| Part | Content |
|---|---|
| Toggle | a `<button>` inside an `<h2>`, `flex-1 min-w-0`, carrying `aria-expanded` and `aria-controls` the body. Holds the rest of this table, left to right. Absent while there is no Shell — there is nothing to open, and the icon is then drawn alone, `pl-6` (the toggle's `px-1`, the chevron and `gap-1.5`) so it sits exactly where the toggle's will once a first Shell appears; a [list failure](#errors) shows under the header either way |
| Chevron | `ChevronRight`, `size-3.5 text-th-text-muted`, turned 90° (`rotate-90`) while expanded — the VS Code section's convention, read before the icon |
| Icon | `SquareTerminal`, `size-3.5`, in the toggle's `text-th-text-muted` — the glyph every Shell row and the Shell page carry, so the header names the section by what it holds. A visually hidden "Shells" is its text, and `title="Shells"` its tooltip |
| Running count | while any Shell is `busy`: the row's `CircleDot`, `size-3`, and the number of busy Shells, `text-xs tabular-nums`, both `text-th-accent`, whether the section is open or not — open, the busy row may be scrolled out of the body. Not delayed: it says a command is in the foreground, which it is ([A Shell's name](#a-shells-name)). There is no total: Shells pile up until deleted, so the total mostly measures untidiness, and opening the section shows the rows anyway; a busy one is usually a forgotten dev server, the one fact worth seeing collapsed. A Shell idle at its prompt is the normal state and is not counted |
| New shell | an L5 **square** icon button at the row's end (`iconButtonClass()`), since it sits in a group header ([Visual weight](sidebar-ui.md#visual-weight)): `Plus`, aria-label "New shell" — the header already says what it adds to, as a VS Code section's `+` does |

The row is `min-h-[32px]`, which the L5 grows to 36, and 44 under a coarse
pointer ([responsive-ui.md](responsive-ui.md#hit-areas-and-spacing)); `px-2`,
the toggle `px-1` inside it so its text lines up with the rows' `px-3`. The
toggle has no resting fill and no hover fill, as an L3 header; its hover lifts
the icon and chevron to `th-text-secondary`, its focus ring is the inset
accent ring the rows use. It obeys
[the narrow-width rule](sidebar-ui.md#the-narrow-width-rule) without a
truncating element: everything in it is an icon or a number.

### Open and closed

What the section shows is one of two states, read in this order:

1. **On a Shell page it is open**, with that Shell's row lit — the sidebar
   says where the user is, as it does for a session. The lit row is scrolled
   into the body's view when the page opens and whenever the body is drawn
   open — by the toggle, or by the drawer or tab it is in being shown, since a
   drawer that was shut when the page opened had nothing laid out to scroll —
   and never on a list update. `ShellSection` notices "drawn open" as the
   body's height going from none to some, through a `ResizeObserver`. Only the
   body scrolls, as `block: "nearest"` would: `scrollIntoView` also scrolls
   every ancestor, the sidebar's `overflow-hidden` columns and a drawer still
   sliding in included.
   Collapsing it there is honoured: it stays closed **until the user leaves
   that Shell's page**. Opening another Shell
   — from New shell, Back or a link — opens the section again, for the same
   reason it opened the first time.
2. **Anywhere else it is as the user left it**, collapsed until they first
   open it.

Only a press off a Shell page is remembered. A press on one is about this
visit — the user put the list away while reading this Shell — and leaving the
page restores what they had chosen before it, as the agreed behaviour asks. So
`shellStore` holds two things, beside the list it already holds:

- `sectionExpanded`, the remembered choice, in `localStorage` under
  `pockode:shellSectionExpanded` — **per browser, for every project and
  worktree**, as the Git list's flat-or-tree is: whether someone works with
  Shells is a habit, not a property of a worktree, and a per-worktree key would
  close the section again on every worktree they create.
- `sectionClosedOn`, the Shell whose page the user collapsed it on, in memory
  only. It is cleared whenever the Shell on screen changes — to another Shell
  or to no Shell — so a later return to the same Shell's page opens the
  section again, as any arrival on a Shell page does. Pressing the toggle
  open on that page clears it too. Pressing it on a Shell page never writes
  `sectionExpanded`.

Neither is new global state: both belong with the Shell list, in the store
already approved for it ([the table above](#shell-ui)).

No height animation: the section opens and closes at once — an animated
height would move the session list's bottom edge for its whole duration.
Closed — or empty — the body stays in the document under the `hidden`
attribute, so the toggle's `aria-controls` always names an element and the
observer above always has one body to watch. When it closes with focus
inside the body, focus moves to the toggle, so it is never left on an element
that went out of view.

### The body

The rows, newest first, in a scroller of their own:
`max-h-[min(10.5rem,30dvh)] overflow-y-auto px-2 pb-2`, rows `gap-1`.

- **About three and a half rows.** 10.5rem is three one-line rows, their gaps,
  and half of a fourth: the half-row is what says the body scrolls, which a
  scroller that ends exactly on a row's edge never says. Fewer Shells, a
  shorter body — the cap is a `max-h`.
- **Never more than 30% of the viewport.** A phone held sideways has a drawer
  about 360px tall; at 10.5rem the body alone would take half of what is left
  below the tab bar. The sessions keep the rest of the tab in every state.
- **Newest first**, as the session list, by creation time — not by recency
  of use: a Shell is a place the user returns to, and a list that reorders
  whenever a command runs would move it from under the thumb. Creation time
  never changes, so neither does a row's place, and that place is also what
  tells two Shells of the same name apart. A new Shell is therefore the top
  row, and it is scrolled into view because it opens. The server lists them
  oldest first and `shell.list.changed` adds a new one at the end, so the
  section sorts them itself, by `created_at` parsed as a time (the server's
  RFC3339Nano trims trailing zeros, so the strings do not compare), then by
  id.
- **Not paged.** It is a live subscription, `shell.list.subscribe`, of the
  current worktree, kept by `shell.list.changed` with no refresh, and
  resubscribed with the session list on a worktree switch (a worktree-scoped
  watcher, dropped by `ws.Subscriptions` with the rest). The body's own
  scroll is what holds a long list.

A second scroller in the tab is the price of a section whose height is its own.
It is a small one, and the session list stays the one that fills the tab.

### The row

A `SidebarListItem`, as a session row is:

| Part | Content |
|---|---|
| Left slot | `SquareTerminal`, `size-3` — what tells a Shell from a chat titled `npm run dev`. `text-th-text-secondary` while the Shell has a process (`starting`, `ready`, `busy`), `text-th-text-muted` while it has none (never started, or ended) |
| Title | the Shell's [name](#a-shells-name): its command in `font-mono` while it has been busy for a second, otherwise its directory's name. In `text-th-text-muted` while the Shell has no process, with a visually hidden ", not running" after the name |
| Subtitle | while the title is a command: the directory, [as a path is shown](#paths), with the root's name (`pockode/web`), cut from the left; while `starting`: "Starting…"; otherwise none — the title already says where the Shell is |
| Indicator | while `busy`: `CircleDot` in `text-th-accent`, aria "Command running"; otherwise none |
| Actions | `DeleteButton`, as a session row's ([Deleting a Shell](#deleting-a-shell)) |
| Lit | while its page is open: the 2px accent bar and `th-bg-tertiary`, as the open session's row. **On a Shell page no session row is lit** — the chat named by `session` is not on screen, and two lit rows would say two pages are open. `SessionsTab` gets `currentSessionId` null under a `shell` overlay (AppShell passes the route's session under every other overlay), so pressing that session's row is an ordinary push to it |

**Muted means no process, not idle.** A Shell sitting at its prompt is ready
for a command, which is the state a Shell is for; one whose process ended, or
never started, has to be started before it runs anything. The muted icon and
title say that much. The [ended notice](#shell-ended) on its page says the rest
— the sidebar does not draw `ended`, and does not tell "ended" from "never
started": both are opened the same way and start on the first command. The lit
row of a muted Shell keeps the muted title; the bar and fill say it is open.

**A busy Shell does not spin.** The spinner rule allows two animated surfaces,
a running session row and the chat's tail line
([lifecycle-ui.md §1.5](lifecycle-ui.md#15-the-spinner-rule)), because a
spinner asserts output is arriving right now. A Shell's command is often a dev
server, busy for hours and silent for most of them; a spinner there is the
two-hour spinner that rule was written against. The static `CircleDot` in
accent is `running`'s glyph without the animation, which is what it means: a
command is in the foreground. A Shell that is `starting`, with or without a
queue, draws nothing beyond its subtitle.

There is no unread dot: a Shell has no notion of read, and inventing one for
output nobody asked to be told about would be a second attention system.

### Creating

Pressing **New shell** calls `shell.create`, then opens the new Shell — a push,
which below `expanded` closes the drawer, as a session row does
([Which presses close the drawer](sidebar-ui.md#which-presses-close-the-drawer)).
It does the same whether the section is open or closed: opening the Shell's
page opens the section with the new row lit, so there is no state in which a
press creates a Shell the user cannot see.

While the call is out the button shows a spinner in place of its icon and
ignores presses. The drawer closes **when the Shell is created, not at the
press**, by the rule a handoff follows
([sidebar-ui.md](sidebar-ui.md#a-handoff-closes-the-drawer-when-it-lands)):
a failure has to be shown where the press was made. A failure shows as an
`role="alert"` line directly under the section's header, open or closed,
`text-th-error`, with a `✕` to dismiss it: `worktree_deleting` reads "This
worktree is being deleted.", and anything else the server's message.

A new Shell has no process and no history, and is named after the worktree
root it will start in ([A Shell's name](#a-shells-name)). There is no rename,
so a name is never an input. New Chat is again the only control in its row
beside the filter: a Shell is created where Shells are.

### Windows

`shell.list.subscribe` answering `supported: false` leaves the section out,
and nothing else changes. A control that can only say "no" would cost every
Windows user its pixels on every visit; the place a Windows user reaches a
Shell at all is a link from another machine, and that page says it
([Not supported](#not-supported-windows)). [platforms.md](platforms.md) says it
for anyone deciding whether to use Pockode there.

### Accessibility in the sidebar

- The section is a `<section aria-label="Shells">`; its header is an `<h2>`
  with the toggle inside, the disclosure pattern, so a screen reader's heading
  list reaches it as it reached the old group header.
- The toggle's accessible name is its text plus the indicator's words:
  "Shells, 1 running" — the dot carries a visually hidden "*n* running"
  rather than an `aria-label` on an `img`, so it reads as part of the name.
- New shell is a sibling of the toggle, never inside it: a button inside a
  button is not reachable on its own.
- Keyboard order is header toggle, New shell, then the rows; Enter and Space
  toggle. Nothing is keyboard-only and nothing is pointer-only.

## The Shell page

### Where it sits

A Shell is a **page over the chat**, `OverlayState` `{ type: "shell", shellId }`,
at `/shell/$shellId` (and `/w/$worktree/shell/$shellId`), carrying the
`session` every overlay carries. It hides the composer
(`composerHiddenOverlays`): the Shell has an input box of its own, and two at
the bottom of one screen would be one too many.

Why a page over the chat and not a fourth kind of main-area owner beside the
session: every rule that already exists for a page — the history trail, the
scroll memory, Back and up, `replaceSession` when the chat underneath goes,
the redirect when its worktree goes — applies to it unchanged. A Shell made a
peer of the session would need its own copy of each, and AppShell's
session-redirect logic is the one place in the app nobody wants a second copy
of. The cost is a `session` in a Shell's URL that the Shell does not draw,
which is what every overlay already carries.

- **Opening** a Shell — its row, New shell — is a push.
- **← goes up to the chat**, the session named by `session`, as Settings' does
  ([project-ui.md §5.1](project-ui.md#51-back-up-and-replace)).
- **A session row pressed on a Shell page** pushes that session, and the Shell
  page is behind it in history.
- **Deleting the Shell on screen goes up**, as every deletion from its own page
  does.

So the change to the routing is: the route, the `shell` `OverlayState`, its
entry in `composerHiddenOverlays`, and `parentOf` naming the chat as its parent
(`types/overlay.ts`).

### The header

```
375px
┌───────────────────────────────────────────┐
│ ☰  ←  src                              ⋯  │  idle: its directory's name
│       pockode/web/src · zsh               │
└───────────────────────────────────────────┘
┌───────────────────────────────────────────┐
│ ☰  ←  npm run dev                      ⋯  │  busy: its command, mono
│       pockode/web/src · zsh               │
└───────────────────────────────────────────┘
```

`PageHeader`, with `back: { to: "chat" }`:

- **Title**: the Shell's [name](#a-shells-name), from its `ShellListItem`, as
  the row's: the command in `font-mono` while busy, otherwise the directory's
  name. Before the list or the snapshot has given an item there is no title
  yet (the skeleton's), and after a failure it is `Shell`.
- **Subtitle**: the live `cwd`, [as a path is shown](#paths), then `· zsh` or
  `· bash` while a process exists (`live.shell`) — the fallback from an
  unsupported `$SHELL` is visible rather than silent
  ([shell.md](shell.md#which-shell)). No process: the cwd alone.
- **`⋯`** (`headerIconButtonClass`) opens a `ResponsivePanel` menu with
  `Clear history…` and `Delete shell…`, the latter in `text-th-error`, under
  the heading `Shell`; the button's accessible name is "Shell actions". Both open
  a `ConfirmDialog` ([Clear history](#clear-history),
  [Deleting a Shell](#deleting-a-shell)). The panel is a layer, so Back closes it
  ([project-ui.md §5.2](project-ui.md#52-back-closes-the-topmost-layer)).

### Paths

A directory is shown **relative to the worktree's root, under the root's own
folder name**, because that is how the user thinks of where they are:

| `cwd` | Shown |
|---|---|
| the worktree root `/Users/me/pockode` | `pockode` |
| below it, `/Users/me/pockode/web/src` | `pockode/web/src` in the subtitle; `web/src` on a block ([below](#a-block)) |
| outside it, `/tmp/x` | `/tmp/x`, absolute |

The root is the connection's `work_dir` (`wsStore.workDir`). A path that has to be
cut is cut **from the left**, as `PathLine` cuts one — the end of a path is the
part that says where it is. The full path is the element's `title` and is said
whole to a screen reader.

### The page's layout

```
375 × 667, keyboard down                      while a command runs
┌───────────────────────────────────────┐    ┌───────────────────────────────────────┐
│ ☰ ←  web                           ⋯  │    │ ☰ ←  npm run dev                   ⋯  │
│      pockode/web · zsh                │    │      pockode/web · zsh                │
├───────────────────────────────────────┤    ├───────────────────────────────────────┤
│ ░░░░░░░░ older records load ░░░░░░░░░ │    │ $ npm test                         ⋯  │
│ ─────── New shell · 08:52 ─────────── │    │ web · 09:01 · 7.0s  [✕ Exit 1]        │
│ $ git status                       ⋯  │    │  FAIL src/auth.test.ts                │
│ web · 09:00 · 0.1s ✓                  │    │ ✓ 12 passed  ✗ 1 failed               │
│ On branch main                        │    │                                       │
│ nothing to commit, working tree clean │    │ $ npm run dev                         │
│                                       │    │ web  [◉ Running 12m 3s]               │
│ $ npm test                         ⋯  │    │  VITE v8.0.0  ready in 412 ms         │
│ web · 09:01 · 7.0s  [✕ Exit 1]        │    │  ➜  Local:   http://localhost:5173/   │
│ ⌃ Show 340 earlier lines              │    │                                    ↓  │
│ ✓ 12 passed  ✗ 1 failed               │    ├───────────────────────────────────────┤
├───────────────────────────────────────┤    │ [Ctrl-C] [Ctrl-D] [Kill]              │
│ ┌ $ Run a command ──────────────────┐ │    │ ┌ Input to npm run dev ─────────────┐ │
│ └───────────────────────────────────┘➤│    │ └───────────────────────────────────┘➤│
└───────────────────────────────────────┘    └───────────────────────────────────────┘
```

Three rows, the page's whole height: the header, **the history** (the one
vertical scroller — its own, as the chat's transcript is, not a `PageBody`: it
opens on the newest command — its end, or its top when it is taller than the
view ([Scrolling and following](#scrolling-and-following)) — rather than where
the reader last was), and **the input area** pinned at the bottom (the
controls row while a command runs, then the box). The history is
`max-w-4xl mx-auto` on wide screens, as the chat's transcript is; the output
itself does not care about the measure, because it is fixed-width lines that
wrap.

## The history

The history draws, oldest at the top: the records the subscription holds, in
seq order, then the running block and the queued commands from the live state.

### A block

```
$ npm test --run --reporter=verbose    ⋯     command: mono text-sm medium, primary
web · 09:01 · 7.0s  [✕ Exit 1]               meta: text-xs, muted, then the badge
┌──────────────────────────────────────────┐
│ ✓ 12 passed                              │  output panel: bg-secondary, rounded
│▌✗ 1 failed                               │  output: mono text-xs, wraps
└──────────────────────────────────────────┘
  muted notes                                notes: below the panel
```

- **The command line** is `$ ` (muted, `aria-hidden`) and the command in
  `font-mono text-sm font-medium text-th-text-primary`, `whitespace-pre-wrap
  break-all` — a command is copied out as often as it is read, so it wraps
  rather than truncating. The weight, not a colour, is what sets it apart from
  its output: the `$` stays muted, because accent marks one thing at a time
  ([sidebar-ui.md](sidebar-ui.md#visual-weight)) and in the history that is
  the running block's badge. A block with no `command` (a line the shell read
  that Pockode did not write, [shell.md](shell.md#a-blocks-bounds)) shows
  `$ ` and an italic muted "a line typed into the previous command" — the
  honest description, since the server cannot say which line it was.
- **The meta line**, `text-xs text-th-text-muted`, a wrapping flex row: the
  directory and times as one item, parts joined by ` · `, then the status
  badge as the last item, so on the narrowest phones the badge drops to a line
  of its own rather than squeezing the directory:
  1. the block's `cwd`, relative to the worktree root without the root's name
     (`web`, `web/src`; the root itself is `.`), cut from the left. When
     `end_cwd` differs (`cd ..`), `web → .`;
  2. the start time, `formatTime(started_at)` — `submitted_at` when it never
     started ([time-display-ui.md](time-display-ui.md));
  3. the duration, `ended_at − started_at` through `toolRun`'s
     `formatDuration` (`0.1s`, `7.0s`, `12m 3s`), absent when it never started;
  4. the status badge, [below](#outcomes): what state the block is in, at a
     glance, by icon and tint and not only by words.
- **The output** sits in a panel, `mt-2 rounded-md bg-th-bg-secondary px-3
  py-2` — the chat's convention that a body is a `bg-th-bg-secondary` box
  ([tool-call-ui.md](tool-call-ui.md)), so a Bash call and a Shell command read
  alike. Everything of the output is inside it: the lines, the omitted-lines
  marker, the clamp and its controls, the huge head and tail. A block with no
  output has no panel, so `cd` and `export` stay compact; a running block's
  panel appears with its first line. The lines are `font-mono text-xs
  leading-4`, `whitespace-pre-wrap [overflow-wrap:anywhere]`. The server's PTY is 100 columns
  ([shell.md](shell.md#one-shell-in-a-pty)); at 375px about 48 columns of
  `text-xs` fit, so a full line becomes two or three rows. Wrapping is the
  phone's answer, chosen in the server's design, and there is no horizontal
  scroll in the history. A wrapped row is indented by nothing: output's own
  indentation is meaningful and a hanging indent would invent some. An empty
  line keeps its height.
- **The `⋯`** (L5 square, `iconButtonClass`) opens a `ResponsivePanel` menu:
  `Copy command`, `Copy output`, `Run again`, `Edit`. Absent on the running
  block, which has the controls instead, and on a block with no command but for
  `Copy output`. `Run again` submits the same command; `Edit` puts it in the box,
  replacing what is there — appending would build a command nobody typed. Both
  are offered only while the box is in command mode, so what `Edit` replaces is
  a command draft, never input to a program; `Run again` also waits for the
  connection and for a command still being sent, as ➤ does. Copy uses
  `useCopyToClipboard`, and is left out where `canWriteClipboard` is false —
  the text is selectable there ([cli-login-ui.md](cli-login-ui.md#copying)).
  `Copy output` copies the kept lines as plain text, SGR removed, with the
  omitted-lines marker as its own line.

Rows are separated by space (`mt-5`), not hairlines or cards: a card per command
puts a frame around every `ls`, and with no hairline between blocks the
restart and cleared dividers are the only ones, so they read as events between
runs. The muted notes a block ends with (`outcomeNote`, the full-screen
notices) sit `mt-1.5` below its panel.

### Outcomes

The badge is `inline-flex rounded px-1.5 text-xs leading-4 tabular-nums`, a
`size-3` icon (`aria-hidden`) and sentence-case words (`ShellStatus`; the words
are `outcomeMeta`'s):

| `outcome` | Badge | Output |
|---|---|---|
| `exited`, 0 | `Check`, muted, no fill or padding; the word `Succeeded` sr-only | as kept |
| `exited`, 1–128 | `X` `Exit n`, `bg-th-error/10 text-th-error` | as kept, the last five lines red (below the table) |
| `exited`, 129–159 | `Ban` `Exit n` and the signal, `bg-th-bg-tertiary text-th-text-secondary`: `Exit 130 · interrupted` (SIGINT), `137 · killed` (SIGKILL), `143 · terminated` (SIGTERM), `129 · hung up` (SIGHUP), otherwise `· signal n−128` | as kept |
| `exited`, other | as 1–128 | as kept, the last five lines red |
| `exited`, no code | none | as kept |
| `not_run` | `CircleMinus` `Not run`, as a signal's tint | none, and a muted line: "The shell didn't run this line — a syntax error, or an unfinished quote that was cancelled. Its message, if any, isn't kept." |
| `dropped` | `CircleMinus` `Not run` | none, and a muted line: "Dropped from the queue — the shell stopped before it ran." The record says no more than that, and the cause — a failed start, an exit, Pockode stopping — is whatever the history shows around it |
| `shell_exited` | `CircleMinus` `Shell exited` | as kept |
| `stopped` | `CircleMinus` `Stopped` | as kept, then a muted line: "Stopped by Pockode — a restart, a shutdown, or this Shell being deleted." |

A success gets a quiet check rather than nothing — nothing is what made a
block's state unreadable — and a muted one, not `th-success`: green on the
light grounds is under the 3:1 a meaningful icon needs, and green is kept off
what is merely fine. The red badge is the pair `FAILURE_TEXT` already uses;
the icon and the word "Exit" carry the meaning beyond colour.

A failed command keeps the transcript's convention: its last five lines are
`FAILURE_TEXT` (red) — `ToolResultDisplay`'s rule, so a Bash call and a Shell
command fail the same way on screen. **A death by signal is not a failure on
screen**: 129–159 is nearly always the user's own Ctrl-C or Kill (or a
hangup), and a dev server stopped on purpose ending in five red lines of
ordinary log would be red for a state that is merely unusual
([sidebar-ui.md](sidebar-ui.md#visual-weight)). The words still say what
happened. A block with `full_screen: true` adds a
muted line at its end: "A full-screen program ran here; its screen wasn't
kept."

### Omitted lines

A block's output is its head and its tail ([shell.md](shell.md#caps)). Where
lines were cut — `omitted` on a record, `[head_end, tail_start)` on the running
block — a muted, centred line stands in for them, the full width of the output:

```
                 ·· 5,120 lines not kept ··
```

It is text, not a control: those lines no longer exist anywhere.

### Other records

- **`restart`** — a divider: a hairline with the words centred on it,
  `text-xs text-th-text-muted`, led by a `RotateCcw` icon: **"New shell ·
  `formatCompactDateTime(at)`"**
  (`New shell · 14:02`, a date in front on another day, as the `cleared`
  divider). With `cwd_missing`, a second line under it: "Started in `pockode` —
  the previous directory no longer exists." (`pockode` is the record's `cwd`;
  the missing path is not in the record, and is not dug out of an older one.)

  The words are vague on purpose. What a new shell loses is everything the
  old process held — exported variables, an activated virtualenv, functions,
  aliases defined by hand, background jobs, `set` options, the directory
  stack — and naming one of them would read as if the rest had carried
  over. "New shell" says the one true thing: what follows
  ran in a different process from what came before. The divider marks *where*
  in the history the process changed; *that* it ended was already said, before
  the command, by [the ended notice](#shell-ended). It is never folded away or
  clamped.
- **`start_failed`** — a block in error tone, `border-l-2 border-th-error pl-3`:

  > **The shell didn't start.** No prompt after 20 seconds.
  > *(or)* **The shell didn't start.** It exited during startup (exit 1).
  >
  > *the last lines it printed, as output, in the output panel*
  >
  > A startup file — `.zshrc`, `.zprofile`, `.bash_profile` — may be waiting for
  > input or exiting. The next command tries again.

  The words are the client's, picked by `reason`; the lines are the record's.
- **`cleared`** — the first thing in a cleared history: a divider led by an
  `Eraser` icon, "History cleared · `formatCompactDateTime(at)`". It is kept
  rather than hidden, so a history that starts mid-way does not look like a
  fault.

### Queued commands

Each `live.queued` entry is a block with its command in `text-th-text-muted`
and, for its meta line, a `Clock` `Queued` badge (`bg-th-bg-tertiary
text-th-text-muted`), below the running block (or at
the end when nothing runs). They are live state: the server's next `live`
moves them, and a `block` record with the same `run_id` ends one. There is no
way to take a command out of the queue in v1 ([Deliberately not done](#deliberately-not-done)).

A command submitted here is drawn once the server's state holds it — queued,
running or, for a fast one, already a record; until then only ➤'s spinner
says it is on its way ([Commands](#commands)). A block the client drew itself
would have to be matched to the server's by its text, and two identical
commands are ordinary.

### The running block

`live.running` and the `RunningOutput` from the snapshot and `shell.output`
(applied exactly as [shell.md](shell.md#notifications) says). It is a block
like any other, with:

- **Meta**: `web`, then a `CircleDot` `Running 12m 3s` badge on
  `bg-th-accent/15` — the one accent in the history, so the running block finds
  the eye by itself. The icon is `text-th-accent` and the words the body colour:
  accent text on its own tint is under AA in the light variants, which
  `tests/tint.test.ts` holds for every accent tint. The time follows the
  live-run counter's rules ([tool-call-ui.md](tool-call-ui.md#live-run)): `formatElapsed`,
  `tabular-nums`, ticked by the shared `useElapsedMs`, its own component. It
  **never subtracts the server's `started_at` from the phone's clock**: a start
  this client saw arrive in a `shell.live` is counted from when it arrived; a
  start known only from a snapshot is counted through the snapshot's
  `server_time` and when it arrived (`readServerClock`,
  [frontend-state.md](code/frontend-state.md#times-on-a-run)), so the two
  clocks never have to agree. No spinner: the elapsed time is the
  liveness, and it cannot lie the way a spinner over a silent dev server does.
- **Before S** (`started_at` absent) the meta line is `web` and a `Clock`
  `Waiting` badge, as a queued one's. For its
  first second on screen nothing more; after that, a muted line: "Waiting for the shell to run this line." While it is
  `busy` with no S for longer than that, the likeliest cause is an unfinished
  quote at the continuation prompt ([shell.md](shell.md#a-blocks-bounds)), so the
  line adds: "If the line has an unclosed quote, type the rest below, or press
  Ctrl-C."
- **A full-screen program** (`live.full_screen`): a notice in place of the
  output's growth, `border-l-2 border-th-warning pl-3 text-sm`:

  > **A full-screen program is running, which a Shell can't show.**
  > Quit it if you know how, or press Ctrl-C or Kill.

  The command is already on the block's own line above it, so the notice does
  not try to pick the program's name out of it (`sudo vim`, `FOO=1 less`).
  Output kept before it stays above the notice.
- **Not clamped**, up to [huge](#long-output). The running block is the one the
  user is watching.

When the `block` record with its `run_id` arrives, the record replaces it in
place, at the same position — the same row and the same elements
(`RunBlock` draws both), so focus, a clamp opened in place and the reader's
anchor carry over — records arrive before the live state that drops
the running block ([shell.md](shell.md#notifications)), so there is never a
frame with both or neither.

### Long output

The history's blocks use the transcript's clamps
([tool-call-ui.md](tool-call-ui.md#budgets)), with one difference:

- **The newest finished block and the running block are drawn whole** — the
  newest is what the user ran the command to read — **up to huge**
  (`HUGE_SCREENS`, [tool-call-ui.md](tool-call-ui.md#huge-content)), past which
  the history draws **its head and its tail** and the viewer draws it whole
  (below).
- **Every older block is clamped at the main budget, read from its end**: it
  fades at the top, with `Show N earlier lines` at the top of the output
  panel, since the end of a command's output is how it ended. Opened, it stays
  open while it is on screen.

**A block drawn whole that is huge** draws, in place of the transcript's one
slice ([tool-call-ui.md](tool-call-ui.md#huge-content)), three rows:

```
│ $ npm run dev                         ⋯ │
│ web  [◉ Running 12m 3s]                 │
│  VITE v8.0.0  ready in 412 ms           │  ← head: the first 40 lines
│  ➜  Local:   http://localhost:5173/     │
│ …                                       │
│      ⤢ Open full output · 12,408 lines  │  ← centred
│ 10:41:07 [vite] hmr update /src/App.tsx │  ← tail: the last 40, live
│ …                                       │
```

- **The head**: the first lines, at most 40 lines and 16,000 characters
  (`sliceOutputEnds`, `lib/hugeContent.ts`, over `sliceText`'s start and end).
- **A centred row** holding the clamp's own *⤢ Open full output · N lines*
  button (`HugeOpenButton`), N counted as any huge block's.
- **The tail**: the last lines, under the same limits, starting no earlier than
  the line after the head, so no line is drawn twice — with 80 lines or fewer
  it is simply the rest. While the command runs it is the live end, recomputed
  on each flush, its lines keyed by line number so the moving cut redraws only
  what is new ([Colour](#colour)). A failure's last five red lines are in it.

Read from the top ([Scrolling and following](#scrolling-and-following)), the
reader gets the start — a dev server's URL, `git log`'s newest commits;
following, they get the live end. A head alone would leave nothing to follow
on a running dev server, and a tail alone would put `git log`'s oldest commits
at the top. The DOM stays bounded either way, and it is the shape the server
keeps a long output in ([shell.md](shell.md#caps)). The viewer opens such a block at
its start; an older block, read from its end, opens at its end
([tool-call-ui.md](tool-call-ui.md#per-kind-of-content)).

What a clamp or *Open full output* counts is what the viewer opens: the kept
lines, with the line that says how many were not kept among them — a build
that printed 60,000 lines and kept the head and the tail says the lines it
kept, and the marker says the rest.

A block that is cut offers **⤢ Full screen** in its clamp's row, as a
`HeaderlessMainBlock` does, and a huge one its *Open full output* in its place:
the full-screen viewer, a `Sheet` in its
`fullScreen` form, with its title `Shell · npm test` ([A Shell's name](#a-shells-name)), the command as its
subject, wrap / copy / find, and the output drawn by `VirtualLines` and colour
parsed by `parseOutput` ([tool-call-ui.md](tool-call-ui.md#full-screen)). The
history owns one `FullScreenHost`, as each transcript does — with no
`CoveredSurface` around it: the Shell page is an overlay, which is unmounted
rather than covered when the user goes elsewhere, and its viewer with it. A
block publishes under `shell:<run_id>`: the running
block and its record share the key, so a viewer open on a running command
carries on into its result, as *Output so far* does into *Output*. Live output
in the viewer follows its tail while the reader is at the end.

### Colour

Output arrives as text and SGR only, each line starting in the default style
([shell.md](shell.md#escape-filtering)), and the history draws it as React
nodes — styled runs of text — never as an HTML string: `lib/sgr.ts` reads the
SGR the server re-emitted, and nothing a program printed ever reaches
`innerHTML`. That is why it is not `ansi_up`, whose only output is HTML; the
reader is small because the server already reduced every line to the codes it
knows. It names the colours exactly as `ansi_up`'s `use_classes` does, so one
palette serves both, and the full-screen viewer still parses with `ansi_up`
(`parseOutput`), as it does for a Bash call. Because every line starts in the
default style, **each line is parsed on its own**, and a line's runs are
memoised on its text and keyed by its line number (`ShellOutput`): a 100 ms
flush re-parses and redraws only the lines it replaced — or, as the cut
between head and tail slides along, the lines that are new — never the whole
block (up to a few hundred KiB). A line
drawn alone — after a cut, on a new page, from a snapshot — is right for the
same reason.

The sixteen basic colours come out as classes — `ansi-red-fg`,
`ansi-bright-blue-bg` — which **no stylesheet in the app styled before**: a Bash
call's red `FAIL` reached the transcript as an unstyled span. The Shell is
where coloured output is the point, so this is where it is fixed, once, for
both:

- `index.css` declares a fixed palette, `--th-ansi-*`, with a light and a dark
  set (VS Code's terminal defaults are the starting point), not the theme's
  semantic tokens: `th-warning` is too pale on the light themes to carry text
  ([sidebar-ui.md](sidebar-ui.md#visual-weight)), and a program's yellow is not
  a warning. The 16 `ansi-*-fg` and 16 `ansi-*-bg` classes, in the
  `components` layer, read it. Each foreground is moved only as far as it
  needs to clear AA; a background keeps the foreground's colour, except black
  and white, which stay black and white as backgrounds.
- Text with no colour class has the output's own colour; the default has no
  class, so nothing is needed for it.
- Bold, faint, italic, underline, strikethrough and overline are inline styles
  (`font-weight: bold`, `opacity: 0.7`, …), as `ansi_up` writes them; concealed
  text (SGR 8) is drawn transparent, still there to select.
- The 256-colour and true-colour sequences are inline `rgb()` (the first
  sixteen of the 256 are the classes): they are what the program asked for,
  and mapping them to the theme would be guessing. A true-colour black on a
  dark theme is the program's choice, and the user's terminal would draw it the
  same way.
- `web/tests/ansiColors.test.ts` holds the sixteen foregrounds over
  `th-bg-primary` in every theme of their mode at **4.5:1**: the colour of a red `FAIL` is
  the colour of the text itself, and owes the floor every text colour here
  owes. So the palette is not literal where the literal colour could not be
  read: `ansi-black` on a dark theme and `ansi-white` on a light one are drawn
  as the nearest values that clear the floor, which is what a terminal's
  "minimum contrast" setting does too. Text over an `ansi-*-bg` class is the
  program's own pairing and is not checked.

### Loading, paging and the empty Shell

- **Opening** subscribes (`shell.subscribe`, the default `limit`) and shows a
  skeleton of three blocks until the snapshot lands; the input box is drawn at
  once and disabled until then.
- **Older records** load as the reader nears the top — the chat's paging
  ([agent-chat.md](agent-chat.md#history-paging)), its trigger and its
  `HistoryReserve` — through `shell.records.page` with the oldest held seq. The
  reserve above the oldest record is the sentinel; a failure shows on it in
  `text-th-error`, "Couldn't load earlier commands: *message*", with `Retry`.
  A page that lands after the history was replaced by a snapshot or cleared is
  dropped (it would leave a gap, or bring back what was cleared), and the
  reserve asks again if there is still more.
- **An empty Shell** (no records, no queue, nothing running) shows, centred in
  the history:

  > `>_` **New shell**
  >
  > Commands run in `pockode`. `cd`, `export` and an activated virtualenv carry
  > over to the next command.
  >
  > Anything running here stops when Pockode stops or restarts.

  The last line is the [limit](shell.md#when-the-process-ends) said where a user
  decides to start a dev server here. It is said once, here, not on every
  running block, where it would be noise by the third time.

### Scrolling and following

The history follows the transcript's rules
([agent-chat.md](agent-chat.md#where-the-view-sits)), with one of its own:
**long output is read from its top.**

- **While the reader follows, the view follows the end — but never past the
  top of the current row.** The *current row* is the running block's, or with
  nothing running the last record's (a finished block, a divider, a start that
  failed); a queued block never is. Once what is below that row's top no
  longer fits in the history, following stops there: the row's top edge sits
  at the view's top, `$ npm run dev` just under it, and the
  view is anchored on it as if the reader had scrolled there. Output keeps
  arriving below, and once the end is more than 50px below the view the
  button and its dot say so, as they do in the chat.
- **Fits** is measured against the history's own height, so the soft keyboard
  opening or the input box growing can be what makes the current row overflow;
  the view then stops at its top. On a phone that is the visible difference
  from a terminal, and it is by design: the keyboard is up because the user is
  about to type, and the press that sends what they type follows again (below).
  Put away without sending, the keyboard gives the height back: the row fits
  again, where the stop would never have stopped it, so following resumes —
  the view goes to the end — rather than being lost with nothing on screen to
  say so. The same holds for a view that is short for a moment as the page
  opens: once it has its height, the last row fits and the view is at the end.
  A view the reader has moved since is theirs, and stays.
- **No jump.** The view moves down with the end until it reaches the row's top,
  then stays. A tall row that appears in one commit — `git log` finishing inside
  one 100 ms flush — is placed at its top in that same commit, before paint,
  and the frame painted before it was above that row, so nothing on screen
  goes back up.
- **A short history is not pushed up.** Rows sit on the bottom of the track as
  in the chat; no spacer lifts a short command to the top, which would push the
  last few commands off the screen after every `pwd`. The row's top is the
  furthest the view goes, not where it has to be.
- **Scrolling up stops following**, and nothing new moves the reader. The
  chat's `ScrollToBottomButton` appears, centred at the bottom of the history,
  with its unseen dot while something arrived below.
- **Going to the end yourself goes past the stop.** The button, or scrolling
  down to the end, on a row whose top the end already puts above the view,
  *releases* that row: the view follows its end from then on, as in the chat.
  Only a different current row — the next command — is stopped at again. While
  the row still fits, nothing is released, and the stop still catches it if it
  overflows later. A tap on the history (to put the keyboard away) is not a
  scroll and changes nothing.
- **Submitting a command, or input to one, follows again** by the same rule —
  the press says where the user is looking — so a row the end has already gone
  past is released and its end shown, and the new command's row is read from
  its top once it overflows.
- **A page of older records** goes in front without moving what the reader is
  looking at.

| Event | Where the view goes |
|---|---|
| Opening the page, or coming back to it (it remounts) | The current row's top if what is below it is taller than the view, else the end |
| A snapshot replacing a paged history | As on opening |
| A new current row while following: your submit, *Run again*, another device's command, the queue moving on, a fast command arriving only as its record, Clear history | Follows; stops at the row's top once it overflows |
| The button, or scrolling to the end, past a row taller than the view | Follows that row's end; the next row is read from its top again |
| The same while the row still fits | Follows, and stops at the row's top if it overflows later |
| A record replacing its running block | Nothing changes: it is the same row element, so the stop, its release and an anchor carry over |
| The reader anchored elsewhere | Nothing moves; a new block brings the dot |
| Ctrl-C, Ctrl-D, Kill, older pages landing | The press or the page moves nothing itself; what it brings is followed as above |

**The button says when output is arriving.** While the running block's output
has changed within the last 2 s (`ARRIVING_MS`, one timer restarted on each
flush), the button's arrow is `text-th-accent` and, under `motion-safe:`,
nudges down 2px on a 1.2 s ease-in-out loop (`animate-arriving-nudge` in
`index.css`); under reduced motion it is accent and still. Only output that
actually arrived counts — never merely running, by the
[spinner rule](lifecycle-ui.md#15-the-spinner-rule) — so a silent dev server
does not animate, and neither does the output a snapshot or the opening brings.
It ends in the commit the block ends in. The dot keeps its own meaning,
something arrived since the reader left, so both can show. Its name is in
[Accessibility](#accessibility).

`ShellHistory` reuses the transcript's own `useTranscriptScroll`, track and
reserve as `MessageList` lays them out, and hands it the current row as
`stopAt` (how the hook stops and releases is in
[agent-chat.md](agent-chat.md#where-the-view-sits)). The end it watches is the
newest record, the running block, its output and the queue; a snapshot that
replaces a paged history is the one change that returns the reader to
following, which clears a release. The input area's submit, and its input to
a running command, call the history's `scrollToEnd`, which is the button's
`scrollToBottom`.

## The input area

### Modes

The input area's shape is decided by the live state, and by the user's own
hiding of their input ([rule 3](#the-rules)):

| `live.process` | `masked_input` | Box | Placeholder | Controls row | Enter / ➤ sends |
|---|---|---|---|---|---|
| `none`, `ready` | — | command | "Run a command" | none | `shell.run` |
| `starting` | — | command | "Run a command — the shell is starting" | `Ctrl-C` | `shell.run` (queued) |
| `busy` | false | input | "Input to `npm run dev`" | `Ctrl-C` `Ctrl-D` `Kill` | `shell.input` |
| `busy` | true | masked | "Hidden input for `npm run dev`" | `Ctrl-C` `Ctrl-D` `Kill` | `shell.input` |

The placeholder names the running command whole, cut by the field's width; with
no command, "the running command". The accessible names
([Accessibility](#accessibility)) use the same words.

**While `busy`, the box only ever writes to stdin**, even when the server would
still queue a `shell.run` behind a non-empty queue
([shell.md](shell.md#commands)). That queue exists because commands were
submitted while the shell started; once one runs, "the box types into what is
running" is the one rule a user can hold in their head, and a box whose meaning
depended on whether something was still queued would not be.

**Two elements, one place.** Command and input are one `textarea`; masked is an
`<input type="password">` — a `textarea` has no `type`, and only a real password
field gets the browser's and the soft keyboard's handling of a secret (no
suggestions, an incognito keyboard on Android). The two are swapped in the same
spot; when the one being swapped out had focus, the other is focused in the
same task. A swap the server causes comes with no user gesture, and iOS Safari
may then drop the soft keyboard at exactly the moment a password prompt
appears; while the masked field does not have focus, its line above the box reads "Tap
to type" in place of its usual words, and a tap brings
the keyboard back ([Known limits](#known-limits)).

**Text moves one way only.** Input to masked: what was typed before the prompt
was detected moves across and is masked from then on. Masked to anything else —
`sudo` timing out, Ctrl-C at the prompt, the command ending — **clears the
field**: a half-typed password must never reappear in a plain field.

- **Command**: `font-mono`, a `$` prefix inside the field, `th-bg-primary`.
- **Input**: `font-mono`, a `›` prefix, and a 2px `th-accent` left bar on the
  field — the standing state "you are typing into a program", which the user
  must not confuse with a command. The placeholder says the same in words.
  At the field's end, an L5 `EyeOff` button, "Hide what I type", switches to
  the masked field by hand, for the prompts the server cannot see: a `sudo`
  inside `ssh`, a program that reads a secret with echo on
  ([shell.md](shell.md#masked-input)). It holds until the command ends — the
  exception [rule 3](#the-rules) names.
- **Masked**: a `KeyRound` prefix icon, the same left bar, and a muted line
  above the box: "The program has hidden what you type." (or, hidden by hand,
  "Hidden while you type.").

Attributes in every mode: `autoCapitalize="off"`, `autoCorrect="off"`,
`spellCheck={false}`, `enterKeyHint="send"`, `text-base` on a coarse pointer
(no iOS zoom). The field itself is borderless: the prefix and the `EyeOff`
sit inside one bordered box, which shows the focus with
`inputFocusWithinClass` — `inputClass`'s ring on the field alone would cut
through the prefix. Masked adds `autoComplete="off"` and is not in a
`<form>` ([Known limits](#known-limits) says what a browser may still do).
The masked field's line above it is the field's `<label>`, so the tap "Tap to
type" asks for lands on the field itself, inside a user gesture.

The command field is single-line in meaning and grows to show a long command
(`rows=1`, growing to at most six rows, Enter never inserting a line). The send
button ➤ shares its row, as the composer's does. It is disabled while the
connection is down; in command mode also while the box is empty or a command
is being sent ([Commands](#commands)). **In input and
masked modes an empty box sends**: an empty line is how a program's "Press
Enter to continue" is answered, or a `[Y/n]` default taken, and ➤'s
accessible name is then "Send Enter" ("Send" with text in the box, "Run" in
command mode).

### Commands

A command is one line with no control characters, at most 16 KiB
([shell.md](shell.md#commands)), and the box holds the user to it before the
server has to:

- **Enter submits**, on every keyboard. Shift+Enter does nothing: there is no
  second line to start. The Enter that commits an IME composition is the
  composition's (`composing`, `utils/keyboard.ts`), not a send — Safari sends
  it after `compositionend`.
- **A paste with line breaks or tabs** is taken as pasted and then refused at
  send, in a line under the box, `text-th-error`: "A command is one line — remove
  the line breaks (multi-line commands aren't supported)." The text stays, so
  the user can fix it; joining the lines with `;` for them would run something
  they did not write.
- **Any other control character** (a pasted escape sequence, say): "A
  command can't contain control characters — remove them."
- **Over 16 KiB** (UTF-8 bytes, as the server counts): "This command is too
  long (16 KiB at most)."
- **Empty or only spaces** does nothing; ➤ is disabled (command mode only —
  see [Modes](#modes)).

On submit the history follows again
([Scrolling and following](#scrolling-and-following)) and ➤ shows a spinner in place of its
icon until `shell.run` replies; meanwhile, in command mode, Enter and ➤ send
nothing and `Run again` is withheld. The command stays in the box as it was,
still editable, and the reply takes it out — unless the user has changed it
since, which leaves their edit alone. `Run again` never touches the box. If
the box turns to input mode before the reply — the command started — the hold
lifts: the draft, the command still in it, is set aside as below, the box types
into the program, and the reply still takes the command out of the draft.

To use a command again, a block's `⋯` has `Run again` and `Edit`
([A block](#a-block)).

**The draft** is kept per Shell, in memory (a `shellStore` map), while the app
runs: leaving the Shell and coming back finds it. It is not written to
`localStorage`, unlike the composer's draft, because a command line can hold a
secret (`export TOKEN=…`), and the draft is the one place the client would
keep it after a reload.

**The command history** is what ArrowUp steps back through, as the composer's
does (Ctrl+P / Ctrl+N on a Mac too; the keys and the draft they set aside are
`useHistoryKeys` and `useInputHistory`, `hooks/useInputHistory.ts`, shared
with the composer). Its scope:

- **One for every Shell**, in every worktree — a shell's own history file is
  shared by all its terminals the same way, and a per-Shell list would be
  empty for each new Shell. Stepping back starts again from the newest when
  the Shell on screen changes, since the draft it set aside was that Shell's.
- **Never the composer's.** The two are separate stores (`lib/inputHistory.ts`):
  a command is not offered in the chat, and a chat message is not offered here.
- **In memory only**, for the draft's reason: it is never written to
  `localStorage`. So neither the draft nor the command history survives a
  reload or a restart of the app, unlike the composer's.
- **Commands only, from the box only.** A command goes in when the box sends
  it — after the client's own checks pass, so a command refused under the box
  is not kept; one the server then refuses is, as the composer keeps what it
  sent. `Run again` adds nothing, and `Edit` only fills the box: the command
  goes in if it is sent from there. Text typed into a program never goes in
  (input and masked mode neither keep nor step through it, rule 4), and while
  a command is being sent the keys do nothing: the box still holds it, and
  stepping away would set it aside as the draft.

**The draft is set aside while a command runs.** The box can turn to input mode
without the user doing anything — another device runs a command, the shell
finishes starting with a queue. A half-typed command left in it would then go
to the program on Enter, and be cleared when the program ends. So on the switch
out of command mode — to input or straight to masked, as a resubscribe or a
coalesced flush can show — the command draft is taken out of the box and kept in the draft
map, and it is put back when the box returns to command mode. The box starts
empty in input and masked mode.

### Input to a running command

`shell.input` sends the text and the server adds the `\r`
([shell.md](shell.md#input-while-a-command-runs)); the box is emptied as it
is sent, and nothing puts the text back — not a failure either. The history
follows again, as it does for a command
([Scrolling and following](#scrolling-and-following)). Each send is one line to the program, so a `y` to a `[y/N]` prompt is
`y` and Enter, as in a terminal. The text is at most 1000 bytes and has no
control characters but tab: a longer line, or one with such a character, says
"Input is one line of at most 1000 bytes." under the box and is not sent — it
stays in the box to be fixed, since it never left the page.

What was sent is not drawn by the client: if the program echoes it, it is in
the output, and if it does not, it was not meant to be seen. Input text **is
never kept** — not in the draft map, not in a store. **When the command ends,
text left in an input or masked box is cleared**, and so is it on leaving the
page. Whatever was typed into a program may be a secret the server could not
see as one, and a secret left in the box would become a command line, which
the shell writes into its own history file and Pockode into a block.

### Ctrl-C, Ctrl-D and Kill

The controls row sits directly above the box while a command runs (and, for
`Ctrl-C` alone, while the shell is starting): three text chips,
`min-h-9 pointer-coarse:min-h-11 px-3 rounded-lg border border-th-border
bg-th-bg-tertiary text-xs font-mono`, `gap-2`, left-aligned so they are reached
by the thumb that is not on ➤. Named as a terminal user names them, because
that is who reaches for them.

| Chip | Sends | Enabled |
|---|---|---|
| `Ctrl-C` | `shell.control` `interrupt` | `busy` or `starting` |
| `Ctrl-D` | `shell.control` `eof` | `busy` |
| `Kill` | `shell.kill` | `busy` and the running block has `started_at` |

- **None of them asks first.** Ctrl-C and Ctrl-D are what a terminal does on one
  key; Kill is the stronger form of Ctrl-C, and a confirmation would make it the
  slowest control on the screen when it is the one for a program ignoring
  Ctrl-C. Kill looks like the other two: `th-error` is for a failure
  ([sidebar-ui.md](sidebar-ui.md#visual-weight)), and the chat's Stop was made
  neutral for the same reason. Its word says it is the hard one.
- **Kill before S** is `aria-disabled` and dimmed, not `disabled`, so it can be
  focused and pressed: pressing it says, in the line under the controls,
  "Kill is available once the command has started — use Ctrl-C." Before S the
  only process to kill is the shell ([shell.md](shell.md#kill)). A disabled
  button's `title` reaches neither a finger nor a keyboard.
- **Kill of the shell itself.** When the foreground group is the shell's own (a
  `read`, a loop), Kill ends the shell; the block ends `shell_exited` and the
  box shows [Shell ended](#shell-ended) at once. That is the user's to learn
  from the notice, not something to warn about on every Kill.
- **Any other failure** is a line under the controls row, `role="alert"`:
  "Couldn't send Ctrl-C: *message*", or, when the connection dropped, "The
  connection dropped before the server answered Ctrl-C." It goes with the
  next press or the command's end.
- **A press after the command ended** is refused `not_running`; the chip does
  nothing more and nothing is said — the command the press was meant for is
  over, which the history already shows. This is the one refusal that is not
  shown, because it is not a failure: what the user asked for has happened.

**With a keyboard** (fine pointer, focus in the box), in input or masked mode:
the Control key with C, when the box has no selection, sends Ctrl-C; with D,
when the box is empty, sends Ctrl-D. With a selection, Ctrl-C is left to the
browser — on Windows and Linux it is copy. The Command key on macOS is never
taken. Both are claimed with `preventDefault`. In command mode the keys are the
browser's.

### When a command is not taken

`shell.run` can be refused, and each refusal is a line at the input area,
`role="alert"`, that keeps the command — taken out of the box, as a reply
takes it — with `Edit`, enabled once the box is in command mode, and `Copy`,
left out where `canWriteClipboard` is false. The command never goes back into
the box by itself: the line is where the user sees what happened to it, and a
box that had turned to input mode would send it to the program on Enter.

| Refusal | Line |
|---|---|
| `busy` | "A command started before yours was sent, so it wasn't run. The box now types into the running command." — the box is in input mode by then, so `Edit` waits for the command to end |
| `queue_full` | "16 commands are already waiting. Wait for one to finish." |
| `no_supported_shell` | "No shell to run it in: neither `$SHELL`, zsh nor bash was found on the server." |
| `worktree_deleting` | "This worktree is being deleted." |
| `unsupported_platform` | [the Windows state](#not-supported-windows) instead |
| an `InvalidParams` | the server's message — the client's own checks make this rare |
| an internal error | "Couldn't run the command: *server message*" |
| no answer in time (the client's timeout) | "The server didn't answer in time; check the history to see whether it ran." — like a lost connection ([below](#several-clients-and-reconnecting)), it may have run |

`shell.input` refused `not_running` — the command ended between the keystroke
and the send — does not put the text back, for the reason input is cleared when
its command ends ([above](#input-to-a-running-command)), and says so: "The
command ended before your input was sent; it was discarded." No answer — a
lost connection ([below](#several-clients-and-reconnecting)) or the client's
timeout, "The server didn't answer in time; check the history to see whether
the program got your input." — is said without the text. `worktree_deleting`
and an `InvalidParams` read as for a command; any other failure of
`shell.input` is "Couldn't send the input: *message*".

The lines are dismissed by the next send — a press the client's own checks
refuse counts as one — or by their `✕`. Input to a program, sent or refused,
leaves a line holding a command, which is kept nowhere else (a `busy`
refusal's). Like the draft, the lines are kept per Shell, in
memory, while the app runs: leaving the Shell and coming back finds them, and
a `shell.run` that fails after the user left is said there on their return.

## States and messages

### Not supported (Windows)

A Shell URL on a server that answers `unsupported_platform` draws, in place of
the history and the input area:

> **Shells aren't available on Windows yet.**
> Pockode's Shell needs bash or zsh in a terminal, which Windows doesn't have by
> default. Ask the agent to run commands instead.

with a `Back to chat` button. The Shell itself is not subscribed.

### Shell ended

A Shell's process ends three ways, and to the user they are one case
([shell.md](shell.md#when-the-process-ends)): their own `exit` (or Kill
reaching the shell itself), Pockode stopping — a restart, a self-update, a
shutdown — or a start that failed. Afterwards the Shell and its history are
all there, and there is no process: `live.process` is `none`. The next command
starts a new one.

The user is told **before they send that command**, not after:

```
375px, a Shell whose process ended
├───────────────────────────────────────┤
│ $ npm run dev                      ⋯  │
│ web · 09:14 · 2h 3m · Stopped         │
│ … Stopped by Pockode — a restart, …   │
├───────────────────────────────────────┤
│ ⏻ Shell ended · the next command      │  text-xs, muted, a Power icon
│   starts a new shell                  │
│ ┌ $ Run a command ──────────────────┐ │
│ └───────────────────────────────────┘➤│
└───────────────────────────────────────┘
```

- **When**: `live.ended` — a Shell that has had a process and has none now ([What the UI reads](#what-the-ui-reads-from-the-server)).
  Read from live state, never from the history: an idle Shell killed by a
  Pockode restart leaves no record at all — no running block was there to end
  `stopped` — and a cleared or capped history may hold nothing about the old
  process. A Shell never started (`ended` false) shows nothing; its empty
  history already says commands start here.
- **Where**: in the input area, directly above the box, in the slot the masked
  field's line uses (the two never meet: masked is `busy`, this is `none`).
  It belongs to the box because it is about the next press of ➤, and it stays
  in view whatever the history is scrolled to.
- **What**: `Power` (lucide, `size-3`, `aria-hidden`) and "Shell ended · the
  next command starts a new shell", `text-xs text-th-text-muted`. The two
  halves are each `whitespace-nowrap` (the `·` with the first), so a narrow
  box breaks the line between them rather than inside one; it never
  truncates. **Muted, not warning**: it is not
  a fault ([sidebar-ui.md](sidebar-ui.md#visual-weight)) — the user often
  ended it themselves — and it must not shout every time the user opens a
  Shell after a Pockode update. It is a state, not a message: no `✕`, it goes
  when the state does.
- **Why it says no more**: what was lost (variables, a venv, jobs, a running
  dev server) depends on what the user did in it, and what the history shows
  above — a `Stopped` or `shell_exited` block — already says what ended. The
  notice's job is the one thing the history cannot say: the *next* command
  runs somewhere new.
- **The box is unchanged**: command mode, placeholder "Run a command", ➤
  enabled as usual. Sending is how a new shell starts; nothing asks first.
- **It goes when the process starts**: the `shell.run` that starts it makes
  `live.process` `starting`, and the notice is replaced by the starting
  state's own words (the placeholder, the `Ctrl-C` chip). While ➤'s spinner is
  out, the notice stays — nothing has started yet; a refused run leaves it, as
  it is still true. Queued commands only exist while `starting` or `busy`, so
  they never stand beside it.
- **After a failed start** it shows again, under the `start_failed` block,
  whose "The next command tries again." it agrees with. Hiding it there would
  mean reading the history to decide what the box says, which rule 2 forbids.
- **Disconnected**: the held live state stands, notice and all, under the
  `ReconnectBanner`; the resubscribe's snapshot decides again. **Deleted on
  another device**: the input area, notice with it, is replaced by
  [that notice](#the-shell-or-its-worktree-was-deleted).
- **Accessibility**: the line has an id and is in the field's
  `aria-describedby`, so it is read with the field on focus — not announced on
  opening the page, where it is simply how the page is. When it *appears*
  while the page is open — the user's `exit`, a Kill reaching the shell, or the
  snapshot after a Pockode restart replacing a live process — the box's live
  region says once, politely: "The shell ended. The next command starts a new
  shell." The first snapshot of a page does not.
- **The sidebar** says nothing of it: the row is the [name](#a-shells-name)
  and, while it runs, its command. An ended Shell's row is an idle one.

The [divider](#other-records) alone is not enough: it arrives only after the
next command is sent, and an idle Shell killed by a
restart had nothing to show at all until then — the user learnt their shell
was new only once it had cost them a command run without their venv.

### The Shell or its worktree was deleted

- **This client deleted it** (its row's delete, the header's `Delete shell…`):
  the page goes up to the chat, as every deletion from its own page does. This
  client is a subscriber too, and its `shell.deleted` can arrive before the
  `shell.delete` reply, so the Shell's id is marked as being deleted here
  before the request is sent; a `shell.deleted` for a marked id is this
  client's own and shows nothing. A refusal drops the mark and the dialog shows
  it; a success keeps it, since a Shell id is never reused and dropping it
  would let the notice below flash while the page goes up — and so does a
  reply lost with the connection, after which the Shell may well be gone by
  this client's own hand. The dialog shows that loss; once the reconnect's
  list answers without the Shell, the delete went through and the page goes
  up, as on a success, rather than offering the other device's notice. A list
  that still holds it drops the mark — the delete never happened — so the page
  carries on, still subscribed, and a later deletion elsewhere is news again.
  Only a lost connection keeps the mark, since only it is followed by a
  reconnect whose list settles the question; a request never sent, or one our
  own clock gave up on while the connection stayed up, drops it as a refusal
  does (should that delete land after all, the page says another device did
  it — the one misattribution left, chosen over a mark nothing would clear).
- **Another client deleted it** (`shell.deleted` for the Shell on screen, or
  its removal from the list once a snapshot has shown it — the two come over
  separate subscriptions, in either order): the page stays, the input area is replaced by a notice, `role="status"`:
  "This Shell was deleted on another device." with `Back to chat`, and the
  history stays readable until the user leaves — it is what they were looking
  at, and a page that vanishes under the reader is the silent failure the
  project forbids.
- **Its worktree was deleted**: the app's existing worktree deletion takes the
  user off the worktree, the Shell page with it
  ([useWorktree](../web/src/hooks/useWorktree.ts)). Before that, the deletion's
  own confirmation said the Shells would go ([Elsewhere](#elsewhere-in-the-app)).
- **A URL naming no Shell**: decided from the list, not from an error's text.
  First `supported`: false draws [the Windows state](#not-supported-windows)
  whatever the id. Otherwise, once `shell.list.subscribe` has answered for the
  worktree the URL names — not before: Back across a worktree switch reaches a
  Shell URL while the connection is still bound to the other worktree, and the
  page neither judges nor subscribes until it has followed (the list is
  subscribed again only once the connection is bound, so a list answered for
  the URL's worktree is that proof — an answer landing while a switch is still
  in flight is labelled for no worktree, and the switch's end or its
  reconnect answers again; a switch that fails leaves the page waiting on the
  list's own error or loading state) — and the id is not
  in it — and no snapshot of this page has shown the Shell, which
  would make it a deletion — the page goes up to the chat, which takes the URL
  off the way back as a session that does not exist is. A Shell this client has just created is in the
  list from the moment `shell.create` answers — the reply's `ShellListItem` is
  added to the list then, so the page it pushes is never taken for missing
  while `shell.list.changed` is still on its way (the later `create` for the
  same id is a no-op).
  A `shell.subscribe` failure is then only ever shown as a failure
  ([Errors](#errors)); `InvalidParams` "shell not found" shares its code with
  every other bad parameter, and the page does not match on its words.

### Deleting a Shell

`ConfirmDialog`, `danger`, confirm label **Delete**:

> **Delete this shell?**
> Its history is deleted. `npm run dev` is running and will be stopped.

The title names no Shell: the dialog is opened from the Shell's own row or
page, and its [name](#a-shells-name) may be a command too long for a title
(the row's delete button, which has to be told from the other rows', is
"Delete shell *name*").

The second sentence only while the Shell is busy, naming the command ("The
running command" when the list item has none) — both
read from the Shell's `ShellListItem` (`process`, `command`), which the sidebar
row and the page both hold; the queue is not mentioned, because the row does
not know it. While the Shell is `starting`: "Its shell is starting and will be
stopped." This cannot be undone,
and the dialog says it with the variant rather than a third sentence. The
dialog stays up while `shell.delete` is out, and shows a failure in itself, as
every `ConfirmDialog` does.

### Clear history

`ConfirmDialog`, `danger`, confirm label **Clear**:

> **Clear this shell's history?**
> Every command and its output shown here is deleted from the server. Your
> shell's own history file (such as `~/.zsh_history`) is not touched. What is
> running now is kept, and is added when it finishes.

The dialog closes when `shell.clear` answers. Clearing the history on screen
is **not** done on that answer, which carries nothing: it is done when the
`cleared` record arrives as a `shell.record` — the same path a clear from
another device takes. The client then drops every record with a smaller seq
([shell.md](shell.md#notifications)) and sets `has_more` false, so the paging
reserve goes too; the history shows the `cleared` divider, then the running
block if any. The full-screen viewer, if open on a block that is gone, closes
with its key.

### Errors

No failure is silent:

| Failure | Where it shows |
|---|---|
| The list subscription fails | a line "Couldn't load Shells: *message*" with `Retry` shows under it, open or closed — a failure is not folded away; the sessions above are unaffected |
| `shell.subscribe` fails | the history shows "Couldn't open this Shell: *message*" and `Retry`; the input area is disabled |
| `shell.records.page` fails | on the paging reserve, in `text-th-error`, with `Retry` |
| `shell.create` | under the Shells section's header ([Creating](#creating)) |
| `shell.run`, `shell.input`, `shell.control`, `shell.kill` | at the press ([above](#when-a-command-is-not-taken)); controls show a failure under the controls row |
| `shell.clear`, `shell.delete` | in their `ConfirmDialog` |
| An internal error | its message, as the server sent it with the Shell id — a user is a developer and the message is the bug report |

## Several clients and reconnecting

A Shell is one process, and every client sees it:

- **Snapshot, then updates.** Opening a Shell on a second device draws the same
  history, the same running block and the same mode. A command run from one
  device appears on the other as its live state arrives — queued, then running,
  then a record.
- **What another device types into a program** is seen only as the program
  echoes it. Neither device's input box shows the other's text.
- **The mode is shared**: when a program asks for a password, every device's
  box turns masked, and the password can be typed on either.
- **Drafts are per device.** A command half-typed on the laptop is not on the
  phone.
- **Two devices sending at once** is the `busy` refusal above: the second
  command is not lost — it is kept in the refusal's line, with `Edit`.

**Reconnecting.** While the connection is down the app's `ReconnectBanner`
says so, the history keeps what it had (the running block's elapsed time
stops; the resubscribe's snapshot counts it again through its `server_time`),
and the box stays typeable with ➤ and the controls disabled. On
reconnect both subscriptions are opened again and **the snapshot replaces what
was held**: there is no resume ([shell.md](shell.md#notifications)). The
reader's place is kept when the block they were reading is in the new snapshot
and no older pages had been loaded; a snapshot replacing a paged history lands them
as opening the page does, following ([above](#scrolling-and-following)).

A `shell.run` whose answer was lost with the connection cannot be known to
have run or not. It becomes a line: "The connection dropped before the server
answered; check the history to see whether it ran.", which keeps the command
with `Edit` — running it twice is the user's decision, not the client's. A
lost `shell.input` is reported the same way, without the text: "The
connection dropped before the server answered; check the history to see
whether the program got your input."

**A Pockode restart** — including one for a self-update — reconnects like any
drop. The snapshot then shows what it did: a running block ended `stopped`
("Stopped by Pockode — a restart, a shutdown, or this Shell being deleted."), `live.process` `none`, and
[Shell ended](#shell-ended) above the box — for an idle Shell too, which has
no block to show it.

## Elsewhere in the app

The limit that a Shell's processes die with Pockode is repeated where the user
decides to stop Pockode:

- **Restart** ([restart-ui.md](restart-ui.md#pressing-restart), where its
  words are) and **Update** ([self-update-ui.md](self-update-ui.md#pressing-update))
  confirmations gain a cost part after the AI turns, and turn `danger` while a
  Shell command runs, as they do for turns. The count
  is `server.version`'s `running_shell_commands`
  ([shell.md](shell.md#outside-the-namespace-serverversion)), across every
  worktree, re-read with the turn count as the dialog opens, so **Restart**
  and **Update** wait for it as they wait for the turns.
- **Deleting a worktree** (`Worktree/WorktreeItem.tsx`): the message gains
  "Its Shells, and anything running in them, are stopped and deleted." before
  "This action cannot be undone." — unconditionally, since the worktree list
  does not know whether the worktree has Shells, and the sentence is true either
  way.

## Width and pointer

- **Below `expanded`** the page is as drawn above. The soft keyboard resizes the
  page (`interactive-widget=resizes-content`, which every page already
  carries), so the box and the controls row stay above it and the history
  shrinks; following keeps the end in view as it does. At 375×667 with the
  keyboard up the history keeps about six lines of output — enough to watch a
  prompt answered.
- **At `expanded`** the sidebar column stays beside the page and the Shell row
  stays lit there. The history is centred at the transcript's measure; the
  input area is the same width.
- **Hit areas**: the chips and every L5 are at the coarse-pointer floor
  ([responsive-ui.md](responsive-ui.md#hit-areas-and-spacing)) — grown through
  `pointer-coarse:`, except the block `⋯` and `EyeOff`, whose 36px boxes carry
  `touch-target` (`iconButtonClass({ grow: false })`);
  the block `⋯` is revealed only on hover under a fine pointer, by the one
  authorised hover-reveal form, and always visible under a coarse one.
- **Text selection** in the output is ordinary — the output is text, never a
  canvas — so a long-press selects on a phone. The `⋯` and the viewer's copy are
  for when selecting by hand is too much.

## Accessibility

- The history is a `role="log"` region named "Shell history", with
  `aria-live="off"`: a dev server's output read aloud as it arrives would drown
  the user. Each block that finishes while the page is open is announced once
  through a visually hidden `aria-live="polite"` line, in words of its own:
  "npm test finished, exit 1" / "npm test finished" / "npm run dev finished,
  exit 130, interrupted" / "ls was not run". A quick command this client never
  saw running is announced too; the blocks of a snapshot or a page are not.
- Each block is an `article` named by its command; the outcome is in words
  (`Exit 1`, `Not run`, and a success's visually hidden `Succeeded`), never
  only the badge's colour or icon.
- The box's accessible name follows its mode: "Command", "Input to npm run
  dev", "Hidden input for sudo"; a mode change is announced politely: "npm run dev
  is running; typing goes to it", "The program is asking for hidden input".
- The scroll button's name says the most current thing first: "Scroll to
  bottom, output arriving", else "Scroll to bottom, new output", else "Scroll to
  bottom" ([Scrolling and following](#scrolling-and-following)). A change in it
  is not announced: the history stays `aria-live="off"`, and the finish lines
  above are the announcements.
- `Kill` before S is `aria-disabled`, focusable, and says why when pressed
  ([above](#ctrl-c-ctrl-d-and-kill)).

## Known limits

- **A password typed before the box turns masked shows in clear** for the
  moment between the program turning echo off and the server's poll and flush
  reaching the client (about 300 ms). The field masks what is in it as soon as
  it turns, and nothing typed is kept either way.
- **A server-caused swap to the masked field may drop the soft keyboard** on
  iOS, where focus moved outside a user gesture does not raise it. The field
  says "Tap to type"; keeping one element focused across the swap would mean a
  `textarea` masked by non-standard CSS, which loses the real password field's
  protections ([Modes](#modes)).
- **Prompts the server cannot see are not masked by themselves** — a `sudo`
  inside `ssh`, anything that reads a secret with echo on
  ([shell.md](shell.md#masked-input)). Typed into the input field, such a secret
  is exposed to the soft keyboard's learning like any text field's; the
  `EyeOff` button ([Modes](#modes)) is the user's way to hide it, and the box
  is cleared when the command ends either way.
- **A browser may offer to save what is typed in the masked field** as a
  password for this Pockode address: `autoComplete="off"` is a hint browsers
  are free to ignore on password fields. Declining is the user's.
- **A running block that turns huge while the reader is in its middle** loses
  their place: the lines they were reading are no longer drawn once the block
  is cut to its head and its tail.
- **Reverse video and blink are not drawn.** SGR 7 and 5 are read and
  dropped, by the history as by `ansi_up`, so text a program highlights by
  inverting it (some selection lists, `git add -p`'s prompt colours) shows
  plain.
- **`not_run` blocks say less than the shell did**: the error the shell printed
  before S is outside the block and was discarded by the server.
- **A line typed into a command that never read it** runs as the shell's next
  line, as in any terminal, and shows as a block with no command
  ([shell.md](shell.md#input-while-a-command-runs)).

## Deliberately not done

- **Renaming a Shell** — a name read from what it is doing needs none, and a
  stored one would go stale the moment the user `cd`s. Multi-line commands, sending output to a chat — out of
  scope for v1 ([shell.md](shell.md#out-of-scope-for-v1)). Copying output is the
  way to hand it to an agent.
- **Cancelling a queued command.** There is no RPC for it; Ctrl-C while
  starting and the queue being dropped on a failed start cover the cases where
  a queue goes wrong. A command to take one out is the natural addition if
  queues turn out to be used.
- **Tab completion.** A tab in a command is refused by the server, and a
  completion UI is a terminal emulator's job.
- **A Shell attention dot or notifications** when a command finishes. A
  long build's end is a real moment, but a second attention system beside the
  sessions' is a design of its own.
- **Opening a dev server's URL from its output.** The server strips OSC 8
  links, and the client does not linkify output in v1; the
  [port preview](port-preview.md) is how a dev server is opened from the phone.
- **Shells in web-cluster.** The cluster frontend draws no worktree pages.

## Where to read further

| Document | Covers |
|---|---|
| [shell.md](shell.md) | The server: process, markers, output pipeline, records, RPC contract |
| [sidebar-ui.md](sidebar-ui.md) | The weight ladder, the narrow-width rule, which presses close the drawer |
| [project-ui.md §5](project-ui.md#5-where-the-segment-lives) | Back, up and replace; layers and Back |
| [tool-call-ui.md](tool-call-ui.md#the-body-problems-2-and-3) | Clamps, huge content and the full-screen viewer the blocks reuse |
| [lifecycle-ui.md](lifecycle-ui.md#15-the-spinner-rule) | The spinner rule a busy Shell keeps |
| [agent-chat.md](agent-chat.md#where-the-view-sits) | Following and the reader's place, which the history follows |
