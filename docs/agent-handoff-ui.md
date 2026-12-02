# Agent Handoff UI

How a surface outside the chat (today: the Git workspace) hands the agent a
piece of work. It writes a prepared message into a session's composer — the one
already under the page, or the chat's, which it takes the user to. **It never
sends.** The user reads what will go out, edits it, and presses Send.

The way back — from the chat to what the agent changed — is not an entry of its
own: each turn's changes card in the transcript records what it changed
([tool-call-ui.md](tool-call-ui.md#the-turns-changes)), and the Git tab's badge
says what is uncommitted now ([git-ui.md](git-ui.md#the-change-count-on-the-tab)).
The chat's attention strip deliberately has no row for it
([§2](#2-decisions-not-to-lose), decision 5).

The handoff is a mechanism, not an entry point. The entries that use it each
belong to their own design — today asking the agent about selected lines
([git-changes-ui.md](git-changes-ui.md#handing-lines-to-the-agent)), the
in-progress operation's `Resolve with agent` and the conflict view's `Ask agent`
([git-conflict-ui.md](git-conflict-ui.md#resolve-with-agent)), a branch's
`Ask AI to merge into current branch`
([git-branches-ui.md](git-branches-ui.md#asking-the-agent-to-merge)), and a
commit menu's `Ask AI to revert`
([git-history-ui.md](git-history-ui.md#ask-ai-to-revert)). This file says only
what every one of them gets by calling
it.

Copy below is the UI's English.

## Goals and constraints

- **Pockode never sends a message the user did not send.** Any message that goes
  to the agent first sits in the composer, where the user can read and change
  it. A background send would bill the user and change the transcript with
  nothing on screen to say why. This is why the Git workspace has no composer
  of its own: the one under its details is the chat's
  ([git-ui.md](git-ui.md#the-composer)), and the way it hands work to the agent
  is to put the message in that one.
- **Never over the user's words.** A half-written draft is the user's. A prefill
  goes after it — or, for a quotation, in at the user's caret
  ([§1.2](#12-what-is-written)) — and never replaces any of it. This is the rule
  [discarded-messages-ui.md §5](discarded-messages-ui.md#5-what-restoring-does)
  already set for *Restore to input*. Appending is the same operation there and
  here, so they share one function.

## 1. Prefill handoff

### 1.1 Which session

The Git workspace belongs to a worktree, but its URL carries `session`: the
chat it was opened over ([git-ui.md](git-ui.md#routes-segments-and-back)). That
session is the **current session** when it exists in this worktree. This is the
test `useWorkspaceEngine` already uses: the shell subscribes to the route's
session detail in the worktree the path names, whatever overlay is up
(`AppShell`'s `useSessionDetailSubscription`). A held detail means the session
is there. The test is the detail, not the session list, because a work's
session is hidden from the list and is still a chat the user can come from.

| The workspace URL's `session` | Target |
|---|---|
| Names a session whose detail this worktree holds | That session |
| Absent (a deep link, a sidebar entry with no chat behind it) | A new session ([§1.4](#14-no-current-session)) |
| Names a session this worktree does not have: deleted, or never here (the user switched worktree inside the workspace, which keeps the segment but not the chat) | A new session |

One rule decides both the engine and the target. So the AI-drafted commit
message and a handoff from the same screen always name the same session. A
read-only cross-worktree session is never a target, because its composer does
not exist ([cross-worktree-session-ui.md](cross-worktree-session-ui.md#the-read-only-screen)).
It needs no separate check: Git routes never carry `from`, so their `session`
is always looked up in the path's worktree, where a session read out of another
worktree does not exist.

The target is resolved **at the press**, from what is held then, and is not held
from when the entry rendered.

### 1.2 What is written

The draft (`inputStore`) of the target session, on this device:

| Draft before | Draft after |
|---|---|
| Empty (no text, or whitespace only) | The prefill text |
| Has text | The user's text, trimmed at its end, then a blank line, then the prefill text |
| Already contains the prefill text verbatim | Unchanged. A second press, or a press after the user came back without sending, adds nothing |

- **Files already in the draft stay as they are.** The handoff carries text
  only. An entry that needs to point at files names them by path in the text,
  which is how the agent reads them anyway.
- **No Pockode commands.** A command is recognised only when it is the whole
  message ([pockode-commands.md](pockode-commands.md)), so one appended to a
  draft would go out as prose. The handoff takes prose only. An entry that
  wants a command has to design its own refusal, as *Restore to input* did.
- **Asking is ruled out.** "Replace or keep?" would be a dialog every time the
  user had typed anything. Neither answer loses less than appending does: the
  user's words stay, and deleting a paragraph the user did not want is one
  gesture in a box they are about to edit anyway.
- **The text is set before navigating**, as fork does with its dropped prompt
  (`ChatPanel`'s `handleFork`). That way the composer is never on screen empty
  for a frame and then filled.

#### In at the caret

The hook has two calls. `prefill(text)` is the table above: a whole message,
appended. `insert(text)` is for a quotation — lines of code, a diff — that goes
with words the user is writing (today only `Ask AI to edit…`,
[git-changes-ui.md](git-changes-ui.md#the-selection-bar)): someone who has typed
"rename this, and also" and then picks the lines wants them there, not under
everything else. Everything else — the target, a new session, pending, the
error, the push — is one implementation, and the two differ only here:

| | Draft after `insert` |
|---|---|
| The composer is on the page ([§1.3](#13-landing-in-the-composer)) and the user has placed its caret | The text in at the caret as a **block of its own**: a blank line apart from the user's words on either side, so a fence never starts mid-line. With a selection in the field, in after it. Only the blank space at the cut gives way; the next line keeps its indent. A caret inside a fenced block (one inserted earlier, clicked into to reread it) puts the text after that block's closing fence instead: a block in there would split the fence |
| Already contains the text verbatim | Unchanged, the caret where it was — the rule above. A caret moved onto the fence's line would break the block with the next key |
| The composer is not on the page, is a registry bar, or its caret was never placed | `prefill`'s append, from the table above |

- **A placed caret is one the user put there**: the field has been focused
  since it was drawn for this session, or is focused now. A caret nobody placed
  is wherever the browser left it — often the start of a saved draft — and no
  place to put anything. (A fine pointer's autofocus puts it at the end of the
  draft for the same reason.)
- **The caret is read at the press, live, not recorded.** It moves with every
  key, and a press that keeps the keyboard up (the selection bar's) leaves
  focus in the field, so no blur would have recorded the last move. The
  default `InputBar` registers a reader per session (`inputActions.registerCaret`)
  and the hook asks it (`readCaret`); a bar that is not mounted has no reader,
  which is the append.
- **Where typing goes on** is a fresh line under the block, for the instruction
  it was put there to go with: at the end of the draft when the block is last
  (it is followed by a blank line), or the blank line between the block and the
  user's words after it. The reveal carries that offset
  ([§1.3](#13-landing-in-the-composer)).

### 1.3 Landing in the composer

Where the text is shown depends on whether the target's composer is already on
the page:

| The press | Where it lands |
|---|---|
| The target is the route's session, on a page that keeps the composer under it — a Git detail, or a Git list URL, whose list is the sidebar's beside or over the chat (`overlayKeepsComposer` of `mainAreaOverlay`, [git-ui.md](git-ui.md#the-composer)) | **In place.** Nothing navigates: the draft and the reveal land in the composer under the page, and the user stays on the diff, commit or branch the message is about — the next thing they want to see is what the agent does to it |
| The target is the route's session, on a page without the composer — a Stories page, say, under the drawer's Git list | The target session's chat route is **pushed**, in the workspace's worktree |
| A new session ([§1.4](#14-no-current-session)) | Pushed, from any page: whatever composer is on the page is not the target's |

**From the drawer.** Below `expanded` the sidebar's Git list is a drawer over
the page, so "the page" in the table is the one under the drawer. The drawer
comes down once the draft lands, not at the press; when and why is
[sidebar-ui.md](sidebar-ui.md#a-handoff-closes-the-drawer-when-it-lands)'s.

The push keeps Back meaningful: Back returns to the page the user came
from, with its selection and scroll (a diff's selected lines excepted,
[git-changes-ui.md](git-changes-ui.md#selecting)), if the user decides not to send
after all.

The composer then shows the text. Three things make the handoff noticeable,
and each one has a reason:

| | Fine pointer | Coarse pointer |
|---|---|---|
| Caret | In the textarea, **at the end of the text** — or, after an insert, on the line under the block ([§1.2](#in-at-the-caret)). Set explicitly, not left to where a browser puts the caret when a value changes under a textarea that is not mounted yet. After an append, a caret anywhere else would be in the middle of the user's own words | Not focused. The soft keyboard is not raised. This is the composer's existing rule ([InputBar](agent-chat.md#the-session-screen), *Restore to input*): the keyboard would cover half the transcript the user came back to read, and Send can be pressed without it. **Unless the field already has focus** — the keyboard is up, the user was typing when they pressed — when the caret is set as on a fine pointer: that raises nothing, and it is where the next key goes. An insert into an unfocused field remembers its offset instead, so a second insert lands under the first block rather than at the end; a tap in the field places the caret itself and drops it, and so does any other rewrite of the draft (*Send again*), which the offset no longer points into |
| Textarea scroll | Scrolled to its end, so the prefill is what shows when the draft is taller than the box's maximum height. After an insert with words below it, scrolled to put the caret's line mid-field, so the block just put in above it is in view | same |
| Ring | The composer's box (the reading column it is held to) wears a 2px inset `th-accent` ring for about half a second, which then fades out over about a second, once | same. The ring is the only visible sign on a touch screen, because nothing takes focus there |

- **The ring borrows the jump's grammar.** `MessageList`'s jump rings the card
  it lands on (`.jump-highlight`, which is `th-warning` on a permission card
  and `th-accent` on a tool row the turn's changes go to). The handoff lands
  on the composer, so the composer is what rings.
  The colour is `th-accent`: this is an arrival, not a warning. Under
  `prefers-reduced-motion` the ring shows and goes with no fade, like the jump's.
- **Nothing says "not sent".** The Send button in its slot already says it. A
  toast would be the global toast system the app deliberately does not have
  ([git-ui.md](git-ui.md#out-of-scope)).
- **Screen readers** hear one polite announcement from a live region the
  composer owns: `Message ready to send.` when the draft is now the prefill and
  nothing else (it was empty, or held exactly that already), `Added to your
  message.` when the prefill sits beside the user's own words. The ring does not reach them, and on a
  coarse pointer focus does not move either.

The reveal (caret, scroll, ring, announcement) is passing device state. It is a
one-shot request per session, and `InputBar` consumes it when it next renders
that session, and only once the bar is enabled (a session just created is
still resolving when the bar first draws it) and nothing covers the page
(`useIsPageCovered`). The second is for a handoff in place made from a sheet —
a commit's `⋯` → `Ask AI to revert`: the request lands while the sheet is still
up, and the sheet hands focus back to its opener as it closes, which would take
the caret from the draft and the ring from view. It is not persisted and not
part of the draft. A bar already on the page takes it there; otherwise the one
that mounts on landing does. The existing
`focusRequest` counter cannot carry it: that counter lives in `ChatPanel`, and
the handoff starts from outside the chat.

**A registry `InputBar` gets the text, not the reveal.** The request is read
from the store by the default bar, not passed through `InputBarProps`, so a bar
an extension puts in its place (`chatUIRegistry`) shows the prefilled draft
with no caret placement, ring or announcement. Its input is its own business,
as with dropped files ([agent-chat.md](agent-chat.md#attaching-by-drop-or-paste)).

### 1.4 No current session

The handoff creates a session in **the workspace's worktree**, which is the one
in the path and the one the work is about. It uses the plain `session.create`
that *New chat* uses. That puts the session on the global default engine and
mode, which is also what `useWorkspaceEngine` falls back to. There is no picker,
for the reason the AI draft has none: the user can change the engine in the
session panel before sending, and a question asked before every handoff would
be one with an obvious answer.

- **While the session is being created**, the entry shows its own pending state
  (the spinner of the button that was pressed, disabled). Nothing navigates yet.
  A second press on the same entry is ignored until its push has landed, so a
  double press never pushes the chat twice and leaves Back pointing at it. A
  press on any other entry, or *New chat*, joins the create already in flight:
  `lib/sessionCreate.ts` is the one create every caller goes through, and
  `useSession` uses it too. It is joined only from the worktree it was asked
  in, because a create sent before a worktree switch is answered in the
  worktree left behind.
- **While the connection is still switching to the workspace's worktree**,
  `session.create` would be answered in the old one, so the handoff does not
  send it: it reports `Couldn't start a new chat` with `This worktree is still
  opening. Try again in a moment.` as the failure below.
- **If the create fails**, the user stays where they were, and the failure is
  reported on the entry's surface as `Couldn't start a new chat` with the
  reason as its detail. Nothing is lost: the text exists only in the entry
  until the session does. The hook does not write a banner itself: it hands the
  failure back as a `GitFailure` (`summary`, and the server's message as
  `detail`) with `dismissError`, and the entry renders it as a failure of its
  own (an `ErrorBanner`, or the branch list's pinned failure), beside the ones
  its surface already has: the Git workspace's
  rule is that feedback appears where the action started
  ([git-ui.md](git-ui.md#feedback-and-errors)).
- **On success**, the draft is set on the new id and the route is pushed — even
  from a page that keeps a composer, which is the old session's — in
  that order, as in [§1.2](#12-what-is-written). If the user is no longer where
  they pressed by then — any navigation while the session was being created,
  leaving the workspace or moving inside it — the draft is still written, and
  nothing navigates and nothing is revealed: the user has gone somewhere of
  their own, and the text waits in the new chat.
- **The hook belongs to a surface that outlives the press** — the page or bar
  the entry sits in, not a menu row that closes on select. Its pending state
  and its error are that call's, and an error handed to a component that has
  unmounted is one nobody sees.

A new session arrives with no conversation behind it. That is visible: its
header reads `New Chat`. Its absence is also the reason it was created. The
chat the user came from is gone, or never existed, so landing in an empty chat
is the truthful result, not a fallback.

### 1.5 The target's state does not gate the handoff

| Target | Behaviour |
|---|---|
| Idle | As above |
| A turn is running | As above. Sending into an open turn is ordinary, and the strip's receipt row covers it ([lifecycle-ui.md §2.2](lifecycle-ui.md#22-chat-the-attention-strip)). Stop shares Send's slot and gives it up because the draft is no longer empty ([§2.3](lifecycle-ui.md#23-chat-composer-and-stop)) |
| Blocked on a permission | As above. Send is disabled and the placeholder says why; the strip's permission row is right there. The text waits |
| Unanswered questions | As above. Coming back from an overlay makes unseen questions raise the answer panel again ([answering-ui.md §4](answering-ui.md#4-when-the-panel-is-up)). That panel does not take focus, because nobody named a question. The composer stays lit with the prefill in it. On a short viewport the composer is folded only while focus is inside the card, and the handoff never puts it there |
| Deleted between the press and the landing | The draft is written to a dead key. The landing shows the existing missing-session handling. The window is one navigation long and is not designed for further |

Entries do not disable themselves because the session is busy: deciding to
send mid-turn is the user's call, in the composer.

### 1.6 Where it lives

| Piece | Place | Note |
|---|---|---|
| Merging text into a draft | `utils/discardedMessage.ts`'s text half of `restoreIntoDraft`, moved to a neutral `utils/draftText.ts` (`appendToDraft(draft, text)`), beside `insertIntoDraft(draft, text, at)`, which returns the draft and where the caret goes | *Restore to input* and the handoff call the one append, so "never over the user's words" has one definition; the insert keeps the same two rules |
| The handoff | `hooks/usePrefillComposer.ts`, returning `prefill(text)`, `insert(text)`, `isPending`, `error` and `dismissError` | Resolves the target ([§1.1](#11-which-session)), creates if needed, writes, files the reveal request, pushes the route unless the composer is already on the page ([§1.3](#13-landing-in-the-composer)). Every later entry calls this; none writes `inputStore` itself |
| The composer's caret | `inputActions.registerCaret` / `readCaret` in `inputStore`: a module-level map of readers by session, not store state — nothing renders from it | Registered by `InputBar` while it draws the session, unregistered on unmount |
| Whether the composer is on the page | `overlayKeepsComposer` in `types/overlay.ts`, of `mainAreaOverlay` — what the main area draws | The one rule, read by `ChatPanel`, which draws the composer, and by the handoff |
| The reveal request | `inputStore`, a non-persisted one-shot keyed by session (`reveals`, `requestReveal`, `takeReveal`): `PrefillReveal`, how the text landed (`ready` / `added`) and, after an insert, the caret offset | Consumed by `InputBar` |
| Creating the session | `lib/sessionCreate.ts` (`createSession`) | The one create `useSession` and the handoff share, so concurrent callers join one request |
| The ring | `.composer-arrival` in `index.css` | A keyframe animation, so the ring is there at once and only its going fades |

## 2. Decisions not to lose

1. **The handoff writes the draft and never sends.** Every AI entry outside the
   chat goes through `usePrefillComposer`. None writes `inputStore` itself, and
   none sends.
2. **Append, never replace, never ask.** One function, shared with *Restore to
   input*. The same text twice is added once. A quotation goes in at a caret
   the user placed instead, as a block of its own, by the same two rules.
3. **The current session is the workspace URL's `session` if this worktree
   holds its detail.** Otherwise a new session is created in the workspace's worktree
   on the default engine. This is the same rule that picks the AI draft's
   engine.
4. **Land where the composer is, and land visibly.** In place under a Git
   detail, pushed into the chat otherwise. Caret at the end (under an insert)
   on a fine pointer, no keyboard raised on a coarse one, the textarea scrolled
   to the caret, an accent
   ring once, one polite announcement — once nothing covers the page.
5. **No review row in the attention strip.** A row saying `N changed files ·
   Review` above the composer once offered the way back. It went: the chat
   column's height is worth more than a second copy of what the Git tab's badge
   and the transcript's changes cards already say.
