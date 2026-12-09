# Project UI

The information architecture of the project page — the list of work, the row,
the creation flow, and the way the two of them connect to a detail page. It was
written to be implemented from and it has been: every screen has one layout,
every group one membership rule, every control one place.

It does **not** restate the state vocabulary. `Activity`, its glyphs, tones and
labels, which lifecycle button exists for which `status`, and the attention dot
are [lifecycle-ui.md](lifecycle-ui.md) §§1–4, and this document only ever names
those leaves. It does not cover the agent-role screens, which are
[agent-roles-ui.md](agent-roles-ui.md), nor the schedules, which share the
Project tab with this list (its `Stories` entry opens it) and are
[schedule-ui.md](schedule-ui.md).

**What it replaces.** This has landed, and it is the page: what the list holds
and how it is grouped is here rather than in
[lifecycle-ui.md §6.1](lifecycle-ui.md#61-list-grouping), which now keeps only
the part that is about the state vocabulary, and the components that draw it are
[projects/frontend.md § UI Structure](projects/frontend.md#ui-structure), which
describes them rather than the architecture. Two rationales in lifecycle-ui.md
were overruled on the way, and each says so where it lands: tasks leaving their
parent to join a group (§2.2), and the story row's labelled Start chip (§3).
What the implementation found out, and which checks it left behind, is §8.

## The one thing this fixes

The page had one screen, and it was asked to do two unrelated jobs at once:
triage what is happening now, and hold the history of everything that ever
happened. Five collapsible status groups was what that compromise looked like,
and every complaint about the page followed from it:

- Finished work sat at the bottom of the same scroll as live work, so reading it
  cost a long scroll and then a tap, and then another tap per story to see the
  tasks inside it.
- A chevron on a story row meant three different things — a toggle, a decoration
  that could not be tapped, or nothing at all — depending on the story's status.
- A newly created story appeared in the *fourth* group down, far below the form
  that created it, still needing a description before it could be started.
- The one group that promised "there is something for you to do here" could not
  hold the thing to do: only stories were grouped, so a task waiting on the user
  was nested inside a story that was not waiting on anything, in a different
  group. The user was told there was something to do, and then had to hunt for
  it.

> **The list is a list of things to do. Everything else is a different screen,
> or it is inside a detail page.**

That single sentence decides all five questions below, and the rest of this
document is what it expands to.

## 1. Two screens, one axis of navigation

| Screen | Route | What it is |
|---|---|---|
| Stories | `/works` | Every work that needs a person or is under way. One column. |
| Stories, archive | `/works?segment=closed` | The same screen filtered to finished work (§5). |
| Work detail | `/works/$workId` | One story, task or job, its children, its comments. |

Both routes carry the usual `/w/<worktree>` prefix outside main, as every route
in the app does; the list itself is global across worktrees either way.

**Pages, not tabs.** The app already routes both of these as full-screen
overlays in the main panel, and the list→detail step is the app's one navigation
axis: a row goes to a page, Back returns. A tab bar would add a second axis
across the top, spend the scarcest space on a phone permanently, and — the real
objection — it would have to name its tabs after states, which puts the same
work in different tabs at different times. A user cannot learn where something
*lives* under a tab bar whose tabs are moods.

The one genuine split is not between states but between **use cases**: triaging
live work and looking something up in the archive. That is a filter over one
list, not a second location, so it is a segmented control (§2.1) and not a tab.
The filter is still spelled in the URL — `/works?segment=closed` — because a
filter nobody can link to or step back out of is a filter the browser cannot
help with (§5).

**Back from a work detail returns to the list**, from a task to its parent
story's detail first, and from a job to its schedule
([schedule-ui.md §2](schedule-ui.md#2-routes-and-navigation)). Delete on the
detail page lands where Back goes. It is worth writing down
because the trip into a detail and out again is the one thing the *Current* /
*Closed* choice has to survive, and §5 says how: the detail's URL carries the
segment it was opened from.

## 2. The Stories screen

```
┌──────────────────────────────────────┐
│ 💬 Stories                          │  the app header
├──────────────────────────────────────┤
│  [ Current ]   Closed                │  segmented control, sticky
├──────────────────────────────────────┤
│ ⏹ Stopped                        1   │  group header, sticky, inert
│   ◦ Rewrite the tunnel retry     💬↺ │
│     Stopped · main · Engineer    2h  │
│ ⏸ Needs you                      2   │
│   ◦ Wire the relay handshake     💬⏹ │
│     Running · 1 to answer · main 5m  │
│   ◦ Rebuild the project page     💬⏹ │
│     Needs perm · main · 1 active 12m │
│ ⏵ In progress                    3   │
│   ...                                │
│ ○ Not running                    4   │
│   ...                                │
├──────────────────────────────────────┤
│           + New Story                │  bottom bar
└──────────────────────────────────────┘
```

The glyphs in that sketch are stand-ins; the real ones are the lucide names in
the tables below, and every one of them already exists in `ActivityIcon`.

The header is the app's own, not a bar of the page's: the page names itself in
it with the way back to the chat, as every page over the chat does
([agent-chat.md](agent-chat.md#the-session-screen)). A work item's detail page
is headed there the same way, as `Story`, `Task` or `Job`.

### 2.1 The segmented control

Two segments, `Current` and `Closed`, full width, directly under the header and
outside the scroll area so it never scrolls away. The control is
`ui/SegmentedControl.tsx`, shared with the Git workspace's three segments
([git-ui.md](git-ui.md#routes-segments-and-back)): it holds no state, and its
`onSelect` is a navigation (§5).

`Current` is everything not `closed`. `Closed` is the archive: closed stories,
newest first, flat. **Closed work is not a group in the main list and not a
collapsed section — it is the other segment**, which is the answer to "it takes
a long scroll and a tap to see finished work". It now takes one tap on a control
that is always in the same place, whatever the list is doing.

**Each segment opens at the top.** They are two lists, not two filters over one
position: an offset into `Current` says nothing about where to be in the archive,
and the archive changes page by returning to the top anyway
([list-paging-ui.md](list-paging-ui.md) §4.2). A segment never inherits the other's offset.

Going *back* to a segment is different. The browser's Back from `Closed`
returns `Current` to where it was left, as going back to any page does
([frontend-state.md](code/frontend-state.md#why-a-pages-scroll-position-outlives-the-page)).
A tap on `Current` does not: a tap on a segment is a pushed navigation (§5),
a visit of its own, and opens at the top like any other. The cost of Back is
accepted: `Current` regroups and reorders while nobody is looking at it, so the
offset it comes back to may sit over different rows than before.

The segment words are chosen against the state vocabulary rather than for
brevity. "Closed" is exactly the status word for what is in it. "Current" names
nothing in the vocabulary on purpose: "Open" and "Active" are both status
values, and a segment wearing either would claim a membership it does not have.

Neither segment carries a count badge. A count is a signal to act, the group
headers inside `Current` already carry the ones that are (§2.3), and a running
total of finished work is a number nobody acts on.

**The archive skips a heading level, deliberately.** `Current` reads `h1` →
group `h2` → row `h3`; `Closed` has no group, so it reads `h1` → row `h3`. The
two ways out are both worse: a hidden `h2` over the archive would be a second
announcement of the segment button the user just pressed, and re-levelling the
rows to `h2` in one segment would make the same row claim two depths depending
on a filter. A skipped level is a best-practice warning rather than a barrier —
the rows are still headings, still walkable, and still in one flat list, which
is what the archive is.

### 2.2 Which work gets a row

> **A row exists for every story that is not closed, and for nothing else.** A
> task never gets a row here, whatever state it is in. A story's tasks are
> listed on the story's detail page, and on its row they are only counted.

Each story is grouped by **its own** status and activity (§2.3). Nothing of its
tasks' state reaches the row's group, its left edge or its glyph: what a story
row says about its children is the two counts in its meta line, `{n} active` and
`{closed}/{total} tasks` (§3).

**This replaced a rule that gave a task that needs a person a row of its own** —
`needsAttention` or `stopped`, the two ways a task can be stuck with nobody
coming for it. The argument for it was the *Needs you* group's promise: the
thing to do is the task, and a group admitting only the story waiting on it
tells the user there is something to do and then makes them go and find it.
In use it read as broken, and the reason is structural rather than cosmetic:

- A task row was an indented card, which says "under the row above". But it was
  sorted by `updated_at` among unrelated stories in *Needs you* or *Stopped*,
  while its own story sat in another group — so the indent pointed at the wrong
  story, almost every time.
- Whether a story's tasks were on the list at all depended on their states, so
  the same story showed some of its tasks one minute and none the next. A list
  whose structure changes with the data's state is one the user cannot learn.

The meta-line parent name (`↳ <story title>`) that a task row carried was the
patch for the first point, and it did not undo the indent's claim.

**No roll-up of child-task state, deliberately.** The obvious middle way — keep
tasks off the list, but lift a story into *Needs you* or *Stopped*, or tint its
edge, when one of its tasks is there — was considered and turned down in
favour of the plain removal. A rolled-up story would be in a group for a
reason its own row does not state, and the row would then need a slot saying
which child put it there: the task row again, folded into its parent. The cost
is accepted and stated plainly: **a task that needs a person is found on its
story's detail page**, and the list says only that the story has `{n} active`
tasks. The Project tab's attention dot still lights for such a task (§3, and
[lifecycle-ui.md §4](lifecycle-ui.md#4-attention-dots)), so the signal is not
lost — it just no longer has a row of its own to point at.

Nothing is listed twice and nothing is orphaned: every row is a story, and no
story row ever contains child rows.

### 2.3 Four groups, and why four

Inside `Current`, in this order:

| Group | Contains | Header glyph | The question it answers |
|---|---|---|---|
| **Stopped** | `status == stopped` stories | `CircleStop` error | What was handed back to me? |
| **Needs you** | `status == active` stories with `needsAttention` | `CirclePause` warning | What is waiting on me? |
| **In progress** | every other `active` story | `CircleDot` accent | What is being handled without me? |
| **Not running** | `status == open` stories | `Circle` muted | What has never been started? |

Two questions decide the group, and they are asked in this order: **has this
work been handed back to a person, and if not, is an engine driving it, blocked
on the user?** The status is asked before the activity, so a stopped work is in
*Stopped* whatever its last activity says — that activity describes a turn that
has already ended and predicts nothing about the next one.

`stopped` and `open` used to share *Not running*, on the argument that they
differ in how they got there and not in what the user does about them: the row's
own control is the same control under both labels, Start and Restart
(lifecycle-ui.md §3). That is true on the axis of *what to do* and misses the
other axis entirely.

- `open` has **never been started**. Nothing is wrong with a work sitting there;
  it is the backlog.
- `stopped` has **run and been handed back**. A line that was already moving is
  broken, and no agent will touch it until a person does.

One group holding both has a count that is neither a backlog size nor a number
of things gone wrong. Splitting them gives the top of the list back its meaning:
*Stopped* is a group that should be empty, and an empty group is not drawn at
all (below), so on a healthy project the list still opens on *Needs you* exactly
as it did.

**Which work gets a row was not part of the split** — that is §2.2's rule
alone. The split changed only which group a stopped row is counted in, and where
that group sits.

***Stopped* leads, and *Needs you* is second.** It is the one group where
nothing at all happens until a person acts; *Needs you* at least has an agent
alive and waiting, which resumes the moment it is answered. The case against is
real — an idling agent costs time too — so the order is one constant
(`GROUP_ORDER`) and swapping the first two entries is a one-line change. The
trigger for making it: a *Stopped* group that sits at five or more rows for days
and pushes *Needs you* off the first screen.

**`stopped` still stays out of *Needs you*, deliberately.** It does need a
human, but it needs one whenever the human gets to it, and a stale stopped work
counted into *Needs you* would teach the user that that group's count is not a
number of things waiting on them right now. That is the same argument
lifecycle-ui.md §4 makes for keeping `stopped` out of the attention dot, applied
to the place a count is read. It is not weakened by the split: *Stopped* gets
its own heading and its own count, it does not join anyone else's.

**Nothing on the row changes because of the split.** A stopped row already
carries three channels — the 2px `border-l-th-error`, the error-toned
`CircleStop`, and the word `Stopped` in slot 2 — and its position under an
error-toned heading at the top of the list is the fourth. A row's appearance is
decided by the work and never by which group it was sorted into (§3.1), which
is what lets the story detail's Tasks list draw the same component with no group
around it at all. Nor does the group need a divider or a fill of its
own: what separates it from the groups below is the rhythm the rest of the list
already has (below), plus its sticky heading — the only error-toned heading in
the column.

Group headers are **inert**: a glyph, a label, a count, and no collapse toggle.
A heading element, not a button — which is also what lets a screen reader jump
between groups, something the buttons never offered.
The one thing collapsing was for was getting the archive out of the way, and the
archive is a segment now. The header sticks to the top of the scroll area while
its rows are being read, so a long group never leaves the user wondering what
they are scrolling through.

The count is the number of **rows** in the group — of stories. It is not a
number of work items in some tree: a story's tasks are counted in that row's own
meta line (§3), where they can be told apart from it, and a task that needs the
user adds nothing to *Needs you*'s count (§2.2).

**The spacing between rows is what separates them, and widening it is what does
the work.** Rows are 8px apart (`space-y-2`) and groups 16px (`space-y-4`), up
from 2px and 8px. What matters is the gap the reader actually sees, which is not
that number alone: a row's `pb-1` sits under its line 2, and its 44px title box
(the touch target, [responsive-ui.md](responsive-ui.md#hit-areas-and-spacing))
leaves about 12px of air under the title before line 2 begins. Measured text to
text, that makes it **about 26px between two works against 12px inside one**,
where it used to be about 18 against the same 12.

The old pair is the diagnosis in one line: the gap between two objects was
barely wider than the gap inside one, and an eye given that resolves the column
as a single paragraph of text rather than as N cards — which no amount of colour
poured over it can undo. The 12px inside a row cannot be taken back, because it
is what the 44px target leaves, so the only direction left was outward. That
direction happens to be free: space is the one channel here that costs no
contrast at all, and [§3](#3-the-row)'s table is why it had to be the one
carrying the weight — the card's own fill and border measure too close to the
surfaces behind them to be leaned on, felt though they are.

The 8px is also the number this app already owed here and was not paying. A
row's whole card is a tap target (§3), and neighbouring targets owe each other
**8px under a coarse pointer**
([responsive-ui.md](responsive-ui.md#hit-areas-and-spacing)) — at 2px apart every
tap near a seam was a coin flip between two works. The same floor applies to the
control that sits in the row flow rather than in a row: `Show earlier work`
above a group's rows, a 44px target against a card. It carries its own
clearance for that reason.

A group with no rows is not rendered, header and all — which is the whole of
*Stopped*'s empty state. No congratulation, no "all clear": the group simply is
not there, and there is no gap where it would have been.

**Every group is sorted `updated_at` newest first**, ties to the higher id,
which is the newer work (ids are uuid v7). This overrules the rule this section
used to give — "rows keep the order the list arrives in, so a work that starts
or blocks while the list is being read stays where the user's eye left it" —
and the trade is worth stating both ways:

- **What it buys.** The top of a group is what most recently happened. That
  matters most in *Stopped*, where "handed back to me a minute ago" and "broken
  since last week" are the same row under any other order.
- **What it costs.** A group re-sorts under the reader when an `updated_at`
  moves. It moves on lifecycle events — start, claim, stop, activate, wait,
  nudge, step done, reopen, an edit to the title or body — and **not** on a
  comment, so an agent writing its way through a turn does not make its story
  jump. The churn is therefore roughly per step and lands almost entirely in
  *In progress*; *Stopped* and *Not running* barely move at all.
- **No cleverness in between.** Nothing freezes the order while the list is
  scrolled: an order that depends on when the user last scrolled is harder to
  explain than one that re-sorts.

Newest first also means the longest-stopped work sinks to the bottom of
*Stopped*. That is accepted: the group's goal is to be empty rather than to be
worked oldest-first, and every row prints its own age (§3 slot 7), so how far
the backlog has slipped is readable.

The `Closed` segment keeps the order it always had, `updated_at` newest first,
served by the server and never re-sorted on the client (its pages are cut along
that order, so a second sort here would disagree with the cut it is drawing).
The one thing the change bought there is that **both segments now share one
order**, so moving between them is not switching between two ideas of what
"first" means.

One thing is deliberately *not* sorted this way: the **Tasks list on a story's
detail page**, which keeps creation order. It draws the same `WorkRow`, so
"unifying" it is a tempting one-line change — it is wrong. This screen is a pile
of unrelated work, where recency is the most useful order; a story's tasks are
the steps it was broken into, and creation order is the plan.

### 2.4 Empty, loading, failed

| State | What is on screen |
|---|---|
| Loading the list | Spinner in the scroll area. The segmented control and the bottom bar are already there and already usable. |
| The subscription failed | The error text, in the scroll area, unchanged. The bottom bar stays: creating work does not depend on the list having loaded. |
| `Current` empty | "Nothing on the go." and one line: "Start with a story — the button below." |
| `Closed` empty | "Nothing finished yet." Nothing else; there is no action to offer here. |
| A group empty | No header, no placeholder (§2.3). |

## 3. The row

Two lines, and a third that is not about the work at all: **line one is what you
can do, line two is what is true, and line three — when it is there — is what
happened when you last tried.**

```
story:  line 1:  [glyph]  Title, truncated to one line        [💬]  [⏹]
        line 2:  Running · main · Engineer · 1 active · 2/5 tasks    3m
        line 3:  invalid work: work is already running

task (story detail's Tasks section only, §3.1):
            line 1:  [glyph]  Title, truncated to one line    [💬]  [⏹]
            line 2:  Running · 1 to answer · main · Engineer
```

**The row is a card, and a task's card sits a level in.** `bg-th-bg-secondary`
on the same `bg-th-bg-primary` page is the "a block on the page" idiom the
detail page's sections already use; the `border-th-border` hairline is this
row's addition, because a fill that close to the page behind it needs an edge to
be read as one (the table below). Then `ml-4` when `work.type === "task"`.
Neither of those is what makes the rows read as separate objects; the spacing in
§2.3 is. `hover:bg-th-bg-tertiary` is unchanged, and is exactly one step up
from the new resting state. A task's card is only ever drawn in the story
detail's Tasks section (§3.1): the list has no task rows (§2.2).

The indent is decided by **the work** and not by the screen, so the row needs
no rule of its own for §3.1: in the story detail's Tasks section, where every
row is a task, the whole block sits in under its heading, which is what it is.

The indent is also the reason task rows had to leave the list rather than be
patched there. An indent claims "one level down from the row above", and in a
list grouped and sorted by state a task's story was almost never the row above
it (§2.2).

**What contrast this row is allowed to spend**, and the reason the rest of this
section is shaped the way it is. Measured over all ten theme variants in
`web/src/index.css` (five hues × light and dark), against the card rather than
the page, because the card is what a row is drawn on now. **This table is the
only place the row's numbers are written down** — the rest of this page and the
code both point here instead of restating them, because a number copied
somewhere else is a number that goes stale where nobody is looking.

| Channel | All ten | Light five | Usable as |
|---|---|---|---|
| `text-th-text-secondary` | 8.91–12.66 | 8.91–9.83 | ✅ load-bearing — tiers 1 and 2 |
| `text-th-text-muted` | 5.26–6.22 | 5.26–5.53 | ✅ load-bearing — the attribute tier |
| Space, indent, glyph shape | — | — | ✅ costs no contrast at all |
| `bg-th-bg-secondary` card vs page | 1.04–1.09 | 1.04–1.07 | ⚠️ felt, never relied on |
| `border-th-border` vs card | 1.19–1.59 | 1.19–1.29 | ⚠️ felt, never relied on |
| `text-th-warning`, and the warning edge | 1.71–12.22 | **1.71–2.73** | ❌ under AA 4.5 *and* under the 3:1 non-text floor in light |
| `text-th-error`, and the error edge | 3.36–6.76 | **3.36–4.49** | ❌ under AA 4.5 in light; clears 3:1 |
| `bg-th-warning/5`, `bg-th-error/5` — the row's old tints, removed | 1.03–1.11 | 1.03–1.08 | ❌ nothing was ever drawn |

Two conclusions everything below rests on. **The palette is deliberately
low-contrast, so what separates one row from the next cannot be surface contrast
— it is space, which costs none** (§2.3). And **hue cannot carry "classify at a
glance" in the light themes**, so the hierarchy is space, position, glyph and
text tier, with hue only reinforcing. The warning edge does not even clear 3:1 in
light; it is kept because it is the one channel that reads before a word does,
and only because the state is *also* written in words on every row — never
because the hue is sufficient on its own. That ceiling is a token-layer debt,
recorded in `ActivityBadge.tsx` and out of this section's reach.

**Line 1** — the activity glyph (`ActivityIcon`, the row's own precise leaf), the
title, and up to two trailing controls:

| Control | When | Shape |
|---|---|---|
| Chat (`MessageSquare`, the icon the detail page's Open Chat already wears) | `session_id` exists | icon-only, 44 × 44 |
| The lifecycle control — Start / Restart / Stop / Reopen | per lifecycle-ui.md §3, by `status` | icon-only, 44 × 44 |

Tapping the row anywhere else opens the detail. The title is the tap target and
takes all the space the two controls leave.

The detail is the right landing even for a *Needs you* row, and not a detour on
the way to the chat: it is the one place the questions themselves are written out
([lifecycle-ui.md §6.2](lifecycle-ui.md#62-detail-page)), which is what tells the
user *what* is being asked, and it carries its own `Answer` button through to the
chat for the user who has read them. The Chat control on line 1 is there for the
user who already knows.

Each icon control names its work in its accessible label — `Open chat for
"<title>"`, `Start "<title>"` — because a screen reader walking a list of rows
meets a column of identical verbs otherwise. The lifecycle control's label comes
from `ACTION_LABEL`, so the word the button speaks is the word it would print.

**Both controls are icon-only on every row, in every group.** This overruled the
one sentence in lifecycle-ui.md §3 that gave a *story* row a labelled Start chip
— true of a row whose meta line had room for a word, and since rewritten there
to point at this rule. Line 2 is facts now, and a control that lives there in
one group and on line 1 in another is a control the user has to look for. The
glyph on the left of the row already says what the button on the right will do.
`WorkPrimaryAction`'s labelled branch was deleted rather than left unused when
its last caller went: an unreachable branch is still measured, and its chip was
the register's entry for a control no user could reach.

**Line 2** is a single line, no wrapping, built from a fixed slot order. Each
slot has one rule for when it appears, and the group never changes it; when the
line is too narrow, the rightmost slots truncate first, which is why the order is
what it is. Slot 7 is the exception: it stands outside the clip, so the
truncation eats slots 2–6 from the right and never the date (its row says why).
The line is **two tiers, not six equals**: slots 2 and 2b are
`text-th-text-secondary`, the rest keep the container's `text-th-text-muted`.
Both clear AA in every variant (the table above) — the tiers are a difference in
weight, not one tier reaching for legibility the other gives up.

| # | Slot | When | Tier | Why here |
|---|---|---|---|---|
| 2 | Activity label | **every row** | state | Which of the eight leaves this is ([lifecycle-ui.md §1.1](lifecycle-ui.md#11-activity)). |
| 2b | `1 to answer` / `{n} to answer` | `unanswered_questions > 0` | state | The second dimension. It sits against the activity label rather than replacing it, because a work can be `Running` and still owe two answers — that pair is the whole reason the `needs_answer` leaf was deleted ([answering-ui.md](answering-ui.md)). Short because line 2 clips from the right and this slot is near the front of it. |
| 3 | `WorktreeBadge` | the work's worktree is fixed | attribute | The list is global across worktrees; the badge and its visibility rule are the old row's unchanged, including staying off rows whose worktree can still change. Its hit area is not: see the hit-area note below. |
| 4 | Role name | the work has a role | attribute | Who is doing it. |
| 5 | `{n} active` | the row is a story with active children | attribute | The only thing lost by not nesting tasks is "something under here is moving", and this is it — in the same words the detail page's children header uses. |
| 6 | `{closed}/{total} tasks` | the row is a story with children | attribute | Progress. |
| 7 | Relative `updated_at` (the `dateAt` the screen passes, §3.1), outside the clip, at the right edge | **both segments** of the list | attribute | Every list here is sorted by it (§2.3), and a sort key the user cannot see is a list in no order at all — which is also why it is the one slot the clip never reaches: as the last slot it would be the first thing a narrow line lost. It is drawn after the clipping container rather than inside it, and that container's `flex-1` pushes it to the right edge so it reads as a column: a date at a different x on every row is a sort order the user has to reconstruct. It is the one slot with no leading `·` — the gap already separates it, and a middot left floating mid-line reads as a slot that failed. That gap is twice the one either side of a `·`, because the clip cuts mid-glyph with no ellipsis: at the slots' spacing a cut-off `2 act` and the date `3m` read as one word. The story detail's Tasks list does not draw it: that list is in creation order (§2.3), so there is no sort key there to show. |

**There is no slot 1, and the numbers are kept.** Slot 1 was `↳ <story
title>`, the parent a task row named because it had left its story; with task
rows gone from the list (§2.2) it named nothing on any row that is drawn, and it
was removed rather than left as a branch nothing reaches. The other slots keep
their numbers, so the references to them in the code and in other documents
stay true.

**The activity label is written on every row.** `Running` repeating the *In
progress* heading above it is the cost. The gain is that `Waiting on subtasks`,
`Background task` and `Idle` stop being separated by nothing but a 14px glyph —
that is the half of "the list is one undifferentiated block" that survived
reading the rows one at a time — and it follows the rule the rest of this section
is built on: a slot that appears in one group and not another is a slot the user
has to re-find. It also means line 2 is never empty, so a resting card is two
lines on every row rather than one or two depending on the data — one rhythm
down the list. Line 3 is the one thing that can still change a card's height,
and only while a command has just failed.

**The label is not tinted with the leaf's tone.** `text-th-warning` on the card
is far under AA 4.5 in every light variant (the table), so a hue there would be
saying nothing in half the themes — and the state slot carried exactly that
defect before, which this fixed as a side effect. The hue stays on the left edge and
the glyph, which owe only the 3:1 non-text floor.

**The left edge is always 2px and only its hue changes**: warning when
`needsAttention` holds — `needs_permission`, or any unanswered question
([lifecycle-ui.md §1.4](lifecycle-ui.md#14-the-three-components)) — error for
`stopped`, `border-th-border` otherwise. One coloured
edge in a column of neutral ones is what reads before a word does; the edge it
replaces went *transparent* on a neutral row, which on a bordered card reads as a
card missing a side. The edge and the label do not repeat each other: the edge
answers "is this stuck", across groups and without reading, and the label answers
"stuck on which of the ten things", within a group.

**No tint behind the edge.** The `bg-th-warning/5` and `bg-th-error/5` fills are
gone, for either of two reasons alone: they are the bottom row of the table, so
no variant ever drew anything with them; and they would now be a second
`background-color` on the element that carries the card's own
`bg-th-bg-secondary`, where the winner is decided by Tailwind's stylesheet order
rather than by the component.

**Line 3 — the command that failed.** Present only while the row's own lifecycle
command has failed and nothing has been done about it since: one line of
`text-th-error` with `role="alert"`, the server's message verbatim — word for
word what the detail page's action bar prints, because the same hook builds it
on both surfaces — wrapping rather than truncating.

It is a third line rather than an eighth slot on line 2, and two reasons decide
that, either of them alone. Line 2 is a fixed sequence of facts *about the
work*, while a command that failed is a fact about the user's last tap: it
belongs to this session, and it is not true for the next person to read the row,
which no other slot can say. And line 2 is built to shed information — it never
wraps and it clips from the right, which is how the slots truncate — so a
sentence put there arrives as its first two words. The line that fixes "the
failure has no words" cannot be the line whose job is to drop them. **Nothing
about line 2 is relaxed to make room: the error never goes there.**

`text-th-error` on the card is under AA 4.5 in the five light variants (the
table above). That is **pre-existing and deliberately not patched here** (§7): the fix is to reselect the token, not to give this one
paragraph a different colour from every other error message in the app.
`role="alert"` means the message reaches a screen reader regardless, which is why
it is a contrast defect and not a lost message.

It wraps because the list is the only place it is ever written. The row and the
detail page hold separate command state, and the list unmounts on the way into a
detail page, so opening the work does not carry the message there — unlike the
title, which truncates because the detail page has the whole of it. A long
message makes a tall row, and that is the accepted cost: it is rare, it clears
itself, and a clamp would lose the text with nowhere left to read it.

It goes when any one of three things happens: the user runs the command again
(which clears the failure before trying), the work's status changes under it so
the button is now a different verb, or the screen is left, which unmounts the
row. The second is the rule that already drops a pending Stop confirmation when
the work leaves `active` — a dialog and a message both belong to the action that
raised them — and a failure that leaves the action untouched survives it,
because a Stop that failed on a work still `active` is still about Stop.

There is no dismiss control: it would be one more thing on the row to aim at,
owing 44 × 44 and a `z-10` lift above the row's own overlay, and those three
rules already cover everything the user does next. Line 3 itself is text and not
a control, so it takes no lift: the row's overlay covers it, and tapping it
opens the work like the rest of the card.

The lifecycle control keeps its error tint, but the tint is a hint and never the
message — Stop is drawn in the error colour to begin with, because the action
itself is the destructive one, so a Stop that failed changes nothing about the
button. What ties the failure to the control that produced it is position: line
3 is under it, on its row. It no longer carries the message itself:
the `title` tooltip that used to hold it is unreachable on the pointer this
platform is built for, and an `aria-label` replaced by the error took the verb
off the button exactly when the user most needs to know which button it was — a
screen reader walking a column of identical verbs loses the row it was aiming
at. `role="alert"` says it once, to everyone, and the button goes on being
Start.

**The message is the button's description as well**, by an `aria-describedby`
from the control to line 3 — the accessible *name* is untouched. `role="alert"`
speaks the message once, and after that the line belongs to no element's name:
it sits outside both the heading and the button. Someone moving by button or by
heading would come back to a control saying only `Start "<title>"` and never
meet the failure again; with the description they get the verb *and* what
happened, at the control they returned to.

This is what makes "the button only says the verb" safe to keep. The name was
the contested channel because it was the only one that reached a screen reader
at that control at all — which is why overwriting it with the error looked
reasonable once. The failure now has a channel of its own on the same button, so
there is nothing left for the name to compete with.

The attribute is there only while the message is: an id pointing at nothing
resolves to the same silence as no description at all, so one left behind would
be a fix that reads as done and is not.

The detail page's action bar deliberately does not do the same. Its one
`role="alert"` paragraph carries `actionError ?? deleteError`, so pointing the
action button at it would announce a failed *Delete* as that button's
description, and a failure attributed to the wrong control is worse than one
with no description. A row can do this because a row offers one command.

There is no toast, here or anywhere: feedback appears where the action started
([git-ui.md](git-ui.md)), and a toast starts somewhere else and leaves on a
timer the user did not set. That rule's other half — an outcome stored in the
panel survives leaving the tab and coming back — is **not** claimed here: line 3
goes with the row, and the third clearing rule above is exactly that. What it
does instead is last as long as the screen it belongs to, which is longer than
any toast and is the whole window in which the user can still act on it.

**Nothing about this line differs by pointer**, and that is the point of it. The
arrangement it replaces had one channel only a fine pointer could reach, and a
failure message that needs a pointer test to explain itself is a failure message
that is still broken.

**No chevrons, anywhere.** No row expands, no group collapses, and the three
different meanings a chevron had on a story row are gone because the affordance
is gone. Children are listed in exactly one place, the story's detail page,
which already has that section.

**No child-rollup attention dot on a story row either.** It fired when the story
or any of its tasks satisfied `needsAttention`. It was removed while a task that
needed the user had a row of its own, and it stays removed now that it does not:
bringing it back would be the roll-up §2.2 turns down, one channel at a time. A
story that itself needs the user says so with its own edge, glyph and group; a
task that does is found on the story's detail page.

The dot on the sidebar's ProjectTab keeps its rule (lifecycle-ui.md §4) — it is
read when the list is *not* on screen, which is the whole reason it exists — and
it still reads the tasks `Current` carries for its story rows. So it can light
while every row on the list looks calm: the waiting task is behind a story's
`{n} active`. That is the accepted cost of §2.2, and the dot is the one place
the screen still answers for it.

Hit areas follow [responsive-ui.md](responsive-ui.md#hit-areas-and-spacing) and
nothing here relaxes them: the two icon controls owe a 44 × 44 box on both axes
under a coarse pointer, and the title — which is the row's own target, covering
the card and growing with it when line 3 appears — states `min-h-[44px]` rather
than letting whatever lines happen to be there add up to one (§8 has the reason
that is not a belt-and-braces).

Slot 3 is the row's third interactive thing and the one that is **not** 44px.
The badge reaches its 44 with a transparent overlay that leaves its own box, and
line 2 clips — that is how the slots truncate from the right — so in a row the
badge is its 20px box and the line's padding, about 26px. Deliberate, and a miss
here opens the work, which is where its worktree is written anyway
([responsive-ui.md, blind spot 9](responsive-ui.md#the-automated-gates), which
also records that the wider row spacing in §2.3 retired half of the original
reason).

### 3.1 One row, two screens

The story detail's Tasks section is the *only* place a story's tasks are
listed — the list has no task rows at all (§2.2) — and its rows are the list's
row component with the same slots, not a second implementation that drifts.
Every slot rule above decides itself from the work, so a story on the list and
a task under its story carry the same kind of glyph, the same two controls and
the same facts, which is what makes the two screens feel like one place.

The one thing the screen decides is slot 7, and only by the order the screen is
in: the row prints whatever timestamp it is handed as `dateAt`. The list hands
it `updated_at`, a schedule's Runs list `created_at`
([schedule-ui.md §4.2](schedule-ui.md#42-runs)), and the Tasks section, in
creation order, nothing — it has no sort key to show.
Nothing about a row is decided by which group it is in.

## 4. Creating work lands you on its detail page

One rule: **`work.create` is followed by navigation to the new item's detail
page.** Nothing is ever created into a list position the user then has to go
and find.

A person creates stories only, with `New Story` in the project's bottom bar.
Tasks are the story agent's to create — it breaks its story down with MCP
`task_create` — so the story detail's Tasks section lists them and offers no
control to add one, and `work.create` refuses a `story_id`
([projects/api.md](projects/api.md)). Everything else a person does to a task —
open it, edit its title, brief and role, start, stop or delete it — is unchanged.

The bottom bar is the existing `BottomActionBar`, with one primary button. It is
at the bottom because that is where a thumb is and because creating is the most
frequent action on this screen, and it is *fixed* because the top-of-list form
it replaces scrolled away exactly when a long list made it most useful.

The form is a `Sheet` (the shared component) holding the two fields the server
requires and no others — title, and the role selector, which offers only the
roles that take stories and preselects by the same rule the
default story role field describes
([agent-roles-ui.md §7](agent-roles-ui.md#7-the-default-story-role-in-words)).
The description is not in the sheet: it is the brief the agent reads, it is
usually several paragraphs, and it has a perfectly good editor on the page the
user is about to land on. A second editor here would be two places to write one
field.

When no agent role exists the sheet cannot ask for one, so it holds the old
form's message instead of the fields — "No agent roles registered", and the
line pointing at the Agent Roles screen. The create control stays
enabled and opens it: a disabled button with no explanation is the one version
of this that tells the user nothing.

An empty list of roles is three facts and only one of them is that message. The
role subscription is app-wide, it starts out loading, it returns to loading on
every reconnect, and it can fail — so the sheet says which of the three it is
rather than telling a user whose roles are still arriving that there are none.

Roles that exist but all take tasks only are a fourth fact, with a different
way out — a restriction to change, not a role to create — so they get their own
message in the same place and style, with the same single Close:

```
No agent role takes stories.
Set a role to take stories in Agent Roles first.
```

The create control stays enabled here too, for the same reason.

The sequence, and what each step is for:

1. Tap the create control → the sheet opens. Focus lands on the sheet itself,
   not the title field: `Sheet` takes it deliberately so its title is announced
   first, and it does so after the form's own effects have run, so focusing the
   field would mean outliving that on a timer.
2. Submit → `work.create`.
3. **It fails** → the sheet stays open with the error under the fields, the
   text intact, nothing navigated. Unchanged from the inline form it replaced.
4. **It succeeds** → the sheet closes and the app navigates to
   `/works/<new id>`. `work.create` answers with the created `Work`
   (`web/src/lib/rpc/work.ts`), so the destination is in the result the form
   already awaits; nothing has to wait for the list notification to arrive.
5. The user writes the description and taps `Start`, which is already the
   primary button in that page's action bar for an `open` work.

Step 5 is the reason for the whole change. Creating a work is never the end of
the interaction — a work with a title and no brief is a work no agent can do —
and the detail page is where the rest of it happens. Landing there turns three
steps (create, find it in the fourth group down, open it) into none.

Back from that detail page reaches the list (§1), where the new row is in
*Not running*. Its position there stops mattering the moment nobody has to go
looking for it.

The wiring this needs is one callback: the create form takes an
`onCreated(workId)` and its call site passes the shell's existing
`handleOpenWorkDetail`. The form does not navigate on its own — `AppShell` owns
every navigation in this app, and a component that routes itself is a second
place worktree-aware URLs get built.

The sheet has no "create another" affordance. Entering several stories in a row
costs a trip back, which is the deliberate trade: a story needs its brief, and
one rule for creation is worth more than the one workflow where landing on the
detail is not what was wanted.

## 5. Where the segment lives

The chosen segment is **in the URL**: `Current` is `/works`, `Closed` is
`/works?segment=closed`. Nothing else holds it — not component state, not a
store.

It was a store (`projectPanelStore`) first, on the reasoning that the segment
filters one screen rather than naming a place and that Back should leave the
list rather than walk back through filter changes. Both halves turned out to be
wrong in use:

- **Back walking the choices is the point.** A segment tap is the only thing on
  this screen that changes what is on it, so Back with nowhere else to go is
  Back that does nothing. Users reported the missing history entry as the bug.
- **The archive is a place.** A reload, a bookmark or a link to `Closed` lands
  on `Closed`, which a store could not offer at all.

Three consequences, each of which is a rule rather than an accident:

- **`Current` is the absence of the parameter, never `segment=current`.** One
  state, one URL — and it is what makes the Stories entry button's plain
  `/works` mean `Current` without the button having to say so.
- **The Stories entry button always lands on `Current`.** It is an entrance, and
  an entrance that opens somewhere different depending on what the user last
  tapped is an entrance nobody can predict. This is the behaviour the store's
  "nothing persists it" gave on a reload only; now it holds on every tap.
- **A work detail carries the segment it was opened from.** The list unmounts on
  the way in, so `/works/$workId?segment=closed` is how Back reaches the archive
  the reader left instead of resetting them to `Current`. The parameter draws
  nothing on the detail page; it is the same device as `session`, which every
  overlay route already carries to remember the chat underneath it.

`AppShell` reads the segment off the route and passes it down, and owns the
navigations: a switch and an open push, and going back to the list is up,
through `handleGoUp` (§5.1) — a component that routes itself is a second
place worktree-aware URLs get built (§4).

### 5.1 Back, up and replace

What a navigation does to the tab's history is one rule for the whole app:

> **Back retraces; ← goes up.** Every page the user deliberately opens — a
> row, the next or previous item, a parent commit, a segment — is one history entry,
> and the browser's Back retraces them one at a time. An in-app ← goes to the
> page's parent: back to the parent's own entry when only pages opened under
> it stand between, and otherwise by putting the parent in place of the pages
> it skips — so after ← the browser's Back never lands on the page just left.
> A page is replaced only when no page was visited: a setting or filter of the
> page on screen, a redirect or normalisation, a URL corrected because its
> page no longer exists, or a page the user's own action destroyed with a
> next one to put in its place. A destroyed page with nowhere to go on to
> goes up, as its ← would. History follows the URLs alone, never the width.

It is the split native apps already make — Android's Up beside its Back,
iOS's pop to a view controller further down the stack — and each half fixes a
failure this app had:

- **Paging is a push.** A review that replaced its entry on every `‹ ›` was one
  entry however many files were read, and Back left all of them at once. The
  next file is a page the user moved to, so Back returns to the one before.
- **← is never a push.** A ← that pushed its parent ping-ponged: the page just
  left was right behind the parent, so the browser's Back reopened it, and
  after paging A → B → C, ← then Back landed on C. Going up instead takes every
  page opened under the parent off the way back.
- **A segment is a place, a setting is not.** A segment has its own URL and
  Back walks the segments (§5). The Git workspace's segments are the one
  exception: they turn the sidebar rather than the page, as its tabs do
  ([git-ui.md](git-ui.md#the-segment-is-the-sidebars)). A History search, its range or a file filter
  is a setting of the list on screen, like wrap or flat-and-tree: written into
  the URL so a reload keeps it, but by replace, so Back leaves the page instead
  of unwinding what was chosen on it.
- **Up is not Back.** A parent commit opened from a commit goes up to its
  list, not to the child it was opened from; Back is what returns to the
  child.
- **A deletion goes up.** Deleting a work, a schedule, an agent role, a file
  or a branch from its own page leaves it the way its ← does, so the browser's
  Back never lands on it. When that is a `go()` back to the parent's entry,
  the deleted page stays in Forward history, where Forward finds it gone and
  says so — a step the user has to ask for, unlike a dead Back. Only a
  destroyed page with a next one (the next file of a review after a discard)
  is replaced by it ([git-ui.md](git-ui.md#routes-segments-and-back)).
- **The session under a page is a setting of it.** The `session` every
  overlay carries names the chat underneath, not a place. When it is
  corrected — the route's session missing, a worktree with none yet getting
  its first, the open session deleted — only the `session` is replaced, and
  the page over the chat stays (`replaceSession` in `AppShell`). A correction
  that answers after the reader moved on moves nobody. An entry left behind
  in a deleted worktree or for a deleted session still costs one Back step:
  Back lands there and the URL is corrected to the fallback page by replace.
  Skipping such entries would need redirects that know which way the user is
  travelling, and is not done.

The mechanism is `useGoToParent` (`hooks/useGoToParent.ts`). Each page names
its parent (`parentOf`), and whether a page was opened under another is read
from that chain (`isUnder`), with a page's identity ignoring what is only a
setting of it — a list's query, a diff's side, the `session` every overlay
carries (`samePage`, all in `types/overlay.ts`). What is behind the page, which
the browser does not tell a page, comes from the history trail
([frontend-state.md](code/frontend-state.md#the-history-trail-is-not-the-scroll-memory)).
Where it knows nothing — a link, a typed URL, a fresh tab — the parent replaces
the page, which can never loop, and opens at its top. A ← is from the page that
asked: one that answers later (a commit made from the review, a delete) moves
nobody once the reader has moved on, and a second press while the first is
under way is dropped. It never reads the width, so a resize changes the
layout of the current entry and nothing in the stack.

Where it applies: every ← and every "Back to …" on a page over the chat — the
Git workspace ([git-ui.md](git-ui.md#routes-segments-and-back)), a file's view
and editor, the settings, the stories and their works, the agent roles and the
schedules — and every deletion made from one of those pages. `AppShell`'s
`handleGoUp` is the way up for a page `ChatPanel` draws; the Git workspace,
and the editor's View and Save, call `useGoToParent` themselves. Every page over the chat has a parent:
the lists, the settings and a file's view go up to the chat, a detail to its
list, the editor to its file's view. Two pages name more than their URL does:
a work goes up to what it belongs to — a task to its story and a job to its
schedule, read off the work's data, a story to the list in the segment its
URL carries (§5) — and the editor's ←, drawn as the way to the chat, goes past
the file's view it was entered from, while its View and Save go up to that
view. `web-cluster` has no router and no pages, so only §5.2 reaches it.

### 5.2 Back closes the topmost layer

§5.1 is about pages. A layer drawn over a page — a sheet, a dialog, a drawer,
a menu — is not a page, and the rule for it is one sentence:

> **A layer the user opened is one step of Back.** While it is up it holds a
> history entry of its own, so the back gesture — Android's system back,
> iOS's edge swipe, the browser's Back, a mouse's back button — closes the
> topmost layer and leaves the page where it was. Every other way of closing
> it takes that entry away again. A layer has no URL, and its entry does not
> outlive it — the two exceptions, a reload and a push made around the rule,
> are below.

**Why.** A Back that leaves the page while a sheet, a dialog or a drawer is
up is the opposite of what a phone's user has been taught. On Android, back dismissing the
topmost dialog, bottom sheet, menu or navigation drawer before it ever
navigates is a platform rule (Material's bottom sheets, dialogs and
navigation drawer, `OnBackPressedDispatcher`, predictive back), and Chrome
on Android applies it to the web's own modal `<dialog>` and popovers
(`CloseWatcher`). Mobile web apps used as apps follow it: X's composer and
media viewer are entries Back closes, and YouTube's mobile site closes its
menus and sheets on Back. A Back that throws away the page,
the draft and the scroll position because a menu was open is the bug users
report; a Back that closes a sheet is never a surprise. iOS has no system
back, but Safari's edge swipe *is* Back and is answered by this same rule;
the iOS-native way to dismiss a sheet, swiping it down, is a gesture on the
sheet and outside this rule.

#### Which layers

**The layers Back closes are exactly the layers `useCoverPage` counts.**
They are one fact: "something the user opened is between them and the page".
Two registries for it would drift, and a layer counted by one and not the
other is the bug in either direction — the chat's interrupt firing under a
menu, or Back leaving the page under a sheet.

| Layer | Back closes it | Why |
|---|---|---|
| `Sheet`, every form — drawer, centered modal, `fullScreen` (the full-screen viewer, the media viewer, file and diff readers built on it) | yes | the canonical case |
| `ConfirmDialog` | yes, as Cancel | Back on a question is "no" — Android's dialog convention |
| `InPlaceFullScreen` — a page the agent drew, full screen | yes | a full-screen view like the viewer's, only drawn in place ([tool-call-ui.md](tool-call-ui.md#full-screen-in-place)) |
| The session sidebar *drawer* (below the expanded tier) | yes | Material's navigation drawer |
| `ResponsivePanel`, both as the drawer and as the expanded tier's dropdown | yes | one component, one rule; see *Desktop* |
| `InputBar`'s menu | yes | an open popup menu is a layer on every platform |
| A subagent's transcript, each level of it | yes, one level per Back | each level is one layer of the stack; it covers the chat's transcript only, so the input bar stays live ([subagent-transcript-ui.md](subagent-transcript-ui.md#back-at-each-depth)) |
| The expanded tier's sidebar *column* | no | part of the page, not drawn over it; it counts as no layer |
| The chat's answer panel | no | raised by the agent and part of the chat surface, not something the user opened ([answering-ui.md](answering-ui.md#3-the-answer-panel)); it counts as no layer. Closing it by Back would hide a question that is still waiting |
| Pages over the chat — Stories, work detail, Settings, the Git workspace, every route overlay | no — they are pages | §5.1 governs them: they have URLs, Back retraces them |
| Toasts, banners, tooltips, a block expanded in place | no | not opened as a layer and not modal; Back is not theirs |

A layer added later gets Back by registering as a layer, and cannot register
without saying what Back does to it (*Mechanism*).

#### Closing it by its own UI

✕, Escape, the backdrop, Cancel, an outside click, a row that does what it was
opened for — every close that is not Back **takes the entry back**: the app
goes back over it once the layer is gone, so the next Back does what it would
have done before the layer opened. A layer's entry is not left behind for a
later Back to land on: a step that changes nothing on screen is the dead
Back the full-screen viewer was built to avoid, and users read it as Back
being broken.

It is taken back only while it is still the current entry. If something
pushed over it — only possible by a path around the rule below — the entry is
left, at the cost of one silent Back, rather than going back over somebody
else's.

A layer that refuses to close — a `Sheet` with `dismissible={false}`, a
`ConfirmDialog` whose action is running — refuses Back too. The traversal has
already happened by the time the app hears of it, so the layer stays up and
**pushes its entry again**: the press did nothing, and the next one is caught
the same way. This is Android's non-cancellable dialog. It holds only for a
Back that landed on the page directly under the layer; a traversal further
than that (the browser's long-press history list) has left the page, and the
layer goes with it whatever it refuses, as it does when its surface is covered
([`CoveredSurface`](../AGENTS.md#shared-code-pockodeshared)). Nor is the
traversal the app makes for a held navigation (below) a Back anyone can
refuse: a `ConfirmDialog` whose running action navigates would otherwise
re-push its entry under the very navigation it asked for, and the push would
wait on it for ever.

What Back calls is the layer's plain close — the one ✕ or Cancel calls — and a
held navigation calls the same one. So a layer's close has to be only a close:
an `onCancel` that also *does* something (declines, discards, reports) is
split, the doing behind the button and the closing shared with Back.

#### Navigating from inside a layer, or while one is up

A navigation never goes over a layer's entry. That entry stands for the page
under the layer, and a page pushed on top of it would leave it behind as a
silent step between the new page and the old one.

- **A push** — a row in the sidebar drawer, a sheet whose action lands on a
  page (a created story, *Open* on a file in the viewer) — is **held until every layer entry has been gone back over**, and
  then made from the page's own entry. The layers close as their entries go,
  on the same notification Back would have sent them. History after it is
  `[… page, new page]`, and Back from the new page lands on the page with
  nothing open — never on the sheet, which is not a place to come back to.
  The hold is in the app's history, not in each caller, so no caller can
  forget it.
- **A replace** — a setting of the page changed from a layer (the History
  scope sheet), a URL corrected because the work behind it went away — is
  written to the current entry at once, the layer's marker kept, so the page
  under the layer shows it while the layer is still up. Whenever a layer's
  entry is gone back over, by Back or by any other close, the entry it lands
  on is brought to the URL of the entry it left, by replace. A setting chosen
  inside a sheet therefore survives the sheet closing whichever way it
  closes, and Back never unwinds it — §5.1's "a setting is not a place".
- **A held push to the page under the layer is a replace.** The router
  pushes the URL on screen afresh when the entry it compares against carries
  more state than the page — a layer's entry does — so a row for the session
  already open, tapped in the drawer, would otherwise land as a second entry
  of the same page. Once the layers are gone back over, a push whose href and
  state are the page's own is made as a replace.
- **`useGoToParent`** waits for the layers as a push does: its ← is a `go()`
  or a replace, never a push, so the history's hold does not catch it, and
  it holds itself. Asked for while a layer entry is up, being pushed or being
  gone back over (`busy`) — a delete confirmed in its `ConfirmDialog`, the
  detail of a schedule or a role turning to "not found" as the list drops the
  item before the delete answers, its dialog's entry still on its way out —
  it first goes back over every layer entry (`unwind`, closing what is still
  up and carrying any setting down) and walks from the page's own entry once
  that has landed. Walking from a layer's entry instead raced the layer's own
  way back: two traversals under way at once, landing back on the deleted
  item's page or one entry past its list. The page asking must be on screen
  both before the unwind and after it, or nothing moves; a second ← while the
  unwind is under way is dropped, as one while the walk's `go()` is.
- **The scroll memory** sees nothing: a layer's entry is keyed as the page's
  own under it, so a sheet going up or down is the same visit
  ([frontend-state.md](code/frontend-state.md#why-a-pages-scroll-position-outlives-the-page)).

#### Stacked layers

Each layer holds its own entry, pushed when it opens: a `ConfirmDialog` raised
over a `Sheet` is two entries over the page. Back closes the top one only —
the dialog cancels and the sheet stays up — and the next Back closes the sheet.
A traversal of several steps at once closes every layer it passes.

A layer that *replaces* another in one commit (a menu sheet putting itself away
as the confirmation it offered opens) is a close and an open: the second
layer's entry is pushed only once the first one's is gone, so history holds one
layer entry, not two, and one Back closes what is on screen.

Sheets still do not nest (`useIsInSheet`); the stack is for a dialog over a
sheet, a sheet over a drawer, or one level of a subagent's transcript over
another ([subagent-transcript-ui.md](subagent-transcript-ui.md#back-at-each-depth)),
which do.

#### Reload, deep links, Forward

**Layers are not in the URL**, and a reload or a link never opens one. A
layer here is an action, a menu or a reader over something that has a URL of
its own; the things worth linking to — a work, a file, a diff, a commit —
are already pages (§5.1). This is where the mobile sites that put a modal in
the URL differ for a reason: X's `/compose` and Instagram's `/p/…` are a post,
a place, drawn as a modal. Here a link opens the page, and a sheet is opened
on it by a tap.

- **Reload with a layer up.** The layer is gone with the document; its entry
  is still the current one. At start the app replaces that entry without the
  marker and leaves it: going back over it would cross into the old document,
  which reloads the app a second time. One Back that lands on the same page is
  the accepted cost of a reload under an open sheet, which is rare and was
  already a lost sheet.
- **A deep link** arrives on a page's entry with no layer anywhere; nothing
  special happens.
- **Forward onto a closed layer's entry** — Back closed a sheet, then Forward —
  reopens nothing: a layer's content and state are gone with it. Arriving by
  traversal at an entry whose marker no live layer owns, the app goes back
  to the nearest entry beneath it that carries no such marker — over several
  at once, after a long-press Forward past a stack — so Forward is a no-op
  rather than a silent step left on the page.

#### Desktop

The same rule at every width. §5.1 already says history follows the URLs and
never the width, and the corollary here is that a layer's entry follows the
layer and never the width: a `ResponsivePanel` that is a drawer on a phone and a
dropdown on a desktop holds its entry in both, so a resize while it is open
changes nothing in history. Desktop Back — the button, the mouse's back button,
a trackpad swipe — closing an open dialog is what X's modals do at every width,
and the entry is invisible to anyone who closes the layer another way.

A layer that *stops being a layer* is the one case width reaches it: the
sidebar drawer becomes the column when the viewport crosses into the expanded
tier. Crossing into the tier **closes the drawer** (`drawerOpen` goes false),
and its entry is taken back as for any close. Crossing back out does not
reopen it: no layer, and no history entry, is ever raised by a resize, only by
a press.

#### No open `<dialog>` while nothing is modal

Back only reaches a layer's entry if nothing on the page takes the gesture
first, and an open `<dialog>` does. Every open dialog — modal or not, opened by
`showModal()`, `show()` or its `open` attribute — holds a close watcher, and
Android Firefox (GeckoView 149 on) hands the system back gesture to a page
holding one as a **close request** to it, not as Back. A dialog that refuses or
ignores the request, as a non-modal one does, swallows the gesture: the URL and
the screen stay put, and the press counts as handled, so the browser never goes
back. The browser's own Back in its menu, and every desktop Back, go straight to
history and still work, which is why it reads as "only the gesture is broken".

So the page holds **no open `<dialog>` while nothing is modal**. The overlay
root and an inline `InPlaceFullScreen` card are both `<dialog>`s drawn while
closed — the root by an inline `display: contents`, the card as a block — and
only `showModal()` opens either. The overlay root once was an always-open
dialog, created with the first overlay, so from the moment of login Back did
nothing on any page in Android Firefox. Content cannot see whether the browser
counts a close watcher, so the test holds the rule itself: no `dialog[open]`
with a card, a sheet and a confirmation up
(`web/src/components/ui/overlayRoot.test.tsx`).

While a dialog *is* modal the gesture is still its close request, and each one
ends where Back would have:

- **The raised overlay root** refuses it and calls `history.back()`, so the
  topmost layer's entry is gone back over and the layer closes — or refuses,
  as on any Back. Escape is a close request too, made from the key's default
  action; one made in the same task as an Escape keydown is the key's, and is
  only refused, never made a Back.
- **A full-screen `InPlaceFullScreen`** is closed by it; its caller's
  `fullScreen` goes false and the layer's entry is taken back, as for ✕.

#### Mechanism

- **One hook, in `@pockode/shared`.** `useCoverPage` takes what Back does as
  a required argument — `useCoverPage(active, { onBack, refuse? })` — and both
  counts the layer and holds its entry while `active`. `refuse` is read at
  the time of the Back: `Sheet`'s is `!dismissible`, `ConfirmDialog`'s is its
  action running. `Sheet` and
  `ConfirmDialog` call it themselves with their own close and refusal;
  `useLockBodyScroll` registers no layer on their behalf, because it
  cannot know what Back should do. `ResponsivePanel`, `Sidebar` and
  `InputBar` pass their close.
- **One stack, `createLayerHistory`, over an adapter given by context.**
  Shared has no router, so the app gives it `LayerEntries` — push an entry
  carrying the layers, go by a delta, read the current entry's layers and
  index, hear traversals — and puts the stack in `LayerHistoryContext`. The
  stack decides everything else: each entry pushed a tick late for
  StrictMode, every move of an entry queued behind the one before, layer ids
  random per document so an entry from before a reload is never owned. A
  layer whose entry has not been pushed yet closes on any traversal of the
  user's: that Back has already left the page it was over. `settled()`
  resolves once no entry is being moved, for a caller that must wait for a
  close to have finished in history — `PagePreview` releases a revision it
  held while the viewer was up only then. `web`'s adapter
  (`web/src/lib/layerHistory.ts`) is over the TanStack router's history —
  never a raw `pushState` — and goes with the Navigation API's `traverseTo`
  where the browser has it, for the `<iframe>` entries a page in the viewer
  leaves behind ([media-viewer.md](media-viewer.md#history)). `web-cluster`'s
  (`web-cluster/src/lib/layerEntries.ts`), which has no router, is over
  `window.history` and writes each entry's index into its state. Without a
  provider — a unit test — a layer holds no entry and everything else about
  it works.
- **The hold on push and the carry-down of replace live in `web`'s history**,
  wrapped once where `router.tsx` creates it, before the trail starts
  ([frontend-state.md](code/frontend-state.md#the-history-trail-is-not-the-scroll-memory)),
  so every `navigate` and every link go through them without knowing. The
  reload strip is made there too, on the window by `replaceState`, so the
  entry keeps the key the trail knows it by.
- **The full-screen viewer and the media viewer** are `Sheet fullScreen` and
  get Back from it; a navigation made from them just closes and navigates,
  and the hold does the rest.
- **A traversal of the stack's own is not the user's.** The `go()` it makes —
  for a hold, or to take a closed layer's entry back — is one it is waiting
  to land, and the layers it passes close without consulting `refuse`.
- **No `CloseWatcher`.** It would answer Android back without an entry, but
  Safari does not have it, and iOS's swipe is a history traversal that only an
  entry can catch. Two mechanisms for one rule would split by browser; one
  entry-based mechanism covers all of them. Worth revisiting when
  `CloseWatcher` is everywhere. Close watchers reach the app anyway, through
  any open `<dialog>` — the section above is what keeps them out of Back's
  way.
- **Escape is not changed by this, and does not yet agree.** Back reaches the
  topmost layer by history order and closes it alone. Escape is a key every
  `document` listener hears, and `Sheet`'s claim does not silence a sibling
  on `document` itself, so Escape on a `ConfirmDialog` raised inside a `Sheet`
  still closes both (the note on `Sheet`'s Escape handler says so;
  [answering-ui.md](answering-ui.md#who-owns-escape)). Back's top-only is the
  intended behaviour; bringing Escape to it — the layer stack this hook keeps
  can answer "am I topmost" — is its own change, not a condition of this one.

#### Known gaps

- **Escape over a stacked dialog**, above: Escape closes both, Back the top.
- **`WorktreeCreateSheet`'s close is more than a close.** It also makes the
  deferred switch into the worktree just created, and Back, calling the same
  close, does it too — the same thing ✕ does there.
- **A refused Back on Android Chrome.** A refusing layer's re-push is a
  `pushState` made from `popstate`, without user activation, and Chrome may
  mark such an entry skippable; a second Back could then go past a sheet that
  refuses to close. Not yet checked on a device.
- **Android back over a modal dialog on a device.** That the gesture over a
  raised overlay root or a full-screen card ends where Back would is held by
  `requestClose()` in Chromium and WebKit and was run once in Firefox's engine
  with GeckoView's own back logic, never on a phone, and not in Chrome on
  Android at all.
- **A ← under a dropdown**, in *Navigating*, above.
- **Entries for a deleted session or worktree** each cost a Back step — a
  matter of pages ([§5.1](#51-back-up-and-replace)).

#### What the implementation has to hold

| Case | Expected |
|---|---|
| Phone, a sheet open, back gesture | The sheet closes; the URL, the page and its scroll are unchanged; the next Back does what it did before the sheet opened |
| A sheet closed by ✕, Escape, the backdrop or a row | No entry left: Back afterwards does what it did before the sheet opened |
| A `ConfirmDialog` over a `Sheet`, Back twice | First Back cancels the dialog only; the second closes the sheet; the third leaves the page |
| A sheet whose action navigates (create a story; *Open* in the viewer) | `[… page, new page]`; Back from the new page lands on the page with nothing open |
| A setting changed from inside a sheet, the sheet then closed by Back | The page keeps the setting; Back once more leaves the page |
| Back on a sheet with `dismissible={false}` | The sheet stays up; the next Back is refused as well; once it is dismissible, Back closes it |
| A `ConfirmDialog` whose running action navigates | The navigation lands; the dialog closes without re-pushing; Back from the new page lands on the page with nothing open |
| A menu sheet replaced by its confirmation | One layer entry; one Back closes the confirmation and leaves no sheet |
| A row in the sidebar drawer opens a session | The drawer closes; Back from the session lands on the previous page with no drawer |
| Drawer open, viewport widened past the expanded tier, then narrowed | The drawer closed on the way in and stays closed on the way out; no entry left |
| Reload with a sheet open | The page with no sheet; one Back lands on the same page, the next leaves it |
| Back with a sheet open, then Forward | Nothing reopens; the URL and the page are unchanged |
| A dropdown on a desktop width, browser Back | The dropdown closes, the page stays |
| The answer panel up, Back | The panel stays; Back leaves the page as §5.1 says |

## 6. Edge cases

| Case | Behaviour |
|---|---|
| A task needs the user and its parent story also does | One row, the story's, in *Needs you* — for the story's own reason. |
| A story is `waiting_children` while a child needs the user | Story in *In progress* with its `Clock` leaf, and the child counted in its `{n} active`. The child is reached on the story's detail page, and the Project tab's dot lights for it. This is the cost §2.2 accepts. |
| A `stopped` task under an `active` story | Story row in *In progress*; the task is counted in its `{closed}/{total}` and nowhere else on the list. Restart is on the task's row in the story's Tasks section. |
| A needs-you or stopped task whose parent is `closed` | No row. `Current` carries no closed story, and so none of its tasks; the task is reached through the story in the archive, and the Project tab's dot does not light for it ([lifecycle-ui.md §4](lifecycle-ui.md#4-attention-dots)). Rare: a story with active subtasks is refused `step_done`. |
| A work changes group while on screen | It moves, and so does everything whose `updated_at` moved with it — its group is sorted newest first (§2.3). |
| Any task, in any state | No row, in either segment. It is inside its story, which is where its tasks are looked for (§2.2). |
| A work in another worktree | Badge in slot 3; the Chat control switches worktree, exactly as the old row's did. |
| A title too long for one line | Truncates. The detail page is one tap away and has the whole of it. |
| A work with no role | Slot 4 is omitted, not drawn as `—`. An empty slot is not a fact. |
| Two rows' commands both fail | Each row carries its own line 3. The failure lives in the row's own command state, and two rows are two works. |
| A command fails, then the work's status changes anyway — the engine stopped it, an agent closed it | Line 3 goes with the status change: by the row remounting if the work changed group, and by the command's own reset if it did not. The button is a different verb now, and the message was about the old one. |

## 7. Deliberately not done

- **Paging.** Not here: the archive pages and the `Current` segment does not,
  for reasons that belong with the other list's — [list-paging-ui.md](list-paging-ui.md).
- **Search or filter over the archive.** One tap reaches it and it is sorted
  newest-first; a project large enough to need search is not a project this page
  has, and a search box would cost the screen its simplest line.
- **A master-detail split on the expanded tier.** The list renders in the main
  panel beside the sidebar, and two columns inside that panel would put a list,
  a detail and a sidebar in the space of one chat. One column at every width.
  The Git workspace reaches the opposite answer on purpose — its diffs are read
  in a run, one file after another, where a story is read one at a time — and
  keeps its list beside the detail by putting it in the sidebar's Git tab
  rather than in a column of the main panel; it says why in
  [git-ui.md](git-ui.md#the-sidebars-list-and-the-detail).
- **Reordering, priorities, due dates.** Nothing in the data model carries them
  and nothing in the page's job needs them.
- **Grouping by worktree or role.** Both are slots on the row and neither is a
  question this list is asked; the group axis is state, and it has one.
- **The agent-role screens.** They were redesigned, but on their own terms and
  in their own document — [agent-roles-ui.md](agent-roles-ui.md). What the two
  pages share is stated once and borrowed: that page's row is this row's card
  idiom, and the contrast budget in §3 is where it reads its numbers.
- **Reselecting `--th-warning` and `--th-error`.** The contrast table in §3 is
  where this page hits its ceiling: in the five light variants the warning hue
  on the card clears neither AA 4.5 for text nor the 3:1 non-text floor, and the
  error hue clears 3:1 but not AA. So the hierarchy here is built to not need
  hue (space, indent, glyph, text tier), and hue only reinforces. Going further means **changing the tokens**, which is a palette
  decision with trade-offs across every screen and a person to make them, not
  something to fold into a row redesign. `ActivityBadge.tsx` has carried a note
  saying the same thing; this is the second surface to reach the same wall, which
  is the argument for a token task of its own rather than a third workaround.

## 8. What the implementation had to get right

The checks, in the order they would fail, and where each one is now:

| # | Check | Held by |
|---|---|---|
| 1 | No task is a row in `Current`, whatever its state — needing permission, holding a question, stopped or closed — and its story is grouped by its own state alone, still counting those tasks in its meta line (§2.2) | `WorkListOverlay.test.tsx`; the server half — a task is sent only with its story's row — is `work_list_segment_test.go` |
| 2 | A `stopped` story is in *Stopped*, which is the first group, and the control on it is Restart | `WorkListOverlay.test.tsx` for the group and the group order, `WorkPrimaryAction.test.tsx` for the label itself |
| 3 | No row renders a chevron or a collapse toggle, and no group heading is a button | `WorkListOverlay.test.tsx`, `WorkRow.test.tsx` |
| 4 | `work.create` resolving lands on the new work's detail; rejecting leaves the sheet open with the error and does not navigate | `CreateStorySheet.test.tsx` for the sheet, `WorkListOverlay.test.tsx` for the caller's wiring |
| 5 | Switching segment and then entering and leaving a detail returns to the chosen segment | `AppShell.test.tsx`, which owns the routing the segment now lives in (§5); `WorkListOverlay.test.tsx` holds only that the list asks for a switch rather than performing one |
| 6 | Back from a story detail reaches `/works`, and from a task detail its parent story | `WorkDetailOverlay.test.tsx` |
| 7 | Both row controls are 44 × 44 under a coarse pointer | `web/tests/touchTarget.test.ts`, which reads every icon-only control |
| 8 | The list and the story detail's Tasks section render the same row component, and only the list dates its rows | `WorkRow.test.tsx` (the date), by construction elsewhere |
| 9 | Creating with no agent role opens the sheet on its message rather than doing nothing | `CreateStorySheet.test.tsx`, which also separates that message from *loading* and *failed*, and from roles that exist but none of which takes stories |
| 10 | A failed row command prints its message on the row, and the control keeps its own action label rather than wearing the error | `WorkRow.test.tsx` for the message and the label together, `WorkPrimaryAction.test.tsx` for the button on its own |
| 11 | The message goes when the work's status changes under it without the row changing group | `WorkRow.test.tsx` |
| 12 | The message is the control's accessible description while it is there, and the attribute is *absent* — not pointing at nothing — while it is not | `WorkRow.test.tsx`, in the same case as check 10. It asserts the missing attribute rather than an empty description, because a dangling id and no attribute compute the same empty description: assert the description and a dangling id passes |
| 13 | A task's card is indented and a story's is not, on both surfaces | `WorkRow.test.tsx` — the indent is read off the work, so one case covers both screens |
| 14 | The slots keep one order whatever the row is, the activity label first | `WorkRow.test.tsx` |
| 15 | Every row writes its activity label, including the leaves nothing is waiting on the user for, and it is never tinted with the leaf's tone | `WorkRow.test.tsx`, a case each for `running`, `waiting_children`, `background`, `idle`, `stopped`, `open` and `closed` — all seven leaves that used to write nothing and can reach a row (`closed` only through the story detail's Tasks section, which lists the same children its `{closed}/{total}` counts). Each is paired with the status it actually arrives with, because a row whose two fields disagree is one the server never sends |
| 16 | The left edge is present on a neutral row (`border-l-th-border`) rather than transparent, and takes the hue on a blocked one | `WorkRow.test.tsx` |
| 17 | *Retired with slot 1 (§3).* It held that the parent's decorative arrow had an `sr-only` `in` beside it; with no parent slot there is no arrow and nothing to stand in for it | — |
| 18 | A project with nothing stopped renders no *Stopped* heading at all — not an empty one, not a gap — and opens on *Needs you* | `WorkListOverlay.test.tsx` |
| 19 | Each group is in `updated_at` order, newest first, and the comparison is of times rather than of strings — two timestamps written with different UTC offsets sort by instant, not by spelling | `workOrder.test.ts` for the rule, `WorkListOverlay.test.tsx` for the list actually using it |
| 20 | Each capped group's heading counts its own hidden rows, and one failure to fetch them prints one message with one Retry however many groups are offering the control | `WorkListOverlay.test.tsx`; the server half is `work_list_segment_test.go` (see [list-paging-ui.md §4.1](list-paging-ui.md#41-current-is-loaded-whole-and-that-is-the-design)) |
| 21 | Line 2 clips the other slots and never the date: the role is inside the clipping container and slot 7 is not | `WorkRow.test.tsx` |
| 22 | Switching segment, either way, opens the new segment at the top rather than at the offset the other was left at (§2.1) | `WorkListOverlay.test.tsx` |
| 23 | The story detail offers no control to add a task, and `work.create` refuses a `story_id` rather than ignoring it into a new story (§4) | `WorkDetailOverlay.test.tsx` for the page, `server/ws/rpc_work_test.go` for the refusal |

Check 6 was the one that reached the end of the rewrite untested. It had been
written down as the behaviour that was already right and could be lost while the
screen around it was rewritten, and it survived — `WorkDetailOverlay`'s ←
still goes to the parent story when there is one (`backTarget`) — but
until the review nothing asserted it, which is exactly how the next rewrite
would have dropped it. Both destinations are asserted now.

Checks 13–17 came with the visual-hierarchy pass. Two of them are the cases where
the *old* assertion was that something is absent, which is the kind that
disappears quietly (15 and 16), and one was a defect the redesign introduced and
review caught rather than the design anticipating it (17, since retired with the
slot it guarded). `WorkRow.test.tsx` asserted "writes no activity label for a
work nobody is waiting on", so it was rewritten against the rules above rather
than deleted — a removed assertion is indistinguishable from one that never
existed.

Removing task rows (§2.2) went the other way, and deliberately: the tests for a
task row in *Needs you* or *Stopped* and for the parent slot were deleted,
because the behaviour they held no longer exists. The test for counting a story
once when it is in both segments stayed, rewritten for the overlap that remains:
a story that closes after the snapshot is pushed into `Current`'s copy on the
client while the archive page carries it too
([list-paging-ui.md §2.2](list-paging-ui.md#22-a-story-arrives-with-the-tasks-it-speaks-for)). Check 1 was rewritten to hold its absence instead, so the
rule that replaced it is asserted rather than merely no longer contradicted.

Both gates named in the original design went red and were answered rather than
silenced:

- **`web/tests/touchTarget.test.ts`** compares the control register in
  [responsive-ui.md](responsive-ui.md#outside-the-floor-today) against the code.
  All three of its `WorkListOverlay` entries stopped existing — the task title
  in a `min-h-[36px]` row (there are no nested task rows, and no 36px row), the
  labelled Start chip (§3), and the title centred in a `min-h-[44px]` row, which
  the design expected to survive and which did not: the screen draws no row of
  its own any more, and `WorkRow` states its 44 rather than centring in it. The
  register and the graded list that named them were regenerated from the scan.
- **`WorkListOverlay.test.tsx`** asserted the five groups, the closed group's
  default collapse and the nested task rows. Those are the behaviours that were
  removed, so the file was rewritten against the rules above rather than adapted.

One thing the implementation found that the design did not know: the scan behind
the register read `after:inset-0` as the control's own box, so the row-wide hit
overlay would have taken `WorkRow`'s title out of both the floor check and the
register at once. The scan now drops tokens behind a pseudo-element variant
before reading them ([responsive-ui.md blind spot
8](responsive-ui.md#the-automated-gates)), and the title states `min-h-[44px]`
as well as laying the overlay — the overlay is the `::after` box, so the `min-h`
is the number the floors are answered with.
