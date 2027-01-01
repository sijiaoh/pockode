# Lifecycle UI

How the three-layer lifecycle (process → session → work) is presented to the
user. The model itself — `TurnState`, leases, work `status` + `wait` — is
[lifecycle.md](lifecycle.md), and this document does not restate it: it is only
the presentation layer, and it is written to be implemented from — every state
has one glyph, one tone, one label and one rule for when its buttons exist.

It replaces the presentation half of
[work-system.md § One Vocabulary for Work Status](code/work-system.md#one-vocabulary-for-work-status)
and the UI claims in
[agent-integration.md § Background Waits](code/agent-integration.md#background-waits).

## The one thing this fixes

"What is the agent waiting for" is drawn today in six places from five
independently maintained facts, and the one case that matters most — a turn
parked on a background task — is drawn as a spinner that can turn for two hours.
The new model makes waiting explicit, so the UI's job becomes narrow:

> **One derived `Activity`, one visual map, every surface.** Nothing on screen
> may spell a state out of raw fields; a surface either renders an `Activity` or
> it renders no state at all.

## 1. The vocabulary

### 1.1 Activity

`Activity` is the only state any surface paints. Eleven leaves, and there is
never more than one — the layers it is derived from are each exclusive.

It answers **what the session is doing**, and only that. What the user has to
*do* is a second, independent dimension — the unanswered questions — which a
surface draws beside the activity rather than instead of it
([answering-ui.md](answering-ui.md)). A work can be `running` and be waiting on
two answers, and both halves are true at once.

| `Activity` | Means | Glyph | Tone | Label |
|---|---|---|---|---|
| `open` | Work exists, never started | `Circle` | muted | Open |
| `running` | A turn is producing output | `CircleDot` | accent | Running |
| `needs_permission` | Turn blocked on a permission request that waits on a person | `Lock` | warning | Needs permission |
| `reviewing_permission` | Turn blocked only on permission requests the permission reviewer is answering | `Bot` | muted | Reviewing permission |
| `background` | Turn blocked on a background task | `Hourglass` | secondary | Background task |
| `waiting_children` | Work waits on subtasks (`story_wait`) | `Clock` | accent | Waiting on subtasks |
| `watching` | Session between turns watches stories that are `active` | `Eye` | accent | Watching stories |
| `idle` | Engine drives the work, nothing is happening | `CircleDot` | muted | Idle |
| `failed` | Session between turns whose last turn ended on an error, with nothing to carry it on | `CircleAlert` | error | Ended on an error |
| `stopped` | Engine does not touch it; a human must act | `CircleStop` | error | Stopped |
| `closed` | Finished | `CircleCheck` | muted | Closed |

Glyphs are all lucide icons the app already imports, except `Lock` and
`Hourglass` (`Eye` was already the file editor's, `Bot` the Unattended mode's,
`CircleAlert` the composer attachments'). Nothing else is new: tones are the
existing `th-*` semantic tokens
(`text-th-accent`, `text-th-warning`, `text-th-text-secondary`,
`text-th-text-muted`, `text-th-error`).

Seven decisions inside that table are load-bearing:

- **`running` and `idle` share `CircleDot`; only the colour differs.** They are
  the same thing — a live, engine-driven work — differing in whether a turn is
  open right now. `open` is a hollow `Circle` for the same reason: it is a
  different *kind* of nothing than `idle` is. Keeping the pair on one glyph is
  also what stops a work from appearing to change identity every time a turn
  settles.
- **One "needs you" leaf, and it is the only one left.** Warning marks *the user
  is the blocker*, and `needs_permission` is now the only state in which that is
  a property of the turn: a question does not block a turn, and a work no longer
  waits on a message. `needs_answer` and `needs_message` are deleted, and what
  they used to say is said by the question count instead — which is what lets it
  be true at the same time as `running`, and that is the one thing an exclusive
  leaf could never express.
- **A request under review is not a "needs you" leaf.** In unattended mode the
  session's permission reviewer answers what YOLO still asks, and the server
  marks such a blocker `reviewing` from the moment it is raised
  ([unattended-mode.md](unattended-mode.md#a-request-under-review)). It can
  still be answered by hand — the chat shows how
  ([unattended-mode-ui.md](unattended-mode-ui.md)) — but calling the user to it
  from a list is exactly what the mode exists to spare them. So it is muted,
  outside `needsAttention`, and its `Bot` glyph says who has it.
- **`background` is deliberately quiet.** `text-th-text-secondary`, no spinner,
  no accent. There is nothing for the user to do and nothing is stuck; the whole
  point of surfacing it is to stop it *impersonating* activity. A tone louder
  than the copy would re-create the two-hour spinner in a new costume.
- **`waiting_children` keeps accent.** Unlike `background` it is a structural
  state the user reads on purpose ("this story is coordinating"), and it is the
  state whose subtasks are the next place to look.
- **`watching` keeps accent too.** A chat that started a story with `watch` and
  stepped back is not finished — it is woken when the story closes, stops or
  asks ([work-system.md § A story's watcher](code/work-system.md#a-storys-watcher)) —
  and a muted glyph, or none, would tell the user it was. It is not a blocker
  and not a wait the engine keeps: nothing about nudging reads it
  ([lifecycle.md](lifecycle.md#activity-one-derived-answer)), and it never reaches a
  work row (§1.2).
- **`failed` is a different kind of nothing than `idle`**, as `open` is: the
  session is between turns, but the last one stopped on an error, and nothing
  will carry it on — no engine drives it (§1.2 has the rule). Read as `idle`,
  a chat that broke looked exactly like one that finished, which is the one
  thing a glance at the list must be able to tell apart. Red, because red is
  kept for errors and failures (§2.3); and it never meets `stopped`, the other
  red glyph, because `stopped` is a work row's alone and `failed` a session
  row's alone. `failed`, `auth_failed` and `process_died` are one leaf: the row
  is a 12px "look here", the cause and its remedy are drawn precisely once the
  chat is open (the error text and `CliRefusalNotice`), and `last_outcome` is
  not a full taxonomy anyway — a spent quota and an overflowing context are both
  `failed`, so singling out credentials would teach a second red glyph for an
  incomplete split. Credentials are a fact about the CLI, not one row, and the
  AI CLI card in settings is where they are shown.

### 1.2 Deriving it

One rule, stated once, and the reason it is short:

> **The session says what is happening; the work's `wait` says what it is waiting
> for when nothing is happening.**

```
activity(work, turn, watching):  // work may be absent; turn may be absent
  no work                  -> skip to the turn branches below
  work.status == "open"    -> open
  work.status == "closed"  -> closed
  work.status == "stopped" -> stopped
  // status == "active"
  turn.phase == "running"  -> running
  turn.phase == "blocked"  -> a permission blocker not reviewing -> needs_permission
                              permission blockers, all reviewing -> reviewing_permission
                              otherwise (background)             -> background
  // turn.phase == "idle", or there is no turn at all
  work.wait == "child"     -> waiting_children
  watching > 0             -> watching
  no work && turn.last_outcome in {failed, auth_failed, process_died} -> failed
  otherwise                -> idle
```

A session uses the same function, and what it passes for the work half is the
one subtle call in this document:

```
sessionActivity(session):
  work = the work the row names, looked up by session.work_id in workStore
  activity(work?.status == "active" ? work : undefined, session.turn,
           session.watching)
```

**A session row sees a work's `wait`, never its `status`.** The wait is a fact
about this conversation — the work is coordinating its subtasks *from here*. The
status is not: a session outlives the work's lifecycle, and a row reading
`Stopped` or `Closed` would be reporting the work list's business in a list that
cannot act on it. Passing the work only while it is `active` gets both halves
from one expression, because the three status leaves are unreachable by
construction once `active` is the only status that arrives.

**The row names its own work; nothing scans the work list for one that names the
row.** Which sessions belong to work is the server's answer, carried on the row
as `work_id`
([subscription-system.md](code/subscription-system.md#which-sessions-belong-to-work)),
and this lookup is the only thing the row still asks the work list for. What it
asks for is the `wait` — and that is why the direction matters: a work the store
has not paged in costs the row its `wait` and nothing else. The row is still in
the right list, still says what its own `turn` is doing, and still links to the
right work. Inverting the list instead would make *membership* depend on the
list being complete, and that is a wrong row rather than a row missing one
field.

**`watching` is the session's, counted by the server, and comes below
`wait`.** It is how many stories the session watches whose news would actually wake it, carried
on the row as `watching` — a client holding a paged work list cannot count what
it was never sent, which is the reason `work_id` is the server's too. The count
is held to the rule the engine delivers by (`work.WakesWatcher`): a story's own
session is not counted, and a session whose own work is not `active` counts
nothing, because the news would not reach either and "this chat wakes when…"
would be false. On the story's side it is `active` and nothing else: a stopped
story keeps its watcher, but it will not move again until a person restarts it,
so a chat counting it would say it is watching something that cannot wake it.
Restarting the story brings it back into the count without a second `watch`,
since the watch itself outlives the stop. It ranks below `wait` because a
session waiting on its subtasks is doing what it was started for, and the
stories it watches are something it does on the side. A plain chat — no work
at all — reaches this branch, and that is the common case: a lead chat is
usually one. A work row always passes zero: what it reports is the engine
driving the work, and an idle `active` work is about to be nudged whether or
not its session watches anything.

**`failed` is the last branch, and holds only with no work at all.** A session
row is passed its work only while the work is `active` (above), so "no work"
means exactly that nothing will drive this session on — a plain chat, a session
whose work is no longer `active`, a helper session. While the work is `active`
its engine is already handling the ending: a credentials failure or a process
that died stops the work with a comment saying why, and any other failure is
nudged on, or rests on a question the row already draws `CircleHelp` for. A red
glyph there would either flash for the settle delay or say a second time what
the engine says. Once the engine stops the work — on either of those, or when
the nudges run out — the row is passed no work and the glyph appears; the work
row says `Stopped`, which is the same ending in the work list's words. So the
rule is one sentence: **the session stopped on an error and nothing will move it
on.** It ranks below
`wait` and `watching` because both mean "this will be woken" — the session is
not stuck — and because `ChatPanel` decides its watching row by
`activity === "watching"`, which a `failed` ranked above would take away. Phase
still outranks it: a turn can be `blocked` while `last_outcome` still holds (a
permission request raised after the turn ended), and that is
`needs_permission` / `reviewing_permission`, the fact about this second.
`aborted` and `completed` stay `idle`: stopping a turn on purpose is not a
failure. A process that died mid-turn with nobody asking it to is
`process_died`, which is one. A work row always carries its work, so it never
reaches this branch; the server evaluates it only so that the rule shared with
the client stays one rule.

Why phase outranks `wait` rather than the other way round: a `wait` is a standing
intention, a phase is a fact about this second. A story that has called
`story_wait` and then keeps writing for another ten seconds *is* running, and the
row should say so; the moment the turn settles, the `wait` takes over. The
alternative — `wait` first — needs a priority table between two kinds of waiting
that can legitimately coexist, and every entry in such a table is an arbitrary
choice someone later "fixes".

`work.wait == "user"` leaves this function, and the `work_needs_input` tool that
set it is gone with it, replaced by `question_post`
([agent-integration.md](code/agent-integration.md#retired-the-paths-this-replaced)).
Waiting for a person is no longer something a work declares; it is the session's
unanswered questions, and they never enter the activity at all.

### 1.3 Where it is computed

- **Sessions** carry `turn` on the wire; the client maps `turn` (plus the work
  it already holds, §1.2) to an `Activity` with the pure function above. Chat
  needs `phase` and `blockers` in detail anyway, so sending the raw state and
  mapping locally costs nothing. `failed` is read from the same `turn`, as its
  `last_outcome`: live state the session store owns (`SessionMeta.Turn`,
  persisted with the session), which `session.ReduceTurn` clears when the next
  turn starts. Never from the transcript's error records or the history's
  turn-end records — those are events, they do not change when the next turn
  starts, and a glyph read from them would outlive the failure it reports.
- **Work rows carry a server-computed `activity` string** (and so does the
  detail). The work list is global across worktrees while the session list is
  worktree-scoped
  ([work-system.md § Displaying a Work's Worktree](code/work-system.md#displaying-a-works-worktree)),
  so a client *cannot* derive a work's activity — it does not hold the
  `TurnState` of a session in another worktree. The server owns the function; the
  client owns the visual map. Those are the two single sources, and they are
  single because each lives where the data is.

  The rule is therefore *evaluated* twice — `server/work/activity.go` for work,
  `web/src/lib/activity.ts` for sessions — and *written down* once, as a table of
  cases at `server/work/testdata/activity_cases.json` that both test suites read
  (`work/activity_test.go`, `web/tests/activityRule.test.ts`). A change made on
  one side and not the other fails on the other side. This is the one thing in
  this document that could not be a single implementation, and the fixture is
  what keeps "two implementations" from meaning "two rules".

  On the detail page that string **rides beside the item rather than on it**
  (`useWorkDetailSubscription`), because the stored record it accompanies knows
  nothing about a session's turn — and the three calls that answer with a bare
  work, `work.create` / `work.start` / `work.detail`, carry no activity at all.
  The client's `Work` type is shaped to say so (`web/src/types/work.ts`).
- An unrecognised `activity` value normalises to `idle` at the wire boundary, the
  same place `normalizeOrigin` folds legacy message origins. Old index values are
  normalised on load, not migrated.

Wire shape the surfaces below assume:

```ts
type TurnPhase = "idle" | "running" | "blocked";
type BlockerKind = "permission" | "background";

interface Blocker {
  kind: BlockerKind;
  /** The card to jump to. Absent on `background`, which nobody answers. */
  request_id?: string;
  raised_at: string;
}

interface TurnState {
  phase: TurnPhase;
  /** Whether a turn is under way behind whatever is in its way. */
  open: boolean;
  blockers?: Blocker[];
  /**
   * Every question this session has asked and nobody has resolved. Not a
   * blocker and not part of `phase`: a session can be `running` with three of
   * these (docs/answering-ui.md). Carried in full on the subscription, because
   * the one session on screen is the one that can be answered.
   */
  unanswered?: PendingQuestion[];
  /** When the session entered this phase. ISO 8601. Drives "since HH:MM". */
  since: string;
  /**
   * How long the open turn has run, as of the moment this state was sent;
   * absent while `open` is false. Derived at send time — see below. Drives the
   * tail line's clock (docs/turn-progress-ui.md §2.3).
   */
  open_elapsed_ms?: number;
  /** How the previous turn ended; says nothing while the phase is not idle. */
  last_outcome?: "completed" | "failed" | "auth_failed" | "aborted" | "process_died";
}
```

This is `session.TurnState` serialized as it stands — with one derived field,
below — rather than the separate `blocker_detail` an earlier cut of this
document specified. The reason is that the detail the strip needs is already the
blocker's own: `request_id` belongs to the prompt that raised it, and a second
field carrying "the request id of whichever blocker leads" would be a second
place where the precedence in §1.2 is decided, free to disagree with the first.

The derived field is `open_elapsed_ms`. What the server keeps on the turn is the
instant it opened, on the server's clock; it changes only when a turn opens, so
it is an ordinary part of the state. What goes on the wire is that instant
subtracted from the server's now at the moment of sending, on every path that
carries `turn`. A reading rather than a timestamp, because the client counts on
from when it received it and so never has to trust its own clock to agree with
the server's; and not `since`, which resets every time the turn blocks and
resumes.

**Background task names are not sent, and no count is either.** The CLI's own
schema says the background task level and the task lifecycle frames have no
defined order against each other and must not be joined, so the live set holds
task ids and nothing that could be shown to a user
([agent-integration.md](code/agent-integration.md#background-waits)). The strip's
copy below is written to need neither.

`SessionListItem` / `SessionDetail`: `state: ProcessState` and
`needs_input: boolean` are replaced by `turn: TurnState`. `unread` stays exactly
as it is. `WorkListItem`: `status: "open" | "active" | "stopped" | "closed"`,
plus `activity` and `wait?: "child"`.

**`watching` is the same shape.** A row carries the count alone; the open
session's `SessionDetail` carries it beside `watched_stories` (`{id, title}`
each, in listing order), which is what the strip lists (§2.2). A
title rides with the session rather than being looked up, so a story the work
list has not paged in is still named; its activity is the one thing read from
`workStore`, and is simply not drawn when the story is not there.

**Every row also carries `unanswered_questions: number`, and only the number.**
That is the second dimension in its list-shaped form: thirty sidebar rows do not
need thirty question texts to draw thirty glyphs. The full list rides on the
`TurnState` of the subscribed session, and on `work.detail` as
`pending_questions`, which are the two places something can actually be answered
or read ([answering-ui.md §1](answering-ui.md#1-what-a-surface-reads)).

`wait_reason` goes too. It was the only place in the app the user could read what
an agent wanted, and what replaces it on every surface below is the question
itself ([lifecycle.md](lifecycle.md#work-four-intentions) has why the field was
the worse of the two).

### 1.4 The three components

`web/src/lib/activity.ts` — `deriveActivity(work, turn, watching)`,
`sessionActivity(turn, work, watching)` (the three-line wrapper in §1.2),
`watchingLabel(count)` (the counted form of `watching`'s label),
`ACTIVITY_VIEW` (`{ Icon, tone, label, ariaLabel }` per leaf),
`needsAttention(activity, unansweredQuestions)`.

`needsAttention` replaces `needsUser(activity)` and is exactly
`activity == needs_permission || unansweredQuestions > 0` — the one predicate
that folds the two dimensions back into the single question every grouping and
every dot asks: *is a person owed something here*. It takes both arguments
rather than reading a whole row, so the same function serves a work row, a
session row and a project tab.
`ACTIVITY_VIEW` replaces all three things `StatusBadge.tsx` and `StatusIcon.tsx`
hold today — `statusLabels`, the badge palette and the glyph switch — and both
files go away with it.

`ActivityBadge` and the `label` half of `ACTIVITY_VIEW` land with the work
surfaces that have room for words: `StatusBadge` is where the badge palette's
whole justification lives, so the two are one edit. Session surfaces need only
the glyph and the dot.

| Component | Shape | Used by |
|---|---|---|
| `ActivityIcon` | glyph only, `size-3.5` (`size-3` at `sm`) | work rows, session rows, group headers |
| `ActivityBadge` | pill: glyph + label | the work detail heading, which is the one surface with room for the word |
| `ActivityDot` | 8px dot, warning, `aria-hidden` | the Project tab's panel (§4); the tab's own dot is a `BadgeDot` in the same hue |

`ActivityBadge` keeps `StatusBadge`'s existing shape — hue on the border, tint
behind it, label in a text colour that passes AA — including its reasoning about
why the hue may not be in the letters. Tones map onto it unchanged:

```
accent    border-th-accent    bg-th-accent/10     text-th-text-primary
warning   border-th-warning   bg-th-warning/10    text-th-text-primary
error     border-th-error     bg-th-error/10      text-th-text-primary
secondary border-th-border    bg-th-bg-tertiary   text-th-text-secondary
muted     border-th-border    bg-th-bg-tertiary   text-th-text-secondary
```

`secondary` and `muted` share a badge palette and differ only in glyph colour —
a badge already carries its label, so the distinction the tone makes is only
needed where the glyph stands alone.

### 1.5 The spinner rule

**Exactly two surfaces animate, and only for `running`: a session row, and the
chat's tail line.** Everything else uses the static `CircleDot`.

A spinner asserts "output is arriving right now". Under the new model that
assertion is finally true and bounded — `running` is a reducer phase that a
background wait can no longer squat in — and the session list and the end of
the transcript are the two places where liveness is the question being asked.
Work rows keep the static glyph for the reason already recorded in
work-system.md: an `active` work with an idle process is an ordinary resting
state, and a settle delay is not an emergency.

A row shows **at most two** indicators, and they are not in competition, because
they answer different questions:

1. `activity != idle` → `ActivityIcon` (spinner in place of the glyph for a
   running session row). `failed` is one of these, so a chat that stopped on an
   error draws its red glyph *instead of* the unread dot: what arrived is the
   error, and the glyph says so more precisely than the dot would.
2. `unanswered_questions > 0` → `CircleHelp` warning, plus the number above 1
   (§2.1). Independent of 1: a row can draw both, and that is the second
   dimension doing its job.
3. neither drew anything, and `unread` → the existing accent dot.

Today's "running beats needs_input" precedence disappears with the fields it
arbitrated between. The unread dot keeps its place at the end for the reason it
always had: it is the weakest claim on the reader, and a row already saying
something more specific does not need it. `unread` and `MarkRead` are otherwise
untouched by this redesign.

"Surface" here means *a surface that paints an `Activity`*. The transcript's own
motion — a streaming bubble, a tool call's own progress — is untouched and is not
covered by this rule: those describe one message, not a state, and a message that
is arriving is the one thing a spinner has always been honest about.

The chat's **tail line** is the session row's spinner for the reader who is
already in the session: it paints `running` and is hidden in every other leaf
— including both `blocked` ones, where the turn-end row's spinner used to keep
turning. The one moment it shows that a row does not is the round trip before
the server reports `running`, through the composer's optimistic half (§2.3),
which the sidebar never sees
([turn-progress-ui.md §2.2](turn-progress-ui.md#22-when-it-shows)).

## 2. Session surfaces

### 2.1 Session list row

`SidebarListItem`'s `isRunning` / `needsInput` / `hasChanges` props become
`activity: Activity` / `unread: boolean`. The existing `<output>` spinner keeps
its markup and becomes one branch of the indicator slot; every other leaf renders
`ActivityIcon` (a 12px glyph reads as an indicator, not as an action, so it needs
no hit area). Every `aria-label` in the table below, the spinner's included,
comes from `ACTIVITY_VIEW` (`watching`'s with its count put in, below) — the spinner is the one element here that had a
hand-written label, and leaving it hand-written would have kept one row of the
vocabulary outside the map that owns it.

| Activity | Row indicator | aria |
|---|---|---|
| `running` | spinner, accent | "Agent is running" |
| `needs_permission` | `Lock` warning | "Waiting for your permission" |
| `reviewing_permission` | `Bot` muted | "Permission reviewer is answering a request" |
| `waiting_children` | `Clock` accent | "Waiting on subtasks" |
| `background` | `Hourglass` secondary | "Waiting on a background task" |
| `watching` | `Eye` accent | "Watching 1 story" / "Watching {n} stories" |
| `failed` | `CircleAlert` error | "Last turn ended on an error" |
| `idle` | unread dot, or nothing | — |

`waiting_children` is the one a session row can only get from a work, and only
from an `active` one, by the rule in §1.2; `open`, `stopped` and `closed` never
reach a session row at all. `watching` comes from the row's own `watching`
count, so it reaches a plain chat as readily as a work session. Everything else
in the table is read from the session's own turn, so it reaches a row whether or
not any work is behind it — except `failed`, which also needs that no `active`
work is behind it (§1.2).

**`failed` goes when the next turn starts, not when the row is looked at.**
Any start does it — a message, an answer or a watched story waking the chat,
the CLI resuming output on its own — because that is when `last_outcome` is
cleared (§1.3). Looking at the chat does not change the fact: the session still
rests on an error, waiting for someone to deal with it, and a glance turning it
back into a finished chat is the very confusion the leaf exists to remove. Tying
it to `unread` instead would need an "unread failure" state of its own, and
would lose the case that matters most: a session that fails while the user is
watching it is never marked unread, so they would leave it and find nothing in
the list. It is `Stopped`'s rule on a work row: the glyph stays until someone
moves it on. `unread` and `MarkRead` themselves are unchanged, as is the
Sessions tab's `has_unread` badge; the question count is drawn beside it as
beside any leaf.

`watching`'s label is the one the row adds to: it knows the count, so `SidebarListItem` takes `watchingCount` and hands
`ActivityIcon` the counted form (`watchingLabel`) through its `ariaLabel`
override. The leaf's own "Watching stories" stays the fallback for a surface
that has no count. Like `waiting_children`, it takes the indicator slot and so
hides the unread dot (§1.5, rung 3); while a turn runs or is blocked, the
turn's leaf wins and the `Eye` comes back when it settles — the rule in §1.2,
with nothing added for it.

**The question count is a second indicator beside that one, never instead of
it** — rung 2 of §1.5. When `unanswered_questions > 0` the row draws `CircleHelp`
in `text-th-warning`, followed by the number when it is above 1, after the
activity indicator. Both are `shrink-0`, so the 280px sidebar pays about 30px and
the title keeps being the one `flex-1 min-w-0` element
([sidebar-ui.md](sidebar-ui.md#the-narrow-width-rule)).

**A count of one is drawn as the glyph alone.** "1" beside a glyph that already
means "a question" is a character spent restating it, and one is the common case
— which is the case that has to fit. `aria-label` carries the words either way:
"1 question waiting for your answer" / "{n} questions waiting for your answer".

This is the case the two deleted leaves could not draw: a session that is
running *and* owes two answers used to have to pick one of those to say.

### 2.2 Chat: the attention strip

One line between the transcript and `InputBar`, saying **what needs the user** —
and, when nothing does, that a message reached the reply the agent is working
on. `BlockerStrip` is renamed `AttentionStrip` with this change: most of its
rows are not blockers, a question does not block a turn at all, and a name that
describes one row of four is a name every later reader works around. It
borrows `ForkOriginBanner`'s chrome — centred, `text-xs`, `size-3` glyph, muted —
because both are one-line statements about the transcript rather than controls,
and the pane should have one vocabulary for them. It sits below the list (not at
the top like the fork banner) because it describes the transcript's *end*.

Five things it can say, in the order it prefers them:

| State | Copy | Trailing action |
|---|---|---|
| `permission` | `Lock` {tool} [+N] {detail, cut like the card's title} — see below | **Deny** **Allow** (plan: **Review**) |
| unanswered questions | "1 question is waiting for your answer." / "{n} questions are waiting for your answer." | **Answer** |
| a message went into a turn already open, unread so far | "Sent — the agent has not read it yet." | — |
| `background` | "Waiting on {task} · nothing to answer." / "Waiting on {n} background tasks · nothing to answer." — see below | "Details" (expands) |
| `watching` | "Watching 1 story." / "Watching {n} stories." | "Details" (expands) |

The layout, copy and controls of the question row are
[answering-ui.md §2](answering-ui.md#2-the-strip); only its rank is decided here.
Uncommitted changes have no row: the Git tab's badge says that
([agent-handoff-ui.md](agent-handoff-ui.md#2-decisions-not-to-lose), decision 5).

Permission is first, and now for a sharper reason than the precedence §1.2 uses:
it is the only row left that Send is refused under (§2.3), and it is also the
state in which *answering a question is refused*, because the CLI holding the
request open reads nothing else. It is the thing that has to happen first in both
senses.

#### The permission row

It is the one row that is a decision rather than a statement, so it is the one
that leaves the strip's grammar — left-aligned and 44px rather than centred and
one text line, read "what, then how" with the answers at the thumb's end:

```
🔒 Bash +2  rm -rf build/ && npm run b…   [ Deny ] [ Allow ]
└──────── summary (jumps to the card) ──┘
```

- **The summary** is the card's own title line — `toolSummary`, its chip (an
  MCP call's server) and the row's `Detail`, so the strip, the card and the
  tool row cut one string one way.
  Pressing it is the old "Jump to request": scroll, ring, focus the card, with
  the answer panel closed on the way and held while it sends.
- **Deny and Allow** go through the card's answer path (`handlePermissionRespond`),
  optimistic update included. There is **no Always Allow**: what it adds is
  spelled out on the card, and a rule should not be written from a line too
  short to show it. Pressing either leaves focus where it was (`onMouseDown`
  `preventDefault`), so a draft's keyboard stays up and a collapsed composer
  does not come back mid-press. They do **not** close the answer panel —
  approving needs nothing from the transcript, and it is what lets the panel's
  send through afterwards.
- **Armed per request.** The answers sit in a fixed place while what they
  answer changes: answering one request brings the next into the same place, and
  a request can arrive under a press meant for something else. So for `ARM_MS`
  (500ms, the composer's Stop uses the same `Armed`) after each new request takes
  the row, Deny and Allow are `inert`. The summary is not held: a jump has no
  side effect.
- **Several requests** (parallel subagents, parallel calls) are taken in the
  order the server raised them: the row speaks for the oldest pending one, and a
  `+N` chip counts the rest. No carousel — answer in order, or jump to a card to
  take another first. A Deny holds the row on its receipt for as long as its
  blocker is listed, instead of handing it to the next request: on Claude a
  deny interrupts the turn, so the rest are about to expire, and their answers
  could only be refused. On Codex the blocker goes at once and the next takes
  over.
- **Receipt.** Between the press and the server taking the blocker down, the
  card is already answered and nothing else is pending; the row holds still with
  a muted `Allowed` / `Denied` (an `<output>`, so it is announced) in place of
  the answers, instead of flashing the send receipt or the background row for
  one round trip. An answer given from the keyboard moves focus to the summary
  (to the row itself while the summary is disabled mid-send), since the pressed
  button is gone; a pointer press never took focus.
- **Refusal.** When the server refuses the row's answer (`promptError` on its
  request), the card has gone back to pending and the error takes the detail's
  place, in `text-th-error`, behind an `AlertTriangle`. The title stays: the
  answers stay too, so it can be tried again, and Allow must not stand beside
  nothing but an error. The card holds the full alert and the detail.
- **A plan** (`ExitPlanMode`) shows **Review**, a jump, in Allow's place: it
  approves all the work after it, and one cut line is not enough to decide that.
- **Card not loaded** — the event has not arrived, or the card sits in history
  not paged in: the row falls back to the old statement, "Waiting for your
  permission. Answer above or Stop before sending." with "Jump to request".
- **Under review** — every permission blocker carries `reviewing`: the row
  swaps `Lock` for a muted `Bot`, leads with `Reviewing ·`, and Allow loses its
  accent; Deny and Allow still answer (first answer wins). Its fallback reads
  "The permission reviewer is answering a request. Answer it yourself or Stop
  before sending." One blocker not under review makes it the ordinary row
  ([unattended-mode-ui.md §3.3](unattended-mode-ui.md#33-the-attention-strip)).

The strip reads the cards as `ChatPanel` hands them over — the blockers'
requests looked up at every depth of the transcript (a subagent's card is filed
under its call), whatever their status — and reads no store for them itself.

The old row's second sentence explained why Send is refused, and a disabled
control with no reason on screen is the silent failure this project forbids.
The new row has no room for it, so the reason is now said in two places. The
row itself is the first: a lock and Deny/Allow directly above the composer are
the decision Send is waiting on. The composer is the second, through
`InputBarProps.sendBlockedReason`, which `ChatPanel` sets to "Allow or deny to
send" exactly while a permission request owns the input, and which the default
bar shows as its placeholder. `canSend` keeps its meaning; the reason is only
ever read when it is false.

The copy is short on purpose, and the bar does not let its length matter
anyway. The first wording, "Answer the permission request to send", wrapped to
two lines at 375px and below, and the autosizing textarea sizes itself by its
placeholder while the draft is empty — so the bar grew by a line (~24px) exactly
as the request arrived, and the composer moved 69px rather than the 45px this
section promises below. That is the tightest state there is: on a 375×560 phone
with the keyboard up, the transcript has about 87px left. "Allow or deny to
send" fits one line at 360px and names the two buttons directly above it in the
strip. The bar also holds the empty textarea to one row (`maxRows={1}` while the
draft is empty, `placeholder:truncate`), so a longer reason a host might pass is
cut rather than allowed to move the composer. A placeholder is hidden by a
draft, so with one written the row alone says it — accepted, because the row
is on the screen whenever the composer is, and stays when the composer folds
([answering-ui.md §3](answering-ui.md), "`AttentionStrip` stays").

The question row carries no such sentence. Sending is not refused while a
question is open — the agent may well be running — so a second sentence there
would be inventing a restriction to explain.

The third row is a **receipt**, and it is the only one the user's own action
produces. It covers the stretch between the message being sent and the agent
reading it: until then the reply above keeps growing and nothing appears under the
message, so a message that landed and a message that vanished look identical
without this line. It stops at the read point rather than at the end of the turn —
that is where a bubble opens under the message and the transcript says it for
itself (§2.3). It is ranked above
`background` on purpose: sending *is* allowed during a background wait, and "nothing
to answer" is the older news of the two, so the other order would leave the one
state where a message lands with nothing said about it at all. It is ranked below
the two prompts because the agent can raise a request after the message went in,
and then both are true at once — the session being stuck is the more urgent of the
two facts.

The receipt is derived, never stored: it is `turnOpen` plus "the last thing in the
transcript is a message the user or another client sent" (`isSendPending` in
`useChatMessages`). There is no queue, no flag on the record, and nothing to go
stale — the moment the agent writes a bubble under that message, or the turn ends,
the line is gone by arithmetic rather than by cleanup. A system-driven message
(kickoff, step advance, auto-continuation) is excluded: the user did not send it,
so there is nothing to give them a receipt for.

The copy says only that the message was sent and has not been read. It deliberately
says nothing about *where* it will be answered: it is answered below itself, which
is where the reader is already looking, and the line's one job is to be believed
about the message having arrived at all. It is also reachable a moment before the
agent has written anything, through `turnOpen`'s optimistic half (§2.3) — two
messages typed inside one round trip put the second one here while the server has
yet to report the first — and "not read yet" is true of that moment too.

**What the strip does not say is that the turn is running.** That is the
transcript's tail line, and the two never speak at once about the turn: the
tail line shows only while `running`, which is the one phase whose strip rows
are about something else (questions, the receipt). The full boundary is
[turn-progress-ui.md §5](turn-progress-ui.md#5-what-it-does-not-say).

Whichever it says, it is one bordered row, so the composer moves by at most one
row's height however many of the five states hold — 33px for a statement, 45px
for the permission row. The composer's own height does not change with the
state (the placeholder above is held to one line), so this is the whole of it.

The permission row's jump uses the jump `MessageList` owns — scroll, ring,
focus the header row — via the permission blocker's `request_id`. The strip does not
re-implement it: the scroll container is there, and a second implementation of a
scroll-and-highlight is a second set of edge cases.

It is the only jump to a **permission card** on this strip; the other way the
strip reaches into the transcript is the background row's task list, which goes
to a task's row by its `tool_use_id`, to a workflow's phase card, or opens the
transcript of a subagent or a workflow's agent (below). The
question row's action opens the answer panel instead, and the pending-question
pill is deleted, because both existed to reach the place answering happened and
answering does not happen in the transcript any more
([answering-ui.md](answering-ui.md)). A question record card therefore carries no
jump handle either — the strip's jump looks for `data-permission-request-id`,
which only a permission card carries. The jump to a tool row by its
`tool_use_id` is the transcript's own, and has callers inside it too — a change
in the turn's changes card going to the call that made it
([tool-call-ui.md](tool-call-ui.md#from-a-file-to-the-calls-that-changed-it)),
the tail line's *Go to call*, an agents-list entry
([turn-progress-ui.md §4.3](turn-progress-ui.md#43-the-agents)).

**The row names what the turn waits on**
([turn-progress-ui.md §4.5](turn-progress-ui.md#45-naming-what-a-background-wait-waits-on)).
The tasks are the background runs that section defines, from the same
`ToolRun`s the rows are drawn from; the blocker itself names no task
(`session.Blocker` carries none for `background`):

| Live background runs loaded | Line |
|---|---|
| one | `Hourglass` "Waiting on" + the run's title and detail, worded as its row's line 1 (`toolSummary` + `Detail`: `Explore Find retry handling`, `Bash npm run build`), truncating, then `· nothing to answer.` `shrink-0` |
| several | "Waiting on {n} background tasks · nothing to answer." |
| none (on pages not loaded, or none at all) | the unnamed "Waiting on a background task — nothing to answer." |

A workflow's line, and its agents in Details, are
[tool-call-ui.md](tool-call-ui.md#the-strip)'s; it is the one exception to the
next rule.

`nothing to answer` never gives way. It is the half that tells a waiting user
there is nothing to do, and the name truncates first. The name is not a button,
because the line is a statement like every row but permission. Going to the
task is in Details.

"Details" expands to "Waiting on background tasks since {HH:MM}", from `turn.since`, and then the
tasks. Two things are
stated in the copy because a user who has waited an hour will otherwise assume a
hang:

- **Nothing is stuck.** The agent resumes on its own when the task finishes.
- **The only lever is Stop.** There is no per-task kill: a blocker is not a task
  manager. Stop ends the turn and stops the tasks with it
  ([code/agent-integration.md](code/agent-integration.md#stop-ends-the-background-work-too)).
  The strip says so before the user presses it: Stop's confirmation copy is in §3.

Expanded copy, verbatim:

> Waiting on background tasks since 14:02. The agent resumes on its own when they
> finish. Stopping ends the turn and loses the tasks.

The clock is dropped rather than faked when `turn.since` is missing or
unreadable — "Waiting on background tasks." and then the same two sentences. The
two things the copy exists to say do not depend on the time, and a made-up one
would be the only false thing on the line.

Under the copy, with one task or several, comes `<ul aria-label="Background
tasks">`, scrolled inside `max-h-32` as the watching row's list is. Each task
is one button: its status glyph, then its title and detail as on its row, then
the row's elapsed counter. A press goes where the agents panel's entries go:
a subagent with work to show opens its transcript
([subagent-transcript-ui.md](subagent-transcript-ui.md)), and any other task
goes to its row; it is disabled under `jumpDisabled` like the permission row's jump
(how the strip reaches the transcript's jump is
[turn-progress-ui.md §4.5](turn-progress-ui.md#45-naming-what-a-background-wait-waits-on)).
A task that
settles while Details is open stays in the list, settled, by the agents list's
rule: nothing moves under a press. It leaves when Details closes, or when the
row itself goes because the turn resumed. The line above the list counts live
tasks only.

No countdown to the 24h lease. A number the user cannot change, counting down to
an outcome they would not recognise, is worse than the sentence above; the lease
expiring produces a visible warning in the transcript (existing `WarningEvent`
path), which is where a deadline belongs.

#### The watching row

The last row says what a chat that started stories and stepped back is waiting
for, which an idle composer would otherwise answer with "nothing". It shows
exactly when the session's activity is `watching`: `ChatPanel` evaluates
`sessionActivity` with the open session's `work_id` and `watching`, the rule
the session's row is drawn by, so the row's `Eye` and this line come and go
together, and the strip is handed `watched_stories` only then. It shares the
lowest rank with `background` and never meets it, since both are leaves; the
question row and the receipt outrank it, and while the turn runs the tail line
has the floor.

- **The glyph is `Eye`, muted** like every glyph on the strip; the accent is
  the row indicator's.
- **The line is the count alone.** When the chat wakes is secondary and made
  the line too long for one row at phone width, so it waits behind Details,
  the way the background row keeps its explanation there.
- **"Details" expands the explanation, then the list.** First "This chat wakes
  when it closes, stops, or asks." ("one" for several), outside the scroll area
  so a long list cannot scroll it away; then `<ul aria-label="Watched stories">`,
  scrolled inside `max-h-32` so a long list cannot push the composer off a short
  screen. Each story is one button: its activity glyph and label read from
  `workStore` the way a work row's are, and its title from `watched_stories`.
  A story the work list has not paged in is still named, and drawn without an
  activity. The list holds only `active` stories, so there is no status to
  fall back on: a stopped story drops off the list rather than being drawn as
  stopped, and comes back when it is restarted.
  Pressing it opens the story's detail page (`onOpenWorkDetail`), the route the
  `watched_story_*` messages already take.
- **No Unwatch anywhere in the web.** The watch is the watching agent's to
  release with `story_unwatch`; a person who wants it gone tells that chat
  ([work-system.md § A story's watcher](code/work-system.md#a-storys-watcher)).
- **Its expanded state is its own.** It is not shared with the background
  row's, so switching from one row to the other does not carry "open" across.

### 2.3 Chat: composer and Stop

`isStreaming` — today `lastIsSending || (lastIsStreaming && isProcessRunning)` —
is replaced by

```
turnOpen = hasUnansweredEcho || turn.phase != "idle"
```

The optimistic half stays, and dropping it would be the one regression easiest to
ship by accident: between the user pressing send and the server reporting
`running` there is a round trip, and a surface watching only `turn` would leave
them with no Stop for the length of it.

`hasUnansweredEcho` is the placeholder this client opened and the server has yet to
say anything about — located wherever it sits in the transcript rather than at the
tail, because a second message sent inside that same round trip is appended *below*
it (§2.2). An optimistic half that insisted on the tail would go false exactly then,
taking Stop off the screen at the moment two messages are in flight and it is wanted
most. What the `turn` half removes is the part that was never reliable — inferring
liveness from the last message's status and a `process_ended` that a restart never
wrote.

`turnOpen` governs Stop, the Escape shortcut and the session panel's engine
and mode — the shortcut wherever the composer is, except over a Git detail,
where Escape clears the review's line selection and Stop is the way
([git-ui.md](git-ui.md#the-composer)) — ([agent-chat.md](agent-chat.md#the-session-screen)). It is **not** the composer's gate, and the table below is where those two
questions part company:

| `phase` | Stop button | Escape shortcut | Send | Composer hint |
|---|---|---|---|---|
| `idle` | hidden | inactive | enabled | — |
| `running` | shown while the draft is empty | active | enabled | the strip, once a message has gone in |
| `blocked(permission)` | shown | active | disabled | the strip, and the placeholder (`sendBlockedReason`, §2.2) |
| `blocked(background)` | shown while the draft is empty | active | enabled | the strip |

Stop and Send share one slot at the composer's end and are never on screen
together, so a destructive target never sits beside Send under a thumb. Stop
takes the slot whenever Send has nothing to do — no draft (text, or files
ready to go), or the host not taking sends (`canSend={false}`) — and Send keeps
it for a draft written mid-turn; interrupting then is an emptied draft away, or
Escape. Because the Stop that replaces Send lands under
the thumb that just pressed it, it ignores presses for its first 500ms
(`Armed` in `Chat/SendStopSlot.tsx`, which the strip's permission row reuses).

**Stop is neutral, not red**: a solid `bg-th-text-primary` with a
`text-th-text-inverse` square — dark on a light theme, light on a dark one.
It was `bg-th-error`, and on a phone that did not hold: Stop owns the slot for
nearly the whole of every turn, so saturated red was the loudest thing on the
screen for most of the time the app is in use, and red there reads as
"something went wrong" while nothing has. Red is kept for errors and failures.
The colour had no protective job to give up: what keeps Stop from being pressed
by mistake is the exclusion with Send above and `Armed`, neither of which
changed, nor did its size or place. And with Stop neutral, a permission wait has
one accent on screen — Allow — which is the press it is waiting for.

**Unanswered questions are not in this table at all**, and their absence is the
model change made visible. They are not a `phase`, so they gate nothing: the
composer is live, Send is live, Stop is whatever the turn says. A message typed
while a question is open is an ordinary message that resolves nothing
([answering-ui.md §6](answering-ui.md#6-the-record-card-in-the-stream)).

**An open turn is not a reason to refuse a send.** A message typed while the agent
is mid-reply *steers* the turn already running: it shares that turn's single
ending, on both CLIs — measured rather than reasoned about, and recorded once in
[lifecycle.md § What was measured rather than assumed](lifecycle.md#what-was-measured-rather-than-assumed).
Sharing an ending is not sharing a bubble: the agent reads the message part-way
through the turn, and from that point on it is answering it, so the transcript
closes the bubble above and opens a fresh one under the message
([code/agent-integration.md](code/agent-integration.md#the-read-point)).
A message sent under a `background` blocker is accepted for a different reason
rather than the same one: there the CLI is between turns and reads what arrives, and
the wait is asking nobody for anything, so the message simply overtakes it — the
blocker expires, the strip's background line goes with it, and the turn stays open
throughout. Send needs to know neither of these reasons, which is the point: one
rule covers both.

**A permission request is the exception, and a hard one.** A CLI holding one open
is inside the tool call waiting for that answer and reads nothing
else, so the message is not delivered at all; worse, accepting it would take the
card off the user's screen, leaving a turn that only an answer nobody can give any
more could end. The server refuses it for that reason, as `-32602`
([lifecycle.md](lifecycle.md#session-one-reducer)), and refuses it for every sender
rather than for the composer alone. So an unblocked composer here would not be a
more permissive Pockode; it would be a hung session. The user's two exits are the
card and Stop — both on screen, and Stop is measured to land even from under a
request — and the strip states them on the line above the composer (§2.2), because
a greyed Send that says nothing is the silent failure the project forbids. The
same refusal covers an *answer* submitted while a permission request is open,
which is why the strip ranks permission above questions and why the answer panel
reports that refusal rather than swallowing it
([answering-ui.md §7](answering-ui.md#7-edge-cases)).

Typing is never blocked in any of these states — only sending — so a drafted
message survives the wait. The session panel's engine and mode stay disabled for the
whole open turn, as they always have — and mid-turn sending is a reason they stay
that way rather than an argument against it: a message that joins the turn already
running is answered by the engine and mode that turn started under, so offering to
change them beside it would offer something that cannot take effect.

An expired **permission** card is untouched by all of this and stays the case it
always was: the process is gone, so `phase` is `idle` and the composer is live
for the ordinary reason. §5. An expired *question* no longer exists: a question
outlives the process that asked it, which is what §5.1 below gives up.

### 2.4 Recovering a dangling turn after a restart

A transcript whose server died mid-stream is closed out by the history itself:
the [restart repair](code/agent-integration.md#restart-repair) writes the
`process_ended` the killed run never got to, so the projection ends the turn —
its calls interrupted, its background work lost with the process — and every
client reads it ended, on every page and every reload. The client keeps no
settling of its own against the session's turn.

What it does decide is how a turn the history leaves *open* is drawn: as
`streaming` while it is the newest turn, whatever it is blocked on, and finished
otherwise. An open turn resumes in the same reply — after a permission is
answered, or, for a background wait, when the CLI picks the turn back up itself
once the task finishes ([agent-integration.md](code/agent-integration.md#background-waits))
— so the reply stays `streaming`: its turn-end slot stays empty on a reload
exactly as it does live ([turn-progress-ui.md §2.2](turn-progress-ui.md#22-when-it-shows)),
and the text written after the wait lands in that same bubble rather than
opening a second one under a reply already marked finished. An open turn that
is not the newest lost its process without a record, and is drawn finished. A
transcript read out of another worktree is never continued, so its open turn is
drawn finished too.

## 3. Button rules

**Which buttons exist is decided by `status`, never by `activity`.** A button
that appears and disappears as turns settle is a button the user cannot aim at.
What a *confirmation* says may read the activity — by then the user has already
aimed, and what they are about to lose depends on what is happening.

### Work side

| `status` | Start | Restart | Stop | Reopen | Open Chat | Delete |
|---|---|---|---|---|---|---|
| `open` | ✓ | — | — | — | if `session_id` | ✓ |
| `active` | — | — | ✓ | — | if `session_id` | ✓ |
| `stopped` | — | ✓ | — | — | if `session_id` | ✓ |
| `closed` | — | — | — | ✓ | if `session_id` | — |

Same table for the list and the detail page, out of one implementation
(`primaryAction(status)`); only the shape differs with the room available. The
detail page renders labels in `BottomActionBar`; **every work row renders the
button icon-only, whatever the row is and whichever group it is in**
([project-ui.md §3](project-ui.md#3-the-row)) — a control that wears a word in
one group and a glyph in another is a control the user has to look for, and the
row's second line holds facts rather than actions. Both shapes are held to the
hit-area floors, by different halves of the rule (§10).
`Start` and `Restart` are the same control
with two labels, as today — the label is the honest difference, since one starts
a fresh session and the other resumes a kept one.

**Stop is shown for every `active` work, including `idle` and every blocked
leaf.** Today it is hidden unless the status is one of three live values, which
is exactly how a work stuck in a stale status became unstoppable. `active` means
the engine is driving it; Stop means "stop driving it". Nothing else needs to be
known.

Stop's confirmation depends on what would be lost, and only these two cases ask
at all:

| When | Confirmation |
|---|---|
| activity is `background` | "Stop and end the current turn? Its background tasks will be lost." |
| a story with active subtasks | "Stop this story? Its {n} active subtask(s) keep running." |
| otherwise | none — Stop is immediate and Restart is one tap away |

Delete keeps its existing confirmation and gains one clause while the work is
`active`: "Its session and its running agent will be deleted too." Deleting
`active` work is the one destructive action here that also kills a process, and
the dialog has to say the whole of what it does.

### Session side

Stop / interrupt follows §2.3 and nothing else. There is no session-side Start:
a session runs when it is sent something.

## 4. Attention dots

One dot, one hue, one meaning: **`needsAttention` is true somewhere below this
thing.** `needsAttention` is exactly
`activity == needs_permission || unanswered_questions > 0` (§1.4) — the two
dimensions folded back into the one question a dot can ask.

| Surface | Condition |
|---|---|
| The sidebar's Project tab | either entry's bit below |
| The Project tab's `Stories` entry | any work in the list satisfies `needsAttention` |
| The Project tab's `Schedules` entry | some schedule's latest run (`last_run`) satisfies `needsAttention` — jobs are kept out of the work list, so this is the only way a run's question reaches a dot ([schedule-ui.md §1](schedule-ui.md#1-the-project-tab)) |
| The header button that brings the sidebar back | the same bit, while the sidebar is off screen ([responsive-ui.md](responsive-ui.md#at-expanded-the-column-collapses)) |
| Session row | the row's own two facts (it *is* the leaf) — §2.1 |

**That tab carries the dot twice, and the two are one dot.** They are both kept
because they answer different halves of one journey: on a phone the tab bar is
itself inside the drawer, so without a badge on the tab a waiting work is found
only by opening the drawer *and* picking this tab. The badge says which tab; the
dot in the panel says where to look once it is open. With the sidebar closed
or collapsed the tab bar is off screen too, so the header button that brings it
back carries the bit a step further out — in this hue, outranking the accent of
the other tabs it also stands for. None of them derives the bit for itself:
the `Stories` entry reads `useWorkNeedsAttention` (`workStore.ts`), the
`Schedules` entry `useScheduleNeedsAttention`, and the tab's dot and the header
button their OR, `useProjectNeedsAttention` (both in `scheduleStore.ts`, by way
of `useSidebarAttention`) — which is where the rule lives so that no call site
can restate it, following `isWorktreeBound`
([work-system.md § Displaying a Work's Worktree](code/work-system.md#displaying-a-works-worktree)).
A second copy of *is anyone waiting on me* is a copy that can disagree, and what
the user would see is a badge for a dot that is not there.

**The tab's dot wears warning, not the accent the other tabs' dots use.** Accent
on that tab bar already means *something arrived here*
([sidebar-ui.md § Visual weight](sidebar-ui.md#visual-weight)); this dot means a
person is being waited on, and it stands for a dot a few pixels away that is
already warning. One hue per meaning is the rule this section opens with, and
two hues for one meaning, side by side, is the thing it forbids.

**The tab also carries a count of active stories, beside the dot and never over
it.** It is the number of stories whose `status` is `active` — the stories
Pockode is driving — taken over the whole `Current` segment the dot reads
(below; `useActiveStoryCount`), and drawn as the Git tab's accent `BadgeCount`
pill at the icon's top-right. Stories only, because a user follows what is in
progress story by story: a story running three tasks is one thing under way,
and the list agrees — it draws one row for it and no task rows
([project-ui.md §2.2](project-ui.md#22-which-work-gets-a-row)). Counting
tasks too would put a number on the tab that the list never shows, and make it
jump whenever a story fans out, though the user started nothing new. Jobs are
left out by the same rule, and the work list does not carry them anyway. Status
rather than activity, because a turn's phase moves every few seconds and the
list's grouping refuses it for the same reason (§6.1); a story on
`waiting_children` is still `active`, so a story waiting on its tasks still
counts. Because the pill takes the top-right, this
tab's dot sits at the **top-left**, whether or not the count is up — neither
badge moves when the other comes or goes, and neither covers the other. The
pill is `aria-hidden`; the tab's name says both, as `Project, needs you, 3
active stories` (the dot's words are the list's own group heading, *Needs you*,
and it is the one tab dot that is spoken, because it is owed an answer). The
word is "active", not "running": `Running` already names an activity. Like
Git's count, it stays off the header button that brings the sidebar back
([responsive-ui.md](responsive-ui.md#at-expanded-the-column-collapses)).

**The two dimensions are separate everywhere a user can act and joined only
in a dot.** A dot cannot be acted on — it says "look over there" — so it needs
one bit, and splitting it into two dots would mean teaching two hues for one
journey. Everywhere the user can actually do something, the activity and the
question count are drawn side by side, because what to do differs: allow or deny
a command, or answer a question.

A work row carries **no** dot, and the story row's child rollup is gone with it
([project-ui.md §3](project-ui.md#3-the-row)). The list has no task rows
either ([§2.2 there](project-ui.md#22-which-work-gets-a-row)), and putting a
child's state back on its story's row was turned down there along with them. The
Project tab's dot is untouched, because it is read when the list is *not* on
screen — which is the whole reason it exists, and the reason the tab's dot
carries it one step further out.

**"The list" the dot reads is the `Current` segment, which is more than its
rows**: it carries the tasks of every story row, because the row counts them.
So a task that needs the user still lights the dot even though the list draws
no row for it, and a lit dot over a calm-looking list means the waiting task is
behind some story's `{n} active`. The edges are the tasks `Current` does not
carry — those of a story that is not a row in it. A task waiting on the user
under a **closed** story (rare: `step_done` refuses to close a story with active
subtasks), or under a stopped or open story held back by its group's cap
([list-paging-ui.md §4.1](list-paging-ui.md#41-current-is-loaded-whole-and-that-is-the-design)),
does not light it; the second lights again once "Show earlier work" fetches the
story.

Deliberately outside the dot:

- **`background`, `waiting_children` and `watching`.** There is nothing to do. A dot that
  means "something is happening" is a dot the user learns to ignore, and that
  habit is what made the old needs-input dot worthless.
- **`stopped`.** A stopped work needs a human, but it needs one *whenever the
  human gets to it*; a dot that only clears when someone restarts every stale
  work is permanent, and a permanent dot is not a signal. Stopped work is found
  through the list's *Stopped* group, which sits at the top of the list and is
  the same argument in the other direction: it is given its own heading and its
  own count rather than being folded into *Needs you*, whose count has to stay a
  number of things waiting on the user right now
  ([project-ui.md §2.3](project-ui.md#23-four-groups-and-why-four)).
- **`failed`**, for the reason `stopped` is: it waits until the user has time,
  and since it lasts until the next turn, a dot for it would be one that never
  goes out. Warning keeps meaning *the user is the blocker right now*; the
  failed chat is found by its red glyph in the session list.

## 5. Expiry

**This section is now about permission requests alone.** A question no longer
expires: it belongs to the session rather than to the process that asked it, it
survives a restart, a stop and a fork, and the only things that resolve it are an
answer, a decline and the agent's own withdrawal
([answering-ui.md §6](answering-ui.md#6-the-record-card-in-the-stream)). The
`expired` question status, the "answer it as a message" path and the three
banners that went with it are deleted; §5.1 below records what they were and why
they are not needed, because the reasoning is what a reader will come looking
for.

A blocker belongs to the process that raised it and ends with it. The user has to
be able to tell which of those endings happened and what they can still do, so
the reason rides on the record next to its status — one field for both the
`expired` and the `cancelled` status, because "why did this stop waiting for me"
is one question.

`reason: "process_ended" | "timeout" | "work_closed" | "step_done"`. Each value
has exactly one producer, and **no value reaches both kinds of card**:

| Reason | Reaches | Producer |
|---|---|---|
| `process_ended` | a permission card | the process going away |
| `timeout` | a permission card | the answer lease running out — now permission-only, since `--answer-timeout` has no question to count |
| `work_closed` | either | the work engine retiring the session of a work it has closed |
| `step_done` | a question card | a step completing while one of its questions was still waiting |

All four arrive the same way, as a `request_cancelled` record naming the request
and carrying the reason, which is also what makes the outcome survive a reload —
the projection would otherwise leave a card waiting on every page it is on.

The client's own copy of this set is `ExpiryReason`, and it deliberately does not
give a permission card a sentence for `step_done`: the missing entry *is* the
statement that the value cannot arrive there, and a sentence written for a case
that never happens is a sentence nobody can check.

The `process_ended` record retires whatever is still open on top of that, and
the overlap is deliberate: a session repaired at startup has one of those and no
per-prompt record, because the run that died wrote nothing. Either way the card
ends up expired; the per-prompt record is what adds the reason, and a card that
already expired takes a reason that arrives afterwards.

**The reason can be absent, and that is an answer rather than a missing one.** A
turn that simply ended, a user who sent a message instead of answering, a session
restored from an index written before any of this existed — the server cannot name
what happened, so it says nothing and the card states what is true of all of them.
Every table below therefore has a fallback row. A question card's absent reason is
narrower and says something definite: the agent called `question_cancel` itself.

### 5.1 What an expired question used to be

A question could expire because the process that held it died, because the
answer lease ran out, or because the work closed. It stayed answerable: the card
kept a live form, its button relabelled to "Send as message", and the message it
produced carried the question text with it, because a CLI resuming after its
process died drops the dangling tool call and a bare "React" would arrive as an
answer to nothing.

All of it is gone, and the reason is worth keeping: **that design existed because
a question was owned by a process.** It is owned by the session now. A process
dying, a lease running out and a work being stopped no longer end anything — the
question is still in the session's unanswered list when the next process starts,
and the answer panel still offers it. What replaced "send it as a message" is
that the real answer path never became unavailable.

Two of the three endings survive under other names and are not expiry:
`question_cancel` is the agent withdrawing its own question, and closing a work
or advancing a step cancels the questions of the session it lets go. Both draw
as `Cancelled` on the record card, with a sentence saying who decided
([answering-ui.md §6](answering-ui.md#6-the-record-card-in-the-stream)).

The third ending — the timeout — has nothing left to time out. The answer lease
counts permission requests only, and `--answer-timeout` with it.

### 5.2 An expired permission can only be a denial

The card is **read-only with no buttons at all** — its existing `pending` branch
already gates the button row on `isPending`, so the only change is the banner.
Glyph stays `X` muted.

**There is no `Expired` chip here**, unlike the question card, and that is a
known gap rather than a shipped decision: a permission request is drawn as a tool
row, whose one chip slot is already the tool's own summary, so the card has
nowhere to put a state chip without giving every tool row a second slot. Expired
and denied are told apart today by the glyph's colour — muted against error — as
they were before this redesign. What this section owes the card — the banner
that states the outcome — is there.

| `reason` | Banner |
|---|---|
| `process_ended` | "The agent's process ended before this was answered, so it counted as a denial and the tool did not run." |
| `timeout` | "This request was not answered in time, so it counted as a denial and the tool did not run." |
| `work_closed` | "This request was cancelled because the work was closed. The tool did not run." |
| absent | "The agent stopped waiting for this request, so it counted as a denial and the tool did not run." |

Every row ends in the same outcome, and that is the point: a permission that was
not granted is a denial whichever way the waiting ended. Only the first clause
differs.

The rule this used to state — *the two expired cards are told apart by their
affordances, not their chrome* — now has only one card to apply to, and it holds
in its stronger form: an expired permission offers nothing to press and states an
outcome instead, because there is genuinely nothing left to do. Reaching for a
chip to say so would put the distinction in a colour the card cannot afford to
shout in; the banner says it in words.

## 6. Work surfaces

### 6.1 List grouping

Which groups the list has, which work gets a row and what a row holds is
[project-ui.md §2](project-ui.md#2-the-stories-screen), which owns the project
page's information architecture. Only the part that is about *this* vocabulary
is here.

**The predicate is asked of a story about the story itself.** Only stories are
rows, and a story's group is read off its own `status` and its own
`needsAttention` — never off its tasks'. A story whose task is waiting on a
permission is grouped by what the story itself is doing — usually
`waiting_children`, so *In progress* — and the task is reached on the story's
detail page ([project-ui.md §2.2](project-ui.md#22-which-work-gets-a-row)
has the reasoning, and why there is no roll-up).

**Grouping reads `status` plus the single `needsAttention` predicate (§1.4) —
never the full `Activity`.** A list that regrouped on every phase change would reorder itself
while being read. A work moving in or out of *Needs you* is the one movement
worth the disruption, since it is the one the user is waiting for — and a
question arriving or being answered is exactly that movement, which is why the
count is inside the predicate rather than beside it. That one predicate is also
enough to draw the whole list: the four groups are "has this
been handed back to a person, and if not, is an engine driving it, blocked on
the user", and the archive is `status == closed` and lives in its own segment
rather than a group. The status is asked before the activity, so a `stopped`
work is in *Stopped* whatever leaf it stopped on — that leaf describes a turn
already over. *Stopped* and then *Needs you* come before the rest, where the old
status order put `in_progress` first: a list of work is a list of things to do,
and the things needing a person come before the things running by themselves.

**A group heading's glyph is fixed per group, not taken from the rows inside
it.** *Needs you* now holds rows for two unrelated reasons — a permission
request, and questions waiting on any leaf including `running` — so a heading
that borrowed a row's glyph would mislabel every other row under it. It is drawn `decorative` for the same
reason — the written label is the honest name of the group. The rows keep their
own precise leaf, which is where the distinction belongs.

Within a row the vocabulary is the row's own: `ActivityIcon` for the glyph,
`ACTIVITY_VIEW[...].label` in the title's `aria-label` and in the row's state meta
slot — written on every row, and in plain text rather than the leaf's tone, for
the contrast reasons in [project-ui.md §3](project-ui.md#3-the-row) — and the left
edge keyed off `needsAttention`: warning when it holds, error for `stopped`, the
card's own border colour otherwise.

**The count is a meta slot of its own, immediately after the activity label**,
reading `1 to answer` / `{n} to answer` in the same `text-th-text-secondary` tier
the label uses, because both are state rather than attribute. Together the two
read `Running · 1 to answer`, which is the whole point of the second dimension in
six characters. Short on purpose: line 2 clips from the right, and this slot sits
near the front of a line that has six other things to fit. The row's **glyph is
not changed** by it — the glyph is the activity's, and swapping it for
`CircleHelp` would be collapsing the two dimensions back into one at the one
place the redesign is trying to separate them.

### 6.2 Detail page

- Heading row: `ActivityBadge` beside `WorktreeBadge`, unchanged in layout.
- **Under the badge, one muted line for the work's own `wait`**, which now has
  exactly one value: "Waiting for its subtasks to finish." Absent otherwise; no
  empty row. The `user` branch and the `wait_reason` it printed are deleted with
  `work_needs_input`.

  The line reads the **wait**, not the activity, and that is the reason
  `background` gets no line of its own: a background wait is a blocker on the
  session's turn rather than something the work declared, the badge above already
  says `Background task`, and the place it can actually be looked at is the chat.
  Repeating it here would mean the detail page deriving a sentence from a state
  it does not own — and then owning a second copy of §1.2's precedence to decide
  when to print it.

  The subtask count is not in this line either. It is on the children section
  header below, next to the children being counted, where it can be checked
  rather than taken on faith.
- **In the space that line used to need, the unanswered questions.** This is the
  one thing the detail page gains from the second dimension, and it takes over
  the job `wait_reason` did badly: it is where a user finds out *what* an agent
  is asking without opening the chat. A bordered block under the badges,
  **whenever `pending_questions` is non-empty**, and gated on nothing else. In
  practice that is `active` and `stopped`: closing a work cancels its questions
  (§8), and a work that has never started has asked nothing. Writing the rule as
  "whenever the list is non-empty" rather than "while active" is what makes the
  `stopped` case work without a second clause — a stopped work still owes those
  answers, and Stop deliberately does not cancel them.

  ```
  ┌──────────────────────────────────────────────┐
  │ (?) 2 questions waiting for your answer      │
  │                                              │
  │  [Database]  Which database should I use?    │
  │              Postgres · SQLite               │
  │  [Region]    Which region?                   │
  │                                              │
  │                                   [ Answer ] │
  └──────────────────────────────────────────────┘
  ```

  **Read-only, and deliberately.** Question text at `text-sm`, the option labels
  under it joined by `·` and muted, a recommended one followed by the same
  `Recommended` tag the panel draws
  ([answering-ui.md](answering-ui.md#what-it-draws)), one entry per
  `request_id`. No radios, no
  free-text box, no per-question buttons. Answering is a conversation — it
  produces a message in a session, the agent replies in that session, and half
  the reason to answer at all is to see what happens next. A form here would be a
  second answer path to keep in step with the panel, on a page with no transcript
  to show the result in.

  One **Answer** button for the block, and only when the work has a
  `session_id`. It navigates to the chat and names the first question, which is
  what the answer panel anchors and reads itself out on — the panel puts itself
  up on arrival either way, so what this button carries is *which* question, the
  one thing showing itself cannot work out
  ([answering-ui.md §4](answering-ui.md#4-when-the-panel-is-up)). The plain
  `Open Chat` control beside it is unchanged: it names no question, so the panel
  comes up on the oldest one and takes no focus.
- **Under the wait line, who watches the story**, whenever the detail names a
  `watcher`:

  ```
  👁 Watched by  Refactor the sidebar
  ```

  Gated on the field and nothing else. Closing releases the watch, so the line
  goes by itself; a stopped story keeps it, because the watch outlives a stop;
  a task never has one. The session's name is a link to it
  (`onNavigateToSession`). It is looked up in `sessionStore` by id rather than
  copied onto the detail, where a rename would leave it stale; the list holds
  only the worktree in view, so a watcher there that the list does not hold is
  `UNLISTED_SESSION_NAME`, and one in another worktree is "a session in
  ‹worktree›". The link works either way.

  The line is read-only: there is no Unwatch beside it (§2.2).
- **While the work is `active`, a "Tell the agent" checkbox in the title and the
  description editors**, checked whenever an editor opens. It is the page's
  `work.update` `notify` ([work-system.md](code/work-system.md#work-tools)).

  ```
  ┌──────────────────────────────────────────────┐
  │ (description textarea)                       │
  └──────────────────────────────────────────────┘
  [✓] Tell the agent
  [ Save ] [ Cancel ]
  ```

  **Only while `active`, because only there is there a choice.** A stopped or
  closed work's changes ride on the restart or reopen message, which is sent
  anyway, so telling it costs nothing; an `open` work has no agent to tell, and
  its title and body are never pending
  ([input 9](code/work-system.md#input-9-a-notified-change)). Every other state
  draws nothing and sends `notify: true`. An active work is different only when
  idle: a running turn takes the notice in its stride, steered in at its next
  step, but an idle one —
  typically a story waiting on its tasks or its question — is woken for a whole
  turn, re-reads its context and may re-plan, for what may be a typo fixed in its
  title. The gate reads the work's status live: if it leaves `active` mid-edit
  the box goes and the save sends `true`, since the reason to uncheck went with
  it.

  **Checked by default, and never remembered.** The two mistakes are not equal:
  a needless notice costs one turn, a missed one leaves the agent working to a
  brief that changed without its knowing — a silent failure. A remembered
  opt-out would swallow the next edit that *is* an instruction, so every edit
  starts checked.

  Only while unchecked, a muted line under it, which the checkbox names as its
  `aria-describedby`: "The agent won't be told. It sees this change only if it
  reads the work again." The label is the whole 44px tap target
  (`CommitSheet`'s "Amend last commit" pattern) and is disabled while saving. In
  the description editor it has its own line between the textarea and Save /
  Cancel — beside them it wraps at 320px and sits a mis-tap from Cancel; in the
  title editor it goes through `InlineEditableHeading`'s `footer`, under the
  input row. Saving never happens on blur, so tapping it saves nothing early. The
  role selector sends no `notify`: a role is never pending.

  If the page ever gains a comment composer, it takes the same control and the
  same rule.
- Children section header gains an active count — "{n} active" — whenever any
  child is `active`. This is what makes both §7 rejections legible without a
  second explanation: it is the same count each of them turns on, and "0 active"
  is the whole reason a `story_wait` was refused.

### 6.3 StepList

The current step is highlighted for every status except `open` and `closed`:

```
isCurrent   = status != "open" && status != "closed" && index == currentStep
isCompleted = status == "closed" || index < currentStep
```

Same behaviour as today's four-value `isActiveState` check, one less thing to
keep in sync with the status enum. `StepList` takes `status`, not `activity`: a
step's position does not change because a turn started.

**A step's text is Markdown**, rendered through the same `MarkdownContent` the
agent role page uses for the very same string — a step written with blank lines
and a list reads as paragraphs and a list here too, not as one line of source.
There is no second step card to keep in step with this one: `StepList` has a
single call site, the detail page's Steps section, and the chat transcript
borrows the step *wording* alone, never this markup
([work-system.md](code/work-system.md#one-vocabulary-for-work-status)).

The glyph beside a step is aligned to the prose line box (`mt-1`, against
`prose-sm`'s 24px line) rather than to the 20px box a plain `text-sm` span used
to give it — a step is a block of prose now, and the icon has to meet its first
line.

The state colour survives the move to prose because of `.prose-inherit-color`
(`web/src/index.css`), which the list adds to the prose root. Typography paints a
body colour on `.prose` itself, which would swallow the whole signal this section
is built on — muted once a step is done, primary while the work sits on it — so
that class hands the text colour and its markers back to `currentColor`, leaving
the colour on the row where it belongs. Links and code keep their own: those
colours say what an element *is*, not what state it is in. The rule is
deliberately unlayered plain CSS rather than an `@utility`, and the reason is
spelled out in the comment above it: everything in this contest is a single
class, so what settles it is that unlayered CSS outranks every layer — an
`@utility` would sit back inside Tailwind's `utilities` layer and leave the
outcome to Tailwind's ordering there.

## 7. The two refusals about subtasks

**The step_done that would *close* the work is the one that is refused**, not
every step_done. A story's steps are its own workflow, and walking through them
while subtasks run is what a story with subtasks does; what is not ordinary is
finishing, because the children would be left with a parent nobody is going to
report to, and closing the story retires the session they report through. Two
things say so before an agent hits it: the MCP tool description, and the
lifecycle section carried by every message the engine sends — which states this
refusal and its complement (§7.1) in the same sentence that tells a story to
wait for its tasks.

The rejection is an agent-facing error, and the user sees it in two places that
already exist. Nothing new is drawn.

The MCP error text — this is the copy, and it is the whole feedback mechanism for
the agent:

> This story still has 2 active subtask(s): "Session layer TurnState and
> reducer", "Process lease table and reaper". Call `story_wait` to pause until
> they close. The step was not completed.

Three properties it needs: it **names** the blockers (an agent told only "there
are subtasks" will guess), it names the **one** way out an agent has —
`story_wait`; stopping a subtask is a person's call and no agent tool makes it —
and it states plainly that nothing happened. That text appears in the transcript
as an ordinary tool error, which is the user's first view of it.

The user's second view is the story detail page: the children section says
"{n} active" (§6.2) and the story's own activity says `idle` or
`waiting_children`. Together those answer "why is this story not finishing".

No toast, no dialog, no comment on the work. The UI never calls `step_done` — it
has no such button — so there is no user action to report a failure for, and a
comment for every rejected attempt would bury the story's real comments under
machine noise.

### 7.1 `story_wait` with no subtask running

**The two gates are exactly complementary**: a `story_wait` is accepted precisely
when the closing `step_done` is refused. That is what makes each error's way out
real — "call `story_wait` to pause until they close" would be a lie if the wait
could be refused for the same story.

A `child` wait is ended by one event and no other: a subtask closing. So a story
waiting with nothing running waits forever — the engine does not nudge a waiting
work by design, its process goes at the idle lease, and `waiting_children` is
deliberately outside the attention dot (§4). It is the one state in this model
that can be stuck with **nobody told**, which is why it is refused at the source
rather than drawn somewhere.

Same three properties, same reason, and a fourth the other refusal does not
need: the situations have different ways out, so they are separate messages
rather than one.

Each is one sentence of what is in the way, then the ways out, then the
statement of no effect — the shape the `step_done` refusal already has, ending
on "The wait was not set" as that one ends on "The step was not completed". The
rule itself leads, so that the third situation, which ends in a list, is closed
by the dash rather than by another comma clause.

| Situation | Copy |
|---|---|
| no subtasks at all | "only a subtask closing ends a wait on subtasks, and **this work has no subtasks** — so nothing would ever end this one. **Create them with `task_create` and start them with `task_start`**, or call `question_post` if you need something from the user, or `step_done`…. The wait was not set" |
| all subtasks closed | "…and **all 3 subtask(s) of this work are already closed** — so… **Create more with `task_create` and start them…**" |
| subtasks exist, none running | "…and **none of this work's subtasks is running, though 2 of them can be started: \"Reducer\" (stopped), \"Lease table\" (open)** — so… **Start them with `task_start`**…" |
| the id names a task | "**… is a task, and only a story has tasks to wait for** — so nothing would ever end this wait. Call `question_post` if you need something from the user, or `step_done` if there is nothing left to do. The wait was not set" |

The fourth exists because `story_wait` takes an id and a task's is as easy to
pass as a story's: without it a task would be told to "create them with
`task_create`", a third level the store refuses, so it gets only the two ways
out that are real.

The third names the subtasks *with their statuses*, because "nothing is running"
and "you never started them" are the same sentence to an agent that has just
created three of them, and the fix is different for each. Two things keep that
list from reading as one that was cut short: the number introducing it counts
what it lists rather than every subtask — a story with four closed subtasks and
two stopped ones would otherwise offer a list of two under "none of 6" — and
what follows the list is a dash, not another "and", which is what would read as
one more item.

Nothing is drawn for this either, for the same reason: the UI has no `story_wait`
button, and the story detail page already answers "why is this not moving" —
the children section says how many are active (§6.2) and the story's own
activity says `idle`.

### 7.2 A wait that becomes unendable is not refused, it is cleared

The refusal only covers a wait that could never have ended. The mirror case is a
wait that was legitimate and then lost what it was waiting for: the last running
subtask is deleted, stopped, or rolled back before it closes.

There the engine clears the wait and tells the agent what became of the subtask
([work-system.md](code/work-system.md#a-wait-nothing-could-end)). It appears in
the transcript as one more work event — subtype `wait_stranded`, drawn exactly
like `child_done` and carrying the subtask's title on its secondary line
([work-system.md § Work Messages in Chat](code/work-system.md#work-messages-in-chat))
— and the story's own activity goes back to `idle`, or to whatever its turn is
doing, which is the truth: it is being driven again.

It is deliberately **not** a stop. Stopping would take away the recovery that
costs nobody anything — the agent restarting the subtask itself — and would make
a user who stopped one subtask restart two things.

## 8. Edge cases

| Situation | Behaviour |
|---|---|
| `active` work whose session was deleted | engine moves it to `stopped`; the row says Stopped and offers Restart. No "ghost" activity, because activity is never read from a missing session |
| `active` work in a worktree that is not loaded | server-computed `activity` still arrives, so the row is fully drawn — the reason §1.3 puts the derivation on the server |
| Turn ends while the row is on screen | `running` → `idle` after the settle delay, one static glyph to another; no flash, because the glyph does not change |
| A question open while a background task runs | Two dimensions, not a contest. The leaf is `background`; the strip shows the question row above the background row, because the question is the one with something to press. Neither hides the other |
| A question open while the agent is running | The row says `Running` *and* `2 to answer`; the strip shows the question row; the composer is live. This is the case the two deleted leaves could not express |
| Fork of a session mid-turn | the fork starts at `phase: idle`, so it has a live composer and no Stop button on its first frame |
| Message sent into a running turn | until the agent reads it the transcript ends on the message with no bubble under it and the strip says so (§2.2); the reply above keeps growing where it is, since arriving underneath a reply never closes it (§2.3). At the read point that reply is closed and a fresh bubble opens under the message, so what answers it is below it. Either way the tail line asks whether a bubble is the open turn rather than whether it is the last row |
| Message sent a moment before a request appears | the accepted message takes the card off screen and the turn is left waiting for an answer nobody can give. Stop recovers it — the half of the strip's advice that survives the card going away, and measured to land from under a request. The window is between the server's check and the prompt reaching the turn state, is milliseconds wide, and is accepted on purpose rather than closed with a lock spanning the CLI's stdin (`session.ReduceTurn`, `SignalPrompt`) |
| Send refused because a request is on screen | the reason is reported as a bubble directly under the message it refused, not at the end of a transcript that may have moved on since. A refusal shown nowhere would leave the message looking delivered, which is the failure shape §2.3 forbids |
| Work stopped by the nudge limit | `stopped`, plus the engine's comment saying so. Chat shows nothing extra — the transcript already ends where the agent stopped answering |
| Work stopped after its last turn failed (credentials, a process that died, or the nudges ran out) | the work row says `Stopped`; its session row, now passed no work, says `failed` until a turn starts there again (§1.2) |
| Plain chat whose turn failed | `failed` on its row until the next turn starts; nothing new inside the chat, which already draws the error and `CliRefusalNotice`, and whose composer stays live. A chat given up on keeps the glyph — true, and the list's `updated_at` order sinks it |
| Helper session (a commit draft, say) whose run failed | `failed` for good: nothing starts another turn there, and "this run went wrong" is what a read-only record of the run should say |
| Fork of a session whose last turn failed | no glyph: the fork starts on a fresh `TurnState`, which carries no outcome |
| Server restart after a turn failed | the stored `last_outcome` is read back and the glyph stays. A crash inside the flush delay can read it back as `aborted` and lose the glyph — harmless, and the existing trade-off |
| Work closed, or its step advanced, while a question is unanswered | The engine cancels it; the card reads `Cancelled` and says the agent's work moved on. The panel's block behaves as a withdrawal ([answering-ui.md §7](answering-ui.md#7-edge-cases)) |
| Work stopped by the user while a question is unanswered | Nothing happens to the question. Stop hands the work to a person, and the question is one of the things that person may want to answer. Its detail page still shows it (§6.2), and answering it reactivates the work the way any message does — there is no restart prompt in the way, which is the existing rule rather than a new one |
| Server restart with a blocked turn | blockers expire on process death and are written to history, so on reconnect the permission cards read Expired and the composer is live. Unanswered questions are untouched: they are turn state on disk, not a blocker, and they are still listed when the next process starts |
| `activity` the client does not know | normalised to `idle` at the wire boundary; an unknown state must not blank a row |
| Story with children in several activities | the story shows its *own* activity. What children contribute to a story row is counts, not a state: "{n} active" and "{closed}/{total} tasks" in its meta line |
| A decision pressed on a permission card that expired a moment ago | the RPC fails with the server's own reason ("this request is no longer waiting for an answer"); the card flips to Expired with §5's banner and the error is shown inline where the buttons were. There is no second route: an expired permission is a denial. The refusal is the session's turn speaking — a request it no longer lists as a blocker cannot be answered, which also covers a decision that arrives after another client's |
| Session deleted while its work is `active` | the work moves to `stopped`. The delete confirmation says so: "Delete "{title}"? The work "{work}" will stop." — a session delete that silently stops work is the kind of silent failure this project forbids |
| Work closed while its turn is still finishing (grace: 2 minutes) | the work row reads `Closed` immediately while its session row may still read `Running` for the length of the grace period. That is two layers telling the truth about themselves, not a contradiction: the engine has let go, the process has not finished speaking. Nothing waits for the other before it updates |
| Work reopened during the close grace | the reopen's restart message cancels the retirement outright — the premise of it was that nobody was coming back. The session keeps its process and its transcript, and the work is `active` again with no trace of the two minutes it spent closed |
| Blocker raised *during* the close grace period | it never appears as `Closed` work needing input: it is cancelled with reason `work_closed` (§5), and the session's phase returns to idle. A question posted then is cancelled by the same rule — a closed work must not leave a card waiting on an answer nobody will act on |
| 280px sidebar | every indicator is `shrink-0` and icon-only; the title is the one `flex-1 min-w-0` element ([sidebar-ui.md](sidebar-ui.md#the-narrow-width-rule)) |
| Reduced motion | the session row's spinner degrades the way it always has; the tail line ([turn-progress-ui.md §2.3](turn-progress-ui.md#23-what-it-says)), a running tool row and a running group summary ([tool-call-ui.md § Status](tool-call-ui.md#status)) swap their `Spinner` for a still accent `CircleDot`, since the shared `Spinner` does not stop itself |

## 9. Deliberately not done

- **No per-task background kill.** §2.2 — the model has no such operation, and
  inventing a UI for it would promise something the process layer cannot do.
- **No countdown on any lease.** §2.2.
- **No status of any kind back in the transcript.** Chat gave that up already
  ([work-system.md](code/work-system.md#work-messages-in-chat)); the attention
  strip is not a re-entry — it describes the *session's* own blocker and its own
  unanswered questions, holds no work state, and disappears with them.
- **No third dimension.** The activity and the question count are the two, and
  they are two because a user can be owed something while the machine is busy.
  Anything else a surface might want to say — unread, worktree, role — is an
  attribute and stays in the meta line's attribute tier. A failed last turn is
  not a third one either: it is a leaf, `failed` (§1.1), because it is what the
  session is doing between turns — resting on an error rather than on a
  finished reply — and it is exclusive with every other leaf.
- **No new tokens, components or dependencies.** Two lucide glyphs (`Lock`,
  `Hourglass`) and nothing else (`failed`'s `CircleAlert` was already
  imported); if either is absent from the pinned lucide version, `Lock` →
  `CirclePause` with its label carrying the distinction and `Hourglass` →
  `Clock` in `secondary` (the tone, not the glyph, is what keeps
  `background` from reading as `waiting_children`).

## 10. What the automated gates will ask

Three of `web/tests/`'s scans read this work without being told to, and two new
controls are what they will land on:

- **Hit areas.** The attention strip's trailing actions ("Jump to request",
  "Answer", "Details", and the permission row's summary, Deny and Allow), the
  answer panel's option rows and its per-question "Won't answer" checkbox, and
  the list row's Restart button are interactive and must clear the floor in
  [responsive-ui.md](responsive-ui.md#hit-areas-and-spacing). The row's button is
  icon-only on every row (§3), so it owes a box on both axes and never appears in
  the register's deferred list at all. The strip's actions carry text, so they owe
  only the height — `touch-target` over a `text-xs` line, which is the shape the
  strip already uses and the one thing worth keeping from the pill it replaced.
  The permission row's controls are `h-7` boxes under the same overlay, in a row
  exactly 44px tall, so no overlay leaves the row. The panel's option rows are
  the exception and take a real `pointer-coarse:min-h-11` box rather than an
  overlay: a panel has room to grow the box, and a real box is always simpler.
  The watching row's story list is the same exception for the same reason —
  stacked overlays would overlap each other — at `min-h-9`, the fine-pointer
  floor, growing to `min-h-11` under a coarse one. The detail page's "Watched
  by" link is text on its line and takes `touch-target`; it truncates inside
  its own `<span>`, because `truncate` on the button would clip the overlay
  with the text.
- **Indicators are not controls.** `ActivityIcon` and `ActivityDot` render no
  button and take no handler anywhere in this design; a 12px glyph that could be
  tapped is a 12px glyph somebody will try to tap.
- **Contrast.** The tone table in §1.4 reuses `ActivityBadge`'s existing
  palette unchanged, so nothing there is new to `contrast.test.ts`. The one
  genuinely new pairing is `Hourglass` in `text-th-text-secondary`, a glyph
  rather than text — so it owes the non-text floor, not AA, and that tone
  already cleared AA where the deleted `StatusBadge` lettered `open` and
  `closed` in it. `failed` puts `text-th-error` on the sidebar's backgrounds,
  which `contrast.test.ts` holds to the non-text 3:1 on `th-bg-secondary` and
  `th-bg-tertiary` (the selected and hovered row) in every theme.

## 11. What each surface reads

| File | Change |
|---|---|
| `web/src/lib/activity.ts` | new — `deriveActivity`, `ACTIVITY_VIEW`, `needsAttention`, `watchingLabel`; `failed` from `turn.last_outcome` |
| `server/work/activity.go` | the same rule for work rows, `ActivityFailed` included; reads `session.TurnOutcome.Failed()` (`server/session/turn.go`) |
| `server/work/testdata/activity_cases.json`, `server/work/activity_test.go`, `web/tests/activityRule.test.ts` | the shared cases (§1.3), with `turn.last_outcome` among their inputs |
| `web/src/components/ui/Activity{Icon,Badge,Dot}.tsx` | new — replace `StatusIcon` / `StatusBadge` |
| `web/src/components/ui/StatusIcon.tsx`, `StatusBadge.tsx` | deleted |
| `web/src/components/ui/ActivityIcon.tsx` | an `ariaLabel` override, for the row that knows how many stories it watches (§2.1) |
| `web/src/components/common/SidebarListItem.tsx` | `activity` + `unread` replace three booleans; `watchingCount` for `watching`'s label. It is a `web` component, not a `@pockode/shared` one — `web-cluster` has no sessions and no work, so nothing here is shared code |
| `web/src/components/Session/SessionItem.tsx` | looks the row's own `work_id` up in `workStore` and passes `sessionActivity` with the row's `watching` (§1.2) |
| `web/src/components/Chat/ChatPanel.tsx` | `turn.phase` replaces `isStreaming`; mounts the attention strip and the answer panel; decides the watching row by `sessionActivity` |
| `web/src/components/Chat/AttentionStrip.tsx` | renamed from `BlockerStrip.tsx` — §2.2, the watching row included |
| `web/src/components/Chat/AnswerPanel.tsx` | new — [answering-ui.md §3](answering-ui.md#3-the-answer-panel) |
| `web/src/components/Chat/QuestionRecordItem.tsx` | replaces `AskUserQuestionItem.tsx` — a record card: four states, no form ([answering-ui.md §6](answering-ui.md#6-the-record-card-in-the-stream)) |
| `web/src/components/Chat/MessageItem.tsx` | permission card's expired banners |
| `web/src/hooks/useChatMessages.ts` | `isProcessRunning` bookkeeping replaced by §2.4 |
| `web/src/components/Project/WorkListOverlay.tsx` | the groups of §6.1, headed by a fixed `ActivityIcon` per group |
| `web/src/components/Project/WorkRow.tsx` | the row itself — `ActivityIcon`, the activity label in its meta line, the icon-only lifecycle control ([project-ui.md §3](project-ui.md#3-the-row)) |
| `web/src/components/Project/WorkDetailOverlay.tsx` | `ActivityBadge`, the `child`-only wait line, the "Watched by" line, the unanswered-questions block, four-status button table |
| `web/src/components/Project/WorkPrimaryAction.tsx` | new — the four-status table and the Stop confirmation. The row renders it; the action bar writes its own labelled button from the same hook and tables, which is why this has no labelled form of its own. It absorbs `WorkListOverlay`'s exported `StartButton`, which was the second answer to "which button does this row get" |
| `web/src/components/Project/StepList.tsx` | §6.3 |
| `web/src/components/Project/ProjectTab.tsx` | one dot per entry, from `useWorkNeedsAttention` (`workStore.ts`) and `useScheduleNeedsAttention` (`scheduleStore.ts`) — the two halves of the bit `SessionSidebar` badges the tab itself with (§4) |
| `web/src/hooks/useActiveStoryCount.ts` | the tab's active-story count and its spoken words; `SessionSidebar` puts it beside the dot, which `TabbedSidebar`'s `badgeCorner` moves to the top-left (§4) |
| `web/src/utils/systemMessage.ts` | the `wait_stranded` work event (§7.2), laid out like `child_done` |
| `web/src/types/{message,work}.ts` | `turn`; `status` / `activity` / `wait`; `unanswered_questions`, `PendingQuestion`; `watching`, `WatchedStory`, `Work.watcher` |
