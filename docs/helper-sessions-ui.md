# Helper Sessions UI

How the web app lists and shows helper sessions — the read-only record of one
AI call Pockode made for a feature (today: drafting a commit message). What a
helper session is, and everything the server promises about it, is
[helper-sessions.md](helper-sessions.md); this document only decides how it
looks.

The design is the permission reviewer's, reused wherever the two kinds agree
([unattended-mode-ui.md §4–§5](unattended-mode-ui.md#4-the-session-list)), and
departing from it only where the contract does: a helper session has no main
session to point back to, no Stop, and no fork.

Related: [cross-worktree-session-ui.md](cross-worktree-session-ui.md) for the
filter panel and `ReadOnlyBar`, [usage-display-ui.md](usage-display-ui.md) for
the Usage section the record exists to feed, [sidebar-ui.md](sidebar-ui.md)
for the row rules every row here obeys.

## 1. Words and the glyph

| Where | Word |
|---|---|
| The kind, everywhere the user reads it | **helper session** (`Helper` where it labels a row or a header line) |
| The feature, from `helper_for` | `commit_draft` → `Commit message draft`; any value this client does not know → no feature named (§2, §3) |

- **"Helper", never "one-shot", "background" or "task".** The design doc says
  why ([Why "helper"](helper-sessions.md#what-it-is)); the UI follows it, so
  the filter reads `Show helper sessions`, not "Helper runs": it sits under
  `Show task sessions` and `Show reviewer sessions`, and a third checkbox
  worded differently would read as a different kind of thing.
- **`Sparkles` (lucide), muted, stands for "helper session"** on the row, the
  header line, the prompt row and the bottom bar. It is the glyph on the
  button that made the call (the commit sheet's `Draft`), so the record wears
  the mark of the action the user pressed. Never coloured: a helper session is
  a record, not a state that wants attention.
- The feature labels live in one table, `web/src/lib/helperSession.ts`
  (`helperFeature(helper_for)` → `{ label, doing } | null`, `doing` being the
  phrase §3.1 puts in a sentence: `drafting a commit message`). A new feature
  adds a row there; a missing row is the generic wording, never an error.

## 2. The session list

### 2.1 The filter

`Filter sessions` gets a third checkbox under the other two:

```
Show task sessions
Show reviewer sessions
Show helper sessions
──────────────────────────────
WORKTREES
  …
```

- **Off by default**, persisted like the other two (`sessionStore`,
  `loadFlag`), sent as `exclude_helper_sessions` to both
  `session.list.subscribe` and `session_view.list`. It travels in
  `SessionListExclusions` as `helperSessions`, so the live-notification
  narrowing (`isExcludedSession`, `!!session.helper_for`) reads it too.
- Hidden by default because a helper session records something the user
  already got back where they asked for it: one row per draft would bury the
  conversations the list is for under the records of a button.
- Like the other two it is a preference: no dot on the trigger, no rename, no
  context line. Toggling it does not close the panel.
- No route leads to a helper session but its row (the feature does not link to
  it), so there is no "opened while hidden" case to design. A URL typed by hand
  opens the session; the checkbox is not flipped and the row is simply absent,
  as for a reviewer.

### 2.2 The row

```
┌──────────────────────────────────────┐
│ Commit message draft                 │   title: the session's own
│ ✦ Helper · 14:22                     │   subtitle: glyph, kind, time
└──────────────────────────────────────┘
  under a cross-worktree filter:
│ ⟨FolderGit2⟩ feature-x · ✦ Helper · 14:22 │
```

- **The title says which feature.** The server titles every helper session
  with the feature's fixed text (`Commit message draft`), so the title already
  names it — including for a feature this client has no label for. The row
  does not repeat it.
- **The subtitle says what kind of row it is**: `⟨Sparkles⟩ Helper · <time>`,
  in the subtitle slot the reviewer's `⟨Bot⟩ for …` uses, after the origin
  label when there is one. It is what tells a helper apart from a chat the
  user happened to title the same, and it survives a rename. `Helper` and the
  time never truncate (it is short; the time is what the list is sorted by).
- Screen readers: `, helper session` after the title, `sr-only`, as the fork
  and HTML-first marks do.
- **Two drafts look alike, and that is right**: they are two calls, told apart
  by their time. Nothing else from the list (`model`, cost) is on
  `SessionListItem`, and the list does not fetch details to fill rows.
- Activity is the ordinary indicator: while the call runs the row shows the
  running turn like any session (the user may watch a draft run), and idle
  afterwards. It is never unread — the server never marks it — and never
  blocks, so it never counts under *Needs you*.
- Delete is the ordinary row action with the ordinary confirmation, and
  renaming is where it is for any session (the header's title); the server
  allows both. Deleting removes nothing else.

## 3. The session screen

The same `ChatPanel`, live-subscribed like any session of this worktree, with
input withheld — the reviewer page's structure
([unattended-mode-ui.md §5](unattended-mode-ui.md#5-the-reviewer-session-page)).
Decided by `helper_for` on the session's detail. Which gates it closes, beside
the other two read-only kinds, is the table there (the *Helper* column); the
differences from the reviewer are: **no Stop and no Escape-to-interrupt**
(the server refuses `chat.interrupt` — the commit sheet owns cancelling), and
**no Fork** (the server refuses it — there is no CLI conversation to resume).

```
[☰] [ Commit message draft ˅        ] [⚙]
    [ Sonnet · ✦ Helper              ]
┌────────────────────────────────────────────┐
│ › ✦ Pockode · Prompt  Commit message draft │  ← collapsed; plain text when open
│                                            │
│   Fix redirect loop after login            │  ← the CLI's reply, as any reply
│                                            │
│   Return to the original URL instead of…   │
└────────────────────────────────────────────┘
 ✦ Read-only — a record of Pockode drafting a commit message.   ← bottom bar
```

No top bar. The reviewer's names *whose* reviewer it is; a helper session
belongs to no one, and the feature it was for is already in the title, the
header line's kind and the bottom sentence. A strip that said it a fourth time
would cost a row of a phone's screen at every scroll position for nothing.

### 3.1 Bottom: `ReadOnlyBar`

| `helper_for` | Copy |
|---|---|
| known (`commit_draft`) | `Read-only — a record of Pockode drafting a commit message.` |
| unknown | `Read-only — a record of an AI call Pockode made for you.` |

- Glyph `Sparkles`. **No action**: there is nowhere to go — the feature does
  not link to its record, and the record does not link back
  ([helper-sessions.md](helper-sessions.md#the-feature-does-not-point-to-it)).
- The sentence says what this is, which is also why nothing can be typed: a
  record of one call is finished by being what it is. It does not add "can't
  be continued" — `Read-only` already says so, and every extra clause is
  another wrapped line on a narrow phone.
- Same bar while the call is still running. The run's progress is in the
  transcript (the ordinary turn progress), and stopping it is the commit
  sheet's (`Cancel`, or closing the sheet), not this screen's.

### 3.2 Header

- **Title** as usual; renaming and deleting stay where they are.
- **Second line**: `<engine> · ⟨Sparkles⟩ Helper`, the glyph muted — the
  reviewer's line with its kind swapped. The engine is the session's own
  `model` (what the call ran on). An empty `model` means the CLI chose, and is
  drawn as Auto is: the agent's label (`Claude`).

### 3.3 Session panel

- **Engine and Permissions are removed** (the server refuses every setting,
  and the stored mode means nothing).
- **In their place, one fact section, `Helper`**, not a control:

  ```
  Helper
  Commit message draft
  Ran on Claude · Sonnet · High effort
  ```

  The first line is the feature label from `helper_for` (unknown: the line is
  left out); it is the one place the feature is named after the user renamed
  the session. The second is the call's `agent_type` / `model` / `effort`
  through the same labels the Engine row uses, with an empty model or effort
  left out of the line rather than shown as a value
  (`Ran on Claude`). This is where the cost below is explained: the header
  line has no room for effort.
- **Usage stays**, unchanged — reading what the call cost is the reason the
  record exists. Work does not appear (a helper has no work).

### 3.4 In the transcript

Reading is untouched — thinking, tool calls, warnings and errors are the
ordinary rows, and **a failed run reads exactly as the server recorded it**:
an auth refusal or a CLI failure in the error row, an aborted tool call as its
ordinary tool row followed by the error. Nothing on this screen adds its own
account of a failure; the history is the account.

- **The prompt** is the session's first record, a `message` with
  `origin: "system"` and no `subtype`. Today that would draw as a work event
  (`Pockode · System Message` with the work glyph) and render a diff as
  markdown. In a helper session it is drawn by `HelperPromptItem` instead:
  - the system-event row shape (`WorkEventItem`'s): chevron, muted
    `Sparkles`, `Pockode · Prompt`, then the feature label as summary,
    truncating;
  - **collapsed by default**: the prompt is long (the instructions, recent
    messages and the whole staged diff), and the reply right under it is what
    a reader looks for first;
  - expanded: **plain text**, monospace, wrapped (`whitespace-pre-wrap`),
    never markdown — the diff's `#`, `*` and indentation would be eaten. It
    is a `HeaderlessMainBlock` with a line count and full screen, its source
    `{ kind: "code" }` with no `language` (a diff inside prose is no
    language, and highlighting it as one would colour the instructions too),
    copy giving exactly what was sent.
  - How the row knows it is in a helper session: `ChatPanel` puts the
    detail's `helper_for` in a context around the transcript
    (`helperSessionContext`, beside `PermissionReviewContext`; the transcript
    view context is the scroll position's and stays so), and a system-origin
    message with no subtype in a session that has one is the prompt. No
    server change: the contract fixes that the prompt is the only
    system-origin record a helper session has.
- **The reply** is the CLI's text, drawn as any agent reply — it is what the
  commit sheet received, before the sheet stripped a code fence; the two can
  differ by that much, and the record is right to show the raw one.
- **Withheld** because the server would refuse them: Fork (`ChatPanel` does
  not pass `onForkMessage`, so no row reserves the menu slot — neither a user
  row nor the agent's turn-end row — as in any session that cannot fork,
  [session-fork-ui.md](session-fork-ui.md#which-rows-reserve-a-slot)), hint
  chips, restoring discarded messages, permission and question answering,
  `AttentionStrip` and the answer panel (a helper has no tools, so it raises
  neither).
- No empty state: the prompt is written when the session is created, so a
  helper session's transcript is never empty once loaded.

### 3.5 Before the detail lands

As for a reviewer: the composer may be on screen for a moment, and that is
accepted rather than delaying every session. A send that reaches the server
comes back `InvalidParams` with `data.reason: "helper"`, and then:

- the screen switches to the read-only presentation. That switch is how the
  refusal is shown — the bar's sentence is its explanation — so it is not also
  raised as an error;
- the draft stays in the input store, and the echo of the refused message is
  taken back (`isHelperRejection`, beside `isPermissionReviewerRejection`);
- `ChatPanel` holds the kind the server refused as (`refusedAs`: reviewer
  or helper, for the session it was sent to), not one flag per kind;
- the bar uses the unknown wording until `helper_for` is known.

Any other refusal with that reason (a setting changed from a stale panel) is
shown as the ordinary refusal error, not swallowed.

### 3.6 Read out of another worktree

A helper session read through `session_view` (its worktree is not the one the
user stands in) meets both read-only conditions; the foreign-transcript copy
wins, as it does for a reviewer: `SessionOriginBar` on top, the
cross-worktree `ReadOnlyBar` (`Open there`) at the bottom, and the header's
second line `Read-only`. The prompt row and the `Helper` panel section still
apply — `helper_for` is on the viewed detail too.

## 4. Widths

Nothing here is width-specific; every surface is an existing one and keeps its
own responsive behaviour ([responsive-ui.md](responsive-ui.md)):

- The filter is a dropdown at `expanded`, a bottom sheet below it; the third
  checkbox is one more row of the same height.
- The row's subtitle at 280px: the origin label truncates first, then nothing
  else — `✦ Helper · 14:22` is fixed width.
- `ReadOnlyBar` wraps its sentence to a second line on the narrowest phones;
  its 52px minimum keeps the page from jumping between sessions, and it grows
  rather than truncates.
- The session panel is the drawer below `expanded` and the dropdown above it;
  the `Helper` section is plain text in either.

## 5. Out of scope

- Any link from the feature (the commit sheet) to its helper session, and back
  — a separate decision with its own contract
  ([helper-sessions.md](helper-sessions.md#the-feature-does-not-point-to-it)).
- Cost on the row, totals across helper sessions, or grouping helpers by
  feature in the list. The list carries no usage, and how many helpers
  accumulate is not yet known (the same reason the server sets no retention).
