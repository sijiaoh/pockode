# AI Agent Integration

Pockode integrates AI Agents (Claude and Codex) through subprocess management. This document explains the design decisions and implementation mechanisms of this integration system.

## Architecture Overview

```
┌─────────────────────────────────────────────────────────────────────┐
│                              Frontend                                │
└───────────────────────────────┬─────────────────────────────────────┘
                                │ WebSocket JSON-RPC
                                ▼
┌─────────────────────────────────────────────────────────────────────┐
│  ws/rpc_chat.go                                                      │
│  ├─ chat.message → ChatClient.SendMessage() / SendAnswers()         │
│  ├─ chat.html_action → ChatClient.SendHTMLAction()                  │
│  ├─ chat.interrupt → ChatClient.Interrupt()                         │
│  └─ chat.permission_response → ChatClient.SendPermissionResponse()  │
└───────────────────────────────┬─────────────────────────────────────┘
                                │
                                ▼
┌─────────────────────────────────────────────────────────────────────┐
│  ChatClient (chat/)                                                  │
│  ├─ Session/Process coordination                                     │
│  └─ Records it writes itself → chatstream.Sequencer                  │
└───────────────────────────────┬─────────────────────────────────────┘
                                │
                                ▼
┌─────────────────────────────────────────────────────────────────────┐
│  ProcessManager (process/)                                           │
│  ├─ Create Agent Session                                             │
│  ├─ Event stream handling: records → chatstream.Sequencer            │
│  ├─ State machine: idle ↔ running → ended                            │
│  └─ Idle timeout cleanup                                             │
└───────────────────────────────┬─────────────────────────────────────┘
                                │
                                ▼
┌─────────────────────────────────────────────────────────────────────┐
│  Agent (agent/claude or agent/codex)                                 │
│  ├─ Subprocess management                                            │
│  ├─ Event channel                                                    │
│  ├─ Bidirectional I/O                                                │
│  └─ Protocol parsing                                                 │
└───────────────────────────────┬─────────────────────────────────────┘
                                │ stdin/stdout
                                ▼
┌─────────────────────────────────────────────────────────────────────┐
│  External CLI                                                        │
│  ├─ Claude: stream-json                                              │
│  └─ Codex: app-server JSON-RPC                                       │
└─────────────────────────────────────────────────────────────────────┘
```

## Which Account a CLI Runs As

Every start of an AI CLI — a session's process, a one-shot, a sign-in, a status
read, a sign-out — runs as one of that CLI's profiles, and asks
`cliprofile.Store.Launch` what to start it with right before it starts: the
profile is read afresh each time — the list every Pockode process of the OS
user shares, and this server's own choice among it — and `Launch` prepares the
profile's directory, picking up whatever the default directory has gained
since. Where profiles are kept and what their
directories are made of is [cli-profiles.md](cli-profiles.md). Sessions
and one-shots run as this server's current profile; the sign-in commands as the
one they are asked for ([cli-auth.md](cli-auth.md#which-profile)). A
choice naming a profile no longer listed — removed here or by another Pockode
process — reads as the default one, and so does, on this server only, a
profile it is removing ([cli-profiles.md](cli-profiles.md#removing-a-profile)).

The [default profile](cli-profiles.md#one-official-mechanism-no-copied-credentials)
adds nothing, so the CLI runs exactly as it would without Pockode. Any other sets `CLAUDE_CONFIG_DIR` (with
`CLAUDE_SECURESTORAGE_CONFIG_DIR`, for the Keychain) or `CODEX_HOME` to the
profile's directory, and Codex also gets `-c cli_auth_credentials_store=file`:
its credentials go in the profile's own `auth.json`, not in an OS keyring entry
the profile might share with the default one — and as an override, because the
profile's `config.toml` is a link to the default directory's, shared by every
profile. A profile that cannot be prepared fails the start
with its reason; it never starts as the default profile instead, which would
run the user's work on an account they did not pick. Where profiles cannot
exist at all — [Windows without Developer Mode](cli-profiles.md#windows-symbolic-links-required),
or no configuration directory to keep them in — the current profile reads as
the default one.

Two starts are left out on purpose: `--version` (and Codex's `--help` probe),
which read no account, and [CLI updates](cli-update.md), which replace the
binary every profile shares.

### A Session Follows the Current Profile

A CLI cannot change account while it runs, so a session moves to a newly chosen
profile by having its process replaced. `process.Manager` resolves the current
profile itself (`agent.ProfileResolver`) and starts the CLI as exactly that one
(`StartOptions.Profile`), so `Process.ProfileID` — "" for the default — is the
account the CLI really runs as, not one read a moment before or after. A start
refused because another process removed the profile between the read and the
start (`cliprofile.ErrNotFound` from `Prepare`) reads the current profile again
— the default one by then — and starts as that, rather than failing the
message.

`GetOrCreateProcess`, the one way a message reaches a process, reads the
current profile on every call. A process on another profile is stopped and a
successor resumed in its place on the current one — the same thing that
happens when the idle lease collects a process and the next message arrives,
so the conversation carries on where it was. That makes a switch on this
server take effect on each session's next message. The choice is this
server's own, so a switch on another cluster node, or in a server for another
project, does not reach this one. A removal of the profile this server had
chosen does, by whichever Pockode process it was made, and without any notice
being sent: the choice then names nothing and reads as the default. A current
profile that cannot be read fails the message; it
does not fall back to the process's old profile or to the default one.

Only a process nothing is waiting on is replaced (`stopIfIdle`) — the same
test the idle lease uses ([The Lease Table](#the-lease-table)): no turn open,
no permission answer pending, not parked on background work. A session mid-turn
keeps its process for this message and is asked again on the next: stopping a
running turn to honour a switch would throw away work the user is waiting on.

Two orderings carry the rest:

- **One CLI per session across a replacement.** The replaced process stays in the map,
  closed, until its CLI has exited; anyone fetching the session waits for that
  before starting the successor, and the idle lease and a closed work's
  retirement leave a closed process alone rather than take it out early. That
  is all that keeps two CLIs from writing one conversation — Claude has no
  writer lock of its own. This is stricter than [a replaced
  process](#a-process-that-has-been-replaced) elsewhere, whose stream may end
  after its successor is in the map — `Close` included, which takes the
  process out before waiting for it.
- **A message racing the stop goes to the successor.** `sendMu` makes "nothing
  is waiting on this process, close it" and "this prompt opens a turn on it" one
  step each: either the prompt opened its turn first and the process is kept,
  or the process closed first and `SendMessage` refuses with
  `ErrProcessReplaced` before any turn opens. `chat.Client` then fetches
  the session's process again and hands the same message, already in the
  transcript, to that one. A CLI that exits on its own is the same race:
  `markEnded` closes its process under `sendMu` before the final
  `process_ended` is reduced, so a prompt either opened its turn in time for
  that reduction to end it, or is refused and goes to a successor. No turn is
  left open with no process behind it. A message is offered to at most
  `maxHandovers` processes, so a CLI that dies as it starts fails the send
  rather than being started for ever. Nothing else is retried: a process closed
  because its session was deleted, its work stopped or its settings changed
  answers `ErrProcessClosed`, and nothing is started in its place. The idle
  test reads the turn from the store, not the process's copy, which can lag a
  prompt and an event that raced and would call a turn that has just begun idle.

The [HTML-first](#html-first-sessions) replacement keeps its own branch, ahead
of this one: a process started with the other guidance is replaced whatever
its profile.

#### Releasing a profile

Removing a profile while a CLI still runs as it would have the CLI recreate the
directory and write a real `projects/` into it, splitting the conversations
from the shared ones ([cli-profiles.md](cli-profiles.md#removing-a-profile)).
`worktree.Manager.ReleaseProfile` is the step `cli_profile.remove` takes before
that removal: across every
loaded worktree — and the ones being unloaded, whose processes may still be
running — it stops each process running as the profile that nothing is waiting
on, waits until those CLIs and any already on their way out have exited, and
returns the sessions still mid-turn on it. An empty answer means no session's
CLI of this Pockode process runs as the profile; a later call, once those turns
are over, releases the rest. One-shots are not sessions and are not seen here:
the removal waits for them separately (`cliprofile.Store.WaitUnheld`). A stopped
session's next message starts on whichever profile is current, as after a
switch — if the profile was this server's current one, the default while the
removal runs, and after it if it succeeds.

The profile must no longer be current when it is called, or whatever it stopped
would come straight back (`process.ErrProfileCurrent`). Removing the current
profile is allowed, so the removal makes that true first by withdrawing the
profile (`cliprofile.Store.Withdraw`): this server's current profile reads as
the default while it runs, without the stored choice changing. The error is
therefore a check of that order, not a refusal a user can meet. With the
profile no longer current, nothing can start as it after the scan, because `GetOrCreateProcess`
reads the current profile a second time under `processesMu`, where it starts a
process and where `ReleaseProfile` scans — a process either was in the map
before the scan, or started after it as the new current profile. That same
lock order is why it must not be called with the profile list's lock held: a
start holds `processesMu` while it reads that list.

What it cannot see — other Pockode processes' CLIs — is in
[cli-profiles.md](cli-profiles.md#removing-a-profile).

## Why Subprocess Instead of SDK

1. **Decoupled AI versions**: Users can upgrade CLI independently without waiting for Pockode updates
2. **Standardized protocols**: Both Claude and Codex provide stable CLI output protocols
3. **Resource isolation**: AI process crashes don't affect the main service
4. **Tool reuse**: CLI's built-in permission system, session recovery, and other features can be used directly

## Agent Interface Design

### Core Interface

```go
// agent/agent.go
type Agent interface {
    Start(ctx context.Context, opts StartOptions) (Session, error)
}

type Session interface {
    Events() <-chan AgentEvent       // Event stream
    SendMessage(prompt Prompt) error // Send user message (text + Pockode's id for it)
    SendPermissionResponse(...)      // Respond to permission request
    DenyPermissionWithMessage(...)   // Refuse one without stopping the turn
    SendInterrupt() error            // Interrupt AI
    Close()                          // Close session
}
```

**Design Decisions**:

- **Long-lived Session**: A Session is a persistent subprocess, not request-response. It survives across multiple messages, supporting continuous context conversations
- **Channel event stream**: Uses unbuffered channels for low-latency event delivery. A consumer drains `Events()` until the agent closes it — that close is the end of the session, and it is what `process.Manager.Close` waits for before letting a caller delete what the session writes to
- **`process_ended` waits for its consumer**: every other send on the channel steps aside when the session's context is cancelled, which is right for output overtaken by a shutdown. The last event cannot: it is needed *most* when that context has just been cancelled on purpose — a reaped or deleted session — and a `select` over the two has both cases ready, so Go picks at random and half the closes never reach the client, which goes on showing the session as running until it refetches history. `agent.EmitProcessEnded` therefore waits for the consumer instead, with only a 10s backstop against a read loop that has stopped draining without closing the session (a panic recovered above it). The guarantee ends at that consumer: the next hop, `chatstream.Sequencer`, appends it and hands it to `watch.ChatMessagesWatcher.Enqueue`, which queues it per subscriber, and a subscriber whose queue is full is told to resync (`chat.resync`) rather than silently missing it ([subscription-system.md](subscription-system.md#chat-delivery)). What was fixed is the hop that dropped the event *by design*, on exactly the closes a user asked for
- **Close() returns nothing**: Session closure is a best-effort operation; errors don't affect the outcome
- **A prompt is a struct, not a string**: `Prompt` carries the text and Pockode's own id for the message record it came from. The id is there for one thing — recognising *this* message being read later (see The Read Point below) — and an agent that cannot carry an id through ignores it

### The Read Point

A message sent while a turn is running is steered into that turn by both CLIs,
so a turn has one ending and any number of messages. `message_ingested` is the
signal that says which message the output after it belongs to. Both CLIs echo a
message back at the moment they fold it into the conversation, carrying the id
Pockode sent it with, and each adapter turns that echo into the event:

| | Codex | Claude |
|---|---|---|
| The echo | a `userMessage` item, carrying the `clientId` sent as `turn/start`'s `clientUserMessageId` | a `user` frame with `isReplay: true` (asked for with `--replay-user-messages`), carrying the `uuid` the message went out with |
| Where it becomes the event | `codex.appSession.handleUserMessageItem` | `claude.readPoint`, called from `streamOutput` before the line reaches the parser |
| A message sent without an id | echoed with none: a read point with an empty `MessageID`, applied where it sits | echoed under a uuid the CLI minted, which matches nothing: no read point |

The boundary is the one the CLI itself drew, so it is exact: a message steered
in while a foreground tool runs is echoed only after that tool's result
(measured on claude 2.1.337). Nothing about which agent reported it reaches a
client.

Claude replays more than Pockode's messages — its own reminders
(`isSynthetic`), and messages that reached it from elsewhere (an `origin`:
another agent, a task notification). Pockode is the only writer to stdin and
sends with neither, so a replay counts as a read point only when it carries
neither flag and its uuid is one this session sent and has not yet seen read
(`unreadMessages`). One other replay is kept: an `origin` of kind `"peer"` is
another agent's message, recorded as a `peer_message`
([agent-event.md](../agent-event.md#a-message-from-another-agent-peer_message))
and never taken as a read point. Every other replay is dropped without a word.
A replay too large to read whole still yields a read point when its uuid
survives; one whose surviving tail carries an `origin` becomes a
`scanner_buffer_overflow` warning instead, because it may have been a peer
message the user is owed a word about, and the origin's kind can sit outside
that tail, so any origin counts.
An id leaves `unreadMessages` when it is echoed or when a Stop's `cancelled`
list names it ([Stop Ends the Background Work Too](#stop-ends-the-background-work-too)),
so a message is read or discarded, never both. The lock the stdout reader
takes for every echo is never held across the stdin write: a reader stuck
behind a message of several MB blocked on a full pipe would stop draining the
very stdout that write is waiting on. A second lock, which only senders take,
is held across the write, so that the set keeps the order the CLI is given the
messages in ([Handing Over to a Queued Message](#handing-over-to-a-queued-message)). An id is
added before the message is encoded and written, so neither its echo nor a
result that says nothing about it
([A Result Ahead of the Message](#a-result-ahead-of-the-message)) can arrive
first, and removed if either fails. An echo of a message carrying images comes
back with their base64 and can be too long to buffer; it still gives its read
point, read from the line's tail (*A line too large to buffer*, under
[Graceful Degradation](#graceful-degradation)).

Two rules are load-bearing and easy to lose:

- **A message that opened its turn produces no record.** Both CLIs echo that
  one too. `process.Process.SendMessage` notes the id of a message that opened
  its turn, before the agent has it, and `handleEvent` drops the read point
  naming it (`dropsReadPoint`). Whether the message opened the turn is answered
  by the reducer that applies the prompt — `session.TurnTransition.Started` —
  and not by reading the turn state beforehand: two sends reaching one idle
  session would both believe they started it, and the second message would lose
  its boundary. By id, not by position: a message that reaches Claude after
  its turn's last step is read only after that turn's result. When the turn
  ends, a handover opens the next turn on it
  ([Handing Over to a Queued Message](#handing-over-to-a-queued-message)), and
  the read point is that turn's first item; when the turn parks, it falls
  inside the same turn. Either way the message is not a prompt's opener, so
  nothing passes it over, and its read point is kept: the message's record sits
  earlier in the history, and the read point is where the reply to it opens.
  Codex's adapter passes its opener over earlier, by the turn id the
  item arrived stamped with (`claimTurnOpener`), because an opener sent without
  an id comes back with none and only the turn identifies it. Without this rule
  every message would carry a boundary — a record saying the agent picked
  something up mid-turn when it had just been handed the thing that started the
  turn. The transcript survives one (it replaces the placeholder the message
  opened rather than adding a bubble beside it), which is deliberate robustness
  and not a licence to write them.
- **The message record is written before the agent has the message.**
  `chat.Client` appends and broadcasts the message, then hands it to the
  process, so a subscriber is never told the agent read a message it has not
  been sent yet. The send path writes no read point of its own.

Half of that is CLI behaviour, which no test below the CLI can check: that the
echo comes at all, that it comes *before* the answer to the message, that the id
survives the round trip, and that a read point naming the turn's opening
message, if one comes, comes before anything the turn says. All are held by the
shared integration suite's `MidTurnMessage` scenario, for both agents, on the
turn it was already sending. The server's half is unit-covered
(`agent/codex/appserver_test.go`, `agent/claude/unread_messages_test.go`,
`process/readpoint_test.go`, `chat/ingest_test.go`); neither half stands in for
the other.

### Event Types

The categories, and what each type is for, are in
[agent-event.md](../agent-event.md#event-types); the complete set of types an
event can be serialized as is `agent.WireTypes`
([History Records and Live Events](#history-records-and-live-events)).

```go
// agent/event.go
type AgentEvent interface {
    EventType() EventType
    Encode() Wire                   // a Record (stored) or a LiveEvent (broadcast only)
    isAgentEvent()                  // sealed interface marker
}
```

**Sealed Interface Pattern**: `isAgentEvent()` is an unexported method that external packages cannot implement. This ensures that when adding new event types, the compiler will enforce implementation of all required methods.

### What an Event Says About Process State

Four questions are the entire contract between an agent and the state layer.
Every agent event answers all four, and nothing else in that layer inspects
event types. The first is answered by what the event encodes as, the other three
by predicates on `EventType`.

```go
// agent/event.go, agent/history.go
event.Encode().(agent.Record)                  // persisted: everything except tool_activity and thinking_delta
func (e EventType) AwaitsUserInput() bool      // done, error, interrupted, permission_request
func (e EventType) IndicatesAgentActivity() bool
func (e EventType) ActivatesSession() bool
```

- Persisted — this belongs in session history: the event encodes as an
  `agent.Record` rather than an `agent.LiveEvent`. Decides whether
  `streamEvents` writes a record before broadcasting.
- `AwaitsUserInput` — the turn stopped: it finished, failed, was aborted, or is
  blocked on a permission request. Now only decides whether the session's
  `UpdatedAt` is touched; what the turn *becomes* is `session.ReduceTurn`'s
  answer ([Turn State](#turn-state)).
- `IndicatesAgentActivity` — a turn is under way. Separates a `system` frame or a
  progress line, which show the turn is alive, from an event that says nothing
  about one at all.
- `ActivatesSession` — the agent has put something on its own side of the
  conversation. Sets `SessionMeta.Activated` (see [Activation](#activation)).
  It is not, on its own, what says a turn has resumed: see
  [Background Waits](#background-waits) for the results it includes that are no
  turn signal.

**Persisted is the one question with no default**, and that is deliberate. The
other three are allowlists because being wrong is expensive and nothing
downstream corrects it (below). Here a new event type cannot be left unnamed at
all: its `Encode` returns one record type or one live-event type, and the two
interfaces are disjoint — no wire type is both, which
`TestWireCompatCases_CoverEveryType` holds — so the decision is made when the
type is written.
The list a record type also has to join, `agent.WireTypes`, is what
`DecodeRecord` reads by; `TestAgentEvent_EncodesAsItsOwnType` checks that the
events it names agree with it. The default worth choosing is still
"record": an event says what was true at one moment and that stays true. The
exceptions are `tool_activity`, which reports the *latest*
value of something still changing and would be a lie in a transcript the moment
the next one arrived ([tool-call-model.md](../tool-call-model.md#tool_activity-is-not-persisted)),
and `thinking_delta`, which says the agent is thinking *now* — the finished
thinking is recorded whole, as `thinking` ([Thinking](#thinking)).
A non-persisted event reaches subscribers with no `seq`, because there is no
record for one to name.

`AwaitsUserInput` and `IndicatesAgentActivity` are not complements. `warning`,
`request_cancelled` and `process_ended` are neither: they can reach the process
with no turn in flight — Codex emits a warning at startup when a restarted session
cannot recover its thread. Nor is `workflow_phase`, which reports on work in the
background and says nothing of the turn
([agent-event.md](../agent-event.md#workflow-phase)).

There used to be a sharp asymmetry here: an event wrongly counted as activity
left a session marked `running` forever, which everything downstream read as "the
agent is working" and nothing corrected. **That is fixed at the reducer rather than
at the list.** `SignalNoise` — what an event on this list becomes — moves no turn
at all, so a type wrongly listed is inert rather than dangerous, and nothing can
strand a session by merely describing itself. What the list still decides is the
boundary with `ActivatesSession`, which is where the expense moved.

#### Why `ActivatesSession` Is Not `IndicatesAgentActivity`

The two differ by four event types — `system`, `tool_activity`,
`thinking_delta` and `plan` — and that
difference is the whole reason the second predicate exists. A turn can be under way from
start to finish without the agent ever contributing to it: a first message sent
through an expired login or a dead endpoint gets an `init`, a run of
`system/api_retry`, the CLI's own account of why it gave up, and a `result`
flagged as an error — the whole turn without the model being reached (measured on
claude 2.1.259 against both a refused port and a local endpoint answering 401).
Those retries mean a turn really is running, so `system` belongs to
`IndicatesAgentActivity`. But nothing was added to the conversation, so it must
stay out of `ActivatesSession` — otherwise the session that just failed to reach
the agent is marked started and locked to that agent type, which is precisely the
case where switching agents is the user's only way out.

The two lists must not be collapsed back into one, and the reason is now the gap
itself rather than a symmetric pair of risks: over-including in
`ActivatesSession` confiscates the escape hatch *and* ends a background wait that
is not over, while over-including in `IndicatesAgentActivity` costs nothing.
So `command_output` and `raw` are in `ActivatesSession` despite being
borderline — neither can come from a turn that never started — while `system`,
borderline in the other direction, is not. `peer_message` is in it although the
agent did not write it: it is in the agent's conversation the moment the CLI
reports it, and the CLI starts a turn for one sent to an idle session, so it has
to be able to open that turn and end a background wait.
`IndicatesAgentActivity` is written as the union
(`system || tool_activity || thinking_delta || plan || ActivatesSession()`)
rather than as a second literal list, so a future output event type added to one
cannot silently go missing from the other. The named types are named rather than
derived:
each says a turn is under way without putting anything of the agent's into it.
`plan` is the agent's own, but it only ever follows content that already proved
the turn reached the model, so it is not the CLI coming back either
([agent-event.md](../agent-event.md#plan)).
(`tool_activity` no longer buys a parked turn extra time: the background lease is
a flat cap on how long a turn may stay parked, not a silence budget — see
[The Lease Table](#the-lease-table).)

That gap is not the whole of what must not end a wait. A `tool_result` that
settles background work (`ToolResultEvent.SettlesBackgroundWork`) is inside
`ActivatesSession` and still is not the CLI resuming. It stays in, because it
only ever follows a call the agent made and so cannot cost anyone the escape
hatch; `agent.TurnInputOf` keeps it from moving the turn by its subtype,
which no predicate on the type can see.

The exclusion this section claims is not something the predicate can enforce on
its own. The CLI's account of the failure arrives as an `assistant` message like
any other, and it stays out of `ActivatesSession` only because
`claude.syntheticNotice` recognises `message.model == "<synthetic>"` (the
spelling as of claude 2.1.259) and maps it to a warning rather than to text. The
property therefore rests on two things in different packages — the lists above
and that one branch in the Claude parser — and losing either brings the bug back
on its own. Anything that restores a text path for synthetic messages restores
the lock-out with it.

It is the only such dependency on the well-formed path. The CLI's other
self-authored frames — an interrupt marker, a continuation prompt — arrive as
`user` messages, and `parseUserEvent` produces nothing from prose: text blocks
are logged and dropped, and plain-string content yields events only for
`<local-command-*>` output.

It is not, however, the only way bytes the CLI wrote can become a `TextEvent` and
start the session. Three fallbacks deliberately surface whatever the parser
cannot decode: a stdout line that is not JSON (`streamOutput`), a `user` frame
whose `message` is neither a block array nor a string, and an `assistant` frame
whose `message` does not decode at all — that last one returns before the
`<synthetic>` check can run, so a malformed synthetic notice would still be read
as agent output. Each is the graceful degradation the server style guide asks
for, and each fires only on output no version of this parser understands, so none
should be closed off blindly. They are why the escape hatch is a property of
well-formed reports rather than an invariant: a CLI that started printing prose
to stdout while failing would take it away again.

The CLI writes synthetic messages for two purposes: announcing why a turn failed
("Invalid API key · Fix external API key", "API Error: 529 Overloaded"), and
answering the continuation prompt it injects into the transcript itself on
`--resume` with "No response requested." Both deliberately take the same path.
Keeping the benign class on the text path would leave a way back to this bug for
whichever future notice landed in it, and a message with no model behind it is
not the agent contributing to the conversation whatever it happens to say. That
class was never meaningful output in any case: the prompt it answers is one the
CLI marks `isMeta` and never shows anyone, so the reply used to surface as an
assistant bubble that came from nowhere.

The warning's `Code` comes from the `error` field on the assistant frame itself,
falling back to `synthetic_message` when the frame carries none. The label set is
open rather than a fixed enumeration: `authentication_failed` and `server_error`
are what the messages on one developer machine carry, and a local endpoint
answering 400 was measured later producing `unknown`. One value is branched on —
`authentication_failed`, which marks the turn as an auth failure (below) — and
the rest are passed straight to the banner, so a label nobody anticipated costs
at most a less helpful code. Across those 35 messages and that run, `error` is
non-empty exactly when `isApiErrorMessage` is true, so reading the second field
would add nothing.

Every one of those messages carries exactly one text block, which is all a CLI
with no model to call a tool with can produce. `syntheticNotice` logs a block of
any other type rather than skipping it quietly, so the day that assumption stops
holding is a line in the log rather than content silently missing from a
transcript.

`SystemEvent` would have kept the session switchable just as well, and is still
the wrong target: `SystemItem` in the frontend runs an unguarded `JSON.parse` on
the content (`web/src/components/Chat/MessageItem.tsx`), so prose reaching it
throws during render. `WarningItem` already draws a message-and-code banner,
which is the shape this is.

#### Auth Failures

A turn the CLI was refused for its credentials — not signed in, a login that
expired, a key the provider rejected — ends in an `ErrorEvent` carrying
`AuthFailure{Agent}`, so the chat can offer the right sign-in from the record and
the turn ends as `auth_failed` (see [agent-event.md](../agent-event.md#records-serialization)).
Neither CLI says so on the frame that ends the turn, so each adapter remembers it
for the turn under way from the CLI's structured signal, never from its text:

| CLI | Signal | Ending |
|-----|--------|--------|
| Claude | `error: "authentication_failed"` on a synthetic assistant frame or a `system/api_retry` frame | the `result` with `is_error` (its `terminal_reason` is `api_error`, shared with every other API failure) |
| Codex | an `error` notification whose `codexErrorInfo` holds `httpStatusCode: 401` under any variant, or is `"unauthorized"` | `turn/completed` with `failed` — whose own info is plain `"other"` on codex-cli 0.153.0, which is why the retries are what is read |

Both CLIs retry a refusal before giving up — Claude up to ten times over minutes
for a rejected key, Codex about twenty seconds — so the retry is marked too, on a
`WarningEvent`: Claude's first refused retry of a turn raises one of its own
(`authentication_failed_retry`), and each of Codex's `stream_error` retry warnings
carries the mark when its status was 401. The turn is not cut short: a retry after
a token refresh can still succeed, and a turn that recovers leaves its marked
warnings as ordinary warnings. The latest word wins: a refusal the turn got past
before failing for something else (a later retry on another status, Claude's
notice naming another cause, or simply the model answering) does not mark the
ending, which would otherwise stop a work session over an overload. Codex's flag is also taken only from errors
naming the turn that is running, so a late report of an earlier turn cannot mark
the next one. Claude's synthetic notice is marked as well; the
client draws one notice per turn and hides the rest
([cli-login-ui.md](../cli-login-ui.md#the-notice)).

Codex quotes a rejected key back in the provider's error text ("Incorrect API key
provided: sk-proj-****9jkl."). OpenAI masks the middle but not the prefix or the
last four characters, and another provider may not mask it at all, so the Codex
texts that carry provider errors — turn errors, retry warnings, `warning`
notifications (the WebSocket fallback quotes its 401), a refused `turn/start` —
pass through `redactSecrets` before they reach a record or the log. A crashed
process's stderr goes through the shared `agent.WaitForProcess` path and is not
covered. A process that has been refused needs no restart
once the CLI is signed in: both CLIs read the new credentials on the next turn
(measured on claude 2.1.283 and codex-cli 0.153.0), which is what makes resending
the message enough.

A record may carry `UsageLimit{Agent}` instead: the CLI said the account it runs
as hit its usage limit, which a user answers by switching to another account and
carrying on ([above](#a-session-follows-the-current-profile)). Again only the
structured signal is read — Claude's synthetic notice labelled `rate_limit`, put
on the warning rather than on the failed ending after it, which would report one
limit twice; a Codex `turn/completed` whose error info is `usageLimitExceeded`.
Claude's label is wider than its name: claude 2.1.325 puts it on every 429 it
gave up on, temporary capacity among them, so the marker means "this account's
requests were refused for rate", not "the quota is spent" — a client wording
it must not claim more. The frame's finer `api_error` is not used: the CLI
marks it internal and sets `usage_limit_reached` only when the notice's text
starts with a phrase it knows. Unlike an auth failure, the turn ends as any
other failure.

Both markers carry `ProfileID`: the account the CLI that produced the record
ran as. It is a fact about that moment, so it belongs in the record —
"Events are events, state is state" ([AGENTS.md](../../AGENTS.md)) — and stays
true after the current account changes, which is exactly when the user reads
it. Only the id goes in: a profile's name can change, and the client looks it
up when it draws the record. The adapter cannot know the account, so
`process` stamps it (`stampProfile`, in `handleEvent`, the one place every
event passes on its way to the transcript) from `Process.ProfileID` — the
account the CLI was started as, not the one current when the event arrives.
The field is not `omitempty`: `""` is the default account, and a marker
without the key was recorded before accounts were, its account unknown.

### Session Forking

Forking is two jobs with one interface between them. Pockode does the first
itself: `chat.Client.Fork` copies the source's history into a new session, cut at
the anchor. The second — bringing the *agent's* own memory of that conversation
across — belongs to the agent, and whether it can is the agent's own answer.

**The agent declares what it can do by implementing `agent.SessionForker`, and
everything else reads that declaration through `agent.ForkSupportOf`.** The
capability and the work behind it are one interface: an agent that cannot be
forked implements nothing at all, and one that can cannot promise a capability it
has no code for. There is no way to configure the two halves into disagreeing, so
nothing has to check a declaration against an implementation.

`SessionForker.ForkSupport` then says *where* a fork may be taken from; it never
answers `ForkUnsupported`, which is what `ForkSupportOf` returns when the
interface is absent. Between them they make two `agent.ForkSupport` values:

| `agent.ForkSupport` | What the CLI can reopen | What Pockode does with it |
|---------------------|-------------------------|---------------------------|
| `ForkUnsupported` (`"none"`) | nothing — it cannot reopen an earlier conversation at all | the fork is refused: `chat.Client.Fork` answers `ErrForkUnsupported` before creating anything, and the frontend offers no fork action in such a session at all ([session-fork-ui.md](../session-fork-ui.md#blocked-and-failed)) |
| `ForkFromAnyMessage` (`"any_message"`) | a conversation at a chosen point inside it | forking is offered from any message and can carry the agent's memory from any of them |

**Both agents Pockode ships answer `ForkFromAnyMessage`**, so nothing returns
`ForkUnsupported` today: it is what `ForkSupportOf` answers for an agent that
implements no `SessionForker`, and the refusal path below is what would meet one
if it appeared. Codex reached that value by changing channels, not by the CLI
learning something — its answer used to be `ForkUnsupported`, and the reason was
always the channel Pockode spoke rather than the CLI
([Forking a Thread](#forking-a-thread)).

The type stays a named string rather than a bool even so. The values are
capabilities, not yes and no: an agent able to reopen a whole conversation and
nothing finer would fork from the end of one and from nowhere else, which the
frontend has to tell apart from both of today's values, since it decides which
messages offer the row and what a disabled row says. `codex exec fork` is shaped
that way — it takes a session id and no message selector — so an agent reached
through a channel like that one would need such a value. Collapsing it to a bool
would cost a synchronised frontend-and-backend change to grow it back, since it
goes over the wire.

Nothing on the subject of forking asks *which* agent it is holding: no branch
anywhere in the backend or the frontend compares an agent type to `"codex"` to
decide what a fork may do. The frontend is sent the same declaration (`agent.list`
→ `rpc.AgentInfo.fork_support`) rather than keeping a table of its own, which would
be a second place for the fact to be told from and would disagree the day an agent
learns something new.

(Forking is the only subject settled this way so far. One agent-name branch remains
elsewhere — `ChatPanel` passes `isCodex` down to decide whether a permission
request offers *Always Allow*, and how the card words what it does — which is a
different fact about an agent and would need a capability of its own to express.)

`process.Manager.ForkAgentSession` reaches the interface through a type assertion
and **reports** an agent that does not implement it as an error rather than
shrugging it off. Callers ask `ForkSupport` first, so that branch answers a caller
that skipped the question: a fork whose agent was never consulted is
indistinguishable, from the outside, from one that was consulted and could not
help.

Under `ForkFromAnyMessage`, `carried == false` is still an ordinary answer: the
source may turn out to have nothing worth reopening. It owes the user a
sentence, which `chat.Client` writes into the forked transcript as a
`fork_agent_context_unavailable` warning rather than leave to be discovered. Only
a returned *error* is a failure, and it costs the whole fork: the caller deletes
the half-made session instead of leaving an empty one wearing the source's title.
So does failing to write that warning: it is the only way the user learns the
agent remembers nothing, and the new session has no subscriber yet who could be
told it was lost.

**Why `ForkUnsupported` is a refusal and not a warning.** The Pockode side of such
a fork would work perfectly — the transcript copies like any other. What the user
would get is a session whose agent has never seen the conversation filling its
screen, and no way to continue it; `session.fork` must not claim to do something
it does not do just because half of it succeeded. The frontend blocks it first for
the user's sake, and the backend refuses it because that is the contract.

**What the cut means.** The anchor names the message the user picked, and which
side of it the cut falls on is decided in `chat.Client.Fork` and nowhere else: an
agent message is kept, because the agent had finished saying it; a message the
user sent is dropped, because the fork returns to before they sent it — and
because the agent's own context stopped one message short of it regardless, there
being no anchor recorded for a prompt Pockode sent ([Claude's case](#forking)).
A client sends back the seq it was handed and does no arithmetic on it. An
anchor the user sent with nothing before it leaves no conversation to keep and
is refused, `ErrForkAnchorNoHistory`, rather than producing an empty session
that would answer "forked" to a request that carried nothing across. The reasoning the user
is shown is in [session-fork-ui.md](../session-fork-ui.md#the-rule).

The cut is not snapped to a turn boundary. Cutting mid-turn leaves a last turn
the agent never ended, and no agent ending is invented to tidy it up: the next
agent reads this transcript too, and one claiming the turn finished where it was
cut would lie to it as well as to the user. What the copy does get is the truth
about the fork itself — no process of its own is carrying that turn — so
`chat.Client.Fork` appends `process_ended`, in no turn, when the copy leaves a
turn open (`projection.State.OpenTurn` of the copy's own fold, which reads old
sources through the inference in [Turn Identity](#turn-identity)). The cut
reply reads "Process ended", and the
history agrees with the fork's idle turn state; it is the same record restart
repair would write at the next start anyway ([Restart Repair](#restart-repair)).
A cut between turns gets nothing.

Events the cut left half of go the other way — `agent.TruncateHistory` drops a
tool call whose result fell after the anchor (with the phase records of the
workflow run it launched), and a permission request or a
legacy `ask_user_question` whose answer did. Extending the cut forward to the
answer instead would copy back part of the very turn the user forked away from.
Only an event with an ID to pair on can dangle; one without could not have been
paired before the fork either, so dropping it would remove history the source
still shows.

**A `question_posted` record is deliberately kept**, and it is the one unclosed
pair that must be. A prompt the CLI raised belongs to the process that raised
it, so one the cut leaves open is a call nobody can ever return; a posted
question belongs to the *session*, so one the cut leaves open is a question the
fork inherits with its `request_id` and can still answer
([A fork inherits what was open at the cut](#a-fork-inherits-what-was-open-at-the-cut)).

**The source's current state is not part of the hand-off.** `ForkOptions` carries
the cut history and the directories, and nothing about whether the source has
records after the anchor or a process still writing them. It does not have to:
the agent finds its fork point *inside* `ForkOptions.History`, pinned to a
message, so everything the source adds — during the call or hours later — falls
past that point by construction. An agent that cannot find a point there carries
nothing rather than falling back on the source's momentary state (see [Claude's
case](#forking)).

**A forked session is [activated](#activation) at birth** when the copied records
contain agent output (`agent.HistoryActivatesSession`) — it has a transcript, so
the agent half of its engine selector locks, which is right: that transcript was
produced by that agent. Model and effort stay open, as they are on any other
activated session — those can change mid-conversation, the agent cannot. The cost
is that activation stops implying "a CLI has run for this session" — an inference
[Claude had to be taught to stop making](#forking). Codex never had to learn it:
nothing on its side reads activation, and its recorded state names where the
conversation lives rather than whether one has run, so a fork that has not
launched yet is already indistinguishable from a session that never started
([Thread Recovery](#thread-recovery)).

**A fork inherits the whole engine choice — agent, mode, model and effort** —
rather than starting from the defaults (`FileStore.CreateFork`). The argument for
the agent carries unchanged to the rest: a conversation continued on a different
model is not a continuation of the one that was forked, and a user who tuned a
session before branching off it means the branch to keep that tuning. Inheriting
needs no validation pass, either — the source's values were already checked
against the source's agent ([Session Models](#session-models)), and the fork runs
the same agent.

## One-Shot Requests

Some features want one piece of text from the model and nothing else — drafting a commit message is the first ([git.md](../git.md#drafting-a-commit-message)). An agent offers that by implementing the optional `agent.OneShotRunner`: `RunOneShot(ctx, OneShotRequest{WorkDir, Prompt, Model, Effort, Recorder})` returns the model's answer. `Registry.OneShot` (reached through `worktree.Manager.AgentOneShot`) hands it out by agent type; an agent that does not implement it is refused there, before anything starts.

### How It Differs From a Session

Everything else in this document is about sessions. A one-shot request shares only the binary, the launch path and the model/effort ids with them:

| | Session | One-shot request |
|---|---|---|
| Process | Long-lived, leased, resumed after an idle exit ([Process Management](#process-management)) | Started per request, gone when it answers |
| Channel | claude stream-json in both directions; codex `app-server` | claude `--print` with stream-json output; codex `exec --json` — there is no thread to keep |
| History | Recorded, listed, forkable | A helper session of its own, written by Pockode, when the caller passes a `Recorder` ([Recording a Run](#recording-a-run)) — read-only and not forkable; the CLI keeps none (claude `--no-session-persistence`, codex `--ephemeral`), and nothing reaches `ProcessManager` |
| Tools | The user's, behind the permission mode | None (below) |
| Input | Messages over stdin, one per turn | One prompt on stdin, closed after it — never on the command line: it can run to tens of kilobytes, past what Windows allows a command line (32 KiB) and far past the npm `.cmd` wrapper (8 KiB, and no newlines; see `agent/cmdline.go`) |
| Model, effort | Validated per session ([Session Models](#session-models)) | The same ids, validated by the caller with `session.ValidateEngine`, passed with the same flags a session uses; empty lets the CLI decide |
| Lifetime | Stop, idle timeout, lease expiry | The caller's ctx: when it ends the whole process tree is killed. The caller sets the deadline and owns cancellation — commit drafts take 90 seconds and a cancel RPC ([git.md](../git.md#drafting-a-commit-message)) |

It runs in `WorkDir`, so each CLI still reads the project's own instructions (`CLAUDE.md`, `AGENTS.md`) — a question about the project should be answered with them.

### No Tools

A one-shot prompt is built from project data — a diff, earlier commit messages — and a line in it that reads like an instruction must not get to act on anything. So the contract an implementation owes is: it switches off every tool its CLI lets it switch off, makes whatever is left unable to act, and if the CLI reports a tool call anyway, kills the run there and returns `ErrOneShotToolUse` instead of an answer. Reading the output as it streams is what makes the kill immediate rather than after the run; `agent.RunStream` does that (it is `StartProcess` plus a prompt written to stdin and a callback per stdout line, and kills the tree when the callback errors; an optional `onStart` callback runs between the start and the prompt, and kills the tree unread when it errors).

- **claude** — `--tools ""` removes every built-in tool; `--strict-mcp-config` with no `--mcp-config` drops the MCP servers of the user's and the project's settings, which `--tools` does not cover; `--disable-slash-commands` keeps skills out. Asked to name its tools, the model answers that it has none. `--bare` would go further, but it reads credentials from `ANTHROPIC_API_KEY` alone and so breaks an OAuth sign-in. That leaves the hooks of the user's and the project's settings running (only `--bare` skips them): they are commands the user configured, not something the model can call, but a hook that fires on every session start or stop fires on a one-shot request too. Any `tool_use` or `server_tool_use` block (a tool the API runs itself, such as web search) stops the run.
- **codex** — has no switch that removes all tools. The flags remove what can be removed — the shell (`features.shell_tool=false`), web search, the features that bring tools of their own, and the user's MCP servers via `--ignore-user-config` (MCP servers run outside the sandbox; `-c mcp_servers={}` merges rather than replaces, so it removes nothing) — and make the rest unable to change anything: `--sandbox read-only` with `approval_policy=never` refuses a write without asking anyone. apply_patch, view_image, code-mode exec and the MCP resource readers remain. Any item that is not an answer, reasoning, a CLI warning or the model's own plan (`todo_list`, which writes only into its context and cannot be switched off) counts as a tool call and stops the run. Two gaps are left, and callers have to account for them: calls made inside code mode are not reported as items, so the sandbox — not the check — is what the guarantee rests on; and the sandbox stops writes, not **reads**, so the model can still read any file the user can and quote it into its answer. `--ignore-user-config` costs the user's provider settings and default model (a model the request names is still passed); sign-in lives beside the config, not in it, and is kept. Feature switches go through `-c` rather than `--disable`, which fails the whole run on a feature name the installed version does not know.

The reader fails closed: the fields the check needs (a frame's type, its content blocks' or item's type) are decoded on their own, and a line that is JSON but does not decode into them stops the run as failed rather than being skipped — skipping would let exactly the frame that matters through unread. A line longer than `MaxLineBytes` (8 MiB) is the same case one level down: only its head is left, so `RunStream` stops the run as failed before any reader sees it. The exact flag lists, with the CLI versions they were measured on, are in `agent/claude/oneshot.go` and `agent/codex/oneshot.go`.

### Errors

An implementation returns `*BinaryNotFoundError` (not installed), `*OneShotAuthError` (not signed in — claude's `authentication_failed` frame, codex's `401 Unauthorized` in its turn failure or last error, since `exec` carries none of the structured auth info `app-server` does), `*OneShotFailedError` (the CLI ended without an answer, carrying its own words — read as the helper session records them, claude's through the session parser's error result and codex's redacted, so the caller and the helper session say the same — or the tail of its stderr, kept to 16 KiB; or it printed a line too large to read), `ErrOneShotToolUse`, or `ctx.Err()`. What an empty answer means is the caller's to decide.

### Recording a Run

A call is meant to leave a helper session behind ([helper-sessions.md](../helper-sessions.md)), and the recording is built so that a one-shot reader only has to supply what is specific to its agent.

**The seam.** `OneShotRequest.Recorder` is an `agent.OneShotRecorder`; a nil one runs the call unrecorded. A runner calls `StartRecording(ctx, OneShotRun{AgentType, ProfileID, Prompt, Model, Effort})` from `RunStream`'s `onStart` — the CLI has started, so the binary was found and the profile launched, and has not been handed the prompt, so nothing has been spent. If the recording cannot start, the run is killed there and the caller gets that error: a call whose record cannot be kept is not made, rather than made silently unrecorded (`git.commit.draft` answers it as an internal error). Through the returned `agent.OneShotRecording` the runner then hands over every event (`Record`), every usage report (`AddUsage`), and last, from a `defer`, the error it returns (`End`). The feature picks the recorder: `process.Manager.HelperRecorder(feature)` — `git.commit.draft` passes the worktree's, with `session.HelperCommitDraft`.

**Claude** (`agent/claude/oneshot.go`, `oneShotReader`) feeds each stdout line through the session's own `parseLine`, `usageObserver` and `thinkingClock`, with per-run trackers as `streamOutput` builds per process, before its tool check — so the tool call a run is stopped on is already in the history. It does so whether or not the run is recorded, because the parser's ending is also the reader's verdict on an auth refusal (`authFailureTracker`, retries included): the caller's `OneShotAuthError` and the history's `auth_failed` turn come from one decision, and a failure's words from the same `errorMessage`. The usage observer reports to the recording instead of `StartOptions.OnUsage`, which is how `total_cost_usd` and `modelUsage` reach the session's `usage`. Control requests never come without `--input-format stream-json`; the refusal callbacks only log one that did. **Codex** (`agent/codex/oneshot.go`, `oneShotReader`; the mapping in `oneshot_record.go`) cannot reuse its session parser: `exec --json` is not the `app-server` protocol — snake_case items, no turn id, no deltas. So each event is mapped onto the records `handleItemStarted` / `handleItemCompleted` write for the same thing, again before the tool check: `agent_message` → text, `reasoning` → thinking (its summary — the one-shot asks for `model_reasoning_summary=auto` as a session does — timed from the item's first sighting when exec reports one), an `error` item → a warning, `todo_list` → a plan record per change of the list (exec repeats it unchanged on completion), and a tool item → the call a session records under Pockode's name (`Bash`, `Edit`, `server:tool`, `WebSearch`; an unknown type under its own name with the item as input). A top-level `error` is a `stream_error` warning once something other than its own failure follows it — exec repeats a fatal error as one right before `turn.failed`, and a session shows only the errors its turn survives — `turn.failed` is an error ending the turn, `turn.completed` the done — a `401 Unauthorized` in either of the first two marks it an auth refusal, the same test the caller's `OneShotAuthError` is decided by, and both are redacted (`redactSecrets`) before either sees them. `turn.completed`'s `usage` is the run's totals, normalized as `codexTokenUsage` normalizes a session's (cached input taken out); no cost and no context figures, which exec does not report.

**The writing side.** `process.Manager.StartHelper` creates the session (`session.Store.CreateHelper`) and writes the prompt as a `system` message that opens its one turn; the returned `process.HelperRun` takes the CLI's events (`Record`), its usage (`AddUsage`) and the call's error (`End`). Everything is written through the worktree's `chatstream.Sequencer`, the same path a session's process writes through, so a client watching the session sees the run live, and turns are tagged the same way. `Record` translates an event as `Process.handleEvent` does (`turnInputFor`, `stampProfile`), leaving out the page and work tool stamping a run with no tools never needs. Events handed over after `End` are dropped: a closed `Process` drops them too (`acceptsTurnInput`), for the same reason. It leaves out the process-state announcement, which is what would mark the session unread, and the turn listeners, since no work and no reviewer watches a helper's turn.

`End` writes the failure only when the history does not hold it already: a CLI that reported its own failure has ended the turn in its own words. A turn the CLI ended as interrupted (an error result with an abort `terminal_reason`) does not count: an interruption carries no reason, so the caller's error follows it as a warning. Cancellation and timeout are written as a warning and abort the turn, because the run was taken away rather than failing; one that lands after the CLI's result leaves that turn as the CLI ended it, with the warning after it. A failure the CLI did not report in a turn it ended — the reader's verdict, not the CLI's — is likewise a warning after the turn, keeping its auth failure so a sign-in is still offered. Every run then ends with `process_ended`, since its CLI is gone. That also keeps the restart repair (`session.FileStore`) from writing one later for a finished helper.

The session is created only once the CLI has started. A call refused before then spent nothing, so it records nothing.

## History Records and Live Events

An event is serialized as an `agent.Wire`, and every `Wire` is exactly one of
two kinds:
- **`agent.Record`** — one line of `history.jsonl`, which a client never
  receives as such: pages and live updates carry the projection's items it is
  folded into ([agent-chat.md](../agent-chat.md#live-updates)). One struct per record type
  (`TextRecord`, `ToolCallRecord`, … and the read-only legacy
  `AskUserQuestionRecord` / `QuestionResponseRecord`), each holding only that
  type's fields.
- **`agent.LiveEvent`** — broadcast and never stored: `ToolActivityLiveEvent`
  and `ThinkingDeltaLiveEvent`. `session.Store.AppendToHistory` takes a
  `session.HistoryRecord`, which `Record` embeds and a live event does not
  implement, so storing either of them does not compile.

`agent.WireTypes` is the one list of every type an event can be serialized as;
the decoder table is built from it, and so are the web client's types.

The discriminator `type` is not a field: each type's `MarshalJSON` writes it
first, from the type itself, so a value cannot be serialized under a type that
is not its own. `agent.DecodeRecord` reads a history line back as the record its
`type` names, and readers switch on the concrete type — a field a record type
does not have cannot be read off it. Fields keep the order and tags the single
flat struct these replaced had, so the JSON is byte-for-byte what it was: a
server from before the split reads what this one writes, and the other way
round. `agent/history_compat_test.go` freezes that flat struct
(`legacyEventRecord`) and holds every type in `WireTypes` to it.

**A history page is not made of these types.** It carries the history
projection's items ([agent-chat.md](../agent-chat.md#history-paging)), which
are built from records decoded through them: a field a record type has no name
for — one a newer server wrote — does not reach a page served by this build.
The types are the source of truth for what Pockode *writes* and for what Go
reads back.

Every moment on a record (`AskedAt`, `ResolvedAt`, `ObservedAt`) is a pointer,
and that is not a style choice: `omitempty` does nothing for a struct, so a
plain `time.Time` would put `"asked_at":"0001-01-01T00:00:00Z"` on every record
that has none.

`ProviderMessageID` is the agent's own id for the piece of its conversation this
event was parsed out of. It is a fact the event arrived with rather than Pockode
state, which is why it lives on the record. It exists so a fork can name its cut
point in the agent's own terms ([Session Forking](#session-forking)): `HistorySeq`
means nothing to a CLI, and one piece of an agent's conversation can produce
several records here, so position cannot be recovered from the records either.
Only the record types parsed out of the agent's own conversation carry it
(`text`, `thinking`, `tool_call`, `tool_result`, `plan`); it is empty on those
for agents that expose no ids, and for every record written
before the field existed — which is why every reader treats it as optional rather
than assuming it.

**A subagent's records carry none.** Both CLIs keep a subagent's conversation
apart from the main one — Claude writes it to a sidechain transcript of its own
(`<session>/subagents/agent-<id>.jsonl`, measured on 2.1.286; the frame uuids
appear there and nowhere in the main transcript), Codex runs it as a thread of
its own — so its ids name nothing `--resume-session-at` or `lastTurnId` can find.
A fork cut inside a subagent's run therefore walks back past them to the last
main-conversation record the cut keeps — for a subagent running inside its call
whatever preceded that call, since the call itself is dropped with its result
after the cut; for a backgrounded one, whose placeholder result came at once,
whatever the main agent went on to do meanwhile — which is a point the main
conversation can be reopened at.

`ParentToolUseID` is what marks those records: the subagent call (Claude's
`Task` / `Agent`, Codex's spawn) a `text`, `thinking`, `tool_call`,
`tool_result` or `plan` record was produced inside. It has to be a field because position cannot say it: a
backgrounded Claude subagent writes between the main agent's own lines, and a
Codex subagent's items arrive interleaved with the parent thread's. A subagent's
subagent names the call that spawned *it*, so the field nests — when the CLI
streams that depth at all: on claude 2.1.330 a nested subagent's own steps
never reached the stream live (the outer subagent's row counted the nested call
and its own Read; the nested row had no steps), so a nested row without children
is what the CLI sent, not a filing fault. What it names may
not be loaded — an earlier history page, or a call a fork cut dropped because
its result fell after the cut — and a client that cannot find it shows the
record where it sits. Claude
reads it off the frame's own `parent_tool_use_id`; Codex derives it, see
[Subagent threads](#subagent-threads).

**What the id names is each agent's own business**, since only that agent ever
reads it back: whatever anchor it accepts for reopening a conversation is what
belongs here. Claude stores a transcript message's `uuid`, the anchor
`--resume-session-at` takes; Codex stores a turn id, the anchor `thread/fork`'s
`lastTurnId` takes. So the field says *message* while the granularity does not
have to be one, and the consequences of the coarser grain are Codex's to state
([Forking a Thread](#forking-a-thread)). The search for the last record carrying
one is shared — `agent.LastProviderMessageID` — because skipping the trailing
records Pockode wrote itself is the same job for both.

`OriginToolUseID` is the earlier call a `tool_call` record is *about*, for the
one call whose input cannot name it: Claude's `TaskOutput` identifies the task it
reads by the CLI's own `task_id`, and only this process holds the map from that
to a `tool_use_id` ([The Task Lifecycle](#the-task-lifecycle)). Empty whenever it
could not be resolved, which is ordinary rather than a failure — a fetch made
after its task settled has no answer, and never will.

`IsError` is best-effort and is only ever set from what the CLI itself reports —
Claude's `is_error` on a `tool_result` block, and the `status` Codex puts on a
finished thread item. It is never inferred from the result text: a wrong "failed"
badge is worse than no badge, so a CLI that stays silent leaves the call looking
successful.

`Contents` holds a tool result that is not prose, cut into ordered blocks; it
and `ToolResult` are the same field in two shapes and never both set. See
[Content Blocks and Attachments](#content-blocks-and-attachments).

`subtype` is on the three record types that have kinds, and on each it means
the same thing — which kind of that record this one is — from a set of values
that is that type's alone. Each set is a Go type of its own, so neither the
server nor the generated client can put one record's kind on another:

| Record | Go type | Values |
|--------|---------|--------|
| `tool_call` | `ToolCallSubtype` | `resumed`: an earlier call announced again because its work started again |
| `tool_result` | `ToolResultSubtype` | `background_started` for the placeholder a backgrounded call handed back, `background_result` for the outcome the CLI reported afterwards, `background_lost` for the one Pockode wrote when the process died with the work still running ([tool-call-model.md](../tool-call-model.md#background-lives-on-tool_result-twice)) |
| `message` | `MessageSubtype` | which prompt a system-origin message is; the values are declared by the packages that send them (`work.MessageSubtype*`, `permreview`) |

An ordinary call, result or user message carries none. The key stays one key
rather than three: the sets never meet on one record, so a reader always knows
which set it is reading from the record's `type`. Renaming it per type would
also mean writing `subtype` beside the new key on every record, forever, because
a downgraded server reads only `subtype` — which would add a key and remove no
overloading.

`duration_ms` is one key for the same reason. On a `tool_result` it is what the
CLI reported; on a `thinking` record the server measured it live. Both say how
long the thing the record describes took, and which one measured it is fixed by
the record's type, so a reader never has to tell the two apart on one record.

`DurationMs` and `ExitCode` are what a CLI reported about a finished call as
figures, and are never inferred from arrival times, which would be wrong on
replay. Codex reports both on commands and MCP calls.

Claude reports no exit code as a figure: on a failure its `tool_use_result` is
only the string `"Error: "` plus the result text. That text is the one place the
code is. A failed `Bash` result's first line is `Exit code N` (measured on
2.1.330), and the adapter reads it there (`reportedExitCode`,
`tool_exit_code.go`). It does so only for `Bash`, only when `is_error` is set,
and only when the first line matches `^Exit code (-?\d+)$` exactly. Anything
else gets no `ExitCode`: a refused call (`<tool_use_error>`), a denial, or a
line in other words. A row without a code is better than a row with a wrong
one. The result text stays verbatim, that line included. A Claude command that
succeeded has no `ExitCode`, because the CLI does not say how it exited.

Claude reports a duration only for a few tools, in the frame's
`tool_use_result`: a subagent's `totalDurationMs` (`Agent`, formerly `Task`),
`WebFetch`'s `durationMs` and `WebSearch`'s `durationSeconds` (measured on
2.1.330). Each key is read only for the tool it belongs to, which is why the
adapter keeps each open call's tool name (`toolCallNames`): an MCP tool's
structured output can hold a `durationMs` that is that server's data, not a
measurement of the call. It is read only from a frame holding one
`tool_result`, since `tool_use_result` is one per frame, and never onto a
`background_started` placeholder. A backgrounded task's duration comes with its
outcome instead: `task_notification`'s `usage.duration_ms`, an optional field,
is the `background_result`'s `DurationMs`.

`Subagent` is the same kind of fact about a subagent's call, on its
`tool_result`: `agent_id`, `agent_type`, `tool_uses`, `total_tokens` — who ran
and what it did, as of that result (its duration is `DurationMs`, where every
call's is). Claude's hand-back carries them in `tool_use_result` as `agentId`,
`agentType`, `totalToolUseCount` and `totalTokens` (2.1.330, which no longer
writes the `agentId:` and `<usage>` lines into the result text). A backgrounded
subagent's placeholder names only `agent_id`; its `background_result` carries
the whole report, from `task_notification`'s `usage` plus the type and id the
adapter kept from `task_started` and the placeholder. While it runs, the same
counters travel live as `subagent_progress` on `tool_activity` (`tool_uses`,
`total_tokens`, `last_tool_name`), which is never recorded; the chat watcher
keeps the newest for a mid-run subscriber in the call's live stream
(`streams.tools[…].subagent_progress`, [agent-chat.md](../agent-chat.md#live-updates)).
Live and final are the CLI's one counter both times — a subagent that made
three calls reported `tool_uses` 1, 2, 3 live and 3 on its notification and its
hand-back — kept as the engine's own account; which number a row draws is the
row's decision ([tool-call-ui.md](../tool-call-ui.md#what-is-measured-and-where-each-figure-comes-from)). `tool_uses` counts the
one call it came with, so a resumed subagent's counts only the resume's calls.
`total_tokens` is the subagent's context at its last request (that request's
input, cache and output tokens; measured equal on 2.1.330), not what the run
spent. The counts are pointers: 0 is a figure, absent means the CLI did not say. Only a
`local_agent` task (or one with a `subagent_type`) forwards them; the same
`usage` on any other task would read as an agent's work. Codex fills the same
fields from a child thread's own frames, with no tool-use count and no live
progress ([Subagent threads](#subagent-threads)).

Arrival times are
recorded separately, as what they are: `ObservedAt` is when the server saw a
`tool_call`, `tool_result`, `permission_response`, `done`, `interrupted`,
`process_ended`, `error`, `message_ingested` or `peer_message` arrive (or wrote
one it synthesized), stamped once where the event enters a session (`agent.ObserveAt`,
called by `process.Process` for the agent's events and by `chat.Client` for a
permission answer) so the stored and
the broadcast record carry the same moment. A `message` record carries one too,
minted once in `chat.Client.sendEvent` and handed to `process.Process.SendMessage`
as the prompt's moment, so a turn the message opens has `TurnState.OpenedAt`
equal to the record's stamp — the tail line's clock and the reply's settled
span ([tool-call-ui.md](../tool-call-ui.md#where-the-duration-comes-from)) start
together; the sender reads it off the same record, which it is sent like
every other subscriber. It is Pockode's clock, never the
CLI's: a call is measured from when it could start (its `tool_call`, or the
answer that let it run) to the `tool_result` that settled it, and one replayed
while still running is counted against the `server_time` reading
`chat.messages.subscribe`, `chat.messages.history` and `session_view.history`
reply with, so the phone's clock never has to agree with the server's. The
turn-ending records say when a turn or process ended, not when a call still open
in it finished. It is absent wherever no honest moment exists — a `background_lost`
result and the `process_ended` a restarted server writes for a run nobody saw
end are both written long after the fact — and a fork's copied records keep
theirs. `HTMLPage` is the
id (`p3`) of the page a successful `html_render` or `html_edit` stored, on that
call's `tool_result` and nowhere else; no CLI reports it — the server stamps it
on the way in, because the MCP call that stores the page never learns the CLI's
tool call id, so the id is matched up from the result's text
([work-system.md](work-system.md#rendering-tool)). `WorkRef` is the work a
successful Pockode work tool call acted on — `{id, type, title}` as of the call,
and no status — stamped the same way, by `process.workCalls`
([tool-call-model.md](../tool-call-model.md#a-call-on-pockodes-own-work)). `Activity` and
`OutputDelta` belong to `tool_activity`, a live event that is broadcast and never
stored (`ToolActivityLiveEvent`), as do `SubagentProgress` and
`WorkflowProgress`. A `workflow_phase` record is one phase of a workflow run and
its agents ([Workflow Runs](#workflow-runs)).

A `thinking` record keeps its text in `Content`, beside `FullReasoning` and
`Redacted`, and its `DurationMs` is the one Pockode measured rather than one a CLI
reported, for Claude ([Thinking](#thinking)). `ContentDelta` and
`FullReasoningDelta` belong to `thinking_delta`, which, like `tool_activity`, is
never stored.

### The client's copy is generated

`server/agent/wirets` walks `WireTypes` and writes
`web/src/types/wire.generated.ts`: one interface per record and live event,
the `HistoryRecord` / `LiveEvent` unions that keep the two kinds apart, and
every type they reach. It derives the JSON the way `encoding/json` does —
exported fields, tags, `omitempty` as an optional field, an embedded struct
flattened — and adds the two things reflection cannot see: the `type`
discriminator, from `Type()`, and from the package's Go source the doc
comments and, for a named string type, the union of its constants. Those
constants may be declared in any package of the module, as
`agent.MessageSubtype`'s are: the type sits beside the record, and the packages
that send each kind of system message (`work`, `permreview`) declare the values,
because they are the ones that know what each is for. The generator scans the
module once and adds them after the type's own, from every file whatever its
build constraint — a value only one platform sends is still one the client
receives.

It refuses what it cannot describe faithfully rather than guess: a nested type
with a `MarshalJSON` of its own, an interface field, a map with non-string
keys, two fields written under one name (or a field under the discriminator's),
a name that is not a plain identifier, a generic type, a type declared twice
(per platform), a value two constants of one type share, and a constant it
could not file under its type's union — one whose value is not a string
literal, one declared through an alias (the type's own package's or a
function's), one in a package that dot-imports the type's, or one through an
import of a directory whose files name two packages — which would otherwise
drop out of the union unnoticed. A constant declared inside a function counts,
unless the function declares a type of that name of its own. Anything outside
this module (other than `time.Time` and `json.RawMessage`) is refused too —
there is no source to read.
`TestGeneratedMatchesMarshaledKeys` holds the output to `encoding/json` itself:
every wire type, filled in to its last field and marshalled, writes exactly the
keys its interface declares.

The file is checked in so the web build needs no Go, and
`TestGeneratedFileIsCurrent` fails when it is not what the Go types produce
now. The Server workflow runs on a change to the file as well as to `server/`,
and runs this test with `-count=1`: the test cache it restores does not watch a
file outside the module, so a hand edit alone would otherwise replay an old
pass. Regenerate with
`cd server && UPDATE_WIRE_TYPES=1 go test ./agent/wirets`, then type-check the
web client: what stops compiling is what the change asks of it. The client no
longer reads records themselves — it is sent the projection's items
([agent-chat.md](../agent-chat.md#history-paging)) — so what it takes from this
file is the payloads those items nest (an answer, a permission update, an
account mark); the page, update and delta shapes around them are hand-written
in `web/src/types/chatItems.ts`, mirroring `server/projection`, which this
generator does not cover. A field added to an item has to be added there by
hand.

The generated types say what this server writes, not what every line on disk
holds: a record from an older build may lack a field the type requires
(`profile_id` on an account mark) or carry a value no constant names
(`origin: "work"`), and a value the server hands through from a CLI unchecked —
a plan step's status, a permission suggestion — may be one no constant names
either. The projection normalizes the legacy shapes as it reads history, and
the client's transcript (`web/src/lib/transcript.ts`) still checks closed sets
as it reads items rather than trusting them.

## Content Blocks and Attachments

A tool result is not always prose. Reading an image answers with the image,
reading a PDF with a line of text and the document, an MCP tool with its report
and its screenshot in one array, a tool search with the names it found. So
`ToolResultEvent` carries either prose or an ordered list of
`agent.ContentBlock` (`agent/content.go`), and a result that is nothing but
prose still carries no blocks at all — the shape that has always been on the
wire stays the shape, and every history record written before blocks existed
loads unchanged.

Blocks are built one element at a time (`agent/claude/tool_result.go`). Deciding
the whole array's fate from a single element in it is what the parser used to
do — an array holding an `image` block became an `image_not_supported` warning
and nothing else — and it cost everything beside that element: the MCP tool's
prose, its resource links and its audio notice all disappeared with the
screenshot, and the warning left behind carried no `tool_use_id`, so it could
not even be shown against the call that produced it. An element of a kind nobody
has seen yet is now passed through as its own raw JSON instead, which keeps it
visible in the transcript without letting it take its neighbours down. History
written before this keeps the warnings it recorded, and they replay as the
warnings they are — nothing rewrites a transcript to say what would be said
today.

### One Route to the Bytes

The two agents hand over different things. Claude delivers the content itself,
base64 inside the frame. Codex delivers a path, regularly one outside the work
directory ([Codex Event Mapping](#codex-event-mapping)). That difference is
settled in the parsers and nowhere above them: Codex's file is read when its
`imageView` item completes and stored where Claude's inline content is stored,
so a block has one field naming its content (`AttachmentID`) and a client has
one way to fetch it. `Path` is description — which file was looked at, and
whether the UI can offer to open it in the Files tab — and it is not the route
to the bytes while there are stored bytes to reach. A block may well carry
both; the path being present says nothing about where the content comes from.
(The one time the path is read for content is when there is no stored content to
read and the reason is `unavailable`; see
[the table below](#what-is-kept-and-what-is-only-described).)

The alternative was to let the client understand both shapes, which buys two
loaders, two sets of failure wording and two click behaviours for what the user
sees as one image.

### Why the Bytes Are Not in the Event

A record is written whole into `history.jsonl` and replayed with every
page of scrollback. One image Claude hands over is around half a megabyte, so a
session with a dozen screenshots in it would carry megabytes of base64 in every
page, forever, for images the reader has already seen. The content is therefore
written once into `sessions/<sessionID>/attachments/`, addressed by its own
sha256, and the record keeps the id alone — a record carrying an image measures
under half a kilobyte.

The id keeps the original file's extension where it had one that names the
content (`contents.ImageExtension`). That is not decoration: the read side types
an attachment by sniffing it again, and SVG, AVIF, HEIC and TIFF cannot be named
from their bytes, so under a bare hash they would come back as plain text or as
an unnamed binary — stored perfectly well and impossible to draw. Every other
format sniffs, and its id is the hash alone.

Transport was never the constraint. The Claude parser used to carry a comment
deferring images until a "10 MB HTTP relay limit" lifted; that ceiling belonged
to a relay transport which packed a whole request into one WebSocket message and
has since been replaced, and today's relay lowers no limit at all
([file.md](../file.md#transfer)). Nor is one JSON-RPC message: a raster image's
bytes are read back over HTTP ([Reading It Back](#reading-it-back)), so the
ceiling that applies is the image preview's, `contents.MaxImageSize` (20 MiB,
the one every raster image is drawn up to, wherever it came from —
[file.md](../file.md#operations)). It is not the store's: a user's upload may be
far larger (`attachments.MaxSize`, 512 MiB), but these images are kept only to be
drawn, and no client draws one past the preview ceiling. For Codex it also
bounds memory, since its file is read in whole (to one byte past the ceiling);
Claude's are bounded before that by the stdout line they arrive on,
`agent.MaxLineBytes` (8 MiB of base64, about 6 MiB of image —
[Graceful Degradation](#graceful-degradation)), and in practice sit far under
both ceilings: claude re-encodes anything large as JPEG
before handing it over, and measured against claude 2.1.263 an 18 MB PNG arrived
as 591 KB of base64, with ~650 KB the largest seen from any input. The cost was
always the writing down, not the sending.

### What Is Kept, and What Is Only Described

A block with no content behind it still describes what the agent produced, and
says why it is empty in `contents.OmitReason` — the same vocabulary the file
namespace omits with, so one client code path renders both:

| Case | `omitted` | Why |
|------|-----------|-----|
| A raster image within `contents.MaxImageSize` (20 MiB); a Codex SVG within `contents.MaxFileSize` (2 MiB) | — | stored; this is the whole point |
| A PDF or other non-image | `binary` | the UI lists it rather than rendering it, and the read that produced it names the file on disk in the text block beside it, so half a megabyte of base64 would buy nothing. The file namespace omits non-image binaries for the same reason. On the Codex side this is also the boundary of the copy: the event says the file is an image and the path is the agent's, so what does not sniff as one is described where it lies rather than copied in on the strength of that claim |
| An image over its ceiling | `too_large` (+ `limit`) | a raster image is held to what a client can be shown; an SVG is read back as text in one JSON-RPC message, which refuses past 2 MiB, so storing more would keep bytes no client can be shown |
| Content that could not be read, decoded or stored; a path the server cannot use | `unavailable` | there is nothing to keep |
| An image in a workflow agent's record ([why](#reading-a-workflow-agents-record)) | `not_loaded` | described with the part, and fetched by its `record_image` when somebody opens it |
| A file the agent only named and Pockode deliberately did not read — a background task's log | `not_fetched` | nothing was attempted. The answer to that call is the prose beside the block, and the log can be arbitrarily large; the path is how it is still reached. A client draws such a block as a reference line in the body rather than as an attachment ([tool-call-ui.md](../tool-call-ui.md#the-body-problems-2-and-3)) |

Of the three reasons that report a failed attempt, `unavailable` is the one a
client may get past. The other two are statements about the content — the same
ceiling and the same refusal would come back from any route — while this one
says only that the server could not keep it, so a block naming a file still in
the work directory is read through `file.get` instead and the image appears
after all. Claude's blocks carry no path of their own, but the call that produced
one does, and its `file_path` is that file: the client fills it in for a lone
file block, which is also what gives a Claude read the file name and the way over
to the Files tab that a Codex read of the same file has. Two conditions on that,
both about not stating something untrue: only a `Read`, whose contract is that the result *is* what is
in `file_path` — plenty of other tools take a path and answer with something
else, and a chart drawn from a CSV is not the CSV — and only when the result
holds exactly one file block, since one path cannot say which of several files
it belongs to (`web/src/lib/contentBlocks.ts`).

Width and height are read from the delivered bytes' own header rather than from
the `tool_use_result` field Claude sends alongside: that field is one per frame
and a frame may carry several file blocks, so it cannot be attributed, and it is
not part of any published shape. They travel with the block so a client can hold
an image's space before the image arrives — without them, paging back through a
transcript re-lays-out under the reader as each one loads.

### Lifetime, and What a Fork Does

A store is the pair `(DataDir, SessionID)` resolved into a directory
(`attachments.NewStore`, and `attachments.Dir` for the read side, which resolves
the same directory without holding a store). Nothing else is state, and the rest
of the lifetime falls out of that. The directory is created on the first write,
so a session that is never handed content costs nothing. A session started
without a data directory to keep anything in gets the zero value, which fails
the write instead of returning an id that resolves to nothing, and the block
then says `unavailable` like any other content that could not be kept.

It also means the store is derived rather than carried, which is what makes a
restart a non-event. The subprocess is restarted for a model change, an effort
change and a resume ([Session Models](#session-models)), and every new process
builds the store from the same session id, so it writes into the same directory:
images from before the restart still resolve, and an image delivered a second
time content-addresses onto the file already there.

Deletion needs no step at all, for the same reason: the attachments are inside
the session's directory, so `session.FileStore.Delete` takes them with it and
there is no separate collector to get wrong. Forking needs one deliberate step
to keep that true (`attachments.Clone`, called from `FileStore.CreateFork`). A
fork copies the source's history records verbatim, and those records name
content by id alone — so without cloning, every image in the fork would resolve
into the *source's* directory and vanish the day that session was deleted. The clone hard-links rather than copies — the content
is immutable and addressed by its own hash, so the bytes outlive whichever
session is deleted first and are freed when the last one naming them goes — and
a clone that fails warns rather than aborting the fork, because a fork missing
its images is still the conversation the user asked for. The pages an agent
drew live beside them under the session's directory and are deleted and forked
the same way (`htmlpage.Clone`, also from `CreateFork`, also warning rather than
aborting), except that a fork takes only the pages up to the highest its copied
history names, and keeps numbering past the source's
([why](work-system.md#rendering-tool)).

### Reading It Back

`attachment.get` (`ws/rpc_attachment.go`) takes a session id and an attachment
id and answers with the same `contents.FileContent` that `file.get` answers
with — MIME sniffed from the bytes, `encoding: "http"` for media, text
for content that is text, omitted with a reason for the rest — so a client
renders an attachment through the file viewer's existing code path instead of a
second one built to say the same things.

The description and the bytes take different routes. The description is a
WebSocket method, small and answered in the shape every other viewer already
reads. A raster image's description carries `raw_path`, a [raw
capability](authentication.md#raw-capabilities-urls-a-browser-element-loads-by-itself)
URL on the session's attachment store with the id as its path, and an `<img>`
loads the bytes from it, as the file viewer loads a workspace image, because
an image of megabytes in one JSON-RPC message would hold up every other
message behind it ([file.md](../file.md#loading-image-bytes)). One capability
covers the whole store, so a transcript of dozens of images costs one.

Two things confine it, and the raw endpoint applies both the same way. The
session id is checked against this worktree's own sessions before it is allowed
to pick a directory — it selects the path, so an unknown one must not become
one — and the attachment id goes through `attachments.Resolve`: a bare file
name the store could have handed out, a regular file, never a path or a lock
file. One check for both routes, so an id one side describes is always one the
other serves. An attachment that no longer exists is an error reply, the same
as a missing file is on `file.get`.

### Why This Is Not the File Namespace

The two routes look alike from the client — both answer with a
`contents.FileContent`, and the same viewer draws either — and they are kept
apart because of what each one lets a request name.

The file namespace addresses a file by a path relative to the work directory,
and `contents.ValidatePath` refuses absolute paths and `../`
([file.md](../file.md#security)). Everything reachable through `file.get`, the
download endpoint, the tree and search is therefore something the user could
have browsed to. What an agent looks at is routinely not: Codex's `view_image`
reads a screenshot out of `/tmp` as readily as out of the project, and Claude
hands over content that was never a file on this machine at all. So the
namespace cannot serve these, and the way to make it able to — letting a path
be absolute — would turn every authenticated client into a reader of the whole
filesystem for the sake of one image, in a validation shared by the writes and
the deletes as well. Merging costs the containment of the file namespace and
buys nothing, because the bytes have already been read by then.

The bytes are secured on this side of the boundary instead. Codex's file is read
once, at the moment the item reports it, by the server acting with the reach the
agent already had; Claude's content was never on disk and arrives in hand. Both
end up in the session's directory, and what a client is given afterwards is an
id into that one directory. The path travels beside it as description — which
file was looked at, and whether the Files tab can offer to open it — and is
never a route to content ([One Route to the Bytes](#one-route-to-the-bytes)).

The split holds on the other side too. A path names something that can change
under the client, so a cache entry held under one is dropped when the Files tab
writes, creates or deletes; an id names bytes that cannot change, so an
attachment's entry is never invalidated by anything
(`web/src/hooks/useAttachmentContent.ts` — which is also why a block that has
only a path shares the Files tab's entry instead of getting one of its own).
Saving an attachment does not reach the HTTP download route either, since there
is no path to ask it with: the [media viewer](../media-viewer.md)'s Save writes
a raster image from the `raw_path` the thumbnail loaded, streamed to disk
by the browser, and an SVG's text back out of its data URL
([media-viewer.md](../media-viewer.md#saving)); an audio or video
attachment is streamed from a raw capability that names it by session and id
([file.md](../file.md#downloading)).

The one crossing is the `unavailable` fallback above, where a block naming a
file that *is* in the work directory is read through `file.get`. That direction
is fine precisely because it is the ordinary one — a work-directory-relative
path, validated as every other file read is.

### Files the User Sends

The store also holds the other direction: files a user sends *to* the agent — a
screenshot from a phone, a PDF, a log. They arrive in two steps, because a photo
is megabytes and the WebSocket carries one message at a time:

1. `POST /api/chat/attachments` stores each file in the session's store and
   answers with its id ([file.md](../file.md#transfer)). The id keeps the
   original extension (`attachments.UploadExtension`): unlike content an agent
   delivered, these are read back by the agent's own tools, and claude's Read
   decides by extension whether a file is a PDF or an image. The read side
   needs it too: a voice memo's container sniffs as video, and only its `.m4a`
   says it is audio ([file.md](../file.md#operations)).
2. `chat.message` names them in `attachments: [{id, name}]`. The handler
   resolves every id inside that session's directory before anything is sent
   (`chat.ResolveAttachments` — an id is a bare name, never a path) and
   describes each from the stored bytes: MIME, size and, for an image, its
   dimensions. One bad id refuses the whole message. Files are refused beside
   `answering`, for the reason content is.

The message record carries those descriptions as `attachments`, a list of the
same `FileBlock` a tool result's file uses, so a client draws both with one
code path and fetches either through `attachment.get`. The record names files
by id only: the path on this machine is handed to the agent and nowhere else.
The sender reads the descriptions off that record too; the `chat.message`
reply carries nothing.

What the agent is handed is each adapter's business, decided at delivery:

| | Image (PNG, JPEG, GIF, WebP) | Anything else |
|--|--|--|
| claude | An `image` content block, base64, beside the text block of the stream-json user message — when the API will take it: at most 5 MB of base64, both sides readable and within 8000 px (an image whose dimensions the server cannot read goes by path), no more than 20 images and 15 MiB inline per message. Anything else goes by path, and claude's Read scales it down. The limits are strict because a refused image block stays in claude's own transcript and is re-sent with every later turn | A note appended to the prompt text listing each file's name, type, size and absolute path, for the model to read with its tools |
| codex | A `localImage` input item naming the stored file; codex reads it itself. One over `contents.MaxImageSize` (20 MiB) goes by path instead: codex decodes a `localImage` whole, and an attachment may be far larger than any image it is meant for | The same note in the `text` item |

A message may be files alone; neither adapter then sends an empty text block,
which the API refuses. A message with neither text, files nor answers is
refused.

claude asks before reading outside its working directories, so it is launched
with the session's attachment directory as an `--add-dir` (created at launch,
since the flag is read once and an upload can arrive while the process runs).
Without it every file sent by path would raise a permission request, and a work
running unattended would stall on one.

Every read Pockode makes of the files comes before the message is recorded, the
session is marked started or a turn opens, so a file that fails one refuses the
message whole and leaves any running turn alone. `chat.ResolveAttachments` opens
each file to describe it. An adapter that sends content inline then reads it
through `agent.AttachmentLoader`, which `chat.Client` calls ahead of the record;
claude implements it, and its `SendMessage` touches no file. Reading there
instead would fail with the turn already open and nothing to end it. codex hands
over paths only and has no loader. A file the store does not have is
`chat.ErrAttachmentNotFound`; one that is there but cannot be read is
`chat.ErrAttachmentUnreadable`. Both are answered `InvalidParams`, on which the
web client puts the text and files back in the composer with the reason (the
text only if nothing new was typed there); the second is also logged as an
error, being the server's fault.

A known limit of the path note: it names files by their absolute path, and that
text becomes part of claude's own transcript. A forked claude session resumes
that transcript, so an earlier message still points into the *source* session's
directory, which the fork's `--add-dir` does not cover — re-reading such a file
raises a permission request, and fails once the source is deleted, although
`attachments.Clone` gave the fork its own copy under the same id. Files sent
after the fork are unaffected.

The capability is declared, not assumed: an agent session that can deliver
files implements `agent.AttachmentReceiver`, and `chat.Client` refuses a
message carrying files to one that does not (`chat.ErrAttachmentsUnsupported`,
`InvalidParams`) before anything is recorded. Sending it without them would
have the agent answer a screenshot it never saw, with nothing on the screen to
say so. Both CLIs Pockode ships implement it today; the check is what keeps a
third from dropping files silently.

## Protocol Baselines

Nothing below is a spec. The event payloads are unversioned — Claude negotiates
named capabilities in `init` precisely because there is no version to branch on,
and Codex's app-server declares no protocol version at all. So every mapping here
describes one observed CLI: **Claude Code 2.1.222** and **codex-cli 0.153.0**.

Each was established by running that CLI with Pockode's own arguments and reading
the shipped source of truth rather than the published docs: the zod schemas
embedded in the Claude binary, whose `.describe()` annotations the online
documentation omits or contradicts, and — for Codex — the JSON schema the CLI
generates for its own app-server protocol (`codex app-server
generate-json-schema --experimental`), which is the same artefact upstream offers
third parties for generating bindings.

Codex has a single baseline again because the whole channel was replaced at
0.153.0 ([Codex Implementation](#codex-implementation)); the fixtures in
`agent/codex/appserver_test.go` and `usage_test.go` are frames captured from that
version. The one exception is noted where it applies: the compaction usage frames
are the MCP channel's, transcribed field-for-field, because compaction cannot be
reproduced cheaply and the behaviour under test is identical on both channels.

Claude has a smaller exception. The mapping was read at 2.1.222, but the
`tool_result` content shapes, the subagent tool's name and the whole of [The Task
Lifecycle](#the-task-lifecycle) were checked live against **2.1.263**: that is
where the text-block array below was observed, and where the subagent tool
answers to `Agent`, and where the truncating-resume behaviour behind
[forking](#forking) was measured — note that `--resume-session-at`
and its companions are absent from `claude --help`, so their semantics come from
running them, not from reading it. Which version renamed it from
`Task` was not established and does not matter — history recorded by older CLIs
still says `Task`, so both names have to keep working
([frontend-state.md](frontend-state.md#tool-runs)).

The versions are written down because these findings expire. When a mapping stops
working, the useful question is which version changed what, and the way to answer
it is to re-run the CLI and diff against the baseline rather than reason about it.
Unit-test fixtures come from captured output for the same reason: hand-written
fixtures agree with the parser instead of with the CLI, which is how the
`exec_command_end` output fields and the patch-approval routing stayed wrong since
Codex v0.44 with green tests the whole time.

## MCP Caller Identity

Every agent reaches the server's `work_*` and `agent_role_*` tools through the
same stdio proxy (`pockode mcp`, see [server/AGENTS.md](../../server/AGENTS.md)),
and until the proxy is told otherwise it has no idea who is calling: the model
has to name every id itself. So the spawn tells it. Both CLIs get the same two
flags alongside `--data-dir`:

```
pockode mcp --data-dir <main data dir> --session-id <session> --worktree <name>
```

`--worktree` is omitted for the main worktree, which has no name; an empty value
would make the flags depend on where the session happens to run. The proxy holds
the pair as an `mcp.Caller` and sends it in the body of every forwarded tool
call, so the `Executor` is handed the caller of each call rather than an
Executor-wide identity — one Executor serves every session at once.

**It is self-reported, not a credential.** The local API's token already
authorizes every tool, so claiming another session's id buys nothing. Whoever
holds that token is code on this machine: the relay refuses to forward the
route, and on the LAN, where the server listens too, the token is what keeps a
caller out ([Authentication → The local
API](authentication.md#the-local-api-uses-a-separate-token)). Nothing about the
caller identity is an authorization decision — with one exception that leans on
it without trusting it: `permission_verdict` answers only requests routed to
the calling reviewer, keyed by a review id minted per request. That keeps an
honest reviewer to its own main session's requests; it does not stop code that
holds the token and has read a review id from the reviewer's history from
answering in its name, which is an accepted risk
([unattended-mode.md](../unattended-mode.md#known-accepted-risks)).

**The two CLIs carry it differently** because their spawns differ: Codex takes
the whole server definition inline per thread, while Claude reads a config file
— which is what makes that file a per-process-run file
([stream-json Protocol](#stream-json-protocol)).

**A session is found by session id alone** through
`worktree.Manager.ResolveSessionWorktree`: sessions are stored per worktree and
nothing else maps one to the other, so anything holding a bare session id has to
scan the worktrees — loaded ones answer from their live store, the rest from
their on-disk index, and resolving a session never builds a worktree.

## Posted Questions

An agent can ask the user something **without stopping for the answer**:
`question_post` records the questions it is given and returns straight away with
a `request_id` for each. Each answer — or the user's refusal to answer — arrives
later as an ordinary message, in a turn of its own, possibly long after the turn
that asked has ended. This is a different thing from the CLIs' own blocking
prompt (`ask_user_question`), which holds the tool call open and dies with the
process — and which no longer reaches a user at all ([Refusing the CLIs' Own
Question](#refusing-the-clis-own-question)).

**A posted question is state, its asking is a record, and the two must not be
confused.** The pair is written by `chat.Client.PostQuestions`, once per
question:

| | Where | What it says |
|---|---|---|
| The asking | a `question_posted` record in the transcript | a question was asked, with its text and options, at this moment. Never changes. |
| The waiting | `session.TurnState.Unanswered` | nobody has answered it *yet*. Disappears the moment somebody does. |

The record goes in first. One written with no state behind it is a card nobody
is waiting on — visible, wrong, repairable; state with no record behind it is a
question a fork could not inherit and a transcript could not explain.

**A question is named by the pair `(session_id, request_id)`, and the
`request_id` alone does not name one.** A fork copies the questions that were
open at the cut with their ids unchanged ([A fork inherits what was open at the
cut](#a-fork-inherits-what-was-open-at-the-cut)), so one `request_id` is then
waiting in two sessions at once and nothing decides which is the real one. That
is the design — an answer has to name the same question the card in the fork's
transcript shows — and not a collision to repair. So every operation on a
question locates it by both halves, with the session either named by the caller
or the caller's own: answering, declining, withdrawing, and the engine's own
reading of what is outstanding. Every lookup by id alone answers with a *list*
and makes its caller say what it does with several
([Finding a question by id alone](#finding-a-question-by-id-alone)). The single
place the pair may be given as half of itself is the `question_answer` tool,
which lets an agent leave `session_id` out while exactly one session is waiting
and refuses the call the moment more than one is
([work-system.md](work-system.md#question-tools)).

**Several questions per call, one `request_id` per question.** An answer names a
question, and so does a refusal to answer one, so a record covering three
questions leaves "I will not answer the second" with no subject. Older
transcripts hold `ask_user_question` records carrying several at once; they came
from the CLI's blocking prompt.

### Asking several at once

`question_post` takes `questions[]`, at least one and with no upper bound. When it
took one question per call, an agent with three related questions made three
calls seconds apart; the panel came up on the first, the user answered what was
in front of them and sent it, and the result was two answer messages and two
turns for the agent.

**A batch is how questions arrive, not a new unit of answering.** Each question
gets its own `request_id`, its own `question_posted` record and its own entry in
`Unanswered`, and is answered, declined and withdrawn on its own — by the user
or by another agent. So every reader of the session state (the panel, the
counts, the work detail, fork inheritance, the question index) and every
operation on a question is exactly what it was, and "one record, one request id"
still holds. Nothing records which call a question came in; the panel draws no
grouping either, because the user answers questions, not calls.

**Order is carried by what already exists, and by nothing new.** A batch shares
one `asked_at` — it was asked at one moment — so the time cannot order it. The
order is the order of writing: `Unanswered` is appended to and never re-sorted,
and the records take consecutive history seqs, so both carry the `questions[]`
order; a fork rebuilds its list from the records in that same order. A batch
index beside them would be the same fact written twice. `chat.Client.postMu`
takes `PostQuestions` calls one at a time, because a model can make two calls in
parallel and their questions would otherwise interleave in both.
Every reader keeps the order it is handed — none sorts by `asked_at`.

**A batch that fails part way keeps what it posted.** Those questions are being
asked; the error names each one by header and `request_id` and says the rest
were not posted, so the agent does not ask them a second time. The work layer is
told about the posted ones either way, in one call
(`work.Engine.HandleQuestionsPosted`), and a story or a watcher hears about one
call's questions in **one** message — a message each would hand it one turn per
question, the same problem moved between agents
([work-system.md](work-system.md#input-4-a-subtasks-question-reaches-its-story)).

**Refused only when the answer would come back wrong.** A refusal costs a round
trip for the model and a longer wait for the user, so `mcp.questionSpecs`
refuses only what would make an answer ambiguous or the form contradict itself,
each with the offending `questions[i]` and how to fix it:

| Refused | Because |
|---|---|
| `questions` empty or missing | there is nothing to ask |
| empty `question` or `header` (whitespace counts as empty) | there is nothing to answer; the header is the card's title, and without it the user cannot tell the waiting questions apart |
| an empty option label, or two equal labels in one question | an answer names the label it picked |
| two questions in one call with the same text (after trimming) | an answer is sent back quoting its question (`Q: …`), so the two answers could not be told apart |
| `multi_select` with no options | the agent believes it is offering a choice; a free-text box in its place is a quiet disagreement |
| more than one `recommended` option without `multi_select` (a `(Recommended)` suffix counts) | two recommendations of which only one can be picked say nothing about which to pick |

**Everything else about a good question is guidance, with no limit behind it.**
No cap on the number of questions (a cap only pushes the rest into a second call,
which is the problem above), on the number of options ("which of these 12 files
should go" is a fair question), on header or label length (labels are often file
paths or branch names, and a word count means nothing in Chinese or Japanese), and
no refusal of a single option (beside Other and "don't answer" it reads as "this,
or tell me otherwise") or of an option the agent named "Other" (one extra row, and
not reliably recognisable across languages). Size is bounded only by the MCP
request body limit. The UI's half of this is that nothing it is given breaks the
layout: long headers and labels wrap, and a long list scrolls inside the panel's
body ([answering-ui.md](../answering-ui.md#3-the-answer-panel)).
`TestQuestionPost_AcceptsWhatOnlyGuidanceGoverns` holds the list.

**A recommendation is a flag on an option, never part of its label.** An agent
marks the option it would pick itself with `recommended`; it travels on the
option in both the `question_posted` record and `Unanswered`, and is omitted
when false, so a record written before it existed reads as recommending nothing.
The CLIs train their models to append `(Recommended)` to that option's label
instead, and a label here is the answer handed back verbatim — left in place,
the suffix would come back inside the user's answer. So `mcp.questionSpec`
strips that exact spelling (case-sensitive, with or without a space before
it) and sets the flag, *before* the checks above: a label that was only the
suffix is refused as empty, two labels equal once it is gone are refused as
duplicates — with an error saying why, since the agent wrote two different
strings — and a suffixed option counts toward the single-choice limit. Other
spellings are left alone; they are the agent's label. Nothing else follows from the flag on the server:
options keep the order the agent gave (the description asks it to put the
recommended one first), and nothing is selected for the user
([answering-ui.md](../answering-ui.md#what-it-draws)).

### Telling the agent when to ask

**When and how to ask is written in two texts, split by when the agent needs
them.** Both CLIs load MCP tools lazily: until a model loads `question_post` it
has the name and not the description, so an agent that never thought of asking
never reads why it should. The guidance eval's first run measured exactly that
— neither CLI called `question_post` once in its default configuration — and
the run after this split is what says it worked
([testing.md](../testing.md#the-question_post-eval)).

- **The asking section of `agent.Guidance`** (`server/agent/guidance.go`) is
  what has to be known before any tool is loaded:
  ask a user's decision with `question_post` (loading it through tool search
  first), and that it is the only way to ask; when to ask (only a decision that
  is the user's and changes what happens next; look things up first; take
  conventional defaults; never ask for permission or "shall I continue?"); that
  a step's decisions go in one call, early, and only those, each either asked or
  taken as a stated default; and what never to do (a question, least of all
  multiple choice, in the reply text; acting on the answer it expects; asking
  for secrets). The one-call rule began in the tool description; it moved here
  after Codex, which loaded the tool and so had it in front of it, still asked a
  single one of a step's decisions and quietly took the rest: by the time it
  read the description, it had evidently settled on asking one
  ([testing.md](../testing.md#the-question_post-eval)).
- **The `question_post` description** is read once the agent goes for the tool,
  and carries the mechanism and how to word a question: each question readable
  alone in a panel over the chat, often on a phone and much later; options for a
  known set, free text otherwise; no "Other" of the agent's own; the option it
  would pick marked `recommended` and first. Its property descriptions state
  purpose and never a number: a number in a description reads to a model as a
  limit, which is exactly what the table in [Asking several at
  once](#asking-several-at-once) declines to set.

`agent.Guidance` is not only about asking. Rendering has the same problem — an
agent that never loaded `html_render` has no idea it can show the user a page —
so the guidance carries a second section, "Showing the user something in
Pockode", with what has to be known before that tool is loaded: reach for
`html_render` (loading it through tool search first) when a comparison, a chart
or a structured report is shown better by something richer than Markdown; a
page can show project files by path, so the screenshots, recordings and data an
agent just produced are referenced rather than inlined; an HTML file already in
the project is shown by passing its `path` instead of `html` — left unsaid, an
agent reaches for an iframe of it, which the page's policy refuses, or reads it
into `innerHTML`, which breaks every relative path in it; and do not repeat or
summarize in the reply what was rendered, since the user already sees it. The
reply's own format is left to the agent and its CLI:
Pockode says when a page is worth rendering and what the reply should then
leave out, never how to write the reply. The tool's description says again
what it is for and not to repeat the page, and its success reply repeats the
latter at the moment it applies; which hosts and files the page reaches and
how big it may be are in the description alone
([work-system.md](work-system.md#rendering-tool)). The two sections are
separate constants joined into one text, so a test of either checks that
section's own words and cannot be satisfied by the other.

The guidance has one source and reaches each CLI through the channel that CLI
shows before loading, both chosen from what was measured on Claude 2.1.286 and
Codex 0.159.3:

| CLI | Channel | Why this one |
|-----|---------|--------------|
| Claude | `instructions` in the MCP server's `initialize` reply (`mcp.Server`) | Claude puts server instructions in the system prompt whether or not the server's tools are deferred. |
| Codex | `developerInstructions` on `thread/start` | Codex shows server instructions only once a tool of the server is loaded, as the description of its namespace. The parameter *replaces* the user's own `developer_instructions`, so the user's value is read with `config/read` first and sent ahead of Pockode's part ([The Environment Statement](#the-environment-statement) has the order); a failed read warns the user and carries on. It is fixed when the thread starts: `thread/resume` and `thread/fork` ignore the parameter and keep what the thread started with, so it is sent on `thread/start` alone, and a thread started before the guidance existed, or before a change to it, goes on without it. |

Both go only where the MCP server does: a session started without it has no
`question_post` or `html_render` to point at. Codex receives the server
instructions as well, on loading a tool; repeating them there costs a few
hundred tokens and is not worth a second text to keep in step.

Ruled out: turning lazy loading off for everything (`ENABLE_TOOL_SEARCH=false`
on Claude — every tool description in every turn; Codex has no switch, its
`tool_search_always_defer_mcp_tools` feature reads "removed"); and keeping the
`question_post` description itself always loaded on Claude, which it supports
through `_meta["anthropic/alwaysLoad"]` on the tool (or `alwaysLoad` on the
server's config entry, for all of them). That would put the whole description
in every turn, on Claude alone, where the instructions put the part that is
needed before the tool is loaded on both.

Claude cuts a tool description and a server's instructions at 2048 characters
(`CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH`), silently and from the end;
`question_post`'s description had grown past it, taking the secrets rule with
it, until that rule moved into the guidance. `mcp`'s
`TestToolDefinitions_FitClaudesLimit` holds every description and the whole of
`agent.Guidance` — both sections together, since they travel as one
instructions text — under it.

The lifecycle prompt points at the guidance rather than repeating it
([work-system.md](work-system.md#prompt-format)).

### Retired: the paths this replaced

Recorded so they do not become blanks nobody knows about.

- **`chat.question_response`**, and the whole chain behind it —
  `ChatClient.SendQuestionResponse`, `Process.SendQuestionResponse`, the
  `Session` interface method, both adapters' implementations, and the
  `AskUserQuestionEvent` that fed them. Gone: nothing can produce a CLI question
  any more, so nothing could ever arrive to be answered. The `question` blocker,
  the `needs_answer` activity leaf and the answer lease's question half went with
  them.
- **`ask_user_question` and `question_response` records** are still *read*, and the
  client draws them through the same card a posted question gets
  ([agent-event.md](../agent-event.md#legacy-ask_user_question-and-question_response)).
  A legacy card nothing settled says in words that it can no longer be answered,
  which is what replaced the `expired` question status and its table of reasons.
- **The `work_needs_input` MCP tool**, with `wait=user` and `Work.WaitReason`
  behind it. For a while the name stayed registered as a stub answering with an
  error naming `question_post`, so an agent still carrying the old lifecycle
  rules could put itself right in the same turn; the engine resends those rules
  with every message, so nothing holds them any more, and the stub is gone too.
  A call to it is now "unknown tool" like any other name.

### Refusing the CLIs' Own Question

Every CLI Pockode drives ships an ask-the-user tool of its own — Claude's
`AskUserQuestion`, Codex's `request_user_input` — and neither reaches a Pockode
user. Both block the turn on an answer that would have to come from a surface
Pockode does not offer, which is exactly what `question_post` exists to replace.

Two lines of defence, in that order:

1. **Keep the tool out of the model's hands.** Claude's `buildArgs` passes
   `--disallowedTools AskUserQuestion`. Measured on claude 2.1.263:
   `--permission-prompt-tool stdio` is what puts `AskUserQuestion` on the
   session's tool list in the first place, and this flag takes it back off — the
   model is never told the tool exists, in default mode and in yolo alike.
   `TestIntegration_AskToolIsOffTheModelsToolList` asserts both directions
   against the installed CLI, because only the pair tells "the flag works" apart
   from "the tool was never there".
2. **Answer where the model is waiting.** codex-cli 0.153.0 offers no equivalent
   switch — nothing in `thread/start`, and `disabled_tools` is a per-MCP-server
   setting, not one for the CLI's built-ins — so the refusal is all there is.
   Claude keeps its refusal too, for the CLI version that stops honouring the
   flag.

**One reason text, `agent.CLIQuestionRefusal`, shared by both.** It says the same
three things as the `question_post` tool result — posted and it returns, nothing
waits on you, the answer comes back as a message — so an agent meeting both does
not have to work out whether they describe one mechanism or two;
`mcp.TestAskingTheUser_TheTwoTextsMakeTheSameClaims` holds them to it.

**The refusal is not silent.** Both sides emit
`agent.CLIQuestionRefusedWarning`, a user-visible record: something happened in
the user's session — the agent asked them something they will never see — and
without it the only trace is a failed tool row (Claude) or nothing at all
(Codex).

**The deny must not interrupt**, and that is a measurement rather than a
preference. On claude 2.1.263, a `can_use_tool` denial with `interrupt: true`
makes the CLI **discard** the message, substitute its own *"STOP what you are
doing and wait for the user"*, and abort the turn (`error_during_execution`).
With `interrupt` absent, the message reaches the model verbatim as an `is_error`
tool result and the turn carries on — which is the whole point, since the message
is an instruction to ask a different way. `SendPermissionResponse` keeps the
interrupting form on purpose: a person pressing **Deny** means stop.
`toolDenial` is the shape, and
`TestIntegration_DenyingTheAskToolLetsTheTurnCarryOn` drives the real CLI through
it.

**Codex's reply has one slot.** `ToolRequestUserInputResponse` is a map of
question id to a list of answer strings — no "declined" field, nothing else — so
the refusal *is* the answer to every question asked. An empty answers map would
read as "asked, and nothing came back", which says nothing about what to do next.
The tool is marked EXPERIMENTAL, which is why the shape is pinned in
`schema_integration_test.go` against the schema the CLI generates for itself.

**codex-cli 0.153.0 does not send `requestUserInput` at all under Pockode's
thread parameters**, and that was measured rather than assumed: prompted to ask
the user something, it puts the question in an ordinary `agentMessage`
(`delivery: "async"`, with a `questions` field) and ends the turn. Turning on
the `default_mode_request_user_input` feature flag did not change it. So the
Codex half of this refusal is a path with no observed traffic, kept because the
flag being flipped upstream is a version bump away and the cost of not having it
then is a turn that never ends. What cannot be observed on this version is
whether the model, told to use `question_post`, does — so nothing here claims it
does, and the shared integration test asserts only what holds on both CLIs: no
question event reaches the user, and the turn ends by itself.

An async `agentMessage` question is not handled specially and is **not** in the
unanswered list: it reads as a message, which is where this design puts free
prose anyway. Taking it over as a structured record would be its own piece of
work, and it would first have to answer how an answer gets back to Codex — a
question this mechanism does not have to ask, since it owns both ends.

### Why the list is on the turn but is not a blocker

`TurnState.Unanswered` sits next to `TurnState.Blockers` and behaves in the
opposite way, which is the whole of the design:

- A **blocker** belongs to the process incarnation that raised it. Only that
  process can take the answer, so every signal that ends a process or a turn
  expires it (`session.ReduceTurn`).
- A **posted question** belongs to the *session*. Pockode holds it, the answer
  comes back as a message, and neither a turn ending nor a reaped CLI nor a
  server restart makes it any less unanswered. So every signal that clears
  blockers leaves it alone, and there is no `expired` state for it to reach.

It also does not touch `Phase`: the agent asked and carried on, so the session is
running, idle or blocked exactly as it would have been. Nothing is stuck, the
composer is not shut, and no lease is waiting on it.

Two signals move it, and nothing else may: `question_posted` (carrying the
question) and `question_resolved` (carrying the id). One signal covers all three
ways out — answered, declined, withdrawn — because the list only records *that* a
question is outstanding. Which of the three it was is a fact about the past, and
facts about the past are in the transcript.

### Answering

Answers ride on the message that carries them: `chat.message` takes an
`answering` array, and the message record keeps it (`MessageRecord.Answering`).
There is no second record per question — a second account of one act could
disagree with the first.

**An answer keeps the agent's own words and the user's apart.** An `answering`
entry has both `answers` and `text`:

| Field | Holds | Checked against the question? |
|---|---|---|
| `answers` | option labels the question offered, and only those | yes — every one of them |
| `text` | what the user wrote themselves: **Other** beside a set of options, or the whole answer to a question that offered none | no |

The label check is the whole point of the split, and it is narrower than it looks.
What it stops is the agent being told it was handed back a choice it never gave —
a label nobody was offered would read in its transcript as its own word. It does
**not** stop the user saying something else: free text is what the user said,
recorded as such, and a user faced with three options that do not fit who types
*"use SQLite"* is answering, not declining. `chat.validateAnswer` enforces the
rest of the shape unchanged — a label must be in the question's table, a
non-`multi_select` question takes one answer in total (a label and a sentence
being two), and whitespace is not an answer, which is what `declined` is for.

The two halves also stay apart in the prose, which is the only thing the CLI
reads: free text is written as *"and, in their own words: …"* (*its* for an
agent) rather than listed beside the labels, and a `note` as *"— note: …"* after
them. An unmarked sentence there would undo structurally what the check guards:
free text would read as a third option, and a note as part of the label before
it, or as an answer rather than a decline's reason. The prose is written by the
server from the answers (`chat.answerMessage`, each answer's line by
`agent.QuestionAnswer.Line`), for a person's answer and an agent's alike, so the
wording has one home — the engine quotes an answer through the same line when it
tells a story or a watcher the question was settled
([work-system.md](work-system.md#input-5-a-posted-question-stopped-waiting)),
which is why it lives in `agent` and not in `chat`; a `chat.message` carrying
`answering` sends empty `content` and is refused if it does not; the sender
reads the written body off its own record, like every other subscriber.

A `note` may sit beside a decline (its reason) or beside picked options (a
remark on them, a multi-select's **Other** included). `chat.validateNote`
refuses it where it would read as a second answer: on a question with no
options, and beside **Other** on a single-select question — both already
answered in the answerer's own words. The answer panel offers the note under
the same rule (`noteApplies`), so the refusal only meets other clients.

**The whole message is validated before anything is delivered, and one bad entry
refuses all of it.** The content is a single string written for every answer
together, so there is no half of it to deliver: a message trimmed to the
questions that still needed answering would reach the agent as prose answering a
question it already had an answer to. A refusal is `CodeInvalidParams` and names
every request that is no longer pending along with what became of it
("answered by the user at …", "answered by the agent working on «…» at …",
"withdrawn by the agent at …"), which is what lets a client grey out exactly
those answers and keep the rest of the draft.

Finding out what became of a question is the *one* read of records allowed to be
about a question's fate, and it is not a second source of truth: whether a
question is still open has already been answered by the turn state, and the only
reason to be in the transcript is that the answer was no.

### An agent may answer, and the record says who did

`question_answer` lets an agent answer a question **another** agent posted: a
story usually knows what its subtask is asking about, and a question it can
settle is a question the user never has to be interrupted by ([A subtask's
question reaches its story](work-system.md#input-4-a-subtasks-question-reaches-its-story)).

Any agent may answer any question but its own, which is the rule the other tools
already follow: the local token authorizes everything, the dangerous acts go
through permission rather than through questions, and whoever has the answer is
who should give it. Answering *your own* is the one refusal — that is not
answering, it is withdrawing badly, and `question_cancel` says so honestly.

**An agent answers or it does nothing; it never declines.** There is no
`declined` input on this tool and no prose for one, because declining is a
person's sentence — *"I am not answering this"* is a decision about being asked,
which nobody but the person asked can make. An agent that does not know the
answer leaves the question where it is, for the user or for another agent, and
that costs nothing: a question is not holding anything open.

Everything but who the prose names — its lead, and whose "own words" — is the
path a person's answer takes:
`chat.Client.AnswerQuestion` shares `deliverAnswers` with `SendAnswers`, so the
same checks run in the same order, the same record is written, and the question
leaves the unanswered list the same way. Two things differ, and each is there to
stop one specific misreading:

| | What it is | Why |
|---|---|---|
| `QuestionAnswer.ResolvedBy` | `{kind, work_id, title, session_id}` on the answer entry | who answered used to be derivable from the record type — an `answering` entry meant the user, a `request_cancelled` record meant the agent — and this tool is what broke that inference. Absent on records written before it existed, which were all the user's; every record written now sets it, the user's included. `session_id` is the answering agent's session: a plain chat runs no work, so it is the only thing that names one, and it is how a watcher is recognised as having given an answer it need not be told about. |
| `MessageOriginAgent` on the message | the `agent` origin | a user bubble would claim the person said something they never saw; the system line would read as Pockode annotating itself. The client draws it as a named block instead ([answering-ui.md](../answering-ui.md#an-answer-another-agent-gave)). |

**The prose leads with who answered**, because the prose is the whole of what the
receiving CLI reads — `answering` never reaches it — and an agent acting on "the
user chose Postgres" when no user has seen the question is the one failure this
tool could cause. The `Q:`/`A:` shape under that lead is the one a person's
answer arrives in, written by the same function.

One refusal is about *reaching* the question rather than about the answer:
**more than one session is waiting on that `request_id`.** A fork carries a
question across with its id, so both copies are open and answering one leaves
the other asking. Nothing can pick between them, so the caller is made to, with
`session_id`. The refusal lists the candidates naming the **work** running in
each, because the work is the half of the pair an agent can recognise — it met
this question through the work around it, and a session id appears nowhere it
looked ([work-system.md](work-system.md#question-tools)).

**There was a second, and it is gone**: a refusal to deliver into a `stopped`
work at all. A `stopped` work is now answered like any other, and the answer
wakes it — by the same input the user's own answers go through, and for the
reason given where the status is owned
([work-system.md](work-system.md#input-3-a-posted-question-was-answered)).

The delivery is synchronous through a cold start when it has to be: a question
outlives the process that asked it, so the commonest target has none, and the
tool returns only once the answer is with the agent.

### Withdrawing

`question_cancel` is the agent taking its own question back — it worked the
answer out, or the user answered in the chat instead. Nothing is sent to the
agent or to the user; the card simply stops asking. That is the difference from
a *decline*, which is a person answering "I will not answer this" and does
reach the agent. Whoever the question was passed on to is told when it may be
holding a copy, as for every other way a question stops waiting
([below](#who-is-told-a-question-stopped-waiting)).

Pockode also withdraws on the agent's behalf, in two cases, and each says which
on the record:

| Cause | `reason` | Why |
|---|---|---|
| the work above the session closed | `work_closed` ([Retiring a Closed Work's Session](#retiring-a-closed-works-session)) | a question left pending on a finished work is one the user can never clear |
| a step completed with questions still waiting | `step_done` (`work.Operations`) | the agent has moved past what it was asking about, so an answer would arrive for a step that is over |

A **stopped** work withdraws nothing, and that is the deliberate opposite: a
stopped work has been handed back to a person, and its questions are among the
things that person may want to answer. They outlive the stop, the restart, and
every process in between.

The client draws both causes as a sentence under "The agent withdrew this
question." — still true, since both are Pockode withdrawing on its behalf — and
draws nothing extra for an absent reason, which is the `question_cancel` case.

So a card has four states and only four: **pending**, **answered**, **declined**,
**cancelled**.

### Who is told a question stopped waiting

A question the work engine passed on — a task's to its story, a story's to its
watcher — may have been forwarded to the user as a copy, and that copy has to
hear when the original stops waiting. Every way of stopping one ends in
`chat.Client`: `deliverAnswers` (a person's answer and an agent's), `CancelQuestion`,
and `WithdrawQuestions` (`step_done` and a close). It is the one thing that
moves a question off the unanswered list on purpose, so it is the one place to
learn it from: `Client.SetOnQuestionsSettled` takes a `chat.QuestionsSettledFunc`,
and `worktree.Manager` wires it to `work.Engine.HandleQuestionsSettled` where it
builds the client. Hooking each caller instead — the answer RPC,
`question_answer`, `question_cancel`, `step_done`, `RetireSession` — would be
five places to remember and one to forget.

What it hands on is an `agent.SettledQuestion`: the question as it was asked,
and the answer, or the withdrawal's reason. That is an event value — handed on
and dropped, never stored; whether a question is still waiting is the turn
state, never this. Three rules shape it:

- **One act, one call.** A message answering three questions, or a close over
  three, is told as one batch, so the engine can pass it on as one message.
- **A refusal tells nobody.** An answer or a withdrawal that was refused
  settled nothing.
- **It is told after the state already says so**, on the caller's goroutine, so
  anything that reads the list on hearing it reads the question gone. An answer
  whose list update failed is told all the same: the agent has the answer, and
  that is what settled it.

Deleting a session takes its questions with it without going through the
client, so it is the one ending nobody is told of. What the engine does with the
news is
[work-system.md](work-system.md#input-5-a-posted-question-stopped-waiting).

### Finding a question by id alone

`worktree.Manager.LocateQuestions` answers "which sessions is this request
waiting in", across every worktree. It is backed by an index that is a
**projection** — of the sessions' `TurnState.Unanswered` lists, not of history
([The History Projection](#the-history-projection) is that one) — never a
second source of truth: it is a session-change listener, so it is
rebuilt from the list a change already carries rather than patched by an add and
a remove somebody could forget. At startup it is filled from each worktree's
on-disk session index — unlike a blocker, a posted question does not expire
because the server stopped — which reads one file per worktree and builds none of
them.

The worktree is deliberately *not* stored in it: it is derivable from the session
(`ResolveSessionWorktree`), and a copy would be a second fact to keep right.

**One id can name several sessions**, which is why the index holds a set and the
lookup returns a list. A fork copies the questions it inherits with their ids
unchanged (see below), so the moment a session with an open question is forked
there are two places that id is waiting and nothing decides which is the real
one. Callers say what they do with several rather than being handed the first:
`question_cancel` asks whether the caller is among them, `question_answer`
refuses and lists them.

### A fork inherits what was open at the cut

A fork reads its questions' state off the fold of the copied records alone
(`projection.State.Unanswered`), and it has to be: what crosses is what was
unanswered **at the cut**, which is not the same set as what is unanswered in the
source now — the source has gone on answering since. The request ids are
unchanged, so answering an inherited question names the same question the card in
the fork's transcript shows.

For the same reason a `question_posted` record left unclosed by the cut is
*kept*, where an unanswered CLI prompt is dropped: a prompt nobody can answer is
a call that never returns, while a question the fork can still answer is the
point.

## The Environment Statement

Every session with the MCP server is told, at the system level and ahead of
the rest of Pockode's text there, where it is running: `agent.EnvironmentStatement`
says the agent is inside Pockode, what Pockode is in one clause, and that
Pockode's own tools come from its MCP server, named by `agent.MCPServerName`.
That name is the key the server is registered under in each CLI's config
(Claude's `mcpServers`, Codex's `mcp_servers` override), and so what its tools
are known by — the `mcp__pockode__*` prefix on Claude, the namespace on Codex;
the server's own `serverInfo.Name` in the `initialize` reply is not what the
model sees. Without the statement an ordinary session was never told what
Pockode is, although `agent.Guidance` says "in Pockode" in its headings.

It states the environment and nothing else: no tool, nothing on how to use one,
nothing on how to reply. What the tools are for stays in the MCP structure —
`agent.Guidance` ([above](#telling-the-agent-when-to-ask)) and each tool's
description — and `agent`'s
`TestEnvironmentStatement_NamesPockodeAndItsServerOnly` and `mcp`'s
`TestEnvironmentStatement_NamesNoTool` hold it to naming none.

**It goes where a session's setup goes, not where the tools are described.**
The MCP server's `initialize` instructions are `agent.Guidance` in every
session, and the proxy takes no mode of its own: they describe the tools.
What sets a session up — this statement, and in an HTML-first session the
guidance [below](#html-first-sessions) — goes to each CLI's system-level
channel instead:

| CLI | Channel | Notes |
|-----|---------|-------|
| Claude | `--append-system-prompt-file <session dir>/system-prompt.md` (`systemPromptArgs`) | *Appends* to the CLI's default system prompt rather than replacing it; the file holds the statement, followed in an HTML-first session by `agent.HTMLFirstGuidance` (`systemPrompt`). Instructions from a tool server carry less weight than the system prompt proper, which is why session setup is not put in them. It goes by file, not inline `--append-system-prompt`: on Windows every argument passes npm's `.cmd` wrapper, and `agent.checkCmdSafe` refuses the newlines and quotes the text contains. One name per session is safe because the content depends only on the session's mode, which is fixed once it starts — a successor's atomic rewrite hands a predecessor the same bytes — and it is removed with the session directory. A session started by an earlier version may still have an `html-first-prompt.md` there, from when only an HTML-first session had a file; nothing reads it, and it goes with the directory. |
| Codex | `developerInstructions` on `thread/start` | In this order: the user's own `developer_instructions`, the statement, `agent.Guidance` ([above](#telling-the-agent-when-to-ask)), and `agent.HTMLFirstGuidance` in an HTML-first session. The same rules apply as for the guidance — the user's own value first, fixed when the thread starts. |

A session started without the MCP server (`DisableMCP`) gets none of this on
either CLI: every text points at a server it would not have.

The built-in `pockode-*` skills reach a session at launch too, from the
session's own directory — Claude's `--add-dir`, Codex's
`skills/extraRoots/set` — and are withheld on the same rule; see
[pockode-skills.md](../pockode-skills.md#how-a-session-gets-them).

The system prompt is fixed when the CLI starts — and Claude records it on a
conversation's first request and resends that record on every resume until the
conversation is compacted (`--system-prompt-snapshot`, on by default; measured
on claude 2.1.319). So a conversation begun before a change to the text, or
before the statement existed, goes on with what it began with, as on Codex;
there is no migration.

## HTML-First Sessions

A session is either an ordinary chat or **HTML-first**, and the one difference
between them is the guidance the agent starts with: the tools, the screen and
the transcript are the same, and so is the asking guidance
([above](#telling-the-agent-when-to-ask)). The mode exists because how much an
agent should put on a page is not one answer for every conversation — a
comparison or a report reads better as a page, a quick fix as two lines of
text — and the place to say which is the guidance, not a second view. What
the user sees of the choice is in
[html-first-session-ui.md](../html-first-session-ui.md).

An HTML-first session is told `agent.HTMLFirstGuidance` *on top of*
`agent.Guidance`, never in its place. The asking section and the base rendering
section still hold; the addition overrides one default of the latter, naming
that section so the agent knows which of the two it reads wins
(`TestHTMLFirstGuidance_OverridesTheRenderingDefaultByName`): a page is the
default for anything structured (comparisons, reports, choices, forms), with
the reply cut to a sentence or two, rather than something to reach for when it
is worth it. It adds that the page works by itself and
sends to the agent only when it needs it; that a page is changed by deriving it
from the old one with `html_edit` and read back with `html_get`; and that it is
drawn for about 320–1280px — fluid where it can be, wide where its content is,
since a wide page scrolls sideways in its card. That range is a recommendation,
and the same one `html_render`'s description gives
(`TestHTMLRender_WidthMatchesTheHTMLFirstGuidance`); why the agent is never
told the actual width is in
[tool-call-ui.md](../tool-call-ui.md#a-page-the-agent-drew-html_render). A
choice on a page does not replace `question_post`: the decision the agent waits
on is still asked there.

**The addition goes where a session's setup goes, not where the tools are
described**, for the same reason as the environment statement: the tools are
the same in both modes. `agent.StartOptions.HTMLFirst` carries the mode to each
CLI's system-level channel, where the addition comes after the statement — the
table and its rules are in [The Environment Statement](#the-environment-statement).
An ordinary chat gets the statement and `agent.Guidance` and nothing more, and
a session started without the MCP server gets none of them. The addition is
outside Claude's 2048-character cut on server instructions, so
`TestToolDefinitions_FitClaudesLimit` checks `agent.Guidance` alone; it is
still read on every turn, so it is kept short.

The system prompt is fixed when the CLI starts, and Claude resends the one a
conversation began with on every resume
([above](#the-environment-statement)), so the mode has to be fixed for the
session's life.

The mode is the session's `html_first` (`session.SessionMeta.HTMLFirst`,
switched with `session.set_html_first`), and what fixes it is `Started`, not
`Activated`. `Activated` is set when the agent first *answers*; between the
first delivery and that answer a switch would still be accepted for an agent
already told the other guidance. `Started` is written by `chat.Client` right
before a message is recorded and handed over — after the checks that can
refuse it, so a refused first message leaves the switch open, while one that
fails in the handover does not, being in the transcript already — under the same store lock
`SetHTMLFirst` judges it by, so a switch either lands first or is refused with
`session_started`. The sender reads the value back from that write and, if it
differs from the one its process was started with (a switch that slipped in
after the process was fetched), fetches again: `process.Manager` never reuses
a process started with the other value, it replaces it. That is also why the
switch itself closes nothing, unlike `session.set_mode`: a close there could
land on the process a concurrent first message had just been delivered to. For
the same reason the manager judges "the other value" against the store, not
against the meta its caller passes: a sender that read the meta before the
switch would otherwise replace a process another sender had already started
with the new value, and perhaps delivered to. A
fork copies the value and is started from birth: it carries on the parent's
conversation, and that conversation was had under the parent's guidance. A
work's session is always an ordinary chat, and the switch refuses it with
`work_session`: the work claims the session's id before it creates the
session and starts it with its kickoff message, so there is no moment at which
it is a draft anyone could choose for. The refusal is judged on that claim
rather than on `Started`, so it holds from the session's first moment.

## Claude Implementation

### stream-json Protocol

Claude CLI uses `--output-format stream-json` for structured event stream output, one JSON object per line.

**Startup Arguments**:

```go
// agent/claude/claude.go
args := []string{
    "--output-format", "stream-json",
    "--input-format", "stream-json",
    "--verbose",
    "--replay-user-messages",
    "--permission-prompt-tool", "stdio",
}

if opts.Mode == session.ModeYolo {
    args = append(args, "--permission-mode", "bypassPermissions")
}

if opts.Model != "" {
    args = append(args, "--model", opts.Model)
}
if opts.Effort != "" {
    args = append(args, "--effort", opts.Effort)
}

launch := resumeState.resolve()
if launch.sessionID != "" {
    if launch.resume {
        args = append(args, "--resume", launch.sessionID)
        if launch.fork {
            args = append(args, "--fork-session")
        }
        if launch.resumeAt != "" {
            args = append(args, "--resume-session-at", launch.resumeAt)
        }
    } else {
        args = append(args, "--session-id", launch.sessionID)
    }
}

if mcpConfig != "" {
    args = append(args, "--mcp-config", mcpConfig)
}
```

`resolve()` is what decides between `--session-id`, `--resume` and
`--resume --fork-session`; see [Session Recovery Ladder](#session-recovery-ladder).
`Start` appends `--append-system-prompt-file` to these in every session with
the MCP server (`systemPromptArgs`); see
[The Environment Statement](#the-environment-statement).
An empty model or effort is how a session says "let the CLI pick", so neither
flag is passed at all in that case; see [Session Models](#session-models) and
[Session Effort](#session-effort).

**The MCP config belongs to one process run.** It is written as
`mcp-config-<random>.json` in the session's own directory, passed to that CLI,
and removed when the process ends. Two reasons, and both of them are failures
with no error message anywhere:

- It names the session being spawned (`--session-id`, plus `--worktree` for a
  named worktree), which is the identity every tool call then carries — see
  [MCP Caller Identity](#mcp-caller-identity). One file shared by all sessions
  would hand whichever session started last to all of them.
- The name is unique per run, not per session, because a replaced process
  unwinds asynchronously: its successor is spawned while the predecessor's
  goroutine is still running its cleanup
  ([A Process That Has Been Replaced](#a-process-that-has-been-replaced)). A
  shared name would let that cleanup delete the file the successor's CLI has not
  read yet, and a CLI that finds no config comes up with no `work_*` tools at
  all.

On a profile other than the default, the file also carries the user's own
user-scope MCP servers, which that profile's CLI would otherwise not see
([cli-profiles.md](cli-profiles.md#a-profile-directory-its-own-credentials-everything-else-linked));
Pockode's own server wins a clash of names. A session whose servers could not
be read still starts, with a warning in the chat.

It is written plainly — `os.CreateTemp`, which is also what makes the name
unique — not through `filestore.WriteFileAtomic`. Nothing here is what the
atomic write guards against: the file has one writer, is never rewritten, and
the CLI reads it only after it is complete and closed; a write that fails is
removed and fails the launch. What the atomic write would add is its sidecar
`<path>.lock`, which outlives the file it locks — and since every run's name is
new, that was one more leftover in the session's directory per launch. Starting
a run therefore also removes any `mcp-config-*.json.lock` (and an interrupted
`.json.tmp`) that older versions left there; it never touches another run's
`.json`, which a predecessor's CLI may still be reading, nor the locks of the
session's durable files such as `claude_resume.json.lock`. The file is `0600`,
since it may carry the user's MCP servers' secrets. A hard crash leaves the file
behind; it goes with the session's directory when the session is deleted.

`StartOptions` carries two directories because they answer different questions.
`DataDir` is the session's own data dir (`claude_resume.json`, history) — for a
named worktree this is the worktree's data dir, so session state stays with the
session store that owns it and is removed when the session is deleted.
`MCPServerDir` is where the running server publishes `server.json`; the MCP stdio
proxy reads it to find the local API. There is one server per process, so this is
always the main data dir — a worktree's `DataDir` has no `server.json`, and
pointing the proxy there would leave the agent unable to reach `work_*` tools.
`MCPDir()` falls back to `DataDir` when the two are not split.

### Session Recovery Ladder

Claude keeps its provider-side session ID in `claude_resume.json` under the
Pockode session directory, and `claudeResumeStateManager` is the only thing that
reads or writes it.

**The ID is claimed earlier than it is useful.** The CLI creates
`~/.claude/projects/<encoded-cwd>/<id>.jsonl` when the first turn begins, and from
that moment `--session-id <id>` is rejected outright (`Session ID ... is already
in use`, exit 1, nothing on stdout). Recording the ID any later than that leaves a
window in which a failed turn burns an ID Pockode never wrote down — and every
subsequent message reruns the same fatal launch, so an expired login or a provider
outage on the *first* message used to kill the session permanently. So the ID is
persisted at `init`, the earliest event that carries it, which is also the exact
event that claims it.

**Only `system/init` counts**, not merely the first event carrying a `session_id`:
a `--resume` against an ID that does not exist emits a `result` event carrying
that same nonexistent ID before giving up, and writing it down would poison the
file with an ID nothing can resume. `init` also repeats at the start of every
turn, so `save()` compares against an in-memory mirror of the file and writes only
on a change.

**The reported ID is always adopted, never assumed from the one passed in.** Asking to
resume a session another live process is holding does not fail — the CLI silently
forks it and returns a brand-new ID in `init` (claude 2.1.259; resuming a finished
session returns the same ID it was given). Because the reported ID is always taken
at face value, that case needs no special handling.

**A failed launch advances a recovery rung**, persisted alongside the ID, which
`resolve()` reads back on the next start:

| State on disk | Launch |
|---|---|
| no file, not activated | `--session-id <pockodeID>` |
| no file, activated | `--resume <pockodeID> --fork-session` |
| `unstarted: true` | `--session-id <pockodeID>` |
| `recovery: ""` | `--resume <sessionId>` |
| `recovery: "fork"` | `--resume <sessionId> --fork-session` |
| `recovery: "fork"` + `resumeAt` | the same, plus `--resume-session-at <uuid>` |
| `recovery: "fresh"` | `--session-id <new UUID>` + a user-visible warning |

Forking is the middle rung because it is the least destructive move that can
still sidestep an ID the CLI already owns: it resumes the transcript *and* mints a
new ID, so the agent-side context survives instead of being discarded. `fresh` is
terminal — it never escalates further, so the ladder cannot loop — and it is the
only rung that mints its own UUID, which must be a real UUID because the CLI
rejects anything else.

Reaching `init` resets the rung to `""`, so a session that recovers does not stay
in recovery mode. Note that a state file plus `Resume == false` still resumes: a
recorded provider ID is proof the CLI owns that ID, which makes `--session-id`
certain to fail. This is a deliberate change from the older behaviour of falling
back to `--session-id` whenever the session was not marked activated.

The "no file, activated" rung also absorbs what used to be a separate legacy
migration path (`hasAssistantHistory()`, now deleted). Both faced the same
situation — a transcript may already exist under the Pockode ID, so using it as
`--session-id` is fatal — and activation now answers it directly: the agent has
answered here before, so an `init` must have been emitted, so the CLI owns that
ID. That is a stronger argument than scanning history for event types that
happened to look like output — and it is also why the rung is now nearly
unreachable: activation implies an `init`, which implies the file was written. What
is left is a session created before the mapping was persisted at all, or one whose
state file was lost.

**Failure is detected structurally, not by matching error text**: the process
exited without ever emitting `init`. Both fatal launches — the ID collision and
`No conversation found with session ID ...` — abort before the first turn, so
neither reaches `init`, and neither depends on an English message that upstream is
free to reword. The signal is only valid because a process is always created to
carry a message (`chat.Client.sendEvent` is the sole caller of
`GetOrCreateProcess` and sends immediately after); a CLI started with nothing to
do exits cleanly and emits no `init`, and would be misread as a failure. A process
Pockode cancelled itself (`Close`, shutdown) never escalates either — killing it
says nothing about whether the session was usable.

Reading "no init" as "the launch failed" is safe precisely because the failures
that motivated the ladder do not look like that: an expired login or a dead
endpoint still emits `init` before its `api_retry` storm, so a healthy session is
never forked merely because the network was down. The genuine false positive is a
CLI that dies before its first turn for reasons of its own — a crash on startup, a
kill from outside — and it costs one message, since the next launch forks,
succeeds, and resets the rung with the agent-side context intact. Only an
installation broken badly enough to fail every launch reaches `fresh`, where the
warning is imprecise rather than untrue: the Pockode transcript really is
unaffected, and there was no agent-side context to lose. Being terminal stops
`fresh` from looping but does not silence it — the warning goes out with every
launch made from that rung until one reaches `init` and resets it.

The `fresh` warning is emitted from the streaming goroutine rather than from
`Start()`. Claude's event channel is unbuffered, so sending before a consumer
exists would deadlock; it also has to come after `ReadStderr` starts draining, or
a CLI that fills the stderr pipe wedges while the warning waits.

`claude_resume.json` is written with
`filestore.WriteFileAtomic` — a half-written one would silently cost the user the
ability to resume that session. It is not on a hot path — it changes when the
provider ID changes or the ladder moves — so the fsync costs nothing measurable.
Sessions with no Pockode session ID (integration tests) skip the write entirely,
since `path()` would otherwise collapse to one file shared by all of them. Codex
keeps a `codex_resume.json` of its own, written the same way for the same reason
and with a much smaller job — see [Thread Recovery](#thread-recovery) for why it
needs no ladder.

### Forking

`claude.Agent.ForkSession` starts no process. It writes the forked session's
`claude_resume.json` ahead of time, so the first launch the user's first message
triggers is already the right one, and the states it can write are the whole
implementation:

| Fork | Seeded state | First launch |
|---|---|---|
| carries the conversation, cut at the anchor | `{sessionId: <source's provider ID>, recovery: "fork", resumeAt: <anchor message uuid>}` | `--resume <source's ID> --fork-session --resume-session-at <uuid>` |
| carries nothing | `{unstarted: true}` | `--session-id <pockodeID>` |

**The `fork` rung is what protects the source**, not a convenience. It is the only
launch that replays a conversation without claiming its ID, and the ladder only
ever escalates away from resuming (`fork` → `fresh`), so no retry of the new
session can decay into a plain `--resume` that would write its turns into the
source's transcript. Once the new session reaches `init` it owns a provider ID of
its own and the rung resets, exactly as a recovery would.

**`--resume-session-at <uuid>` is what makes a fork from the middle carry
anything.** `--resume` alone replays a conversation in full; adding it keeps the
transcript entry with that uuid, drops everything after it, and does so before the
session is forked. Both facts were measured against claude 2.1.263 and are pinned
by the shared suite's `ForkFromTheMiddle`: a fork taken at the first of two turns
knows the first and has never heard of the second.

Pinning by *message* rather than by *time* is also why the source's own state
stopped mattering. Whatever its process appends to its transcript — while the
fork is being taken, or hours later — lands past the anchor and is cut away by
the same slice. The same test forks from a source that is still running and makes
it talk again afterwards; none of it reaches the new session, and the source's
transcript keeps every turn.

**It is also why there is no uncut fallback.** An earlier design let a fork with
no anchor replay the source whole, guarded by "the source is not truncated and
has no live process". That guard cannot hold: `ForkSession` only *seeds* the
resume state, and the CLI reads the source's transcript when the forked session
first launches, which may be days later and after the user has talked to the
source again. An uncut replay would then deliver exactly the turns the user
forked away from — silently, since the fork reported `carried == true`. No anchor
now means no context, which the user is told about.

The optional companion flag `--resume-drops-turn` is deliberately **not** passed.
It asserts that everything being discarded belongs to one named turn and refuses
the resume otherwise, which is a guard for undoing a single turn; a Pockode fork
routinely discards many, so passing it would turn the normal case into a refusal.

**Naming the anchor needs the CLI's own uuid for that message**, which Pockode
keeps in `TextRecord.ProviderMessageID` (and the other record types that carry it) — `HistorySeq` means nothing to the CLI,
and one CLI message can become several records, so position cannot stand in for
it. `forkAnchorMessage` takes the last record in the copied history that carries
one. The message it names is kept whole, so a cut *inside* an assistant message
(text, then a tool call) brings that message across entire: the CLI reports the
tool call whose result was cut away as failed, which is a better mismatch than
dropping the very message the user forked at.

The mismatch runs the other way wherever the **last kept record names no
message** — a prompt Pockode sent, which the CLI never streams back and so leaves
without a `ProviderMessageID`, or a warning Pockode wrote itself. (A prompt does
have a uuid in the CLI's transcript: it goes out with its message id as its
`uuid` ([why](#stop-ends-the-background-work-too)), and claude 2.1.289 keeps that
as the transcript entry's uuid. Nothing records it as an anchor, though.) The
replay then stops at the last message the agent did speak, while the transcript
shows more, which is the safe direction — carrying less than the transcript
shows rather than more — and the only one available.

A fork anchored on a user message used to be the ordinary way into that
mismatch, and is not any more: `chat.Client.Fork` cuts that message away (*What
the cut means*), so the kept history normally ends on the agent's turn and the
replay stops exactly where the transcript does. **Normally, not always** — the
mismatch survives wherever the record *before* the anchor also names no message:
two prompts sent back to back while the agent worked, or a message Pockode wrote
itself — a work event, say — sitting in front of the anchor. Do not read the
change as having removed it.

Two situations carry nothing, both reported the same honest way —
`carried == false`, which makes `chat.Client` record it in the new session's
history:

- **no record in the copied history carries a message uuid** — history written
  before Pockode stored the uuids, or a session the agent never spoke in. There
  is no point to cut at, and replaying uncut is not an option (above). The second
  case has no memory to carry in any event.
- **the source has no provider session recorded, or gave up on the one it had**
  (`recovery: "fresh"`) — replaying it would fail, which is worse *after* telling
  the user it would not.

**A fork of a fork falls out of this** with nothing extra. The provider session
read from the source is the source's *own* source when the source has not
launched yet, and copied uuids survive `--fork-session` (the CLI keeps them), so
the grandchild's own anchor names a message that session really contains — and it
is at or before the source's own cut, because the grandchild kept a prefix of
what the source kept.

One promise can still be broken after the fact: a uuid the source's current
provider session does not contain — because it started over at some point and the
earlier messages live in a conversation it has abandoned, or for any other reason
an entry is no longer in that transcript — makes the first launch exit with
`No message found with message.uuid of: ...` before `init`. That is a launch
failure like any other, so the ladder escalates `fork` → `fresh` and the user gets
the `session_not_resumable` warning — late, but honest. A fork taken at the end
of the conversation is the one case it cannot reach: that anchor is the newest
message recorded, and nothing removes the newest entry from a transcript.

**`unstarted` exists because a forked session is [activated](#activation) at
birth.** Activation is otherwise proof the CLI owns the Pockode ID (the "no file,
activated" rung above), and that inference is false for a session whose transcript
was copied in: resuming it would fail, walk the ladder, and arrive at the
`--session-id` launch it should have started with — after telling the user Claude
"could not reopen this session's earlier conversation", about a conversation it
never had. Claude's answer records the fact in the state file that already decides
how the session opens; Codex needs no such flag, because its state file records
only where a conversation lives, so a fork that has not launched yet looks exactly
like a session that never started ([Thread Recovery](#thread-recovery)).
`unstarted` only means anything while no provider ID is recorded, because
recording one is precisely what stops a session being unstarted.

### Message Type Mapping

| CLI Message | Subtype / Field | Converts To |
|-------------|-----------------|-------------|
| `assistant` | `message.model` is `<synthetic>` | `WarningEvent` (the CLI's own notice, not the agent — [why](#why-activatessession-is-not-indicatesagentactivity)) |
| `assistant` | anything else | `TextEvent` + `ToolCallEvent` + `ThinkingEvent` (a `thinking` / `redacted_thinking` block — see [Thinking](#thinking)) |
| `user` | `isReplay: true` | `MessageIngestedEvent` for an echo of Pockode's own unread message, `PeerMessageEvent` for `origin.kind` `"peer"`, nothing for any other — handled before the parser ([The Read Point](#the-read-point)) |
| `user` | anything else | `ToolResultEvent` |
| `result` | any | `InterruptedEvent`, `ErrorEvent`, or `DoneEvent` (see below) |
| `control_request` | `can_use_tool`, `tool_name` is `AskUserQuestion` | `WarningEvent` + a `deny` that does not interrupt ([why](#refusing-the-clis-own-question)) |
| `control_request` | `can_use_tool` | `PermissionRequestEvent` |
| `control_request` | anything else | `WarningEvent` + a `control_response` error (the CLI blocks until answered) |
| `control_response` | answers an `interrupt` we sent | `InterruptedEvent` |
| `control_response` | answers a `stop_task` we sent | (no event — logged against its `task_id`, see [Stop Ends the Background Work Too](#stop-ends-the-background-work-too)) |
| `control_cancel_request` | — | `RequestCancelledEvent` |
| `system` | `background_tasks_changed` | (no event — updates the live task set, see [Background Waits](#background-waits)) |
| `system` | `task_progress` | `ToolActivityEvent` (see [The Task Lifecycle](#the-task-lifecycle)) |
| `system` | `task_notification` | `ToolResultEvent` for a backgrounded call, no event for any other |
| `system` | `task_started`, `task_updated` | (no event — updates the task tracker) |
| `system` | `local_command_output` | `CommandOutputEvent` |
| `system` | `thinking_tokens` | `ThinkingDeltaEvent`, the first of a stretch only (see [Thinking](#thinking)) |
| `system` | allowlisted subtypes | `SystemEvent` |
| `system` | other | (dropped — internal bookkeeping) |
| `progress`, `tool_progress`, `tool_use_summary`, `rate_limit_event`, `auth_status`, `prompt_suggestion`, `command_lifecycle` | — | (dropped — telemetry / host control) |

A `user` message carries tool results, whose `content` arrives in three shapes.
A JSON string is the result text as-is. An array is walked element by element,
and if any element is one the UI cannot render as prose — an image, a document,
a tool reference — the array becomes ordered [content
blocks](#content-blocks-and-attachments), which is how an image, a PDF and a
tool search's answer reach the transcript as themselves instead of as the raw
JSON they were flattened into before. An array with nothing like that in it is
joined back into one string as it always was: the subagent tool reports this way
and its report is Markdown, so forwarding the array verbatim would show the user
a wall of escaped JSON instead. An object, or content that does not decode at
all, is forwarded as raw JSON — there is nothing there to cut.

`system` subtypes are **allowlisted**, not denylisted: the CLI emits dozens of
internal subtypes (`session_state_changed`, `turn_duration`, `hook_*`, …) and
keeps adding more, so a denylist guarantees future transcript noise. The
allowlist (`userVisibleSystemSubtypes`) covers
`compact_boundary`, `informational`, `api_retry`, `permission_denied`, and the
`model_*_fallback` family. Unknown subtypes are dropped with a debug log.

The five task-lifecycle subtypes are taken out *before* the allowlist is
consulted, not added to it: they are signals about live state rather than
transcript entries, and what they produce — a progress line on a row, the outcome
of work that outlived its call — is not a `SystemEvent` at all. A plain `echo hi`
alone emits `task_started` and `task_notification`, which is what the allowlist
would otherwise have to keep out.

This mirrors the CLI's own SDK message adapter, which renders the same set and
ignores unknown subtypes. `api_retry` and `permission_denied` are deliberate
additions: the adapter drops them because the interactive REPL has its own retry
banner and denial dialog, which Pockode does not.

A `control_request` from the CLI is a *request*, not a notification: the CLI blocks
until it gets a `control_response`. Pockode serves exactly one subtype
(`can_use_tool`) and answers **everything else** with an error: a subtype no
version of this code has seen, a request with no body, and a body of the wrong
shape. An `AskUserQuestion` is answered too, but as a tool denial rather than a
protocol error — the request was served, and the answer is no.

Dropping a request with a debug log is the worst available failure — it costs nothing visible and hangs the
conversation forever, with neither the user nor the log saying a request went
unanswered, and there is no path back from it. Answering an error is recoverable
by comparison: the CLI fails that one call and the turn goes on. That is also why
a parse failure here declines instead of degrading gracefully into a raw
forward the way one in a *notification* does — a notification has nobody
waiting on it.

The one request that cannot be answered is one whose `request_id` itself is
unreadable; that logs a warning saying the turn may hang, because it is the only
case where silence is forced. `unsupportedControlSubtypes` names the six known
subtypes only to word the message ("Pockode does not support MCP elicitation"
rather than the raw subtype); it is not what decides whether to answer.

This is the opposite arrangement from `system` subtypes, and deliberately so.
There, an unknown subtype forwarded by default is noise, so the safe default is
to drop; here, an unknown subtype dropped by default is a hang, so the safe
default is to answer. Both are "unknown input takes the recoverable branch".

The `result` message is classified in this order:

1. `terminal_reason` starting with `aborted` → `InterruptedEvent` (2.1.222 sends
   `aborted_streaming` and `aborted_tools`). This is how the CLI itself
   classifies an abort; a denied tool ends the turn this way. Matched by prefix
   for the same reason control requests are declined by default: an abort read as
   a failure would let the work engine carry on with a turn the user stopped,
   and no other terminal reason the CLI defines uses that prefix. CLIs that
   predate the field fall back to matching `Request was aborted` in `errors`.
2. `is_error` → `ErrorEvent` carrying `errors` (or `result`, which is where a
   `success` subtype flagged `is_error` puts its message).
3. background tasks still running → nothing at all (see
   [Background Waits](#background-waits)).
4. otherwise → `DoneEvent`.

A Stop during a running turn therefore ends it twice: the `interrupt`'s
`control_response` and the aborted `result` each map to `InterruptedEvent`,
and both are recorded (measured on claude 2.1.330: two `interrupted` records
17ms apart), and the client draws one ending line for the two. The CLI's own
report of the cut call — an `is_error` `tool_result` saying it was stopped —
comes 9ms after the first, which is why a late *error* result does not make a row
[finished after the Stop](../tool-call-ui.md#status).

### Background Waits

A turn that started a background task (`run_in_background`) ends with an ordinary
`result` frame, and the CLI then resumes output **on its own** when the task
finishes — no input from the host. Both frames of such a turn are identical in
every field (measured on claude 2.1.263: `subtype: success`, `is_error: false`,
`terminal_reason: completed`), so nothing in the ending itself says whether it is
the last one.

Pockode says so outright: the adapter emits a `BackgroundWaitEvent` in place of
the pseudo-ending, and `session.ReduceTurn` parks the turn on a `background`
blocker ([Turn State](#turn-state)). The turn is neither over nor being worked
on, and every surface can say which.

**This replaces swallowing the ending**, which is what the adapter used to do so
that the wait read as one long thought. It worked in the sense that nothing
downstream had to know, and the cost was that nothing downstream *could* know: a
spinner and a Stop button and a work item claiming to be running for hours of a
turn nobody was running, with the reaper needing a hole cut in it to avoid killing the
tasks. The event is recorded like any other, so the wait is visible
in the transcript where it happened.

**Only content ends the wait.** `SignalOutput` — text, a tool call, another
agent's message (a subagent messaging its parent brings the turn back) — and
`SignalToolResult` — a result — clear the blocker, because content is the only
proof the CLI resumed. A `system`
frame does not, and that exclusion is load-bearing rather than cautious: the
background task list changing *is* a `system` frame, so counting it would make a
task **finishing** look like the turn coming back. The task's outcome itself is
excluded for the same reason. A `tool_result` with subtype `background_result` or
`background_lost` records how background work ended — as the CLI reported it, or
as Pockode observed it — not the model saying anything, so `agent.TurnInputOf` maps it
to `SignalNoise`: it is stored and shown like any result, but it neither ends a
wait nor opens a turn. The proof the CLI resumed is what the model writes after
it. The same holds once the turn
is over: a task that outlives the wait's budget is recorded when it finishes and
leaves the session idle, and only the model's reply to it starts a turn. A
`background_lost` delivered when a session restarts cannot open a turn ahead of
the prompt the process was started for, either; nor can the CLI's own report of
the lost work end that prompt's turn
([A Result Ahead of the Message](#a-result-ahead-of-the-message)).

**Tracking what is live.** The only usable signal is `system` /
`background_tasks_changed`, whose payload is every live task after the change.
It is a *level*, not an edge — the CLI's own guidance is to replace your set with
each payload rather than pair `task_started` / `task_notification` bookends, so a
missed bookend cannot wedge a stale indicator — and it is per-process: nothing is
emitted at startup, so `backgroundTaskTracker` is created with the process and
starts empty. Tasks flagged `ambient` (housekeeping, live-update watchers) are
excluded, because the CLI tells hosts to keep them out of activity indicators and
they must not hold a turn open either. The set is live state and never enters an
event record or the history: a snapshot of it becomes a lie the moment a task
finishes. A payload the parser cannot read **empties** the set — an empty set only
costs the parking (the turn ends the way it did before this existed, noisily but
recoverably), while a stale non-empty one would park the turn with nothing left
to clear it.

**What gets parked.** Only a normal ending. The abort and `is_error` branches
run first and still produce `InterruptedEvent` / `ErrorEvent`, because both are
real endings. Narrowing further — to `terminal_reason == "completed"` — would be
wrong: besides `completed`, the reasons that survive both branches are
`hook_stopped`, `tool_deferred`, `background_requested` and `stop_hook_prevented`,
and the CLI itself describes turns ending via the first three as ones that "may
only be answered on continuation/resume" — to-be-continued by construction, the
same class the fourth belongs to. The reasons that really are failures
(`max_turns`, `budget_exhausted`, the API and model errors) are all built with
`is_error: true` and never reach the parking branch.

**Nothing here bounds the wait.** The parking cannot be open-ended — session-scoped
monitors never finish, and a model can start a task and be genuinely done — but
the bound is not the adapter's. It is the `background` row of the lease table
([The Lease Table](#the-lease-table)), which ends the turn with a `WarningEvent`
and then a `DoneEvent` once the budget runs out, after which everything falls
back to the behaviour it had before background waits existed: idle, then the
usual auto-continuation.

The adapter used to hold a timer of its own for this, and removing it is the
point rather than a tidy-up. That timer could only measure **silence**, because
the adapter had no way to ask whether a turn was parked; it had to be pushed out
by any sign of activity, disarmed by any real ending, and grown across firings to
compensate. The lease knows the turn is parked, so it measures the thing it is
actually about, and there is one budget rather than one per adapter.

**Telling the agent, not just the user.** A warning in the transcript is only half
of "no silent failures": the agent is about to be nudged and would have no idea
Pockode stopped waiting for its task. `agent.SessionNotifier` is how the reaper
leaves a one-shot explanation; Claude implements it with `cliSession.QueueNote`,
and `SendMessage` prefixes the note to the **next** prompt inside a
`<system-reminder>` block. The wrapping happens at the CLI boundary only, so the
user's message is stored in history as written and the frontend needs no
knowledge of it. The lost-task report below uses the same channel. An agent that
has nowhere to put a note simply does not implement the interface — the note is
an explanation, never a correction, and the transcript carries the fact either
way.

**Why the process is not collected in the meantime.** A process waiting on
background work looks exactly like an abandoned one, since the wait produces no
events to refresh `lastActive`; collecting it would kill the very tasks being
waited for, with no explanation anywhere. The reaper reads the turn state, so a
`background` blocker is simply a different row of the lease table — there is no
separate predicate, and no optional interface for it to type-assert for; an agent
without the concept simply never emits the event.

That row is deliberately not keyed to the live task set, for the same reason the
blocker is not: the set only shrinks when the CLI sends another frame, so after a
silent or dead process it would stay non-empty forever. The blocker is cleared by
the CLI resuming, or by the budget ending the turn — and the process then falls
to the idle row with `lastActive` untouched, which by then is a day old, so it is
collected on the next pass rather than granted a fresh idle window for an ending
Pockode wrote itself.

#### Stop Ends the Background Work Too

Stopping during a wait was once thought to need no compensation: the CLI
acknowledges an `interrupt` even with no turn running, so a parked turn gets its
`InterruptedEvent` through the normal path. That part holds. The conclusion did
not, because **an `interrupt` only ends the turn** (measured on claude
2.1.289). A backgrounded Bash, a `Monitor`, a background subagent all keep
running. When one finishes, the CLI queues its notification and **starts a new
turn of its own**, and what the model writes in it Pockode correctly reads as
the CLI resuming (`SignalOutput`). The user pressed Stop, saw `interrupted`, and
some time later the agent went on talking. Session histories carried instances
of exactly that: tool calls after an `interrupted`, with no message from the
user in between.

So `SendInterrupt` stops the turn **and the background work it left running**.
That is what the CLI's own protocol means by Stop: its description of
`cancel_queued` names "a remote UI's Stop button" as the client that wants
everything stopped. The process is not killed. Its lifecycle (leases, resume,
the lost-task report) is a separate matter, and a Stop must not drag it in.
Claude's `SendInterrupt` sends, in this order:

1. **`stop_task` for every live non-ambient task**, read from the same tracked
   set that parks the turn. A stopped task ends with a `task_notification` of
   `status: "stopped"` and **does not wake the model**. For a backgrounded call
   that notification is recorded as its `background_result` like any other
   outcome — an error saying the task was stopped before it finished — so the
   transcript shows what the Stop ended. Ambient tasks are left alone, because
   they are the CLI's own housekeeping and not the turn's work.
2. **`interrupt` with `cancel_queued: true`.** This drops notifications already
   queued for a turn that has not started. It is not enough without step 1: a
   task that finishes *after* the interrupt queues a new notification and wakes
   the model anyway. An older CLI ignores the field. The queue it empties is not
   only notifications: a message the user sent mid-turn that the CLI has not
   folded in yet waits there too, and goes with them — without the field it
   would survive the interrupt and run as a turn of its own (a work's
   `work_updated` notice steered mid-turn is one such message, which is why the
   work engine puts it back when the turn ends aborted —
   [work-system.md](work-system.md#input-9-a-notified-change)). So each prompt
   goes out with its message record's id (`Prompt.ID`) as its `uuid`, and every
   one of those the response lists under `cancelled` becomes a
   `MessageDiscardedEvent` naming the message by that id, ahead of the
   `InterruptedEvent` so that it lands in the turn the Stop ended
   ([the record](../agent-event.md#a-discarded-message-message_discarded)).
   The response is the signal, not the CLI's `command_lifecycle` frames: the
   message whose turn the interrupt aborts gets a lifecycle `cancelled` too, yet
   it was read, and is not in the list (measured on 2.1.289). A uuid in the list that
   Pockode did not send — the CLI may enqueue commands of its own — is only
   logged. Two cases go unreported: a message with no record, and so no id, to
   send (its failed history write is already logged as an error); and an older
   CLI without `interrupt_cancel_queued_v1`, which ignores the field, so nothing
   is discarded and the list never comes. Which messages to read the list
   against is kept in `unreadMessages`: those sent and not yet echoed back
   ([The Read Point](#the-read-point)). A message the CLI has read is not
   cancelled, and one that outlives a Stop stays in the set, so its later echo
   is still its read point.

The tasks are stopped first, so the window in which one finishes and queues a
notification is as small as possible. The order also decides what comes back,
and on 2.1.289 it was the same every time, for background Bash, Monitor, and
Bash started by a background subagent: `background_tasks_changed []`, then
`task_updated status: killed`, then `task_notification status: stopped`, then
the `stop_task` response, then the interrupt's. Nothing depends on that last
step. A `stopped` notification is recorded as a `background_result`, which is not
a turn signal ([Background Waits](#background-waits)), so one arriving *after*
the interrupt's acknowledgement is recorded in place and the turn stays aborted.
`TestIntegration_StopDuringBackgroundWait` checks what Stop is for, not the
order: after Stop it watches past the time the task would have finished, lets
the stopped task's own error result through, and fails on anything else — the
task completing, or the model producing anything.

**A `stop_task` response is never the interrupt's acknowledgement.** The turn
ends on the interrupt's `control_response` alone. A task that cannot be stopped
must not keep the turn from stopping, so each `stop_task` is fire-and-forget:
success is logged, and failure is logged at warn level with its `task_id`. A
failure does not mean the task had already ended, because the CLI acknowledges
an unknown or finished `task_id` with `success`. It means the CLI cannot handle
the request at all: an older one does not know the subtype, a host without the
callback registered says so, or the `task_id` is not a string.

**A lease that expires stops the same way.** `requestStop` (the turn and answer
rows of [the lease table](#the-lease-table)) calls the same `SendInterrupt` a
user's Stop does: once Pockode says a turn is over, the agent must not come back
on its own. **The background row deliberately does not.** Running out of the
wait budget means Pockode stops *waiting* for the work, not that anyone asked for
it to stop, so it delivers the ending the CLI never sent — a warning, a note for
the agent ([above](#background-waits)), then the usual auto-continuation — and
leaves the tasks running. If one finishes, the CLI resumes as it would have
without the budget; if the process is collected first, the next start reports
them lost.

**Scheduled work is not stopped.** The CLI's cron jobs (`CronCreate`,
`ScheduleWakeup`) are not background tasks, and on 2.1.289 they still fire on
time after an interrupt. The protocol has no request to cancel them. They are
future actions the agent explicitly scheduled, not the interrupted turn carrying
on, so Stop does not reach them: an agent that scheduled a wakeup can still come
back after Stop.

Codex has no background tasks, so its interrupt only has the turn to stop.

#### A Discarded Answer Reopens Its Question

A message answering posted questions (`answering`) can be among those a Stop
discards, and the questions left the unanswered list the moment the message
reached the CLI (`chat.deliverAnswers`). So the turn keeps them aside rather than
letting them go: `SignalQuestionResolved` carrying the message's id moves each
question from `TurnState.Unanswered` into `TurnState.Delivered`, and the
`message_discarded` event translates to `SignalMessageDiscarded`, which moves the
ones that message answered back, appended at the end. Nothing is written about
the question itself: the message record still says it was answered, and the
discard record says what became of the message — the reopening is live state,
held where the list is.

`Delivered` lives only as long as the session keeps running. An ending that
leaves the session idle clears it, because a message the CLI took in before
then has been read, and the one thing that discards a message reports it ahead
of the ending; so it is neither stored nor sent, and no restart can find a
discard to wait for. An ending that hands over keeps it
([Handing Over to a Queued Message](#handing-over-to-a-queued-message)): the
messages queued behind the one handed over to are still unread, and a Stop in
the new turn can discard them — as can a Stop already in flight when the
result arrived. The projection keeps it across the same records
(`projection.handsOver`). Two lifecycle edges
are settled by the same list:

- **A step advancing or a work closing** lets go of `Delivered` along with
  withdrawing `Unanswered` (`chat.Client.WithdrawQuestions`), without a record:
  the question was answered and the transcript says so. A discard arriving after
  that leaves it answered — bringing it back would put it on a step that is over,
  where nothing would ever withdraw it.
- **Two answers racing for one question** are both accepted (see
  `SendAnswers`), and only the one that took it off the list holds it; a discard
  of the other changes nothing.

A fork reads the same thing off the copied records (`projection.State.Unanswered`):
a `message_discarded` reopens what the named message answered. It differs from
the live list in one place, deliberately: a step advancing between the answer
and the discard writes nothing, so a fork cut after the discard has the question
open where the source has it answered. That is the truth for the fork — its
agent never read the answer either — and a fork is a plain session on no work's
step, so there is no step for the question to be stranded on.

One narrow window is left open. A Stop answered before `deliverAnswers` has
applied its resolve (the CLI round trip has to beat a few lines of Go) finds
nothing in `Delivered`, and the question stays answered.

#### The Task Lifecycle

Beside that level signal, Claude runs a per-task edge stream on `system` frames,
and it is what the transcript is built from — which call is running, what it is
doing, and how backgrounded work ended. Measured on claude 2.1.263:

| Subtype | Payload | Read as |
|---|---|---|
| `task_started` | `task_id`, `tool_use_id`, `description`, `subagent_type`, `is_backgrounded`, `spawn_depth`, `task_type`, `workflow_name`, `prompt`, `skip_transcript`, `ambient`, `owned_by_subagent` (seen on 2.1.357) | registers the task: the `task_id` → `tool_use_id` join, and whether this call's own result will be a placeholder |
| `task_progress` | `task_id`, `tool_use_id`, `summary`, `description`, `last_tool_name`, `usage{total_tokens, tool_uses, duration_ms}` | a `ToolActivityEvent` on that call; on a subagent's task, `usage` and `last_tool_name` are its `Subagent` progress; a workflow run's is read [on its own terms](#workflow-runs) |
| `task_updated` | `task_id`, `patch{status, description, end_time, total_paused_ms, error, is_backgrounded}` | a field changed; only `is_backgrounded` is read — a status and an end time say the task is over, and the notification says that with the outcome attached and an id to hang it on |
| `task_notification` | `task_id`, `tool_use_id`, `status` ∈ `completed`/`failed`/`stopped`, `output_file`, `summary`, `usage`, `resource_links` | the outcome, recorded only for a backgrounded call; a subagent's carries its final `usage` into the record's `subagent` |
| `background_tasks_changed` | `tasks[]` of `{task_id, task_type, description, ambient}` | the live set, above |

Six things about that table are not guessable from it, and the first two were
measured only after the design had assumed the opposite:

- **`task_progress` carries no `summary` on 2.1.263**, though the schema
  documents that field as the progress line. What arrives is `description`
  ("Running <description>"), so the adapter reads `summary ?? description` — the
  documented field first, so the better line wins the day the CLI starts filling
  it — and emits nothing when both are empty.
- **A non-backgrounded subagent `Task` also gets a `task_notification`, and it
  arrives before that call's own `tool_result`.** So only a call whose task is
  backgrounded (`is_backgrounded`, or [a workflow run](#workflow-runs)) may turn
  one into a record; every other call reports its outcome through its ordinary
  result, and recording both would write one ending into history twice.
- **`task_started` arrives before the call's `tool_result`**, which is what lets
  the placeholder be stamped as one while it is being parsed, with no retroactive
  record. This one was measured because the code was about to depend on it, and
  it held.
- **`task_updated` carries no `tool_use_id`**, only `task_id` — the whole reason
  the join map exists.
- **A backgrounded subagent can complete more than once.** Measured on claude
  2.1.330: a background subagent that backgrounded a command of its own and
  ended its turn got a `completed` `task_notification` 5.9s in ("the command is
  running in the background…"), and when the command finished the CLI woke it
  under a *new* `task_started` for the same `tool_use_id`, whose notification 43s
  in was the real report. Recorded as the outcome, the first settled the row
  while the subagent was still at work, and the turn's end showed no agent
  alive. So a subagent's `completed` notification is held while a backgrounded
  task started from inside it is still live: the adapter keeps each call's
  `parent_tool_use_id` until its result (`noteCall`), so a task knows whose work
  it is. The call stays owed an outcome — a process dying in between reports it
  lost, like any other backgrounded call — and the resumed task inherits the
  agent id the placeholder named. Nothing is dropped by holding it: what the
  notification says is the subagent's last text, already in the transcript.
  A Stop is the one way out that wakes nothing: it stops live background tasks,
  and a held subagent's own task has already ended, so when its last
  background child ends `stopped` the subagent is recorded as stopped with it
  (`releaseStopped`) rather than drawn running until the process goes away.
- **`tool_use_id` is optional on the edges too.** A task with none is a task no
  tool call asked for (scheduled and housekeeping work) and has no row to belong
  to, so the frame is dropped rather than rendered loose: a progress line that
  cannot say what asked for it is worse than silence. `ambient` and
  `skip_transcript` tasks are filtered for the same reason, recorded at
  `task_started` so the whole lifecycle is filtered with one decision.

A `stopped` notification's `summary` is empty or repeats the task's description
(measured on claude 2.1.357, for a command and a workflow), so the adapter says
that the task was stopped in its own words, followed by the summary only when it
says something else.

After a process died with background work running, the next one reports that work
as `stopped` with `reason: "unfinished_at_resume"` and no `task_started` (same
version, same two kinds of task). The new tracker does not know the task, so the
frame is dropped, and `background_lost` stays the one record of that ending.
Tasks a Stop ended are reported again the same way, without the `reason`, and
dropped the same way: their `background_result` was recorded at the Stop. Either
report is followed by a result of its own
([A Result Ahead of the Message](#a-result-ahead-of-the-message)).

Tracker entries are removed on `task_notification` **whether or not the frame
produced anything** — the cleanup is deferred at the top of the handler, so the
resolve below still finds the task while a dropped one is forgotten just the
same. Without that, an hours-long process starting ambient watchers leaks an
entry per task.

The join is also read in the other direction, at one tool call: `TaskOutput`
fetches a task's output and names the task by `task_id`, which nothing outside
this process can turn into the `tool_use_id` the transcript joins on. So the
adapter resolves it while parsing the call and sends the answer along as
`origin_tool_use_id` (`originOfCall`). `TaskStop` — and its older names
`KillShell` and `KillBash`, which name the task by `shell_id` — is resolved the
same way, since it too names its task and nothing else. A fetch made after its
task settled — or
by a process that did not start it — resolves to nothing and the field is simply
absent, which the client is required to treat as ordinary; the reasoning, and why
the output is not recorded as a second `tool_result` on the original call, is in
[tool-call-model.md](../tool-call-model.md#a-call-about-an-earlier-call).

What the records mean once they reach the client, and why the placeholder is kept
beside the outcome, is [tool-call-model.md](../tool-call-model.md#background-lives-on-tool_result-twice).

**Tasks lost with the process** (`background_loss.go`) are reported at the *next*
start of that session, not when they die. Background tasks live inside the CLI
process, so an idle reap, a stop, or a server restart takes them along — and at
that moment there is nowhere to say so: the event channel and the history writer
are closing behind the process, and on shutdown the whole write path is going
away. So what was running is persisted to the session directory and turned into a
`WarningEvent` plus a queued note when the session next starts, which is both the
one delivery that works for every way a process can die and the moment it matters
— when the conversation that was waiting continues. The record holds two fields:
`lostTasks`, how many were running, and `lostCalls`, the `tool_use_id`s they
belonged to. Each lost call gets a `tool_result` carrying `subtype:
"background_lost"` and `is_error`, ahead of the warning. That result is not what
makes the row true: the `process_ended` record the dying process left already
settled it on the client, which has no reason to wait for a next start that may
be days away ([frontend-state.md](frontend-state.md#tool-runs)). It is the
explanation arriving later — on the row for the user, as the queued note for the
agent — and it settles only a row whose `process_ended` the client never loaded,
or that never got one — a session stopped by an older build, whose shutdown
wrote none, or one whose stream `Shutdown`'s drain gave up on. (A hard kill
writes neither record; the [restart repair](#restart-repair) supplies the
`process_ended`, and the loss itself goes unreported.)
The subtype is kept apart from `background_result` because the author differs —
that one is what the CLI said, this one is what Pockode observed of a process it
killed or watched die
([tool-call-model.md](../tool-call-model.md#a-third-subtype-with-a-different-author)).

**The two fields come from two unrelated streams on purpose.** `lostTasks` is
counted off the `background_tasks_changed` level; `lostCalls` comes from the task
lifecycle's own set of backgrounded calls that have not reported an outcome. The
CLI's schema says the ordering between those streams is unspecified and that they
must not be correlated, so neither is derived from the other, and each half
stands alone: a count with no ids delivers the warning only, ids with no count
reach the rows only, and a record written before `lostCalls` existed still reads
as the summary-only behaviour it had then. Two details carry that
guarantee: the record is written synchronously in `Close` (the last point a server
shutdown waits for) with the streaming goroutine covering only deaths the process
inflicted on itself, and reading is split into `peek` / `clear` so the record is
dropped only after the explanation actually made it onto the event channel — a
record consumed before delivery would be a silent failure about a silent failure.

The CLI's own recovery path (`CLAUDE_CODE_RESUME_INTERRUPTED_TURN`, which reads
`orphaned_background_tasks_pending_notification` on resume) was evaluated and not
adopted: the same switch also replays or synthesizes a continuation prompt, which
would collide with the work engine's own nudge and corrupt its accounting,
and its benefit — telling the agent — is already covered by the queued note, while
the user side would still be unexplained.

What this means on the work side is covered there: why the work item stays
`active` with no wait, why its activity reads `background`, and why nothing
nudges it
([Background Waits and the Work Item](work-system.md#background-waits-and-the-work-item)),
and why messages sent through the other, non-idle paths are *not* deferred until
the wait ends
([Follow-ups During a Background Wait](work-system.md#follow-ups-during-a-background-wait)).

#### Workflow Runs

Claude's `Workflow` tool runs a script that orchestrates subagents, always in the
background. A run is recorded as any backgrounded call is — `background_started`,
then `background_result` or `background_lost` — with no status or subtype of its
own. What differs is what the CLI says about it, all measured on claude 2.1.357:

**`task_started` carries no `is_backgrounded`**, so `task_type: "local_workflow"`
is read as backgrounded (`startTask`). It precedes the launch receipt, as for any
call. A script that does not parse starts no task: its result is an ordinary
`is_error` one, and stays one.

**The receipt is what identifies the run.** The call's input may be a script, a
saved name or a path, and need not name the run at all; the receipt's
`tool_use_result` does, for every way of launching:

| `tool_use_result` | `workflow` on the record | |
|---|---|---|
| `workflowName` | `name` | declared by the script's `meta` |
| `summary` | `description` | likewise |
| `runId` | `run_id` | `wf_…`; `task_started.run_id` is a different id, which names no run |
| `transcriptDir` | `transcript_dir` | `<the CLI's session directory>/subagents/workflows/<runId>`, where the CLI writes the transcripts of the run's agents |
| `scriptPath` | `script_path` | the script's file, for an inline script too |

It also carries `status: "async_launched"`, `taskId` and `taskType`, which are not
kept: a task id means nothing once its process is gone. The record is
`agent.WorkflowReport`, on the receipt only; the projection carries it onto the
result that supersedes the receipt, so an item has it however the run ended.

**How a run ends:**

| Ending | `task_notification` | Wakes the model |
|---|---|---|
| completed | `completed`, `Dynamic workflow "<description>" completed`; the output file is JSON whose `result` is what the script returned | yes |
| failed | `failed`, `Dynamic workflow "<description>" failed: <error and stack>`; the output file is empty | yes |
| stopped, by [Stop](#stop-ends-the-background-work-too) or the model's `TaskStop` | `stopped`; the output file is empty | not after a Stop |

So the output file is named on the outcome only for a completed run. A run can end
before the turn that launched it does; its wake-up is then a second turn.

**Resuming a run (`resumeFromRunId`) is a new launch**: a new call and a new task
with the same `runId`. The earlier call gets no further events and keeps its
ending, so a run id can be on several calls and is no join key for one.

**The agents inside a run start tasks whose tool calls are never on stdout.**
Nothing about them has a row, so they are excluded at `task_started`:
`owned_by_subagent` *and* a `tool_use_id` this process never reported a call for
(`seenCalls`). Neither half is enough alone — an ordinary subagent's tasks are
`owned_by_subagent` too, and do have rows. Those running in the background are in
`background_tasks_changed`, so a Stop stops them, and a process dying counts them
in `lostTasks` beside the workflow.

**The agents of a run come from its progress frames**
(`agent/claude/workflow_progress.go`). Its `task_progress` carries one of:

| Field | Sent | |
|---|---|---|
| `workflow_progress` | when an agent is queued, starts or ends, and otherwise at the first activity about 10 s after the last list | every phase and agent of the run |
| `workflow_agent_tool_calls` | between two lists | `{index, toolCalls}` of the agents that made a call; absolute counts |

A frame with neither says nothing about the agents and erases nothing. The rest
of the frame is not forwarded: its text only repeats the run's description or an
agent's label. The run's `task_notification` carries the list once more, with
`workflow_progress_omitted`, how many entries were cut from it (only 0 has been
measured). So an agent a list leaves out stays as it was, and one missing from a
cut final list whose ending is not known is `interrupted` with no
`ended_with_run`: nothing is claimed about it. A process that dies sends no
final list, and the notification the CLI sends for that run once the session is
resumed carries none.

A list has two kinds of entry:

| Entry | Fields |
|---|---|
| `workflow_phase` | `index`, `title` |
| `workflow_agent` | always `index`, `label`, `model`, `state`, `promptPreview`; `phaseIndex` and `phaseTitle` unless it is outside any phase; `agentId` and `startedAt` once it has started; and, as they come to apply, `queuedAt`, `attempt`, `lastProgressAt`, `lastToolName`, `lastToolSummary`, `tokens`, `toolCalls`, `durationMs`, `promptFramed`, `resultPreview`, `error`, `endedWithRun`, `cached` |

- **`index` is the agent's name**, unique in the run and there from the first
  list. `agentId` is not: a queued agent has none.
- **A listed phase has not necessarily started.** Every phase the script declares
  is listed from the first frame; one has started when an agent has its
  `phaseIndex`. A phase entered again keeps its index, an undeclared one is
  appended when first used, and a child `workflow()` is one phase, `▸ <name>`,
  whose own phases are not shown.
- **`state` is `start`, `progress`, `done` or `error`.** `start` with no
  `startedAt` is queued, and an agent still queued when its run is stopped stays
  so in the final list.
- **An agent a resumed run reuses** is `done` and `cached`, with no tokens, calls
  or duration.
- **Every list repeats every agent**, at 0.5 to 1.2 KB each, and agents changing
  together send lists as little as 20 ms apart. That is why only the changed ones
  leave the adapter, and why the chat watcher paces them
  ([subscription-system.md](subscription-system.md#chat-delivery)).
- Never seen: an `attempt` above 1, and a run of more than 40 agents.

**An agent's whole work is in its transcript**,
`<transcript_dir>/agent-<agentId>.jsonl`, which the CLI writes as the agent goes,
and nowhere else: neither `--forward-subagent-text` nor the `initialize` option
`forwardSubagentText` puts these messages on stdout. `WorkflowAgent` keeps the
`agentId` (`agent_id`), and the file is read when somebody opens the agent
([below](#reading-a-workflow-agents-record)). A resumed run writes to the same
directory. An agent it runs again may keep its id and go on in the same file, or
get a new id and file; both were seen. So the id is always taken from the
launch's own list, never found by label.

What is read of a list becomes `agent.WorkflowAgent`, by the agent's `index` in
the run. A list names an agent's current tool, a count does not, so `tool_name`
is present only while the last list's `toolCalls` equals the newest count. The
texts are kept up to a limit (`workflow_progress.go`), since a run can have a
thousand agents: 1,000 characters of a label's first line, 2,000 of an error, and
1,000 of the `resultPreview`, which the CLI has itself cut to about 400. An
agent the CLI reports as an `error` with `endedWithRun` was cut short by its
run, not failed.

Two things leave the adapter:

- **Live, a `ToolActivityEvent` with `Workflow`** on the launching call: the
  agents the frame changed.
- **Recorded, a `WorkflowPhaseEvent`**, keyed by the launching `tool_use_id` and
  the phase's index. The run id would not do, since a resumed run shares it. One
  is written when the phase's first agent appears, with names and no states,
  which gives the phase its place in the transcript. Another is written once all
  its agents have ended, and at the run's end for each phase whose newest record
  does not already say how they ended. A script can feed one phase an agent at a
  time, ending the phase with each, so an "all ended" record waits until the
  phase has twice the agents of the last one: about log n records of n agents.

**No agent outlives its run.** Ahead of a run's outcome the adapter records how
each agent ended: by itself, `interrupted` with the run's ending in
`ended_with_run`, or `not_started`. When the process goes, however it does, the
same is emitted ahead of `process_ended` (`agent.EmitAtExit`). If nothing could
be written, because the server itself was killed, the projection settles what is
left when the launching item settles (`endRun`,
`server/projection/workflow.go`).

A phase record moves no turn. A run usually outlives the turn that launched it,
so most phases begin during a background wait, which their records must not end;
measured, they are filed in the parked turn. One recorded with no turn open goes
to the end of the newest turn, and opens none.

#### Reading a Workflow Agent's Record

`workflow_agent.read` (`ws/rpc_workflow_agent.go`) serves one part of an agent's
transcript file. **The file is read when somebody opens the agent, a part at a
time, and never copied into the history.** The 87 files of one machine were 1.3 GB
together (median 5.9 MB, largest 66.5 MB), nearly all of it images and lines the
CLI writes for itself. What outlives the file is what the phase's record holds:
the agent's state, figures, error and `resultPreview`.

**The format is internal to the CLI.** It was measured on claude 2.1.357, the only
version whose workflow records were at hand. Ordinary subagents' files have the
same format, and the fields read here were in all seven versions looked at, 2.1.330
to 2.1.357. So a line of an unknown type is skipped, and a file with lines of
which none can be read is `unknown_format`, not an empty transcript. A change of
format costs this view and nothing else.

**Nothing from a client becomes part of a path.** The request names a session of
the bound worktree, the launching call and the agent's `index`; the run's
directory and the agent's id are what Pockode holds of them, the live state first
and then the history. The directory is CLI output, so it is not opened as it
stands either. Its last segments must be
`projects/<project>/<session>/subagents/workflows/<run id>`, with the recorded run
id, and only what is below `projects` is used, looked up through an `os.Root` in
the `projects` directory of each Claude profile. So a link cannot lead out, a run
made under a profile since removed is still found, and the file itself has to be
regular (`agent/claude/agent_record.go`).

**The parser and the fold are the stream's own.** A line has the stream's
`message` unchanged, so it goes through `parseAssistantEvent` /
`parseUserEvent`, the thinking clock (on the lines' timestamps) and a
`projection.Projection` of its own, and comes out as the `PageItem`s a chat is
made of. What a record adds (`agent_record_lines.go`):

- The CLI's other line types, `isMeta` notes, the summary after a compaction and
  `[Request interrupted by user]` are dropped. A compaction itself is a
  `record_note` item. An unknown type is skipped.
- The first user line is the prompt, sent as `prompt`, not as an item, without
  [the harness text before the task](#the-harness-text-before-the-task).
- The CLI's messages about the account keep their text and lose
  `auth_failure` and `usage_limit`: those would offer to act on an old state.
- Images are described (type, size, dimensions) and marked `not_loaded`, with a
  `record_image` to fetch each by ([below](#one-image-of-a-record)). They are
  nearly all of a record's bytes.
- A result has no `duration_ms` or `exit_code` of its own: the tool's structured
  output, where the stream has them, is missing from 97% of the results. Its
  `started_at` and `ended_at` are the two lines' timestamps.

**Ids and cursors are places in the file.** A cursor is the byte offset of a line;
an item's id is its line's offset × 1024 plus the block's place in it. So the
same item has the same id in every part. The fold's own ids count from one per
fold and would collide between parts. Bytes behind the last line end are a line
still being written, and wait for the next read.

**Every part stands alone** (`agent_record_window.go`). An older part goes back
until each of its results has its call. A newer part starts at the oldest call
the agent is still making, so that call is sent again, under its id, when its
result arrives or the agent ends; and one that has to stop short of the end goes
on until the calls of the message it is in are answered. A call with no result is
`running` only while the agent is, and only until the model writes another
message: an agent cut short and resumed leaves calls that will never be answered.

**What bounds a read:**

| | Limit |
|---|---|
| messages in a part | 50, up to 200 on request |
| text and input in a part | stops after 1 MB |
| one value, one line | 256 KB, 1 MB; the rest is cut, with an `omitted` note |
| a line held in memory | `agent.MaxLineBytes`; of a longer one only the ends are read, to say what it was |
| file gone through | 64 MB |
| to keep a call with its result | up to 1,000 more messages and 64 MB more of the file; past 2 MB of text, 1 KB of each |
| reads at once | 3 per process |

Measured over the 87 records on one machine, whole, page by page: 81 ms for the
worst page and 414 KB for the largest.

| Request | |
|---|---|
| `session_id`, `tool_use_id`, `index` | the agent |
| `before` or `after`, with `record_id` | a cursor and the record it is from; neither for the newest part |
| `limit` | in messages |

| Reply | |
|---|---|
| `status` | `ok`, or why there is nothing: `pending` (running, nothing written yet), `empty`, `none` (no id: not started, or recorded before ids were kept; or no launch receipt, so no directory), `gone`, `unknown_format`, `unreadable` (with `reason`), `superseded` |
| `record_id` | the record this is from. `superseded` is a cursor of another one than the agent has now |
| `ended` | whether the agent had been reported ended before the file was read. With no `has_newer` this was the last read, unless the client saw the agent at work: the CLI writes an agent's last line just *after* reporting it done (15–17 ms after for five agents of six, claude 2.1.357), so such a client reads once more 500 ms later |
| `items`, `prompt` | the part, and the prompt when the part has the beginning |
| `has_more`, `before` | older parts; not in the reply to `after` |
| `has_newer`, `after` | newer ones; not in the reply to `before` |

There is no subscription: a client follows by asking with `after`
([when it does](../tool-call-ui.md#following-a-running-agent)).

**Known limits:**

- **A record can be gone while the session is not.** The CLI deletes its files
  after 30 days by default, and a run made on another machine, or under a
  `CLAUDE_CONFIG_DIR` that is no profile's directory now, is not found.
- **An agent can have a file and no id to find it by**: one recorded before ids
  were kept, and one whose phase's newest record has names only, because the
  server was killed during the run or a fork was cut there. The file is not
  looked up by label, which a resumed run can have in two files.
- **An earlier run's agent can show work done after its row ended**
  ([why](../tool-call-ui.md#following-a-running-agent)).
- **A thinking step can lack its duration**, when it opens a part and the message
  before it is more than 1 MB back in the file.
- **A user message in the middle of a record is not shown.** None was found in the
  60 smallest records. The CLI has texts for one case where it would matter: a
  relayed user request (`[Workflow harness — user request]`) that says the task
  follows in the next turn. If it is the first user line, the prompt is the
  request and the task is not shown. No record at hand has it.
- **Only the bound worktree's sessions are served**; `session_view.*` has no
  counterpart.
- **Not measured:** an agent that starts a subagent of its own, and an agent the
  CLI counts as a second attempt within a run (whether it gets another id). A
  request the CLI sends again after its own five-minute timeout is not one: the
  agent goes on under its id, in the same file (claude 2.1.357).

##### The Harness Text Before the Task

The CLI does not hand an agent the script's prompt as it is. The first user line
of all 96 records at hand (claude 2.1.357) has this one form, and the same text
is in the binaries of 2.1.346 and 2.1.354:

```
[Workflow harness — computed task] The task text below was … The computed task text follows:
  <first line of the task>
  <every other line, blank ones included, behind the same two spaces>
```

The harness text is the first line, and ends at the first line break. Nothing
follows the task. The view wants
[the task alone](../tool-call-ui.md#where-it-opens-and-older-parts), so the
prompt sent is the lines after the first, less two spaces each. Only two: the
rest of a line's indentation is the task's own, and Markdown reads it.

**It is taken off only when the whole form is there**: the first line is the known
paragraph, word for word; something other than blanks follows; and every line
after the first starts with the two spaces. Otherwise the prompt is sent as it
is. The paragraph is compared whole, not by its bracketed start, because it is
dropped without a trace: a CLI that reworded it may have put something in it
worth reading. The cost of a rewording is the paragraph being shown again, until
the new one is added here.

- It is done before the text is cut to its limit. A cut can leave a last line
  without its indentation, and the form would no longer be recognised.
- It is done once: a task that quotes the harness text keeps its quotation.
- The binaries hold other texts of the kind (`user request`, `assistant context`,
  `automated trigger`), in no record at hand as a prompt. They are not the known
  paragraph, so they are shown.

##### One Image of a Record

`workflow_agent.image` fetches one image a part described: `session_id`,
`tool_use_id`, `index`, the `record_id` the part was from, and `image`, the
block's `record_image`. That name is the line's place in the file and the image's
place among the line's, so finding it reads one line, never the file again. The
agent and its file are found as for a part, under the same limit on reads at once.
The name is the client's word, so it is held to a line's beginning, a line no
longer than `agent.MaxLineBytes`, and what a part would have described there:
no name reaches anything `workflow_agent.read` would not show. An image over
`contents.MaxImageSize` never gets one (`agent_record_image.go`).

The image is then put in the session's attachment store, and the reply is its
`attachment_id` with the `file` that `attachment.get` answers for it, `raw_path`
included, so from there it is an attachment like any other: it outlives the
record, and is deleted with the session. Bytes that do not sniff as a raster image
are not kept, whatever the record calls them. `status` is as for a part, with
`not_image` for those; a name that is no image of the record is an error.

### Stream Parsing Implementation

```go
// agent/claude/claude.go
func streamOutput(ctx context.Context, stdout io.Reader, events chan<- agent.AgentEvent, resumeState *claudeResumeStateManager) {
    scanner := agent.NewLineScanner(stdout, agent.MaxLineBytes)

    for scanner.Scan() {
        line := scanner.Bytes()
        // Decode the stream-json envelope once and share it with both the resume
        // observer and the parser, rather than unmarshaling the same line twice.
        var event cliEvent
        if err := json.Unmarshal(line, &event); err != nil {
            events <- agent.TextEvent{Content: string(line)} // graceful degradation
            continue
        }
        if resumeState != nil {
            resumeState.observe(event)
        }
        for _, ev := range parseLine(log, line, event, pendingRequests) {
            select {
            case events <- ev:
            case <-ctx.Done():
                return
            }
        }
    }
}
```

**Key Design Points**:
- **Lines up to `agent.MaxLineBytes` (8 MiB)**: Handles large tool outputs
- **Single decode**: The envelope is unmarshaled once per line and reused by both the resume observer and `parseLine` (which retains the raw `line` only for events needing a superset struct), avoiding a redundant parse on every high-frequency line
- **Non-blocking send**: Checks `ctx.Done()` to avoid deadlocks
- **Graceful degradation**: Returns raw text when JSON parsing fails, no data is discarded
- **Plan records come out of a layer after `parseLine`**: `planTracker` (`agent/claude/plan.go`) reads each frame's parsed events and appends a `PlanEvent` after any plan call's result that changed the plan. It is state the adapter keeps across frames — the Task tools are incremental, and only the adapter sees every call live — so it sits beside `parseLine` rather than in it; an oversized line goes through it too, so a lost result lets go of its held input ([turn-progress-ui.md §4.6](../turn-progress-ui.md#46-the-plan-record))

### Bidirectional Communication

**Sending user messages**:

```go
type userMessage struct {
    Type    string      `json:"type"`
    Message userContent `json:"message"`
}

// Format: {"type":"user","message":{"role":"user","content":[{"type":"text","text":"..."}]}}
```

**Sending permission responses**:

```go
type controlResponse struct {
    Type     string `json:"type"` // "control_response"
    Response struct {
        Subtype  string `json:"subtype"` // "success"
        Response struct {
            Behavior string `json:"behavior"` // "allow" or "deny"
            // ...
        }
    }
}
```

**Control requests Pockode sends** (Stop sends both, `stop_task` first — [why](#stop-ends-the-background-work-too)):

| Request | Payload | Sent | Its response |
|---|---|---|---|
| `interrupt` | `{subtype: "interrupt", cancel_queued: true}` | on every Stop, by the user or by an expired lease | `InterruptedEvent` — the only thing that ends the turn — preceded by a `message_discarded` for each of our uuids under `cancelled` |
| `stop_task` | `{subtype: "stop_task", task_id}` | on Stop, once for each live non-ambient background task | no event; success logged, error logged with the `task_id` |

```go
type controlRequestOut struct {
    Type      string `json:"type"`       // "control_request"
    RequestID string `json:"request_id"`
    Request   any    `json:"request"`    // interruptRequestData or stopTaskRequestData
}
```

Pending control requests we need to correlate later are tracked via `pendingRequests *sync.Map`. It holds a marker for each request Pockode sent, matched against an incoming `control_response`: an interrupt marker emits `InterruptedEvent`, and a stop-task marker carries its `task_id` so that the log line can name the task. It used to hold a second kind — the original `AskUserQuestion` tool input, to echo back with an answer — and that is gone with the answer path: the question is refused where it arrives, so no answer can arrive to need it. Which is also why `control_cancel_request` no longer deletes from this map: the ids in it are ones Pockode generated, in a namespace disjoint from the CLI's, so a cancel from the CLI could never name one.

## Codex Implementation

### Why the app-server Channel

Pockode used to speak `codex mcp-server`, whose two tools were `codex` (start a
thread) and `codex-reply` (continue one by id). That channel had a single defect
that everything else about Codex followed from: **a thread lived in the memory of
the process that created it.** `codex-reply` resolved thread ids against an
in-memory map and answered `Session not found for thread_id` for anything else,
so a restarted session could not continue its conversation, could not be forked,
and lost the agent's memory to every mode or model change. Pockode's own
transcript survived all of that, which is what made the loss easy to miss.

`codex app-server` — the same binary, a different subcommand — removes the defect
rather than working around it. `thread/resume {threadId}` loads a thread back from
its rollout file on disk, `thread/fork` does the same and cuts the copy at a
chosen turn, and both reopen threads the **MCP channel** created, so no session
recorded before the move was lost (measured on codex-cli 0.153.0, against a
rollout Pockode's own integration tests had left behind).

Two things about the old conclusion are worth keeping straight, because the
version of it that said *Codex cannot reopen a conversation* was always too
strong:

- **The limit was the channel, not the CLI.** The MCP server offered no way to
  open a thread from the rollout files on disk. That was the limit that applied,
  because that was the channel Pockode spoke.
- **The remaining `exec` channel is still not the answer.** `codex exec` runs one
  turn per process, and `codex exec fork <SESSION_ID>` takes a session id and no
  message selector of any kind — whole-conversation forks and never the one this
  feature is for. More decisively, its `--help` offers no way to put an approval
  in front of a user at all: the choices are `--approve-for-me` and a full bypass,
  so there is nowhere for a `PermissionRequestEvent` to come from. That is read
  off the interface surface, not from a live run.

The trade is that `codex app-server` is marked `[experimental]` in `codex --help`
where `mcp-server` is not, and that the handshake declares an `experimentalApi`
capability on top of that ([Startup](#startup)). What makes it acceptable is that the
protocol is machine-checkable: the CLI generates the JSON schema for it (`codex
app-server generate-json-schema --experimental`), so a shape that moves can be
found by asking rather than by a user running into it.
`TestIntegration_ProtocolSchemaStillFitsWhatWeSend` is where that is asked. It
generates the schema and asserts the shapes this package depends on — the fields
each of `thread/start`, `thread/resume` and `thread/fork` is sent, the `turnId`
that `item/started` and `item/completed` must keep marking required, the four
approval decisions, and the three `PatchChangeKind` variants
`web/src/lib/codexChanges.ts` renders. A schema that *grows* is not drift and the
test ignores it; what it catches is a field disappearing, a required field
becoming optional, or a union gaining a case that would be silently dropped.

It sits behind the `integration` tag because it needs `codex` installed, but
unlike its neighbours there it **spends no tokens and never reaches a model** —
generation is local, and the whole check runs in under a second. CI does not run
it, for the same reason CI runs no integration test: no CLI on the runner.

"app-server is the channel the official VS Code extension speaks" is an
**inference**, not a measurement, and the paragraph above deliberately does not
rest on it. The evidence for it is indirect: upstream ships `generate-ts` /
`generate-json-schema` for third parties to build bindings from, and `thread/start`
writes `source: "vscode"` into the rollout of every thread it creates whatever the
client passes.

### Channel Differences

| Aspect | Claude | Codex |
|--------|--------|-------|
| Protocol | stream-json, one JSON object per line | JSON-RPC 2.0 over stdio (`codex app-server`) |
| Turn boundary | one `result` frame | `turn/started` … `turn/completed` |
| A message sent mid-turn | **steers** the running turn: both messages share one turn and therefore one ending | the same, and a change from the MCP channel it replaced (below) |
| Permission requests | `control_request` / `can_use_tool` | server→client JSON-RPC *requests*, answered with a `decision` |
| Interrupt | `control_request` / `stop_task` for each live background task, then `interrupt` with `cancel_queued` | `turn/interrupt {threadId, turnId}` |
| Session recovery | `claude_resume.json` + a recovery ladder ([above](#session-recovery-ladder)) | `codex_resume.json` + `thread/resume` ([below](#thread-recovery)) |
| Session forking | `--resume-session-at <message uuid>` ([above](#forking)) | `thread/fork` + `lastTurnId` ([below](#forking-a-thread)) |

The steering row is the one that changed a contract rather than a mechanism. The
MCP channel aborted a running turn and replaced it with the new message; the
app-server answers both inside the turn already running, and the second
`turn/start` returns that turn's own id (measured on codex-cli 0.153.0). It is the
better of the two — nothing the agent had already done is thrown away — but it is
why `agent.Session.SendMessage` promises nothing about endings *per message*, and
why Codex's adapter counts nothing per message either. Codex can also refuse to
steer a turn; what that does to the turn is in [Ending a Turn Exactly
Once](#ending-a-turn-exactly-once).

What the row does not say is where the two answers go. Sharing an ending is not
sharing an *answer*: the agent reads the second message part-way through the turn
and answers it from there, so the turn holds both answers and the split between
them is the read point ([above](#the-read-point)), never the ending.

Claude's half of that row said **queued** until it was measured, and it was
wrong: on claude-code 2.1.263 a mid-turn message steers the running turn just as
Codex's does — the turn acted on the new instruction at its next step and then
ended once. So neither adapter needs a rule for two endings, and the row is one
behaviour rather than two.

The row says nothing about a turn that is **blocked** on a permission request or
a question, because there is nothing an adapter can do about it: the CLI is
inside the tool call waiting for that answer and does not read its input at all.
A message sent then is not delivered on either CLI — no event for four minutes,
with the request still answerable at the end of it — so the refusal lives one
layer up, in the send path (`chat.ErrTurnAwaitingAnswer`), where a caller can
still be told — the work engine, for one, holds a notified change back and
retries it on the turn change that clears the request
([work-system.md](work-system.md#input-9-a-notified-change)).
`MidTurnMessage` and `MidTurnMessageWhileBlocked` in the shared
integration suite are what keep both halves honest across a CLI upgrade; the
reasoning is in [lifecycle.md](../lifecycle.md#session-one-reducer).

### Startup

`Start` does three bounded things before it hands back a session: probe that the
CLI has the subcommand, answer the JSON-RPC handshake, and open this session's
thread. All three are bounded because `Start` runs under the process manager's
worktree-wide lock ([Lock Strategy](#lock-strategy)), where a step that never
returns freezes every session in the worktree rather than just this one.

**The capability probe reads `codex --help`, not `codex --version`.** The version
that introduced `app-server` is not documented anywhere Pockode can check, so a
version comparison would be a guess in both directions: too high locks out installs
that work, too low defers the failure into an unreadable JSON-RPC error much later.
Asking which subcommands exist answers the actual question. The match is on the
line's first field rather than anywhere in the text, because other entries'
descriptions mention the string too — `agents` and `remote-control` both do on
0.153.0.

**The handshake declares `capabilities.experimentalApi: true`.** Without it a
fork anchor can be refused outright — `thread/fork.beforeTurnId requires
experimentalApi capability`. Only `beforeTurnId` was observed being refused that
way; `lastTurnId`, the one Pockode actually sends, is present in the schema
generated *without* `--experimental` as well, so it may not need the flag at all.
Declaring it settles the question without having to keep answering it: capabilities
are negotiated once, at the handshake, and nothing arrives because of it that the
notification dispatch does not already drop by default.

**Pockode's MCP server rides in as a config override.** The thread parameters
carry a `config` map that overrides `config.toml` for this thread only, and
`mcp_servers.pockode` there is what gives the agent its `work_*` tools — the
counterpart of Claude's `--mcp-config`, with no file to write and therefore none
of the lifetime problem that one has: the spawn is already per thread, so the
caller identity (`--session-id`, `--worktree`) goes straight into it. `model_reasoning_effort` rides in the
same way, for a different reason ([Session Effort](#session-effort)), and so does
`model_reasoning_summary` ([Thinking](#thinking)).

**`threadSource` says whose thread this is, and does not say it where you would
expect.** It lands in the rollout's `thread_source`, next to `originator` (which
takes `clientInfo.name`, also `pockode`). It does *not* change the rollout's
`source` field: on 0.153.0 that one is hard-coded per channel and reads `vscode`
for everything app-server creates, whatever is passed (measured — which is also
the second piece of indirect evidence behind the VS Code inference above).

The two budgets — 10s for the probe, 45s for the handshake plus opening the thread
— carry no model latency: nothing in either step sends a prompt anywhere, and a
resume or a fork is told to skip hydrating the thread's turns (`excludeTurns`,
since Pockode renders from its own history).

**That is not the same as "local work", and it is worth being exact about,
because the margin is thinner than it looks.** Measured on 0.153.0 with no prompt
involved, over five cold runs: `initialize` 2.3–4.9s, `thread/start` 8.6–14.2s,
11–19s together. The CLI logs its own network timeouts while doing it (`failed to
refresh available models`), so it is reaching the network during the handshake,
not just reading disk. Against the 30s this budget started at that is a margin of
well under 2x, and two integration runs on a contended machine exceeded it
outright, failing with `codex did not answer the app-server handshake within 30s`
and `codex did not open a thread within 30s`. Hence 45s, about 3x the worst
measured start.

The asymmetry is what picks the number. The budget is only ever spent in full
when a start is genuinely stuck, and then all it decides is how long the user
waits to be told so. Set it too low and it kills starts that would have
succeeded — and the user pays the whole wait again on the retry. Waiting longer
to report a real failure is the cheaper of the two mistakes.

`web/src/lib/wsStore.ts` mirrors their sum as `CODEX_START_BUDGET_MS` and keeps
the timeout of the requests that run `Start` above it: if the client gave up
first, the error naming the stalled step would go into a reply nobody is waiting
for. The two constants have to grow together.

### Thread Recovery

A session's thread id lives in `codex_resume.json` under the session directory,
written atomically for the same reason Claude's is — a half-written one silently
costs the user the ability to reopen that conversation. Sessions with no Pockode
session id (integration tests) skip the write, since the path would otherwise
collapse to one file shared by all of them.

**There is no recovery ladder, and the difference from Claude is the point.**
Claude's ladder exists because its CLI *claims* a session id the moment it starts,
so reusing one is fatal and a failed launch has to be told apart from a stale
mapping. A Codex thread id is only ever a key into a rollout file: `thread/resume`
either finds it or says so, at the one moment it matters, in one step. So the
state file holds where the conversation is and nothing about whether a session has
ever run — which is also why `ForkSession` writing nothing is a complete answer
([below](#forking-a-thread)) where Claude needed an `unstarted` flag.

**Reopening that fails does not fail the session.** A rollout that is gone —
deleted, or written by a Codex install that is no longer there — would otherwise
make the session permanently unusable. Codex starts a fresh thread instead,
records the new id over the dead one so the next restart does not repeat the same
failure, and emits a `session_not_resumable` warning carrying Codex's own reason.
The user needs to know the agent no longer remembers the transcript in front of
them.

**One failure deliberately does not degrade**: the startup budget running out. A
timeout says nothing about whether the thread is good, and starting a new one
would burn a recorded id for nothing. It is returned as a start failure instead.

**Two live processes on one thread do not silently share it.** A second
`thread/resume` of a thread another process is holding is refused outright
(`-32600 thread <id> already has an active writer`, measured on 0.153.0). Pockode
runs one process per session, so reaching this means a process leaked; it takes
the same degradation path as a missing rollout, and the warning carries Codex's
wording so the cause is visible rather than guessed at.

### Forking a Thread

`Agent.ForkSession` starts no process. It writes the forked session's
`codex_resume.json` with the *source's* thread id and a `forkAtTurnId`, and the
first process that session ever starts opens its thread with `thread/fork` instead
of `thread/resume`. Deferring the work is what keeps a fork from costing a process
for a session the user may never type into, and it stays correct however long the
wait is, because the anchor is a turn id rather than anything sampled from the
source's current state.

**One field carries the intent, and recording a thread is what retires it.** The
state is written whole, so the moment the fork has been taken and the new thread
recorded, `forkAtTurnId` is gone and the next launch resumes the fork's own thread
rather than forking the source again.

**The anchor is `lastTurnId`, which is inclusive, and not `beforeTurnId`.** A turn
is the finest anchor this channel offers, so the fork keeps the whole turn the
anchor sits in — including anything the agent went on to do later inside it, which
the copied transcript may stop short of. Steering makes that visible: a message
sent while a turn was running belongs to that turn, so a fork taken at it carries
the answer to it as well. The alternative cuts the turn away entirely, which would
leave the agent not remembering the very exchange the user forked at — prompt
included — while the transcript in front of them shows it. Carrying slightly more
than is shown is the smaller of the two mismatches, and it is the direction
Claude's fork errs in too, at the finer grain of a message.

**The turn id comes from the notification the item arrived in**, not from the
session's idea of which turn is running. `item/started` and `item/completed` both
carry `turnId` as a required field (checked against the generated schema), and
which turn a record belongs to is a fact that arrived with it — reading it back off
the session would stamp an empty id on any item processed after `turn/completed`
had moved on, silently making that record unusable as an anchor. It is stored in
`provider_message_id`, the same field Claude puts a message uuid in
([History Records](#history-records-and-live-events)).

**An anchor turn that is still running is refused**, says the schema the CLI
generates (*The referenced turn cannot be in progress*) — which is what a fork
taken from a session mid-turn, and typed into before that turn ends, would name.
Whatever Codex answers to it lands in the degradation below. Recorded as the
schema's claim rather than as a measurement.

**A fork that fails degrades to a new thread and never to resuming the source.**
That is the one constraint here that cannot be relaxed: two sessions resuming one
thread would write their turns into a single conversation, which is precisely what
forking exists to prevent. The user is told, exactly as for a source with nothing
to reopen.

**`carried == true` can still be an over-promise, and knowingly is.** A source
that once degraded to a new thread has history naming turns of *both*, and an
anchor landing on the abandoned one is a fork Codex will refuse. Nothing on
Pockode's side can tell those ids apart — only the thread knows which turns are
its own — so the question is left to the one place that can answer it: the fork is
attempted at first launch, and a refusal lands in the degradation above. The
ending is honest even where the promise was not.

**`ForkSupport` is a static declaration and probes nothing.** It is read on every
`agent.list` call, and probing would mean spawning a process to answer a question
about the installation rather than about any session. If `lastTurnId` is renamed
or withdrawn by a Codex release, the cost is bounded and visible: forks are still
offered, the first launch fails to fork, and it degrades to a new thread with the
user told — the same answer as an unreopenable source, one step later.

### Approvals

Codex asks for approval by making a JSON-RPC **request** of Pockode —
`item/commandExecution/requestApproval` or `item/fileChange/requestApproval` —
which is answered with one `decision` string: `accept`, `acceptForSession` (the
*Always Allow* answer, which lasts as long as the thread) or `decline`. There is
no externally tagged enum and no rejection payload; the MCP channel's
`{"denied": {"rejection": …}}` shape is gone with it. Which actions get this far
at all is decided by the approval policy in force, which Pockode sets only in
`yolo` (see [Session Modes](#session-modes)), rather than by this path.

Each request is handled on its own goroutine, because everything else the CLI has
to say keeps arriving while the user decides.

**A request is answered, always.** Every server→client request Pockode does not
serve gets a definite reply rather than silence: an MCP elicitation is declined
(the one server Pockode installs never elicits, so it can only come from one the
user configured in Codex themselves), a `granular` permission grant hands back an
empty permission set, `item/tool/requestUserInput` is answered with the refusal
text ([Refusing the CLIs' Own Question](#refusing-the-clis-own-question)), and
anything unrecognised gets `-32601`. Refusing costs one call; not answering hangs
the turn for the life of the process. Unrecognised methods are logged at **warn**,
not debug — the protocol still defines the v1 `execCommandApproval` /
`applyPatchApproval` pair, which 0.153.0 does not send here, and the day something
starts sending it should read as a log line rather than as a turn that mysteriously
gave up.

**A file-change approval does not carry its own patch.** The patch arrives in the
`item/started` that precedes the approval and nowhere else, so the session keeps
the rendered input of in-flight items and the prompt reuses it — which also makes
the prompt and the transcript row agree, since it is literally the same rendering.
Two shapes have nothing to reuse: a file change whose `item/started` was never
seen, and a command approval of `kind: "writeStdin"` (input sent to a terminal
already running), which has no command of its own. Both fall back to the request's
own `reason` — the CLI's explanation of why it is asking, which every
`on-request` approval observed on 0.153.0 carried ("May I read old.txt outside the
sandbox to make your requested edit?") — because a prompt that says why beats an
empty box the user is still expected to decide on.

`reason` is nullable, so the fallback needs one of its own: empty fields are
dropped, and a request that described nothing at all gets a sentence saying so
and suggesting denial. This is not cosmetic. The frontend summarises a request by
the first non-empty string in its input and hides the body when every field is
empty, so `{"reason": "", "kind": ""}` renders as a prompt with no question in
it — while still blocking the turn until the user answers.

**Two approvals must never share one request id.** The CLI sends an `approvalId`
wherever one item can raise several callbacks, and that is what keeps them apart;
the id of the item is used only when there is no `approvalId`. If two live
approvals ever did collide, one would replace the other and the user's single
answer would settle whichever was still there, leaving the other's request
unanswered forever — a turn wedged for the life of the process. So a collision is
logged as an error and the second approval is declined outright: refusing one
request costs that request, while wedging costs the session.

**Interrupting answers the prompts before it interrupts.** A turn blocked on an
approval is not reading its interrupt request, so answering is what actually
unblocks it — with `cancel`, the decision that refuses *and* ends the turn.
`RequestCancelledEvent` is emitted before the decision is handed over, not after:
the decision is what lets `turn/completed` arrive, and an ending that overtakes
the withdrawal leaves a prompt on screen that nothing will ever take away.

An app-server that exits withdraws nothing: its prompts expire with the process,
which is what records why
([What Becomes of an Expired Prompt](#what-becomes-of-an-expired-prompt)).

The two kinds are not equally reachable from a test, which is why only the command
one is in the integration suite. A command approval is asked *before* the command
runs, so it needs nothing working from the sandbox. A file change does:
`apply_patch` verifies its target through Codex's sandbox helper — bubblewrap on
Linux — so on a host that restricts unprivileged user namespaces
(`kernel.apparmor_restrict_unprivileged_userns=1`, the default since Ubuntu
24.04) the patch fails while merely *reading* the file, long before an approval
is needed. No prompt works around that, so the file-change path is pinned by unit
tests against captured payloads and reproducing it live means a privileged
container.

### Codex Event Mapping

The channel reports work as **thread items** with a lifecycle — `item/started`
when one begins, `item/completed` when it ends — wrapped in a turn.

| Notification | Agent Event |
|---|---|
| `turn/started` | (none — supplies the turn id `turn/interrupt` has to name, and is where a stop that arrived before it is carried out) |
| `turn/completed`, `status: "interrupted"` | `InterruptedEvent` |
| `turn/completed`, `status: "failed"` | `ErrorEvent` |
| `turn/completed`, otherwise | `DoneEvent` |
| `item/started`, `commandExecution` | `ToolCallEvent {ToolName: "Bash"}` |
| `item/started`, `fileChange` | `ToolCallEvent {ToolName: "Edit"}` |
| `item/started`, `mcpToolCall` | `ToolCallEvent {ToolName: "server:tool"}` |
| `item/started`, `imageView` | `ToolCallEvent {ToolName: "Read"}` |
| `item/started`, `imageGeneration` / `sleep` / `dynamicToolCall`, and `collabAgentToolCall` with any `tool` but `spawnAgent` | `ToolCallEvent` named `GenerateImage` / `Sleep` / `namespace:tool` / `AgentControl` (`tool_items.go`) |
| `item/completed`, `webSearch` | `ToolCallEvent {ToolName: "WebSearch" or "WebFetch"}` — its start names nothing on codex-cli 0.171.0 — then its `ToolResultEvent` |
| `item/completed`, `agentMessage` | `TextEvent` |
| `item/completed`, the item types above | `ToolResultEvent` (`imageView`'s carries a file block, `imageGeneration`'s the prompt and a file block, the rest text) |
| `item/started` or `item/completed`: `subAgentActivity` `kind: "started"`, or `collabAgentToolCall` `tool: "spawnAgent"` once it names its thread | `ToolCallEvent {ToolName: "Task"}`, once per spawn; its result comes from the child thread's `turn/completed` — see [Subagent threads](#subagent-threads) |
| `item/commandExecution/outputDelta` | `ToolActivityEvent {OutputDelta}` — real stdout/stderr as it is produced |
| `item/mcpToolCall/progress` | `ToolActivityEvent {Activity}` — the tool's own one-line status |
| `item/completed`, `reasoning` | `ThinkingEvent` — see [Thinking](#thinking) |
| `item/started`, `reasoning` | `ThinkingDeltaEvent` with no text, the main thread's only — the item's start is also half its duration |
| `item/reasoning/summaryTextDelta`, `item/reasoning/textDelta` | `ThinkingDeltaEvent`, the main thread's only |
| `mcpServer/startupStatus/updated`, `status: "failed"` | `WarningEvent` per failed server |
| `error` with `willRetry` | `WarningEvent` |
| `warning`, `guardianWarning`, `configWarning` | `WarningEvent` |
| `thread/tokenUsage/updated` | (none — feeds the usage observer, see [Usage Reporting](#usage-reporting)) |

The tool names are Pockode's rather than Codex's: the frontend renders a command
as `Bash` and a patch as `Edit` for either agent, so the mapping happens here
instead of in a frontend branch on agent type.

**`imageView` is the one item rendered as a tool it is not.** It is what Codex's
`view_image` tool puts in front of the model, and it has no result of its own to
report: `item/started` and `item/completed` carry the identical `{type, id,
path}` and nothing else (measured end to end on codex-cli 0.153.0). Read as a
`Read` call whose result is the file, it lands in the same chat UI as claude
reading an image — one renderer, one set of failure wording — instead of earning
a branch of its own for an operation that is a read. The result's file block is
built by the parser, which is where the bytes are fetched and stored
([One Route to the Bytes](#one-route-to-the-bytes)); the item is still reported
when the path turns out to be unusable, with `omitted: unavailable`, because a
transcript that says the turn looked at an image it could not fetch is worth more
than one that says the turn never touched an image at all.

**That path is not promised to be absolute.** The schema types it as a bare
string, while `imageGeneration`'s `savedPath` in the very same union is typed
`AbsolutePathBuf` — so the omission reads as deliberate, even though 0.153.0 was
only observed sending absolute paths. A path that is not already anchored by the
OS is therefore resolved against the thread's `cwd`, which is what a path the
agent wrote means. Resolving it against the Pockode process's own working
directory — what opening it unchanged would do — has nothing to do with the
session, and would show the user a different file under the agent's name. The
test is `pathutil.IsAnchored` rather than `filepath.IsAbs`, which reports the
Windows `\shot.png` and `C:shot.png` forms as relative and would have them
joined into nonsense.

**Item types not in the table produce nothing**, which is a second and separate
place work is dropped from the ignore list below: the echo of the prompt just
sent, plans and context compactions all arrive as ordinary `item/*`
notifications and fall through the type switch. They are dropped for the same
reason — no surface to render them on — and would be picked up by adding a case
rather than by removing a list entry. `functionCallOutput` is the one with a case
of its own that still produces nothing: it is logged at debug, because what it
carries is unmeasured rather than known to be bookkeeping.

**A command item carries Codex's own parse of what it is doing.**
`commandActions[]` — `read` / `listFiles` / `search` / `unknown`, each with its
sub-command and path or query — is passed through in the tool input as
`command_actions`, along with `exitCode` and `durationMs` on the result. All
three used to be dropped by `toolCallOf`, which rebuilds a codex input field by
field: anything it does not name is gone before any client sees it. They are
forwarded as *data*, not as a rendered title — the frontend derives the row's
title from them ([tool-call-model.md](../tool-call-model.md#toolrun)), and
`formatInput` keeps them out of the approval prompt, which shows the user what
was asked for rather than the CLI's analysis of it.

**A patch's `changes` payload is forwarded as Codex sent it**, and its shape
changed with the channel: the MCP channel sent a map of path to change
(`content` or `unified_diff`, with `move_path` on the change), the app-server
sends an array of `{path, kind, diff}` (measured on 0.153.0: `diff` is the whole
file for an add or a delete, and hunks without a file header for an update).
`web/src/lib/codexChanges.ts` reads **both**, and has to keep doing so: history is
replayed from the records as they were written, so dropping the old shape would
blank out every patch in every Codex session that predates the move. A malformed
entry sends the whole payload to the raw-result fallback rather than rendering
half a patch.

**Exactly one event ends a turn**, which is the contract
`agent.Session.Events` describes, and `turn/completed` is the only thing that
produces one. A frame that cannot be parsed still ends the turn — deliberately,
since a turn left pending waits for an event that is never coming. The `error`
notification is the one thing that looks like an ending and is not forwarded as
one: a failure the turn does not survive is already reported by `turn/completed`,
and emitting here too would show the user the same failure twice. Only
`willRetry` is forwarded, because that turn goes on and the retries are what
explain a turn that has apparently stalled. It keeps the MCP channel's
`stream_error` code so that a transcript recorded before the move and one recorded
after carry the same code for the same event; nothing branches on the value.

**Failure is read off the item's `status`, not off an exit code.** Codex has
already folded the exit code into it (a command exiting 2 reports `failed`,
measured on 0.153.0), and `status` also covers failures that produce no exit code
at all — a declined approval reports `declined`, which is how a refusal reaches the
transcript as words rather than as an empty successful-looking row.

**`configWarning` reaches the transcript on purpose.** It is how the user finds
out that, say, bubblewrap is missing and the sandbox could not start — which is
also the explanation for why every single command is suddenly asking for approval.
The cost is that a standing misconfiguration repeats its line on every process
start; silence would cost the user any way of understanding the prompts.

**Everything else is dropped through an explicit list** (`ignoredNotifications`)
rather than forwarded. The app-server defines 81 notifications, most of them
per-turn bookkeeping or increments of content that also arrives whole, and
upstream keeps adding more — a parser that forwards what it does not recognise
fills the transcript with noise on every CLI update. The list also keeps the
default branch meaning "a method we have never seen", which is what its debug log
is for. Only methods actually observed on 0.153.0, plus those whose names say
plainly what they are, are listed; guessing at the rest would put entries there on
no evidence.

Two entries left the list when tool runs gained live progress:
`item/commandExecution/outputDelta` and `item/mcpToolCall/progress` now become
`ToolActivityEvent`s. They are still increments of content that also arrives
whole, which is why they are the one event type Pockode never records — losing
one costs a moment of liveness and nothing else
([tool-call-model.md](../tool-call-model.md#tool_activity-is-not-persisted)).
A schema integration test asserts both still carry the fields read here, so the
day upstream renames one it fails loudly rather than going quiet.

`turn/plan/updated` is not on the list: each one becomes a `PlanEvent`
(`codex/plan.go`, [turn-progress-ui.md §4.6](../turn-progress-ui.md#46-the-plan-record)).
`item/plan/delta` is, despite the name: it streams plan mode's proposed plan,
which is not that checklist.

A delta is only sent for output a command produces while it is still holding the
call open. One that finishes at once carries its whole output on `item/completed`
and sends no delta at all — in every approval mode, and whether or not the
sandbox escalated to an approval, because none of those change the execution path
(measured against codex-cli 0.153.0: `echo hi` produced no delta in any of them,
while the same output spread a second apart produced one per line but the last).
That is why the shared suite requires the event of a command that prints and then
keeps running, rather than of `echo hi`.

Plans and the turn's accumulated diff are listed by choice
rather than by accident — they carry real information Pockode has no surface for
yet, and their whole form is dropped alongside their increments, so they are not
increments of anything rendered.

Two entries there are not increments of anything and are listed for reasons of
their own. `item/fileChange/outputDelta` is dead: the schema says outright that
the server no longer emits it. `item/fileChange/patchUpdated` is a *revision* of
a patch already shown — it carries the whole `changes` array again — so dropping
it would leave a superseded patch in an approval prompt if it ever arrived. It is
listed on a measurement rather than on its name: an `apply_patch` driven end to
end on 0.153.0 never sent it, and `item/started` carried the final patch, byte for
byte what `item/completed` then repeated. Nothing Pockode offers can revise a
patch either — that is the editable approval surface of a desktop client. If
either of those stops being true it has to be wired to `rememberToolInput`, since
the prompt reads from there.

#### Subagent threads

With `multi_agent` on — the default on codex-cli 0.159.3 — the model can spawn a
subagent, and app-server runs it as **a thread of its own on the same
connection**: the child's `turn/started`, items, `thread/tokenUsage/updated` and
`turn/completed` all arrive here, told apart from the session's own only by the
`threadId` they name. Measured end to end: the spawn is reported on the parent's
thread as a `subAgentActivity` item (`kind: "started"`, `agentThreadId`: the
child), whose id is the model's spawn call; the parent then sits in a
`collabAgentToolCall` `wait` while the child's turn runs and ends; the parent's
own turn ends after that. The same codex-cli reports a spawn in a second shape,
depending on the model (measured with `gpt-5.6-luna`): a `collabAgentToolCall`
whose `tool` is `spawnAgent`, carrying the `prompt`, whose `receiverThreadIds`
is empty on `item/started` and names the child on `item/completed` — before any
of the child's items, in every measured run; nothing enforces that order, and a
child item arriving first would be drawn flat. Both shapes are read as the
spawn, from whichever half of the item first names the child. A `spawnAgent`
that fails names no thread and draws no row: the agent's next words are the
only account of it.

So a notification naming a thread that is not the session's is set apart
(`isOwnThread`; one naming no thread, or arriving before the thread is known, is
the session's):

| From a subagent's thread | Handling |
|---|---|
| `turn/started`, `turn/completed` | not the session's — read as the session's, the child's ending ended the parent's turn while it was still waiting, and the child's start re-aimed `turn/interrupt` at the child. The child's `turn/completed` settles the spawn's row instead, and its `turn/started` drops a result held from its interrupted previous turn, or announces a settled spawn again as resumed (below). For a child whose spawn was never seen there is no row: a `failed` ending is said as a `subagent_failed` `WarningEvent`, so the child's work does not just stop unexplained, and any other ending is dropped |
| `thread/tokenUsage/updated` | kept apart from the session's usage — a running total of another thread wrecks the accumulator's deltas and reports the child's prompt as this session's context. Its `last.totalTokens` (the latest request's whole prompt plus output) is kept per thread for the spawn's result instead (below); the session's totals do not count the child |
| `userMessage` items | dropped — the child's prompt is not a message anyone sent this session, so it is no read point |
| every other item | mapped as above, with `ParentToolUseID` = the spawn call (from either spawn shape, empty if the spawn was not seen) and no `ProviderMessageID` |

**The spawn is drawn as a subagent call.** The item that reports it becomes a `ToolCallEvent` named `Task` — Claude's subagent call, so a client
draws it with the same row, files the child's records under it and counts its
steps ([tool-call-ui.md](../tool-call-ui.md#a-subagents-own-work)) — emitted
for whichever half of the item arrives first. A spawn inside a child carries
that child's own spawn as its parent, so subagents nest. What a Codex spawn
cannot carry, measured on 0.159.3:

- **No description.** A `subAgentActivity` names the agent's path
  (`/root/read_a`) and nothing else, and the child's prompt is not echoed on its
  thread either: the input is `{agent_path}`, the row names the agent by the
  path's last segment, and the body has no Prompt section. A `spawnAgent` call
  carries the prompt and no path: the input is `{prompt}`, the row is named by
  the prompt's first line, and the body has its Prompt section.
- **No outcome of its own.** The child's `turn/completed` is what settles it, as
  a `ToolResultEvent` on the spawn: `completed` carries the child's latest
  `agentMessage` — the report, which is what the parent's `wait` reads back, as
  a Claude Task's result is — and `failed` the redacted error, `IsError`.
  `interrupted` is `IsError` too, since the child did not finish, but no result
  can say "interrupted": a client draws a call as interrupted only when its
  turn ends interrupted while the call is still running
  ([frontend-state](frontend-state.md#tool-runs)), which is how a Claude Task
  cut short by Stop reads. A child the user's Stop interrupts can end before
  the parent's turn does, and settled at once its row would read as failed. So
  while the session's turn runs, an interrupted child's result is held
  (`heldSubagentResults`) until that turn ends. If it ends `interrupted`, the
  result is dropped and the `InterruptedEvent` settles the row as interrupted;
  it is not sent after the ending either, because a result is output and output
  after an ending opens a turn nothing would end
  ([turn state](#turn-state)). The child's last words are already filed under
  the row. If the turn ends any other way, the model stopped the child from
  inside the turn, and the result goes out before the ending with a sentence
  saying it was interrupted, red — as a Claude background task the model stops
  is. A child that starts another turn under the same spawn first was
  interrupted only to be given more work (`sendInput` with `interrupt`), and its
  held result is dropped. With no turn running nothing is held. A child given
  more work later (`sendInput`, `followupTask`) runs another turn under the same
  spawn and settles it again; the report stays the child's latest words, so a
  turn that said nothing does not erase it. That
  turn's `turn/started` announces the spawn again, as a `ToolCallEvent` with
  the spawn's own id and input and `Subtype: ToolCallResumed`, so the row reads
  as running until the turn settles it — said by a record, so a replay draws
  it running too ([frontend-state](frontend-state.md#a-subagents-children)).
  Only a child whose row has settled is announced (`subagentSpawn.Settled`): by
  its result, or by the user's Stop, whose ending settled it with no result.
  The first turn's start announces nothing, the spawn having announced the
  call, and nor does a turn after a held interrupt, whose row never stopped
  running. A client that predates the subtype reads the record as a resend of
  the call and changes nothing; a fork cut between a resume and its result
  drops the resume, which no result in the fork would end
  (`TruncateHistory`). The `subAgentActivity` `kind: "completed"` the
  parent's thread also gets is ignored: it says nothing about how the turn
  ended.
- **The figures it does have** go on that result, as `DurationMs` and
  `subagent` ([History Records](#history-records-and-live-events)), measured on 0.171.0: the child turn's
  own `durationMs` — the subagent's run, which is what a Claude subagent's
  `totalDurationMs` measures too, and a later turn's for a later settle, as a
  resumed Claude subagent's call reports its own — `agent_id` = the child's
  thread id, `agent_type` = the spawn's `agentPath` verbatim (none from a
  `spawnAgent` call, which names none), and `total_tokens` = the child's latest
  `last.totalTokens`: its context at its last request, the quantity Claude's
  figure is, not the thread's running `total`, which re-counts every prompt.
  There is **no tool-use count** and no live progress: Codex counts neither, and
  the row counts the child's own calls.
- **No agent name beyond the path.** The path's last segment is the task name
  the model chose at spawn (`/root/file_reader`), not a role: 0.171.0's spawn
  tool takes no agent type. The child's thread does carry `agentRole` and a
  random `agentNickname` (`Hegel`), but only on `thread/read` — no
  `thread/started` reaches this connection for it — and the role was null even
  when the model was asked for one, so neither is fetched.

Every other `collabAgentToolCall` — `wait`, `sendMessage` and the rest — is not
a spawn and opens no subagent row: it becomes an `AgentControl` call of its own
(`agentControlCall`, `tool_items.go`), its agents named by the path their spawn
named, and its result the states it reported (`agentsStates`), one line each. It
never settles a spawn's row — the child's own `turn/completed` does that — so a
`wait` that names no receiver and no state, as one beside a `subAgentActivity`
spawn does, is a row with no agents and nothing lost.

Nothing makes the parent wait for its child. A parent whose turn ends while a
child still runs ends the session's turn as usual, and the child's items that
arrive afterwards land after that ending, carrying their parent as always — the
spawn's row goes on running past the turn until the child's own ending settles
it; an approval a late child item asks for still works, but loses the patch
preview a file change would show, because the turn's ending forgot every item's
input (`forgetToolInputs`), the child's included.

### Deliberately Not Wired Up

These are choices, recorded so they do not become blanks nobody knows about.

- **`item/tool/requestUserInput`** is Codex's counterpart to Claude's
  AskUserQuestion, and it is not wired to the user — deliberately, and
  permanently: `question_post` is what replaced it. It is answered with the
  refusal text rather than ignored — and on 0.153.0 it is never sent in the
  first place ([Refusing the CLIs' Own
  Question](#refusing-the-clis-own-question)).
- **`thread/settings/update`** can change model and reasoning effort without
  restarting the process — something Claude cannot do. Pockode still restarts, so
  the two agents keep one code path; the win is now cheap in any case, since the
  restarted process resumes the thread ([Session Models](#session-models)).
- **The `granular` approval policy** (`AskForApproval` is `untrusted`,
  `on-request`, `never` or a `granular` object) would let individual approval
  classes be turned on one at a time. Pockode sets no policy outside `yolo`
  ([Session Modes](#session-modes)), so choosing one is the user's, in their own
  Codex config; a third mode needs a reason in the UI before it needs a policy
  value.
- **The app-server's session-management surface** — listing, naming and searching
  threads — is not used at all. Pockode *is* the session manager; a second index
  of the same conversations could only disagree with the one the user sees.
- **The items beyond commands, patches, MCP calls and image views** — web
  searches, image generations, sleeps, calls about subagents and dynamic tools
  — became tool calls in `tool_items.go`, measured end to end on codex-cli
  0.171.0 where the CLI could be made to produce them; the mapping and what
  stays dropped (`plan`, `contextCompaction`, review mode, `hookPrompt`,
  `functionCallOutput`) are in
  [tool-call-model.md](../tool-call-model.md#codex-items-beyond-commands-patches-and-mcp).
- **`BackgroundWaitEvent`** has no Codex counterpart to emit. Codex has no
  backgrounded task, so a Codex session never parks one — a subagent still
  running when its parent's turn ends does not hold the session open
  ([Subagent threads](#subagent-threads)) — and the
  `background` blocker simply never appears on it
  ([Background Waits](#background-waits)).

## Thinking

Both CLIs report what the model thought before it answered, and Pockode carries
it in two events with opposite lifetimes ([agent-event.md](../agent-event.md#thinking)):
a `thinking` record once a stretch of thinking is over — its text and how long
it took — and a `thinking_delta` broadcast while the main agent is thinking now,
which is never recorded. The UI they feed is
[turn-progress-ui.md](../turn-progress-ui.md).

| | Claude | Codex |
|---|---|---|
| The record | a `thinking` or `redacted_thinking` content block of an `assistant` frame | `item/completed` of a `reasoning` item: `summary[]` → `content`, `content[]` → `full_reasoning`, each joined as paragraphs |
| Its text | only when the CLI is started with `--thinking-display summarized` | only when `model_reasoning_summary` is configured |
| Its duration | measured by `thinkingClock` (below) | `completedAtMs` minus the item's `startedAtMs` — the engine's own clock |
| The live signal | `system/thinking_tokens` frames, cut to one per stretch; no text | `item/started` of the item (the signal alone), then `item/reasoning/summaryTextDelta` → `content_delta`, `item/reasoning/textDelta` → `full_reasoning_delta` |
| A subagent's | recorded under its spawn; no signal | recorded under its spawn; its deltas are dropped |

**Neither CLI sends thinking text unless asked**, and both are asked. Measured
on claude 2.1.289, every thinking block arrives with `"thinking": ""` and only
a signature: the model's thinking display defaults to `omitted`. Measured on
codex-cli 0.160.0, a reasoning item completes with `summary: []` and no summary
deltas are sent. So the Claude adapter passes `--thinking-display summarized` —
the summaries the CLI's own transcript view shows — and the Codex adapter sets
`model_reasoning_summary: "auto"` as a thread config override, like
`model_reasoning_effort`. A thread override takes precedence over a summary
setting in the user's own `config.toml`.

**`--thinking-display` is version-gated.** It is hidden from `claude --help`,
and a CLI that does not know a flag refuses to start at all. Bisected over the
published releases, 2.1.92 rejects it as an unknown option and 2.1.94 accepts
it (there is no 2.1.93), so the adapter asks `claude --version` on every launch
— it can be updated under a running server, and the answer takes milliseconds —
and passes the flag from 2.1.94. A version it cannot read gets no flag: such a
CLI's thinking rows carry a duration and no text, which is the cheaper way to
be wrong.

**Claude's duration has to be measured, and Codex's does not.** Codex stamps
both ends of the item. Claude reports no thinking time and its thinking arrives
whole, in one frame of its own, so `thinkingClock` measures from the thread's
last *transcript* output — text, a tool call, a tool result, a previous thinking
block, or the message that opened the turn — to the frame's arrival. Transcript
output on purpose: the CLI writes `thinking_tokens` estimates and bookkeeping
frames throughout a think, and measuring from the last line of any kind would
make almost every thinking `0s`. The clock is kept per thread — the main thread, and each subagent from the
call that spawned it — because a backgrounded subagent writes between the main
agent's lines. Every event the adapter sends passes the clock, including the
results it writes for a line too large to read: a result the clock missed would
put the call's whole runtime into the next thinking.

What does *not* move it is as deliberate:

- **A message sent into a running turn.** Sending it moves nothing: a thinking
  under way when it was sent goes on regardless. Another agent's message
  arriving mid-turn moves nothing for the same reason. Nor does its read point
  ([The Read Point](#the-read-point)), which is the transcript's boundary and
  not something the agent said.
- **Background work finishing while the turn runs.** Its result is nothing the
  agent said. Only when the turn is parked does that result start the clock,
  because there it is what brings the turn back.
- **The time a turn is over or parked.** An ending clears the main thread's
  start, and so does parking, so what follows begins from a message — Pockode's,
  or another agent's that the CLI opened the turn for — or from the result that
  ends the wait. One exception is a message sent after the
  turn's last output that the ending had not answered — the CLI had finished
  before it arrived — which opens the next turn, so its send time is kept and
  that turn counts as running. The other is the message that opened the turn,
  when the ending answered a notification ahead of it
  ([A Result Ahead of the Message](#a-result-ahead-of-the-message)). Neither
  holds after Stop, which may have discarded the message with the turn;
  then the next message sent starts the clock. An ending also forgets the calls
  the turn left unanswered (a web search's result is not a tool result; Stop
  cuts calls off), except backgrounded ones whose subagents run on.

A thinking with no start to measure from is recorded without a duration, never
with one guessed.

A measured duration is never written as `0`: `duration_ms` is `omitempty`, and
an absent one means "not measured". A think the server timed at under a
millisecond is recorded as `1`.

**The live signal is the main agent's alone.** A subagent's thinking is
described in its own row, and the main tail line must not say the main agent is
thinking while it waits on one. Codex says whose a delta is by its `threadId`,
and other threads' are dropped. Claude's `thinking_tokens` frames carry no
`parent_tool_use_id`, and a subagent writes none, with or without
`--forward-subagent-text` (measured on 2.1.289), so every frame is the main
agent's. The adapter still drops one that names a parent, in case a CLI starts
to send them. The frames arrive several times a second and say only a token
estimate, so the clock passes the first of a stretch and drops the rest until
the next transcript output. Not every think produces any: short ones go
straight to the block.

**Codex deltas build exactly the recorded text.** Each delta names its part
(`summaryIndex` / `contentIndex`). The first delta of a new part carries the
paragraph separator, once for each part boundary crossed, so the deltas
concatenate into the joined text the record will hold. That includes a part
that streamed nothing. `item/reasoning/summaryPartAdded` says nothing the
indices do not, and is ignored. The live copy is still best-effort: the
subscription drops non-persisted events first when a client falls behind, so
the record is what a client keeps.

**A reasoning item cut off by Stop leaves no record.** Measured on codex-cli
0.160.0: an interrupt during the summary deltas ends in `turn/completed` with
`status: "interrupted"` and no `item/completed` for the reasoning. That is the
same live and on replay. The item's start is forgotten when its own thread's
turn ends — a subagent still reasoning when its parent's turn is over keeps its
timing.
Claude has no in-flight block to lose: a thinking block either arrived whole or
did not arrive.

**A Claude thinking record names no fork anchor.** Its frame has a uuid like any
other, but a fork anchored there would resume a conversation ending in a
thinking-only assistant message, and nothing has shown `--resume-session-at`
accepting that. Without `provider_message_id` the anchor falls back to the
record before ([Forking](#forking)), and a fork cut there loses only the
thinking. A Codex record carries its turn id like every other item of the turn.

## Usage Reporting

Both CLIs say, every turn, how many tokens the conversation has consumed and
(Claude only) what it cost. Those figures travel a path of their own, running
beside the event stream rather than through it:

```
CLI frame (Claude's `result`, Codex's `thread/tokenUsage/updated`)
  ├─ parser        → AgentEvent → history + broadcast    what was said
  └─ usageObserver → UsageAccumulator → OnUsage → store  what it cost
```

A per-backend observer (`claude/usage.go`, `codex/usage.go`) reads the figures out
of the stream the parser is reading, `agent.UsageAccumulator` turns them into
increments, and `StartOptions.OnUsage` hands those to the session store, which
folds them into `SessionMeta.Usage` (`session/usage.go`). A frame need not take
both branches: Claude's `result` ends a turn and also reports its cost, while
Codex's `thread/tokenUsage/updated` has nothing to say to the transcript at all —
it arrives several times within a turn as well as at the end of one, which taking
deltas makes harmless.

**Usage is not an event.** Every `AgentEvent` is persisted into history and
broadcast to chat subscribers, and a history record is fixed at the moment it was
written — it says what was true then and cannot be corrected. A running total is
the opposite: one mutable fact the session store owns, which every reader must
see the current value of. Shipping it as an event would put a number into the
transcript that goes stale as soon as the next turn lands, and any reader
recomputing the total would be re-deriving state the store already holds. This is
the *events are events, state is state* rule in `AGENTS.md`. The parser side of it
is visible in Codex's `thread/tokenUsage/updated`, handled by an explicit case that
feeds the usage observer and emits nothing, rather than left in
`ignoredNotifications`: it is not a notification Pockode has no surface for, it is
not an event at all.

**Increments, not the totals as reported.** Both CLIs count from the start of
their own *process*, not of the session — a resumed session's counters start
again at zero (measured on claude 2.1.263 and codex-cli 0.153.0; two turns inside
one Codex process ran 16,721 → 33,458, and the resume that followed began afresh).
That Codex can now resume at all does not change this — the counters still belong
to the process, which is what `agent.UsageAccumulator` is built for. A session
outlives many processes, so storing what was reported would drop everything spent
before the last restart, and adding it every turn would count each turn again for
every later turn. One accumulator per process, contributing only what is new,
does neither. Two consequences are worth knowing: usage before Pockode started
counting is unrecoverable, and a counter that moves backwards mid-process is
clamped to no increment and warned about once — the honest response to a case
neither CLI has been seen to produce, where guessing would mean choosing
double-counting or under-counting on no evidence.

**One convention across backends.** Counts are stored Anthropic-style, with
cache reads and cache writes beside the input count rather than inside it. Codex
reports the other convention, so its parser subtracts them back out and then
checks its normalised sum against Codex's own `totalTokens`, warning once if
they disagree — the assumption cannot be proven against the one provider
available for testing, so it is wired to announce itself if it ever goes stale.
Without a single convention, adding two sessions' totals would add up two
different things, which is exactly what the work-level aggregation does
([work-system.md](work-system.md#usage-aggregation)).

**Cost is what an agent charged, or nothing at all.** Claude prices its own
turns; Codex reports rate limits, plan and credits and never a price. So an
absent cost means *this agent does not price*, not zero, and it stays absent all
the way to the screen — Pockode estimates none from a price list, because a
number we invented is indistinguishable, once displayed, from the one the
provider will bill. Two visible consequences: a session whose agent type was
switched — possible only while it is unactivated, and a session can burn tokens
before it activates — carries tokens from both agents and a price from at most
one of them, and a work subtree mixing the two backends reports a floor rather
than a total ([work-system.md](work-system.md#usage-aggregation)).

**Context size is a level, not a total.** `ContextTokens` / `ContextWindow`
describe how full one live conversation currently is; compaction makes them fall
while the totals keep climbing. They belong to a session and are never summed —
the work aggregate carries no window at any depth.

**The level is one request's prompt, and each CLI also reports a total that looks
exactly like it.** Both were measured on the same CLI versions as the counter
behaviour above, and reading the wrong one is the whole history of this section:

| | The level | The total it is not |
|---|---|---|
| Claude | the last main-conversation `assistant` frame's `message.usage`, summed as `input + cache_read + cache_creation` | `result.usage` — every request the turn made, added up. A seven-request turn reported `cache_read_input_tokens: 163135`, to the token the sum of its seven per-request reads |
| Codex | `tokenUsage.last.inputTokens`, which is one request's whole prompt with its cached part already inside it | `tokenUsage.total` — the running total since this process opened the thread. The same shape of turn had it at 87,193 while the level was 12,726 |

Read either total as a level and the reading is inflated by every request it has
already summed over — for Claude every request in the turn, for Codex every
request in the thread. A `904%` sitting in a stored index came from exactly that.
Claude needs one filter besides: an `assistant` frame carrying
`parent_tool_use_id` belongs to a subagent's own conversation (11,800 against the
main conversation's 24,034), and a turn that ends in a Task call would otherwise
report the subagent's context as the session's. Codex's equivalent is the
thread filter: a subagent's thread reports its own usage on the same connection,
and that is dropped ([Subagent threads](#subagent-threads)).

**Two fields that look like the level after compaction, and are not.** Claude's
`compact_boundary.compact_metadata.post_tokens` counts only the conversation that
was kept, without the system prompt and tool definitions the next request still
sends: `pre_tokens` 66,631 against a measured prompt of 66,200, but `post_tokens`
3,026 against a measured 24,876. Codex's compaction usage frame zeroes every
field of `last` apart from a `totalTokens` of 6,140 — its own estimate of the
compacted history, where the next real request measured 12,616 (measured on the
MCP channel, whose counters these are the renamed form of: compaction is not cheap
to reproduce and the behaviour under test is the same on both). Either would make
the reading collapse and then jump back. Taking the level from the fields above
instead means a compaction frame reports no level at all, and `session/usage.go`
reads that zero as *this frame measured nothing* — never *the conversation is
empty* — and keeps the previous reading, so the level falls once rather than
flickering.

**The percentage is not clamped, and does not match Codex's own.** On one thread
Codex's status line read `1% used` where Pockode showed 5.6%: Codex subtracts a
fixed baseline of roughly 12,000 tokens — the magnitude of a thread's first
prompt, which is to say the system prompt and tool definitions that every later
prompt carries too — from both sides of the ratio. Pockode does not. The constant
appears in no event, so copying it would be a magic number that rots silently;
subtracting it for Codex alone would make two agents' percentages incomparable on
one screen; and those tokens genuinely occupy the window. For the same reason a
level above the window is displayed above 100% rather than capped — how full an
agent lets its own context get is its decision to show, not Pockode's to hide.

**A stored reading is a cache, not history.** Nobody is owed the number an agent
reported last month, so a reading known to have been taken wrong is dropped
rather than kept or guessed at. `indexData` therefore carries a `version`, and an
index older than version 1 loses its Claude `ContextTokens` on load — the window
is kept, since it was always read correctly and says which window the next
measurement will be against, and Codex's readings are untouched because that side
was measuring the last prompt all along. Nothing can recompute the right figure:
the per-request counts it would come from were never stored.

`SessionMeta.Usage` reaches clients through `session.detail` alone; the list row
has no use for it and goes to every subscriber on every change
([why](subscription-system.md#why-a-session-is-two-subscriptions)). Recording
usage deliberately does not touch `UpdatedAt` — every counted turn would
otherwise reorder the sidebar — and a fork starts at zero, since the tokens
behind its copied history were spent by the session it came from.

## Permission Handling Mechanism

### Session Modes

A session runs in one of three modes, `default`, `yolo` or `unattended`, and each CLI is told
which one at startup and only there — Claude through its arguments, Codex through
the thread parameters of `thread/start`, `thread/resume` and `thread/fork`.
`session.set_mode` therefore closes the running process instead of retuning it.
For Codex that now costs exactly a restart: the new process resumes the same
thread under the new mode, so the agent keeps the conversation
([Thread Recovery](#thread-recovery)). It used to cost the conversation with it,
which is the single largest thing the channel move bought
([Why the app-server Channel](#why-the-app-server-channel)). Codex could avoid even
the restart ([Deliberately Not Wired Up](#deliberately-not-wired-up)); doing so
would buy one agent a path the other cannot have.

| Mode | Claude | Codex |
|---|---|---|
| `default` | no `--permission-mode` | no `approvalPolicy`, no `sandbox` |
| `yolo` | `--permission-mode bypassPermissions` | `approvalPolicy: never`, `sandbox: danger-full-access` |
| `unattended` | same as `yolo` | same as `yolo` |

**`default` overrides nothing.** Each CLI applies its user's own permission
settings, and whatever those send for approval reaches the user — Claude's
through `--permission-prompt-tool stdio`, which it gets in both modes, as a
`PermissionRequestEvent`; Codex's as an approval request
([Approvals](#approvals)). Pockode adds no allowlist, policy or sandbox of its
own.

That is what lets one mode mean the same thing on both agents. `default` used to
pick a pairing for Codex — `on-request` + `workspace-write` — while leaving Claude
to its own rules, so the two `default`s promised different things and the
frontend copy had to be keyed on agent to say which. It also overrode a choice
the user had already made: someone who had told Codex to ask before every command
got Pockode's pairing instead. Deferring removes both. The settings a user tuned
in their terminal are the ones their phone session runs under, and
`web/src/lib/sessionMode.ts` holds one description per mode, because there is
now one thing to say.

What a CLI does with the settings Pockode leaves unset is that CLI's business and
deliberately not part of this contract: it is the CLI's to change, and
describing it here would turn it into a promise Pockode has no means to keep.

`yolo` is the one place Pockode overrides: the user asking for every gate to come
down, so each CLI is told to drop its own, Codex additionally dropping its
sandbox. The mechanisms differ, but what the user is promised does not — nothing
prompts, on either agent.

**`unattended` is more permissive than `yolo`, not a restriction of it.** It
launches exactly as `yolo` (`session.Mode.BypassesAgentGate` is the one check
both agents read), and adds what happens *after* a request is raised: whatever
`yolo` still sends for approval — Claude's own safety checks, which
`bypassPermissions` cannot skip — is answered by the session's permission
reviewer instead of waiting for a person. The definition is one for every
agent; whether an agent needs reviewer logic follows from it. Codex under
`approvalPolicy: never` never raises a request, so it has none
(`session.AgentType.HasPermissionReviewer` is true for Claude alone), and the
mode stays selectable for Codex without ever reaching a review. The reviewer
and the RPC contract around it are in
[docs/unattended-mode.md](../unattended-mode.md).

**The integration suite pins what production leaves unset.** Its Codex approval
scenarios are written against `on-request` + `workspace-write`, and with
production sending neither, a developer whose own `config.toml` said otherwise
would see them fail for a reason that is not a defect. So the agent the shared
suite runs (`newCodexAgent` in `server/agent/codex/codex_test.go`) passes both
as `-c` flags to `codex app-server`, the layer above `config.toml`; `New()`
passes none, and `yolo` still overrides them per thread.

**Under `on-request` the prompt is a model decision, not a gate.** The CLI
describes the policy as "the model decides when to ask the user for approval"
(codex-cli 0.153.0). A sandbox-blocked action may equally just fail and be handed
back to the model, with the escalation arriving only afterwards — or never. What
is enforced is the sandbox; the prompt is how the model asks for it to be lifted
for one action. The integration suite holds that line: a first approval preceded
by any tool result means the CLI asked only after something failed, and the suite
fails such a run rather than counting it as a boundary that worked.

### Permission Options

```go
// agent/event.go
type PermissionChoice int

const (
    PermissionDeny        // Deny this request
    PermissionAllow       // Allow this request
    PermissionAlwaysAllow // Allow and persist the rule
)
```

### Answers That Are Not a Person's

A permission request can be answered by a permission reviewer session rather
than by a person (the record it leaves is in
[agent-event.md](../agent-event.md#permission-requests-and-their-answers)).
Three things in the permission path exist for that.

**What the reviewer is shown.** `PermissionRequestEvent` carries Claude's
`decision_reason` and `blocked_path` from the `can_use_tool` request as
`DecisionReason` / `BlockedPath`. They say *why* the CLI asked even under
`bypassPermissions` — a dangerous-`rm` check, a protected path — which is what
a reviewer has to judge. Codex's approval request has no counterpart (its
`reason` is the model's own request to escalate, and is already shown as the
tool input when there is nothing better), so both stay empty there — moot
today, since no Codex request reaches a reviewer.

**A deny that is advice, not a halt.** A person pressing Deny means stop, so
`SendPermissionResponse`'s deny interrupts the turn. A reviewer's deny means
"not like that": `Session.DenyPermissionWithMessage` refuses without stopping,
and the agent reads the message as the refusal and can rewrite the call.

| | Person's deny (`SendPermissionResponse`) | `DenyPermissionWithMessage` |
|---|---|---|
| Claude | `behavior: deny`, `interrupt: true`, fixed "User denied permission" | `behavior: deny`, no `interrupt`, the message verbatim — the form `denyTool` already uses ([why interrupt must be absent](#refusing-the-clis-own-question)) |
| Codex | `decline` | `decline`; **the message is dropped** |

The Codex row is a protocol limit, not a choice: an approval's answer is a bare
`decision` enum (checked against codex-cli 0.169.0's app-server schema), so the
model learns only that the call was declined, not why. The turn still carries
on. Steering the turn with the text afterwards (`turn/steer`) would get it
there, but would put a user-turn message into Codex's thread that Pockode's
history does not have. No Codex request is reviewed (Codex has no reviewer),
so the method exists only because `agent.Session` requires it, and this is left
until one is.

The chat-level entry point is `chat.Client.SendPermissionVerdict`: allow is
`PermissionAllow`, never always-allow, so a reviewer never persists a rule; a
deny must name a `PermissionDenyCategory` and is sent with
`PermissionReview.DenialMessage()`. Its sibling
`chat.Client.DenyPermissionAutomatically` is Pockode's own deny when the review
falls through: recorded `by: pockode` (`RespondedByPockode`) with
`PermissionReview.Automatic` set and no category, and told to the agent as
`Pockode denied this call: <reason>`. Both take the `*process.Process` that
raised the request rather than a session id, and refuse with
`ErrRequestNotPending` once the session runs another one.

**One answer per request.** A request on screen can be answered by a person
while the reviewer is still thinking, or after. `process.Process` claims a
request (`claimAnswer`, under `answerMu`) before handing its answer to the CLI
and remembers it in `answered`; any later answer, through either method, gets
`ErrRequestNotPending` and reaches neither the CLI nor the history. The turn
state alone was not enough: two answers could both read the prompt as still
waiting before either was reduced, and both went to the CLI — a second
`control_response` for a request Claude has already settled.

### The Review Flow

Package `permreview` is the reviewer side, one `Service` per worktree (a main
session and its reviewer always share one: the store that creates the reviewer
is the main session's).

```
main session's CLI raises a request
  → process.Process.handleEvent: asks the PermissionRouter (SetPermissionRouter) before reducing
  → permreview.Service.HandlePermissionRequest(proc, …) — decides from the session alone, at once
       session unreadable → not reviewing; Route records permission_review_failed
       raised by a reviewer → not reviewing; Route denies (denyOwnRequest, reviewer_request)
       main session not unattended → nothing
       agent without a reviewer (!HasPermissionReviewer) → nothing, warning logged
       unattended → Reviewing: the blocker is raised under review
  → reduced (TurnInput.Reviewing), recorded, broadcast
  → PermissionRouting.Route — starts Service.route on its own goroutine
       Store.EnsurePermissionReviewer                 — find or create
       agent type must match the main session's
       Store.SetModel/SetEffort from EngineFunc        — the settings, read now
       remember (review id → reviewer, proc, request)  — before the send; arms the timeout
       chat.Client.SendSystemMessage(reviewer, …, "permission_review")
       any failure → Pockode's deny, reviewer_failed
  … reviewer's CLI calls permission_verdict
  → mcp.Executor.permissionVerdict → Service.Verdict(caller session, verdict)
       review id not routed to this reviewer → ErrNotRouted
       deny without a valid category          → ErrDenyNeedsCategory, nothing sent
       already settled                        → NoLongerPending
       chat.Client.SendPermissionVerdict(proc, …)
         ErrRequestNotPending → NoLongerPending (dropped, not a failure)
  … or it does not:
       Service.HandleTurnEnded (settled ending)  — nudge ≤ MaxNudges, then no_verdict;
                                                   any other outcome → reviewer_failed
       timeout (DefaultTimeout from arrival)     — timeout
       Service.OnSessionChange (reviewer deleted) — reviewer_failed
         → chat.Client.DenyPermissionAutomatically(proc, …) — by: pockode, review.automatic
  … or a person answers first:
       Manager.onTurnChanged → Service.HandleTurnChanged — drops the request, stops its timeout
```

- **Launch.** `StartOptions.PermissionReviewer` is set from
  `SessionMeta.IsPermissionReviewer()` on every launch; only Claude implements
  it. A reviewer gets `--tools "" --strict-mcp-config --disable-slash-commands
  --allowedTools mcp__pockode__permission_verdict`, `--settings` pointing at
  `reviewer-settings.json` in its session dir, no attachment dir, no
  `pockode-*` skills root (`SkillsRoot` is `""`), and
  `agent.PermissionReviewerInstructions` as its appended system prompt. It
  ignores the stored mode. Routing reaches it only for an agent with
  `HasPermissionReviewer`: a request from an unattended session of any other
  agent is not expected, and if one arrives `HandlePermissionRequest` logs a
  warning and leaves it to the person, as under `yolo`, rather than create a
  reviewer nothing can launch as one.
- **Runs in the project, without its instruction text.** `process.Manager`
  starts a reviewer's CLI in the main session's worktree, like any session
  there, and every settings source loads. That is so the reviewer reaches the
  model exactly as the main session does: a sign-in (`env`, `apiKeyHelper` —
  Bedrock, Vertex, a proxy) may live in the project's settings as well as the
  user's, and a reviewer that skipped them would fail every review there.
  - **Instruction files are what is kept out.** The main agent can write every
    `CLAUDE.md` in the project — and the project's auto memory, which the
    reviewer would share by running in the same directory — and the reviewer
    judges from the request alone. `reviewer-settings.json` sets
    `CLAUDE_CODE_DISABLE_CLAUDE_MDS=1`, which drops both. It is a
    `--settings` file rather than the process environment because a settings
    `env` outranks the process's, so a project setting the variable to `0`
    would turn the files back on; flag settings sit above user, project and
    local settings, under managed policy alone. It is a file rather than inline
    JSON for the same reason the system prompt is: inline JSON cannot pass the
    Windows `.cmd` wrapper.
  - **Project hooks run.** That is the accepted cost of loading the project's
    settings: adding a hook means writing `.claude/settings.json`, a
    protected-path write that raises a request this very reviewer reviews
    ([unattended-mode.md](../unattended-mode.md#known-accepted-risks)).
    `--safe-mode` is not a way out: it drops the `--mcp-config` server too.
  - **MCP servers stay Pockode's alone.** `--strict-mcp-config` keeps both the
    user's servers and the project's `.mcp.json` out.
  - **Unaffected.** The review message's `cwd` / `project_root` come from the
    worktree (`permreview.Config`). Pockode keeps the reviewer's transcript in
    its own history as for any session, and Claude resumes a conversation by
    id, so a reviewer an earlier version started in a directory of its own
    resumes from the worktree.
- **Tools.** The proxy is spawned with `--permission-reviewer`
  (`StartOptions.MCPProxyArgs`) and then offers `permission_verdict` alone, with
  no initialize instructions (`mcp.NewPermissionReviewerServer`); every other
  proxy offers everything but it. A proxy refuses a call to a tool it does not
  offer without forwarding it. That only the routed reviewer can answer a request
  is the service's check (`ErrNotRouted`), not the proxy's.
- **Engine changes.** `process.Process` remembers the model and effort its CLI
  was started with, and `GetOrCreateProcess` replaces a process whose values
  are no longer the session's once nothing is waiting on it — the same rule as a
  profile switch. That is what makes a settings change reach an existing
  reviewer on its next review without killing a review in progress.
- **No work follow-up.** A person's answer calls
  `workEngine.HandleUserMessage`. A verdict does not: the reviewer is not a
  person looking at the work, and its answer only resumes the turn the request
  blocked.
- **Every request gets an answer.** Whatever the reviewer does not answer,
  Pockode denies (`chat.Client.DenyPermissionAutomatically`, recorded
  `by: pockode` with `review.automatic`), without interrupting the turn. The
  reviewer's settled turn endings come through the same `SetOnTurnEnded`
  listener as the work engine's (worktree.Manager fans the one settled answer
  out to both); the nudge count is per reviewer, in memory, reset by any verdict.
  A turn ending acts only on `Routed.Delivered` requests, set once the review
  message is in; `sendReview` re-offers a message refused with
  `chat.ErrTurnAwaitingAnswer` (a reviewer held by its own request, until
  `denyOwnRequest` lands). `autoDeny` does nothing once the service is closed.
  Only a store read failure, where it is unknown whether the session is
  unattended at all, leaves a `permission_review_failed` warning instead.
- **Tied to the raising process.** A routed request is keyed by a minted review
  id and holds the `*process.Process` that raised it, which is what
  the `PermissionRouter` is handed. Verdicts and denies go to that process
  only (`chat.Client` refuses one the session no longer runs with
  `ErrRequestNotPending`), so a CLI request id reused by a successor process —
  Codex's `approval-<n>` — can never be answered by mistake.
- **Clean-up.** `Manager.SetOnTurnChanged` tells the service of every turn
  change; a main session's request that is no longer waiting is dropped and its
  timer stopped. Answered review ids stay in a small `settled` set so a late
  verdict hears "no longer pending" rather than "never sent". Deleting a session
  (store change listener) drops what it held, and a deleted reviewer's process
  is stopped too: `Worktree.DeleteSession` stops the reviewer it finds, but one
  created by a request routed while that delete was under way is removed by the
  store's cascade alone. `Service.Close`, called from
  `Worktree.Stop`, stops every timer and cancels in-flight sends.
- **In-memory routing.** The routed requests live only in the service, because a
  request dies with the process that raised it. `Service.Pending` lists what a
  reviewer still owes, pruning requests the raising process is no longer waiting
  on or that its session no longer runs.
  `permission_verdict`'s result ends with that list, so the reviewer can tell
  which requests are still open. The tool input is decoded and re-encoded
  without HTML escaping, so a command's `&`, `<` and `>` reach the reviewer as
  written.

### Permission Updates

```go
type PermissionUpdate struct {
    Type        PermissionUpdateType        // addRules, replaceRules, removeRules, setMode
    Behavior    PermissionBehavior          // allow, deny, ask
    Destination PermissionUpdateDestination // userSettings, projectSettings, localSettings, session
    Mode        PermissionMode              // default, acceptEdits, bypassPermissions, plan
}
```

Permission rules can be saved to different locations:
- **session**: Valid only for current session
- **localSettings**: Local settings
- **projectSettings**: Project-level settings
- **userSettings**: User global settings

Those destinations are Claude's, and Pockode picks none of them:
`PermissionAlwaysAllow` echoes back the `PermissionSuggestions` the CLI attached
to its own request, so the CLI decides where its rule is stored. Codex has no
equivalent — its answer is one `decision` field, and always-allow becomes
`acceptForSession`, which lasts as long as the thread and is not written anywhere
([Approvals](#approvals)).

## Process Management

### Starting the CLI

Every AI CLI launch goes through `agent.Command` (`server/agent/command.go`)
rather than `exec.Command`, because two things have to happen before `Start`
that `exec.Cmd` will not do: finding the binary where `PATH` alone does not,
and, on Windows, building the command line by hand.

#### Finding the binary

`lookupBinary` is the one answer to "which `claude` / `codex` does Pockode run",
for every caller: session start, one-shot requests, sign-in
([cli-auth.md](cli-auth.md)), `--version`, update and install
([cli-update.md](cli-update.md#where-the-cli-is-found)), and the startup banner —
so what the banner reports and what a session gets are the same answer, not two
implementations of it. Nothing caches it; every launch looks again.

1. **`PATH` first, and it always wins.** Whatever the user's own shell would run
   is the copy Pockode runs, and the one an update has to reach. A CLI found
   there runs with the environment exactly as inherited.
2. **Only when the name is not on `PATH` at all**, the CLI's official installer
   directory, then the platform's:

   | | Directory | Where it comes from |
   |---|---|---|
   | claude | `~/.local/bin` (`%USERPROFILE%\.local\bin` on Windows) | where `claude install` — what `claude.ai/install.sh` and `install.ps1` run, and so where [cli-update](cli-update.md#installing-a-missing-cli) installs a missing one — puts the launcher |
   | codex | `$CODEX_INSTALL_DIR` when set, else `~/.local/bin`; on Windows `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` | the defaults in `chatgpt.com/codex/install.sh` and `install.ps1`, the scripts [cli-update](cli-update.md#installing-a-missing-cli) installs a missing one with; the override is honoured because the installers honour it — with it set, that is where codex went |
   | any, Windows only | `%APPDATA%\npm` | where `npm install --global` puts its `.cmd` shims — still a common way to install either CLI by hand |

   Each CLI declares its own directory with `agent.RegisterInstallDir` from its
   package's `init` (`agent/claude/install_dir.go`, `agent/codex/install_dir*.go`),
   because the installers disagree: one list for all of them would be right for
   some and a guess for the rest. The directory is read from the environment at
   lookup time, not at registration. Unix adds no platform directory: package
   managers there install onto `PATH` already, so guessing further would be a
   second, worse `PATH`. Each directory is probed with `LookPath(<dir>/<name>)`,
   so on Windows `PATHEXT` finds `claude.cmd` or `codex.exe` as `PATH` would.
3. **Otherwise not found**: `agent.BinaryNotFoundError`, which every caller
   reports as the CLI not being installed. The message names the CLI, says it
   has to be on the `PATH` of the process running pockode and that pockode must
   be restarted, lists every directory tried after `PATH` (`also looked in:`),
   and on Windows adds that a CLI installed inside WSL is not reachable from a
   Windows process. Naming the search set is the point: without it "not found"
   is a conclusion the user cannot check.

The fallback exists because an installer puts its directory on `PATH` by
editing a shell profile (on Windows, the user `PATH`), and a process keeps the
environment it was started with. When the CLI was installed a moment ago, or
pockode was started from something that predates the profile change — a
service, an app launcher, a terminal opened earlier — the CLI is sitting in
exactly that directory and nowhere on the `PATH` pockode inherited.

A CLI found in step 2 runs with that directory **appended** to the end of its
child process's `PATH` (Windows' `Path` matched case-insensitively; just the
directory when there is none). Whatever the CLI runs in turn — a hook, or
itself again by name — then resolves the way it would from the user's shell,
and appending rather than prepending shadows nothing the user already had. So a
caller adding environment variables builds on `cmd.Environ()`, not
`os.Environ()`, or drops that `PATH`; `agent.StartProcessEnv` does. It also
sets `PWD` to the working directory on unix, which exec does by itself only for
a command with no environment of its own. The startup
log says which case it was: `AI CLI found`, or `AI CLI found outside PATH;
appending its directory to the PATH it runs with` with the directory.

#### Building the command line

**The command line has to be built by hand for `.cmd` wrappers.** `npm install
-g` installs the CLIs as batch files, and Windows runs a batch file by handing
the command line to `cmd.exe`. Go quotes arguments for `CommandLineToArgvW`,
which quotes only on spaces and tabs — so a path containing `&`, `^`, `(` or `)`
arrives at `cmd.exe` unquoted and is split at that character. Go documents this
as the caller's problem and does not intend to fix it, which is why it is fixed
here: `agent.Command` invokes `cmd.exe` explicitly, so that the behaviours a user
can change in the registry — AutoRun, command extensions, delayed expansion — are
pinned here rather than inherited, and quotes each argument for both parsers it
will cross. Arguments that quoting cannot make safe — a quote, a newline, a `%NAME%`
naming a variable that is actually defined — are rejected with an error that
names the offender, because handing the CLI a quietly different path is the worse
outcome. The string-building half lives in `agent/cmdline.go`, deliberately
platform-independent so it can be tested everywhere rather than only on a Windows
runner.

Both are the same code path for every caller. A short probe that has to
be abandonable — `codex --help` behind a timeout — uses `agent.CommandContext`,
which is `agent.Command` plus a context; a session process uses
`agent.StartProcess`, which owns its own lifecycle (below).

`server/AGENTS.md` carries this as a rule: start an AI CLI through that path,
never `exec.Command`. `lookupBinary` is unexported for the same reason —
resolving a path separately and then calling `exec.Command` on it would bypass
exactly the quoting that the resolved path determines, and the `PATH` a CLI
found off `PATH` needs.

### Subprocess Lifecycle

`agent.Process` (`server/agent/process.go`) wraps the CLI subprocess. Both agent
implementations go through it instead of using `exec.Cmd` directly, because an
AI CLI is never a single process:

- It spawns processes of its own — shell commands it runs, MCP servers it starts.
- On Windows npm installs `claude` as `claude.cmd`, so the direct child is the
  `cmd.exe` invoked above and the real node process is a grandchild.

Two consequences follow, and `exec.Cmd` handles neither on its own.

**Killing the child is not killing the tree.** Terminating only the direct child
leaves the rest running: sessions never end, goroutines leak, and the worktree
cannot be removed because orphans still hold files in it. `Process` therefore
tracks the whole tree from the start:

| Platform | Mechanism |
|----------|-----------|
| Unix | The child leads its own process group (`Setpgid`); termination signals the group |
| Windows | The child is assigned to a Job Object; termination calls `TerminateJobObject` |

The agent side asks for `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` as well
(`proctree.KillOnClose`), so if the server itself dies the OS tears the tree down
instead of leaving orphans behind. A session outlives the call that started it,
and a crash leaves nothing to terminate it.

Both mechanisms live in `server/internal/proctree`, not in `agent`: an AI CLI is
not the only subprocess with descendants that have to go with it. A network
`git` spawns `git-remote-https`, `ssh` and credential helpers, and on Windows
that is how a timed-out `git` is stopped — see `server/git/terminate_windows.go`.
That caller does *not* ask for kill-on-close: it closes the tree after every
command, including the ones that succeeded, and a credential daemon git started
on purpose is not an orphan.

**Reaping must not depend on the pipes.** Descendants inherit the stdout and
stderr write ends, so those pipes do not reach EOF while any of them is alive.
`Cmd.StdoutPipe` must not be read after `Wait`, which forces callers into
"drain, then Wait" — and that deadlocks outright the moment one orphan survives:
the drain never finishes, so `Wait` is never reached. `Process` supplies its own
`os.Pipe` files instead, which keeps `Wait` dependent only on the direct child,
and reaps it concurrently with the drain:

```
Start ──┬─ reap goroutine:  Wait ─→ terminate tree ─→ close pipes
        └─ caller:          drain stdout ─→ OutputDone ─→ Wait
```

Once the direct child is reaped, anything still holding the pipes outlived it, so
the tree is terminated there too — that is what lets the caller's drain finish.
A backstop closes the pipes a few seconds later regardless, covering a descendant
that escaped the tree entirely (e.g. by starting a new session).

### Turn State

This section and the ones under it are the process and session halves of the
three-layer lifecycle. The model itself — which layer owns what, which way the
dependencies run, and what the design it replaces got wrong — is
[lifecycle.md](../lifecycle.md); what follows is how it is built here.

A process has no state of its own beyond existing — not even a lifetime, which
is read off the session too ([The Lease Table](#the-lease-table)). What a session
is doing lives on the session, as one `session.TurnState`, and is written by one
pure function.

```go
// session/turn.go
type TurnState struct {
    Phase       TurnPhase   // idle | running | blocked
    Open        bool        // a turn is under way behind whatever is in its way
    Blockers    []Blocker   // permission | background
    Since       time.Time   // when this phase was entered, or a handover opened the turn
    OpenedAt    time.Time   // when the open turn began; zero while !Open, never stored
    LastOutcome TurnOutcome // completed | failed | auth_failed | aborted | process_died, for the turn that ended
    Unanswered  []PendingQuestion // questions posted and not yet answered
}

func ReduceTurn(state TurnState, in TurnInput) TurnTransition
```

**The phase is derived, never assigned**, by `phaseFor`: blockers first —
anything in the way is `blocked`, whatever else is true — and `Open` separates
the other two. `Open` is there because a CLI can raise a prompt *after* the turn
it belonged to reported its end, and a session blocked with no turn behind the
prompt has to land back on `idle` when that prompt is withdrawn. Both choices are
argued in [lifecycle.md](../lifecycle.md#session-one-reducer); what matters here
is that neither fact is ever written by hand, so no code path can set one and
forget the other. The old model kept `Open` as a second flag on the process for
the same reason it exists now; what changed is that it is an input to one rule
rather than a rule of its own.

Two blockers, one per thing that can stand in a turn's way. One of them is a
person and one of them is not, and nothing else about them is shared:

| Blocker | Raised by | Cleared by |
|---|---|---|
| `permission` | `permission_request` | the user's decision (or a reviewer's, or Pockode's deny), `request_cancelled`, or the death of the process that raised it |
| `background` | `background_wait` | the agent producing **content** again ([Background Waits](#background-waits)) |

It used to be three: the CLI's own blocking question was one. That is gone in both
directions — the tool is refused where it arrives ([Refusing the CLIs' Own
Question](#refusing-the-clis-own-question)), and a question an agent asks through
`question_post` is not a blocker at all.

A `system` frame, a live progress line, or a `tool_result` settling background
work produces `SignalNoise`, which moves nothing at all. It must not clear a
`background` blocker (the task list changing *is* a `system` frame, so a task
finishing would look like the turn coming back), and it must not open a turn
either: noise keeps arriving after a turn is over — a
background task that outlived its budget goes on reporting progress — and a turn
nothing started is a turn nothing will end.

`Unanswered` is the one field that is not about the turn in front of it, and it
is the deliberate opposite of a blocker in every respect: it belongs to the
session rather than to a process, it survives every ending, and it does not
affect `Phase` at all. See [Posted Questions](#posted-questions).

A blocker belongs to the process incarnation that raised it and never outlives
it ([A Prompt Belongs to the Process That Raised It](#a-prompt-belongs-to-the-process-that-raised-it)).
`SignalProcessEnded` expires every one of them and marks a turn still open as
`aborted` — or `process_died`, if nobody asked the process to end
([below](#when-the-process-dies-unasked)); the same reduction runs over the
whole index at startup, which is what a restart-killed run leaves behind (see
[Restart Repair](#restart-repair)).

**Inputs are signals, not event types.** `agent.TurnInputOf` is the whole of
the translation. It reads what an event encodes to, so two callers share it:
`process.turnInputFor`, which adds only what an arriving event knows and its
record does not, and the inference of turns in old histories
([Turn Identity](#turn-identity)), which has only the records. The translation
exists because the mapping is not one-to-one in either
direction: five event types all mean "the agent produced content", while a
`system` frame means "the turn is alive" and must specifically *not* mean "the
CLI resumed". Nor is it keyed on the type alone: a `tool_result` settling
background work is noise, and so is content an adapter flagged as arriving
after its turn ended (`agent.MarkAfterTurn`); every other result is
`SignalToolResult`, which never opens a turn, and every other piece of content
is output.
Nothing else in the server reads event types to decide what a session is doing.

The send path supplies the two signals no event carries: `SignalPrompt` when a
prompt goes out, `SignalAnswered` with the request id when an answer goes back.
One input carries a decision made outside the reducer: a `permission_request`
is shown to the process's `PermissionRouter` (the permission reviewer's
routing) *before* it is reduced, and `SignalPermissionRaised` raises the blocker
already `reviewing` when the router takes it — `TurnInput.Reviewing`. Before,
not after, because the raise is itself what calls a person: a turn blocked on a
request nobody else answers is a session falling idle and going unread
([What Is Left of the Narrowing](#what-is-left-of-the-narrowing)), and a mark
applied once routing had run would land after that. The router reads only the
session's mode, so it can answer on the stream's goroutine; what takes seconds
(starting the reviewer) is its `Route`, run once the request is in history and
broadcast ([unattended-mode.md](../unattended-mode.md#a-request-under-review)).

**Ended is reported once.** Agents can announce the same ending twice — Claude
acknowledges an interrupt with a `control_response` and then ends the same turn
again with an aborted `result` — and a second ending reads downstream as a second
stop. `TurnTransition.Ended` is true only for the input that actually closed an
open turn.

#### When the Process Dies Unasked

A process that goes away with its own context still live was not asked to: a
stray `kill`, an OOM kill, a crash, an exit mid-turn. That is reported twice,
in this order:

1. `agent.WaitForProcess` emits an `error` with the CLI's stderr, or the signal
   or exit code when it wrote none. A clean exit has nothing to report and emits
   none.
2. `agent.EmitProcessEnded` emits `process_ended`.

Both records carry `process_died: true`, and the reducer ends the open turn on
whichever comes first, as `process_died`. The error has to say it, not only the
`process_ended`: it arrives first and closes the turn, so without the mark the
turn would read as `failed` — an error the CLI lived through — and the work
engine would nudge it, starting a new CLI.

`process_died` is its own outcome because its readers want different halves of
it. `TurnOutcome.Aborted()` is true, so the work stops. `TurnOutcome.Failed()` is
true, so the session list marks the session as stopped on an error. And it is
neither `aborted`, which is what a stop somebody asked for and a server restart
leave, nor `failed`. A turn that had already ended keeps the outcome it had.

**A stop the CLI dies before acknowledging is still a stop.** `Process.SendInterrupt`
— a user's Stop, or an expired lease's — notes the turn it was asked of, and a
death reported while that turn is still open is preceded by the `interrupted` the
CLI never sent (`Process.settleAskedEnd`). The turn ends `aborted`, in the
history as in the turn state, and the error still shows after it. The note names
the turn, so a stop asked of an earlier one never hides a later death. Denying a
permission is not noted as a stop: Codex carries on after one, so a death later
in the turn is unasked.

Likewise a death reported once Pockode has begun closing the process: the
`process_ended` loses its mark, and the turn ends `aborted`.

#### Handing Over to a Queued Message

A message that reaches Claude after its turn's last step is not steered into
that turn ([The Read Point](#the-read-point)). It waits behind the turn, and the
CLI starts on it as soon as the turn's `result` is out. Claude's own transcripts
log each `queue-operation`, and they show it dequeue the message 5–12ms after
the result. The CLI then prints nothing, not even the echo, until the model's
first output 1.3–2.5s later. Left alone, that silence reads as the session going
idle. The UI drops to idle and back, the unread mark fires, the settler releases
an ending for a session that is in fact working, and the output that ends the
silence opens an `origin: output` turn that names no message. So the ending
**hands over**: it ends the turn and opens the one for the queued message in one
reduction, and nothing that reads the state sees idle in between.

Which endings hand over is decided by what the CLI does next:

- **A finished turn and a failed one** (`done`, `failed`, `auth_failed`). The
  transcripts show the CLI dequeue after an `is_error` result exactly as after a
  finished one.
- **Never an interruption.** A Stop's `cancel_queued` throws the queue away, so
  there is nothing to hand over to. The adapter stamps no `InterruptedEvent`, and
  the reducer refuses a handover on `SignalInterrupted` whatever the event says.
  That covers an abort no Stop asked for (a denial that interrupts) too, by
  choice: if the CLI goes on to a message still queued there, its output opens a
  turn of its own, as before handovers.
- **A park is not an ending.** A result that arrives while background tasks
  run is a `background_wait` ([Background Waits](#background-waits)). The turn
  stays open, and the queued message's output clears the blocker inside it.

The parts, in the order an ending passes through them:

- **The adapter names the message** (`claude.queuedHandover`). On the stdout
  reader, so every echo printed before the result has already left the unread
  set, it stamps the `DoneEvent` or `ErrorEvent` with `NextMessageID`: the
  earliest message still unread, in the order they were written to stdin, which
  is the order the CLI dequeues them in. The field is on the event only; the
  `turn_started` the handover writes is its record. Codex never sets it.
- **Only a message queued *behind* a turn counts.** A message the CLI opened a
  turn on, sent while it was idle or handed over to, is echoed before anything
  else that turn says, so one still unread at that turn's ending is never coming:
  the turn failed before it reached the model (a 529, an auth failure, a usage
  limit), or the echo was lost. The ending lets it go rather than hand over to
  the message the turn just failed on, so a stale id costs one turn at most. The
  exception is a result that was not about the message at all
  ([A Result Ahead of the Message](#a-result-ahead-of-the-message)). A
  Stop ends a turn twice ([Turn Identity](#turn-identity)), and both endings let
  go only of what was sent before the Stop. How `unreadMessages` tells these
  apart (`opensTurn`, `busy`, the Stop's mark) is in its comments.
- **The reducer makes it one transition** (`session.TurnInput.NextMessageID`,
  read only when a turn is open). The turn ends with its outcome and its blockers
  expire, as at any ending. `Open` stays true under a new `TurnID`, `OpenedAt`
  and `Since` are taken afresh so a turn budget counts from the new turn, and
  `LastOutcome` is cleared. The transition reports `Ended` and `Started` both
  (`TurnTransition.HandedOver`): `Turn` is the turn that ended and
  `State.TurnID` the one that opened. The phase stays `running`, so the settler
  cancels rather than arms ([Settling](#settling)) and no idle reaches the
  unread mark or a client. `Delivered` survives it
  ([A Discarded Answer Reopens Its Question](#a-discarded-answer-reopens-its-question)).
- **The sequencer writes the ending first**, under the old turn, then the new
  turn's `turn_started` with `origin: prompt` naming the queued message. That
  message stays filed in the turn it was sent into, and its echo is the new
  turn's first item: [agent-event.md](../agent-event.md#a-turns-start-turn_started)
  says how the records read, and [The Read Point](#the-read-point) why the echo
  is kept.

**A handover is a belief, so it lapses.** It opens a turn because of a message
the adapter thinks the CLI holds unread. If the CLI never read it, nothing the
agent says will ever end that turn. `process.Process.watchHandover` gives the
agent `defaultHandoverLapse` (2 minutes, far past any first output measured) to
show it is working on a request: the model's output, thinking, the echo, or a
`system` frame the CLI writes only on the way to the model (`api_retry`,
`compact_boundary`: `agent.SystemEvent.OnRequest`), either of which can outlast
the lapse by itself. Background-task noise, a straggling tool result and other
`system` frames (hook feedback, notices) do not count, because an idle CLI
writes them too and a wrong handover would then run for good. When the lapse
passes, the turn ends as `failed` with an error telling the user to send the
message again, and the work engine nudges as after any failure.

That ending is decided off the stream, and the agent's own events may have moved
the turn on before it lands. So it names the turn it was armed for
(`TurnInput.OnlyTurnID`); the reducer drops an input whose turn is no longer
open (`TurnTransition.Dropped`), and the sequencer then writes nothing. What is
left of the race — an event proving work reduced at the very moment the lapse
fires — is in the comment on `handoverLapsed`. Its worst case is how such output
was read before handovers: the turn ends as failed and the output opens a turn of
its own.

#### A Result Ahead of the Message

A Claude process resumed after its predecessor left background tasks unfinished,
or had them ended by a Stop, reports those tasks before it reads the message it
was started for: a `task_notification` for each, then a single empty `result`
for all of them, then the message's echo and the reply (measured on claude
2.1.357). Read as the turn's ending, that result reports the turn finished
before its reply. The session goes idle with the agent at work, Stop disappears,
and a work item whose agent takes longer than the settle delay to say anything
is nudged while it is answering.

**What tells it apart is `origin.kind: "task-notification"` on the result**
(`claude.answersNotification`). Neither of the more obvious marks works:
`num_turns: 0` is also what a local command such as `/context` ends with, and
the notifications' `reason: "unfinished_at_resume"` is absent after a Stop. A
CLI that writes the result without an `origin` cannot be told apart, and its
turn still ends early.

**Such a result says nothing about a message still unread**, so the adapter
keeps the turn's opening message and names it as `NextMessageID`. It does not
drop the result: with nothing unread it is an ordinary ending, which is how a
turn the CLI started on a finished task ends. After a Stop that discarded the
message it is also the only result that comes, and must not hold anything open.

**A `done` that names its own turn's opener holds the turn**
(`process.Process.holdsTurn`). It is neither recorded nor reduced, and the turn
stays open for the reply. Handing over instead would also keep the session
running, but leave an empty `done` and a second turn on the same message in the
history. An error has something to tell the user, so it is recorded and does
hand over; the new turn then names the message that opened the one before, and
gets no read point, since the message is still an opener. No such error has been
seen from the CLI.

A held turn rests on the same belief as a handover, that the CLI holds the
message unread, so the same lapse watches it. The opener's echo ends the watch
even though it writes no record.

#### Settling

`session.TurnSettler` holds "the turn is over" back for a moment
(`DefaultSettleDelay`, 2s) and drops it if the session starts running again
inside that window. This is the one heuristic in the lifecycle, and it lives here
so that it exists exactly once: a turn reaching idle is a fact, "this session has
stopped" is a guess, and an aborted turn is routinely followed by its replacement
a moment later. A queued message's turn is not one of those: its handover
keeps the session running across the ending, so there is nothing to hold back
([Handing Over to a Queued Message](#handing-over-to-a-queued-message)). Raw
state changes are unaffected — a client's spinner should stop immediately; only decisions taken *because* a turn ended need the settled answer.

**The work engine is its consumer**, and its only one: `process.Manager.SetOnTurnEnded`
is where a worktree wires the two together, and a settled ending is the engine's
main input ([work-system.md](work-system.md#input-1-a-turn-ended)). One listener,
because two would be two consumers of a guess — which is how the guess ends up
made twice with two answers, exactly what the old per-consumer settle delays
were. The engine also *asks* whether an ending is still unsettled
(`TurnSettler.Settling`, which stays true until the listener has returned) —
not to judge it, but to hold back a message that would cancel it
([work-system.md](work-system.md#input-9-a-notified-change)).

#### What Is Left of the Narrowing

Nothing outside this package reads a turn through a process state any more. The
client carries the whole `TurnState` — on `SessionListItem`, `SessionDetail` and
the chat subscription — and derives what it draws from it
([lifecycle-ui.md](../lifecycle-ui.md)). It goes out as `rpc.Turn`, which swaps
`OpenedAt` for `open_elapsed_ms`, a reading taken against the server's clock as
the message is built: the tail line's turn clock counts on from when that reading
arrived, so it never compares two clocks
([turn-progress-ui.md](../turn-progress-ui.md#23-what-it-says)). `OpenedAt` is not
stored because no open turn survives a restart ([Restart Repair](#restart-repair)).
The work layer derives its activity from
the same state ([work-system.md](work-system.md#activity)) and hears turn
*endings*, settled, from the settler.

So `StateChangeEvent` has been narrowed to what its one remaining reader needs.
It carried a `NeedsInput` flag, an `Interrupted` flag and the state; the first
two existed because the work layer had nothing better to read, and both went with
it. What is left is `process.viewTurn`:

| Turn | State |
|---|---|
| a `permission` blocker not under review, whatever else is true | `idle` |
| otherwise, a `permission` blocker under review, open turn or not | `running` |
| otherwise, a turn is open (running, or blocked on `background`) | `running` |
| otherwise | `idle` |

and the reader is the unread mark: `SessionListWatcher.HandleProcessStateChange`
marks a session unread when it falls idle and nobody is looking, and does nothing
else. Blocked-on-a-person reading as `idle` is what that rule wants — nothing is
being produced and the user has to look. Blocked only on requests the
permission reviewer is answering reads `running`: someone is producing the
answer, and calling the person to it is what an unattended session exists not
to do. A request routing hands back to the person is never under review, so it
still marks the session unread. Blocked on background work reading as
`running` is where the narrowing still loses something real, which is why nothing
but the unread mark may be written in terms of it.

`IsInitial` — the idle a process emits on creation — is the one flag kept without
a reader. Whether merely starting a session should mark it unread is a product
question, and deleting the flag would answer it by accident.

The session list needs no notification of its own when this fires, either. A
row's whole state is the session's turn, and the process writes that into the
store before announcing anything — so the store's own change notification has
already carried it.

#### A Prompt Belongs to the Process That Raised It

A message starts a process when the session has none; an answer does not.
`chat.Client` sends permission and question responses only to a process that is
already there (`chat.Client.liveProcess`), and reports `ErrSessionNotRunning`
otherwise. That is not caution on Pockode's part, it is the shape of the
transport. A prompt is a request still in flight on the process's own stdio
connection, addressed by an id that only that connection ever issued:

| CLI | How the prompt arrives | How an answer is addressed |
|---|---|---|
| Claude | `control_request` | `control_response` carrying the same `request_id`, matched against the session's own pending-request map |
| Codex | MCP `elicitation/create` | a JSON-RPC response to that request's id on the same connection |

Neither id outlives the connection that issued it, and nothing replays an
in-flight request into a later process — so an answer has exactly one possible
recipient, and it is a live one. Starting a process to take an answer therefore
delivers it nowhere and leaves that process running with no turn to end it. An
interrupt in the same situation succeeds silently: nothing to stop is what the
caller wanted.

A prompt can therefore outlive the only thing that could answer it — replayed
from history after a restart, with the card still on screen. Two rules elsewhere
exist to keep that window as narrow as the premise allows, and they point in
opposite directions for the same reason:

- **While the server runs, the process is kept for the decision — for an hour.** A
  permission request gets a lease of its own rather than being collected with the
  idle ones ([The Lease Table](#the-lease-table)), because only that process can
  still take the decision. When the hour runs out the request is *withdrawn*
  rather than left to answer nowhere, and that is final: a permission nobody
  granted is a denial. An hour is affordable because losing the process costs one
  cold resume, not because the decision could be given later.
- **Across a restart, the blocker expires and the transcript says so.** The
  session store reduces every stored turn with `SignalProcessEnded` when it loads
  the index, and appends the `process_ended` record the killed run never wrote
  (see [Restart Repair](#restart-repair)), so the cards read Expired. A **posted
  question is not one of these cards** and survives untouched: it belongs to the
  session rather than to the process, so a work whose agent asked something is
  kept active at startup and a message answers it whenever the user gets to it —
  while a work that was merely being carried by the dead process is stopped
  ([work-system.md](work-system.md#input-8-startup)).

**Both rules stand on this premise and have to be revisited if it changes.** The
change to watch for is a CLI re-offering its outstanding prompts to a resumed
session, or accepting an answer addressed by something more durable than a live
request id. Either one makes the answer lease pointless: the process would no
longer be the only way back to the question, so holding it would be a plain
resource cost. Neither rule has a second reason to fall back on, which is why the
premise is written down once here instead of being re-derived at each of them.

#### Restart Repair

Nothing survives a restart, so every blocker a process raised is unanswerable,
every turn it was carrying was aborted, and every background task it was running
died with it. A graceful shutdown says so itself: it
closes every process and waits for the streams to drain, and they write on
`context.Background()` rather than the manager's context — which `Shutdown` has
already cancelled, and on which the store would refuse every write — so the
CLI's own `process_ended` is reduced and recorded like any other close. The
stored turn is idle, and the repair below finds nothing to do. But a server
killed with `SIGKILL`, crashed or cut off from power had no chance to write
anything on the way out, and a session still streaming when `Shutdown`'s 10s
drain gives up on it may not get to; for those the stored state may still say
a turn is running, and the history may end on a call still running in the
background. Such a crash also takes the last second of turn moves the index had
not yet written — which is safe only because this repair rebuilds them, or
reads them back as an aborted turn ([The Session Index](#the-session-index)).

**The authoritative record is Pockode's own, not the CLI's.** A CLI killed
mid-prompt may leave a dangling `tool_use` with no result, a last line written
half way, or no trace of the question at all; all three resume cleanly, and none
of them can be asked what happened
([lifecycle.md § What was measured](../lifecycle.md#what-was-measured-rather-than-assumed)).

So `session.FileStore` repairs it at load, in two parts:

- **The state**, reduced with `SignalProcessEnded` — the same rule that handles a
  process dying while the server runs, which is the point of there being one
  rule.
- **The transcript**, which gets the `process_ended` record the killed run never
  wrote — in no turn, like every `process_ended` ([Turn Identity](#turn-identity)),
  so it ends whatever turn the run left open. That record is what a replaying
  client reads to mark a pending permission card `expired`; without it a restarted server shows requests that
  look decidable and are not, and it is what settles a backgrounded call
  ([frontend-state.md](frontend-state.md#tool-runs)). It deliberately does *not*
  touch a question card — that card is not a prompt a process holds open.

**Who gets the record is decided by the history, not by the turn.** A run that
was closed out — reaped, stopped, or shut down gracefully — writes
`process_ended`, since both adapters emit it as their last event, and that is
nearly always the last record its history holds. So the record is written when
the reduction aborted something, or when a non-empty history ends on anything
else: a run left open, or one of the harmless cases below. The turn alone would
miss one: a turn that went idle on its
[background budget](#stop-ends-the-background-work-too) while its tasks kept
running, killed with the server before anything was written. Only the last
readable record is read (`filestore.ReadLastJSONL`, which skips a torn or
oversized tail the way `ReadJSONL` does), because this runs over every session at
every start. No other state is needed to keep it from repairing a session twice:
the record it writes is the record the next start reads last.

A history can also end on something written after its process was gone — a
fork's copied transcript, a question withdrawn or answered after its process was
reaped, the expiry of a permission request the ending took down with it
(recorded after the `process_ended`, so the client sees the ending first) — and
gets the record too. That is harmless by what the record says: no process is
running for the session, which is true of every session at startup, and the
client retires on it only what no process could still report back on. A posted
question is not among them. A session with no history never ran and is left
alone.

The turn state is repaired the same way it always was, and so are sessions
written by a build from before turn state existed: those read back with no turn,
an absent phase means idle, and the state repair is a no-op for them. That is the
whole of the migration — there is no migration script, and the obsolete
`needs_input` still on disk is simply never read. The work index is normalised
the same way, on load and with no script ([work-system.md](work-system.md#four-statuses-and-a-wait)).

### Event Stream Handling

```go
// process/manager.go
func (p *Process) streamEvents(ctx context.Context) {
    for event := range p.agentSession.Events() {
        p.touch()      // Update active time

        if event.EventType().ActivatesSession() {
            p.markActivated(ctx, log) // first transition only
        }

        in, reduce := turnInputFor(event)
        wire := event.Encode()
        record, _ := wire.(agent.Record)

        // 1+2. Turn state decided, any turn_started and the record written,
        // in one step under the session's lock
        switch {
        case reduce:         transition = stream.Advance(ctx, sessionID, in, record, applied)
        case record != nil:  stream.Append(ctx, sessionID, record, nil)
        }
        if live, ok := wire.(agent.LiveEvent); ok { stream.Publish(sessionID, live) }

        // 3. Turn state, announced
        if reduce { p.manager.emitTurn(p.sessionID, transition) }
    }
}
```

The turn is **decided** before the record and **announced** after it, which are
two separate promises. Deciding first means anything that sees the record sees
the state it caused, already settled. Announcing after means a listener woken by
the change cannot go looking for a record that is not there yet.

Events buffered behind a process that is already being closed are dropped rather
than reduced (`acceptsTurnInput`): they were true when the agent produced them
and are not any more. `process_ended` is the exception, because that is the one
thing still true about it — and it is announced through `observeTurn` rather than
`emitTurn`, because the goroutine that owns the stream reports the process's own
ending once the channel closes.

### The Lease Table

A process exists for exactly as long as the session holding it has a lease it
has not used up. That is the whole of the process lifecycle policy, and it is one
table:

| Lease | Held until | Default budget | What expiry does |
|---|---|---|---|
| `LeaseTurn` — a turn in progress | the turn ends | none (`--turn-timeout`) | interrupt the turn |
| `LeaseAnswer` — blocked on a person | the prompt is answered or withdrawn | 1h (`--answer-timeout`) | withdraw the prompt (interrupt) |
| `LeaseBackground` — parked on background work | the CLI produces content again | 24h (`--background-timeout`) | end the turn (warning + done) |
| `LeaseIdle` — nothing is happening | the next message | 5m (`--idle-timeout`) | close the process |

The lease is **derived, never stored**. `session.LeaseBudgets.LeaseFor` reads it
off the session's `TurnState` and nothing else: the phase says which row, and the
phase's entry time — or, for a blocked turn, the `RaisedAt` of the oldest blocker
in the way — says what the budget is measured from. The process itself holds no
lifecycle state at all. It exists, it produces events, and what it is allowed to
wait for is a question about the session.

The rows are read in the order above, which is the order the waits nest in rather
than a preference. A blocked turn is also a turn in progress; an idle session is
what is left when none of the other three applies. Prompts come before background
work because a session can hold both at once — an agent can park on a task and
then ask something — and the person is the one being kept waiting.

**Only the idle row reads `lastActive`.** For every other row, silence is the
normal condition of the wait, so "nothing has happened lately" says "busy" and
"abandoned" in exactly the same words: a `Bash` call around a build produces no
events for minutes, and a person takes longer than that to answer. An idle
session is the one case where silence means what it looks like, and it is where
a user answering a prompt or opening the chat should postpone the collection.

**A zero budget means "no budget"**, not "expire immediately" — read literally it
says the opposite, since every wait is older than zero the instant it starts. It
turns off its own row and nothing else, which is a change from `--idle-timeout=0`
when that was the only number there was: an operator who wants nothing collected
now sets all four. A table with nothing budgeted at all turns the reaper off
entirely rather than waking it up to decide nothing, which is also what keeps
`time.NewTicker` from being handed a non-positive interval.

#### Why There Is No Cap on How Many Processes Exist

The table budgets how long a process may live and says nothing about how many
there may be, and that is a decision rather than an omission.

A cap needs a rule for what to do when it is reached, and both available rules
are worse than the problem. *Refuse the start* turns a user's own action — start
this work, send this message — into a failure they cannot act on, in a product
whose users are the ones deciding how much to run at once. *Kill something to
make room* is the idle lease's job already, five minutes earlier and with a
reason: the processes a cap would evict are the idle ones, and the ones it would
have to evict instead — a turn in progress, a prompt waiting on a person — are
exactly the ones nothing here is willing to take away.

What is left is the case where every process is genuinely busy at once, and a cap
there is a way of telling the user they asked for too much *after* they asked.
The honest version of that is a number they choose in advance (how many works
they start), which they already have. If a real machine is ever brought down by
this, the missing piece will be evidence about what it ran out of — memory, file
descriptors, CLI subprocesses — and a cap written against that evidence will be a
different thing from a round number picked now.

#### What an expiry does

Three of the four end with the session idle, and the idle row is then what
collects the process; the fourth *is* the idle row. **None of them writes turn
state directly.** An expiry
produces the same signal the equivalent real event would, and `session.ReduceTurn`
decides what that means, so the reaper cannot invent a state the rest of the
model does not know about — there is one place the transitions are defined and
one place they can be wrong.

Two of the four are **requests, not decisions**. Interrupting a turn is a message
to the CLI, and the turn only ends when the CLI says so; that is deliberate, so a
CLI winding down finishes properly and the abort is recorded once, by the path a
user's own Stop already uses. A CLI that ignores the interrupt would otherwise
leave a lease permanently expired and a process nothing collects — the exact
failure this table exists to remove — so an expiry that has been asked once and
is still there `leaseGrace` later ends the process instead. One expiry produces
one interrupt however many times the reaper looks at it; the ask is keyed on the
lease's start, so a new turn gets its own.

**An expired prompt says why it expired.** The cards the withdrawal leaves
behind are written a `request_cancelled` record carrying
`reason: "timeout"` — the same field and the same record shape the work layer
uses for `work_closed` — so the client can say "you did not answer in time"
rather than "the agent stopped waiting", which reads as a fault that was not
there. See [What Becomes of an Expired Prompt](#what-becomes-of-an-expired-prompt).

**Withdrawing an unanswered prompt is what an interrupt already is**, and it is
the only withdrawal available: the data a proper answer needs
(`PermissionRequestData`) comes from the card in the client, not from anything
the server keeps. Codex answers its outstanding
approval with a cancel before it stops the turn ([Approvals](#approvals)); Claude
needs no equivalent, because its CLI acts on the interrupt while it is blocked on
a control request — measured on claude-code 2.1.263, which withdrew the request
and ended the turn in about a tenth of a second, and re-checked by the shared
suite's `InterruptWhileBlocked`. The grace backstop is still there, but for a
different case than it was written for: a CLI that is wedged rather than merely
blocked. Either the CLI ends the turn or the process does, so the outcome is
bounded either way.

**A background wait is the one expiry nobody can be asked about**: the CLI is not
listening, it is waiting on work of its own. The ending is delivered on its
behalf — the warning the user reads in the transcript, then a `DoneEvent` — and
everything downstream falls back to what it did before background waits existed:
idle, then the usual auto-continue. The agent gets its own copy of the news
through `agent.SessionNotifier`, without which it would be nudged to continue
with no idea Pockode stopped waiting for a task it is still expecting a result
from. Tasks still running die with the process when the idle lease collects it,
and are reported on the next start by the adapter's own loss record
([Background Waits](#background-waits)).

The injected events go through `Process.handleEvent`, the same function the
event stream uses, so a synthesized ending is recorded, reduced and broadcast
exactly like a real one.

**What the work layer sees is an ordinary turn ending**, which is the point of
routing expiries through the reducer rather than around it: an interrupted turn
is `aborted`, so the work stops and waits for a person
([work-system.md](work-system.md#input-1-a-turn-ended)); a background wait ended on the
session's behalf is `completed`, so the work auto-continues exactly as it did
before background waits existed. Neither needed a rule of its own.

#### Where the numbers come from

They are written down once, in `session.DefaultLeaseBudgets`, and each is a
trade someone has to be able to look up.

**A turn has no budget by default.** A build, a test run or a long tool call can
legitimately take any amount of time, and a budget here kills real work for the
crime of being slow. `--turn-timeout` exists for an operator who would rather cap
it than be surprised by a machine held overnight.

**A prompt waits an hour.** Not because an answer stops being useful — it does
not. Killing the process costs one cold resume and nothing else, and that was
measured rather than assumed
([lifecycle.md](../lifecycle.md#what-was-measured-rather-than-assumed)). What the
hour buys is the other side of the trade: a person who has not answered within an
hour is not in the middle of answering, and until they do the process is a CLI
holding memory to wait. It is deliberately not day-scale — the resume behaviour
was verified across a process death, not across a day of one, so a longer budget
would assume something nobody checked.

**A parked turn waits a day.** Running out costs more here: an unanswered prompt
can still be answered afterwards, while background work that is killed is gone.
The budget only has to be short enough to catch the two shapes of background work
that never finish on their own — a session-scoped monitor, and a model that
started a task and considers itself done — and a day catches both. It also
measures something stricter than what it replaces: the CLI adapter used to hold a
parked turn on a timer of its own that a task reporting progress pushed out, so a
chatty task could park a turn indefinitely. This is a flat cap on how long a turn
may stay parked, because the model now knows when a turn is parked rather than
inferring it from silence.

**An idle process waits five minutes**, which is what `--idle-timeout` has always
defaulted to. Nothing is waiting on it, and the only cost of collecting it is the
resume the next message pays for — history lives in the store, and
`process_ended` reaches the client either way. What it costs the *work* bound to
that session is "nothing it was not already exposed to": a collected process
aborts whatever turn it was carrying, and an aborted turn stops the work
([work-system.md](work-system.md#input-1-a-turn-ended)) — but a process with no
turn open, which is what an idle lease collects, ends no turn and so moves no
work at all. A work waiting on a person or on its children is therefore
untouched by collection, which is the whole reason the idle budget can be short.

The reaper's own tick is a quarter of the shortest budget in the table, so the
entry that matters soonest is not overshot by the entries measured in hours.

### What Becomes of an Expired Prompt

A blocker belongs to the process that raised it, so a prompt can stop waiting
for its answer without anybody answering it. Whenever that happens,
`Process.recordExpiries` appends a `request_cancelled` record naming the request
and, where Pockode can say it, why:

| Cause | `reason` |
|---|---|
| the process ended — reaped, crashed (on the `error` that reports it, which comes first), killed with the server | `process_ended` |
| the answer lease ran out | `timeout` |
| the turn simply ended, or the user sent a message instead of answering | absent |

The one blocker left with a request id is a permission request, so this table is
about permission cards alone. `CancelReason` has two more values — `work_closed`
and `step_done` — and they belong to posted questions and are written elsewhere,
by the work layer that knows those facts. Nothing produces both kinds for one
record: a permission request is the only thing a process holds open, so it is the
only thing that can run out of time or die with one, while a posted question can
only be withdrawn deliberately.

**The record is Pockode's own, and it has to be.** The CLI is killed with
SIGKILL, so its transcript may not hold even the frame that raised the request;
and without a record, the projection would leave the card pending, on every
page and every reload, long after nothing could decide it. The turn state alone cannot
cover it either — it says which requests are still live, not what became of the
others.

Two things about how it is written. It is **not injected**: the blocker is
already gone from the turn state, so there is nothing left to reduce, and this is
a record of something that happened rather than a signal that it should — which
also lets it be written by a process on its way out, which `inject` deliberately
refuses to do. And it is written and announced **after the event that caused
it**, in both history and the broadcast: the ending, then what that ending did
to the prompts on screen. Announcing it first would hand a subscriber a higher
sequence number before the one below it, and those numbers are what a client
pages and anchors forks with.

The `timeout` mark is kept **per request id** rather than as a flag on the
process. The two are not the same claim: a CLI can answer the interrupt by
withdrawing the prompt itself — Codex does exactly that — in which case nothing
expires, and a flag would still be set when some later, unrelated prompt did.

An absent reason is a real answer and not a gap: the client then states what is
true of all of them ([lifecycle-ui.md §5](../lifecycle-ui.md#5-expiry)).

#### An Answer Nobody Is Waiting For

The other side of the same fact: `Process.SendPermissionResponse` refuses a
request the session's turn does not list as a blocker
(`process.ErrRequestNotPending`). It covers the card that expired a moment ago,
the process that was replaced by a successor which never saw the request, and the
decision that lost a race to another client.

Refused rather than forwarded, because forwarding is worse than it looks: a live
CLI handed an answer to a request it has forgotten does nothing with it, while
Pockode would have recorded a turn as started — a session claiming to be running
with nothing coming to end it. The refusal carries its own reason to the client,
which is what puts the card back to Expired. There is no second route from there:
a permission that was not granted is a denial.

It is a check, not a lock: two clients answering at the same instant can both
pass it, and the second answer is then the CLI's business as it was before. What
it removes is the answer that arrives *after* the prompt stopped being one,
which is the case that left a turn open with nothing to close it.

The same fact governs the work layer's side of both handlers: the WebSocket
message and permission methods call `Engine.HandleUserMessage` (or, for a message
carrying `answering`, `Engine.HandleAnswer`) **after** the send, because what
resumes a work is the agent having been handed something to go on. A send that
failed handed it nothing.

### Retiring a Closed Work's Session

A lease answers "what is this turn waiting for". Nothing it can see knows that
the *work* above the session has been finished with — so when a work closes, the
work layer says so directly: `Manager.RetireSession`
([work-system.md](work-system.md#the-session-lease)).

Retirement is not a kill. The CLI may be mid-sentence — an agent calls
`step_done` and then signs off — and what it bounds is that sentence, not the
work: the session id and the transcript stay for Reopen, so nothing is lost by
ending the process. Three things follow from "nobody is coming back to this
session":

- **Every prompt on screen is cancelled**, with `reason: work_closed` on the
  record. That holds for the whole retirement, not just its first instant: a
  question raised inside the grace would otherwise sit pending forever on a work
  the user has finished with. The withdrawal goes in as an ordinary
  `request_cancelled` event, so it is recorded, reduced and broadcast exactly
  like one the agent sent itself, and the client needs no second way to learn a
  card is dead.
- **Every question posted with `question_post` is withdrawn**, with the same
  `reason: work_closed`. Unlike a prompt on screen this one is not the process's
  to lose: a posted question outlives every process, so it is withdrawn through
  the session store whether or not anybody has that worktree open. Left standing,
  it would sit on a finished work with none of the surfaces that offer it left.
- **A turn that ends inside the grace ends the process with it.**
- **The grace is a deadline, not a budget activity extends.** A background task
  started on the way out does not buy the session another day; `workCloseGrace`
  (2 minutes) is measured from the close and nothing pushes it out.

Calling it twice changes nothing. The work store reports a change for reasons
that have nothing to do with the session — a retitle, an edit — and each of those
reaches the engine as another "this work is closed"; restarting the grace on
every one of them would make a closed work's process outlive an edited title.

**A prompt cancels the retirement outright**, and that is not an exception to the
deadline — it is the premise failing. Retirement means *nobody is coming back to
this session*, and a prompt is somebody coming back: a work closed and reopened
inside the two minutes sends its restart message to this very process, and a user
can type into a closed work's chat whenever they like. Without it the turn they
just started would be ended by a timer armed before it existed. The work stays
closed either way — what the process is worth from then on is the ordinary idle
lease's business, which is exactly what a session with no work above it gets.

The deadline is also armed for **one process, not for a session id**. A work
reopened inside the grace builds a *new* process under the same id, and a timer
that closed by name would kill it; `endRetirement` closes only the process it was
armed for.

### A Process That Has Been Replaced

A session outlives its processes: one is collected — by the idle lease, by a
closed work's grace, by a Stop — and the next message builds another under the
same id moments later. The predecessor's stream then ends *after* its successor
is in the map, and everything the ending does is written in terms of the session.

So the epilogue asks first whether another process has taken the session over
(`isReplaced`, by identity), and says nothing for the session if one has. Both
halves of it are wrong once it has been replaced:

- **Removing "the process for this session" evicts the live successor.** It keeps
  running, unreachable and uncollectable — no lease can find it — while the
  session reads as having no process and the next message starts a third.
- **Reducing `process_ended` aborts the successor's turn.** The predecessor's own
  abort has already been recorded, by the successor's `SignalProcessStarted`
  ([Turn State](#turn-state)); repeating it here ends a turn that is running. With
  the work engine stopping work on an aborted turn
  ([work-system.md](work-system.md#input-1-a-turn-ended)), that is a work stopped
  because a process that died before it got the last word.

This is why every collection path removes by identity rather than by name, and
why `Close(sessionID)` — which means "whatever process this session has now" —
is the one that is allowed to be keyed on the id.

A process whose CLI exits on its own has no successor yet, and the order of its
epilogue keeps it that way: it leaves the map (`dropProcess`) only after its last
turn has been reduced. Until then `GetOrCreateProcess` finds it closed and waits
for it, so no successor can start in time to have its first turn ended by that
reduction.

`reason` is a field on the cancellation record, shared with expiry, because "why
did this stop waiting for me" is one question:
`process_ended` | `timeout` | `work_closed` | `step_done`. All four are produced,
each by exactly one place — the process ending, the answer lease, the work layer's
retirement, and a step being completed — and a fifth case, where none of them can
be named, writes no reason at all ([What Becomes of an Expired
Prompt](#what-becomes-of-an-expired-prompt)). The first two belong to a permission
request and the last two to a posted question; no record ever carries one of each.

## Session Management

### Session Metadata

```go
// session/types.go
type SessionMeta struct {
    ID                   string
    Title                string
    Activated            bool        // True once the agent has produced output
    AgentType            AgentType   // claude, codex
    Mode                 Mode        // default, yolo, unattended
    Model                string      // agent-specific model id; empty = CLI decides
    Effort               string      // agent-specific reasoning effort; empty = CLI decides
    Turn                 TurnState   // what the session is doing; see Turn State
    Unread               bool        // Has unread changes
    ForkedFrom           *ForkOrigin // Set on a fork, naming the session it came from
    PermissionReviewerOf string      // Set on a permission reviewer, naming its main session
    HelperFor            string      // Set on a helper session, naming the feature whose call it records
    Usage                Usage       // Tokens and cost, as the agent reported them
    HTMLFirst            bool        // Told HTMLFirstGuidance too; see HTML-First Sessions
    Started              bool        // Set just before the first message is delivered
}
```

`Unread` is set by every idle the session reports while nobody is viewing it,
including the initial idle a process emits the moment it is created — so simply
building a process marks the session unread, whether or not the agent said
anything. `StateChangeEvent.IsInitial` distinguishes that first idle, and nothing reads it
any more — the work engine acts on settled turn endings, and a process's first
idle is not one. Noted rather than fixed: what "unread" should mean for a session
that was merely started is a product question, and removing the flag would be
answering it by accident.

`Usage` is the one field here no user action sets and no RPC writes — it is
accumulated from what the CLI reports, and [Usage
Reporting](#usage-reporting) covers how.

### Session Models

Each session carries its own model, and the choices are per agent — Claude takes
aliases (`opus`, `sonnet`, …), Codex takes slugs (`gpt-5.6-sol`, …). Neither CLI
can list its models, so `session/model.go` holds the list by hand and is the
only place it exists: `session.models` answers the UI from it and
`session.set_model` validates against it, so the UI can never offer a choice the
server would then reject. It needs a manual update whenever an agent retires a
model.

The one other source that exists is Codex's own catalog cache
(`~/.codex/models_cache.json`, whose `visibility: "list"` entries are exactly
what a picker should show). It was rejected: an undocumented internal file that
a fresh or logged-out install may not have, and Claude has no counterpart — so
the hand-written list has to exist either way, and reading the cache would only
add a second source that can disagree with it. If Codex's models start turning
over fast enough to make the manual list a burden, that cache is the first thing
to reach for.

An empty model means *pass no model flag* — the CLI picks for itself. It is
where a new session starts unless whoever creates it names a model: the global
default in Settings names one for every session created from scratch, and a
session started for a work item can take the agent role's instead ([Role Engine
to Session Engine](../projects/workflow-engine.md#role-engine-to-session-engine)).
Since the field simply did not exist before, it is also the value every older
session already reads as, so no migration was needed.

The same lists judge the engines chosen *outside* a session — an agent role's,
and the global defaults — through `session.ValidateEngine`, which takes agent,
model and effort as one trio, so a combination refused in one of those places is
refused in the other. A session checks the two lists one at a time instead: its
agent type is settled by the time it is created, and `session.set_model` /
`session.set_effort` each change a single value and answer with
`ErrModelNotAvailable` / `ErrEffortNotAvailable`. Judging the global defaults as
a trio is what makes them refused as a whole rather than half-applied, and that
is why a client changing the default agent sends an emptied model and effort with
it: `settings.update` carries the whole settings object, so a model picked for
the previous agent would otherwise come back with the write and be rejected.

Like the mode, the model is only read when a CLI is launched: Claude gets
`--model` in its arguments, Codex gets `model` on whichever of `thread/start`,
`thread/resume` or `thread/fork` opens its thread. `session.set_model` therefore
closes the running process, at the same cost for Codex as a mode change (see
[Session Modes](#session-modes)).

A session that has already started can still change its model, unlike its
[agent type](#activation), because nothing outside the next launch is keyed to
it: each agent's resume file is written per session, not per model, so the session
resumes across the change with its context intact. That now holds for Codex too —
its thread is keyed by nothing the model touches.

Switching agents drops a model the new agent does not have, rather than trying
to map it — no model is shared between agents. Both halves of that invariant
live in the store: `SetAgentType` clears a model the new agent cannot run, and
`SetModel` refuses one, judged against the agent type while the store lock holds
it still. An RPC handler that checked first would be racing the other call, and
it would have to kill the session's process before finding out the request was
invalid. So `session.set_model` writes to the store first and closes the process
only once that write is accepted — the reverse of `session.set_mode`, which has
nothing to reject and closes first.

### Session Effort

How much reasoning an agent spends before answering is carried exactly like the
model: per session, agent-specific, read only at launch, and kept in a
hand-written list (`session/effort.go`) that is the single source both
`session.efforts` and `session.set_effort` read — so the UI can only offer what
the server would accept. Empty means *pass nothing, let the CLI keep its own
default* and, like the empty model, needed no migration. Everything
[Session Models](#session-models) argues for that shape holds here unchanged,
down to writing the store before closing the process so a refused level costs
nobody their running CLI. Four things are its own.

**Neither CLI refuses a level it does not understand, so the server must.**
Claude answers an unknown `--effort` with a single warning line and then runs the
turn at its default; Codex does not inspect the value at all and hands it to the
API's `reasoning.effort`. So `IsValidEffort` is not the belt-and-braces it looks
like next to `IsValidModel`: a level it let through would not fail anywhere
downstream — it would run the turn at something the user did not choose and say
nothing.

**Codex receives it as a config override rather than an argument.** The thread
parameters have no effort field at all — checked against the protocol schema the
CLI generates — so the level rides in as a `config` override under
`model_reasoning_effort`, the key `config.toml` uses for the same setting. Claude
simply takes `--effort`.

**The levels belong to the agent, not to the model.** Claude's `--effort` is a
session flag whose accepted set does not vary with the model, and every model in
`session/model.go`'s Codex list answered an invalid level with the same accepted
set, so there is no per-model variation to encode. Should a model narrow its set
later, the refusal comes from the API at the point of use and reaches the user as
a real error — whereas the alternative is maintaining by hand a model-by-level
matrix neither CLI publishes. Hence switching agent resets a level the new agent
does not offer, the way it drops an unusable model, while switching model leaves
the level alone.

**An agent with no effort concept has no list at all, rather than an empty one.**
That absence is the answer the UI needs: it distinguishes *this agent has nothing
to offer* from *the list has not arrived*, and the empty effort stays valid for
such an agent so nothing has to special-case it.

Neither accepted set comes from a stable published source: Claude's is the
parenthetical in its own `--help`, Codex's is the enum the API names when it
refuses an invalid level. Both will drift with upstream, so `effort.go` records
which CLI version each was read from and how — that is what makes the list
checkable again later instead of merely re-guessable. One level the API accepts
is deliberately left out of the Codex list (`none`): a coding agent asked not to
reason at all is not a choice worth offering.

### Activation

`Activated` marks a session the agent has answered in, and three things read it
— not to be confused with `Started`, set earlier, when the first message is
handed over, which fixes only the [HTML-first mode](#html-first-sessions):

- Claude's [recovery ladder](#session-recovery-ladder), which receives it as
  `StartOptions.Resume` — overridden for a forked session, whose transcript is
  [not a conversation of its own](#forking).
- `session.set_agent_type`, which refuses to switch a started session's backend.

Codex used to be a third reader, through the same field, to warn that a restarted
session had lost the agent's earlier turns. It no longer reads it at all: a thread
now survives its process, so whether the agent still remembers is answered by
whether the recorded thread reopens — a question `thread/resume` settles at the
one moment it matters ([Thread Recovery](#thread-recovery)) rather than something
to infer from activation.

It is set from the event stream — the first event answering
`ActivatesSession` — rather than when the process is created. Spawning a CLI
proves nothing about the session behind it, and the difference is the whole point
of the flag: a first message that dies before the agent says anything (expired
login, provider outage) leaves a session that never really started, and the user
should be able to point it at a different agent instead of retrying the broken one
forever. `process/manager.go` owns the write because the event stream passes
through it already, next to the history append.

The write happens on the transition only, guarded by an `atomic.Bool` seeded from
the session's existing flag, so an active session does not rewrite the index and
broadcast a change on every event it produces. There is deliberately no `closed`
guard like `SetRunning` has: that guard exists to avoid announcing stale process
*state*, whereas "the agent has spoken" is a fact that reaping the process does not
undo.

Switching agent type also closes any live process for the session.
`GetOrCreateProcess` keys on session ID alone and ignores agent type, so a CLI
still running from the first turn nobody heard back from — exactly the case this
switch exists for — would keep receiving the next messages, and the user's choice
would silently do nothing. The close happens after the `Activated` check, so a
rejected request does not kill a process on its way out.

**Known limitation**: the check and the switch are not atomic. `Activated` is
read from a snapshot taken before the close, so a user who picks a different
agent in the instant the first token lands kills a process that was working and
has the session marked activated by the events already in flight. The window runs
from that read to `SetAgentType`, and the state it leaves is self-consistent — the
resume file is intact, so switching back resumes — which is why it stands. Closing it
properly means a compare-and-swap in the store (`SetAgentTypeIfNotActivated` or
similar) instead of a read followed by an unconditional write.

The frontend disables the agent half of the engine selector on the same flag,
which reaches it through `session.detail` — the session list does not carry it,
having no row to draw with it. Using the transcript instead
(`messages.length > 0`) looks equivalent and is not: a failed first turn leaves a
user message and an error behind, so the selector would stay disabled in exactly
the situation it is meant to rescue.

### History Storage

History is stored in JSON Lines format, one `agent.Record` per line behind a
small envelope (see "The seq is stored in the record" below):

```
<dataDir>/sessions/<sessionID>/history.jsonl
```

This format facilitates append-only writes and streaming reads.

Binary content an agent delivered inside its output is written beside it, in
`sessions/<sessionID>/attachments/`, and named from the record by id — that is
what keeps a line holding an image small enough to replay on every page. What
goes there, what only gets described, and what a fork does with it are in
[Content Blocks and Attachments](#content-blocks-and-attachments).

**Crash safety** (`server/filestore/jsonl.go`):

- Each record is written with a single `write` syscall, so a killed process can
  never split one.
- Appends are not fsynced: this is the streaming path, and a disk round-trip per
  event would stall messages on their way to the UI. A power loss can therefore
  drop the not-yet-flushed tail.
- The next append terminates an unterminated trailing line before writing, so a
  partial line left by a crash cannot swallow the following record.
- Reads skip lines that are not valid JSON, or longer than the 9 MiB line limit.
  That limit covers `agent.MaxLineBytes` (8 MiB) **plus headroom**, so a
  record we were able to append is never one we then refuse to load back: the
  line is the CLI event wrapped in the record's own JSON and the seq envelope,
  so two equal ceilings would leave that wrapping's worth of payloads writable
  and unreadable (`agent.TestLineLimitsCoverHistory`). The rest of the
  conversation stays loadable, and the count is reported so the session store
  can log it and surface a `warning` record in the chat.
- That ceiling is a limit and not an allocation: `ReadJSONL` assembles a line
  above a 64 KiB read buffer rather than buffering the whole of it. Buffering
  the ceiling made reading an 8 KiB history cost the whole ceiling — measured at
  20ms and 8.4 MB, against 1ms and 91 KB — on a path the user waits on, since
  `GetHistory` runs when a session is opened and again for every page scrolled
  back — each time over the whole file
  ([why](#the-history-projection)).

The session index (`sessions/index.json`) is a whole-file rewrite instead, with
durability rules and a concurrency model of its own — see
[The Session Index](#the-session-index).

**A deleted session takes no more writes.** Deleting a session closes its
process first and waits for it (`process.Manager.Close`), but that process is not
the only possible writer: a process already replaced by a newer one still drains its last
output on its own, and nothing stops a message from starting a new process
between the close and the delete. Their writes can arrive after the directory is
gone. Appending creates the directory it writes into, so a late write used to
bring `sessions/<sessionID>/` back as an orphan that nothing lists. The store therefore remembers, in memory,
the sessions it deleted, and `AppendToHistory` / `WriteHistory` refuse them with
`ErrSessionNotFound`, which `chatstream.Sequencer` logs for an append at debug level: nothing was
lost, there is no longer a session to lose it from. The memory is cleared when the
same id is created again (a work restarts its deleted session under its own id),
and needs no persisting, since a session deleted by an earlier run has no process
left in this one. The ordering that keeps an in-flight append from slipping
between the check and the removal is in the comment on `session.sessionHistory`:
the tombstone and the newest seq are kept per session, under a lock of that
session's own, so counting one large history on its first append never holds up
another session's stream.

**One order for every writer** (`server/chatstream`). A session's records have
more than one writer: the process reading the agent, the chat client recording
what a person or Pockode itself said (messages, answers, warnings, questions),
the reaper expiring a prompt nobody answered. When each persisted and then
broadcast on its own, two of them could interleave between the two steps, and a
client was sent seq 8 before seq 7 — a transcript drawn in an order its history
does not hold, and a reload that reorders it. `chatstream.Sequencer` is the one
place both steps happen, under a lock per session: `Append` writes the record
and hands it to the chat subscribers' queues (`chatstream.Sink`, which is
`watch.ChatMessagesWatcher`) before any other record of the session can be
written, and `Publish` puts a live event in its place among them the same way.
So the order a subscriber is sent records in is the order they were numbered
in; how each subscriber's queue keeps that order is in
[subscription-system.md](subscription-system.md#chat-delivery). There is one
sequencer per worktree, made by `process.Manager` (`Manager.Stream()`) and
handed to `chat.Client`, so the process's records and the server's share it. The
sequencer only appends and enqueues; `Enqueue` never blocks, so the lock is
never held across a write to a connection.

Nothing appends around it while the server runs — an append that did would take
a seq no client is ever sent. The one exception is the store's own repair on
load (closing the turns the last run left open): it runs inside `NewFileStore`,
before any session can be subscribed to, so there is no stream to order it in.
A fork's `WriteHistory` into the new session is likewise not an append to a
stream anyone holds.

**A record that cannot be written is never shown.** Every writer gets the same
policy, in `Sequencer.Append`:

- The record is not enqueued — in particular never sent live with no seq. A
  record a client is shown and then loses on reload is worse than a gap it is
  told about.
- Every subscriber of the session, the sender included (its own copy was not
  saved either), is sent a `warning` with code `history_write_failed`
  (`chatstream.HistoryWriteFailedCode`) in the record's place, naming the type
  lost and why. A `warning` and not an `error`, because an `error` ends the
  turn on the client. It is not persisted, like the warning `GetHistory` puts in
  place of lines it could not read, and so carries no seq. The failure is also
  logged as an error. A session that no longer exists (`ErrSessionNotFound`)
  gets no warning: nobody is watching it.
- The error is returned, and the caller decides only whether *its own*
  operation failed. A message still goes to the agent, and no record ever names
  its id, so the sender's echo is never claimed and the warning is what it is
  told; a permission response or a reviewer's verdict still
  succeeds, since the answer reached the agent; posting or withdrawing a
  question and `RecordWarning` fail; process events go on moving the turn. A
  fork whose "will not remember" warning cannot be written fails as a whole
  ([Session Forking](#session-forking)).
- The caller's cancellation is not honoured (`context.WithoutCancel`): a record
  is written because something already happened, and a client hanging up
  mid-request does not undo it.

Because a sent message is appended and enqueued before it is handed to the
agent, the other clients see it live even when the handover then fails — which
is what a reload shows too, since it is in history either way.

**Naming a record.** A client that needs to point at one record — paging back
and forking so far — quotes back a `session.HistorySeq`. The server hands the
number out on every item (its first and newest record's, `seq` and
`last_seq`), on a history page and in a `chat.update` alike, and the client
only ever reads it back.

**Counting records client-side is the trap the number exists to close.** Not
every record reaches every client as an update of its own: a record written
before a client subscribed reaches it only on a history page, and one written
while it was reconnecting on a page or folded into the one update a resume
answers with. A client's own counter would drift for each — silently, and a fork would
then cut somewhere the user never chose. The seqs a client knows can be sparse
for the same reason, which is harmless: it can only anchor on a record it has
seen.

**The seq is stored in the record.** Each line `AppendToHistory` writes is the
record's own JSON behind an envelope, `{"seq":N,"v":3,"turn":…,` and then the
record's fields (`session/history_envelope.go`); `turn` is described under
[Turn Identity](#turn-identity). `seq` is assigned under the session's
lock, one past the newest record's, and written before the lock is released,
so seqs reach the file in the order they were handed out. `v` is the line's
format version, so a later change has something to key a migration on; a line
without one is version 1. Version 2 had no `turn`. The envelope adds nothing else — no timestamp:
`observed_at` stays the record's own field, present only where the moment was
honestly observed.

Seqs are unique and increasing within a session, but not dense. Appends are not
fsynced, so a power loss can drop a tail whose seqs clients were already told,
and the counter, seeded from what survived on disk, hands them out again. Paging
(`projection.Projection.Page`'s `before_seq`) and fork anchors (`FindHistorySeq`) therefore go
by the stored numbers, never by position, and a `before_seq` inside a gap still
means "older than this". Telling a reused seq from the one a client saw is the
wire's job, not the file's: a power loss always comes with a restart, and the
`auth` reply's `server_instance` changes on every one
([agent-chat.md](../agent-chat.md#history-paging)).

**Old files are upgraded in memory, never rewritten.** `session.HistorySeqs`
numbers a record carrying no seq one past the record before it. A file written
entirely before seqs were stored therefore numbers exactly as positions among
its readable records always did — damaged lines are skipped by the reader, take
no number and still produce the "skipped N entries" warning — so the anchors,
`before_seq` cursors and fork points clients already hold keep naming the same
records. A file whose old prefix is followed by new lines numbers on from the
old ones, because the counter was seeded by numbering them; so do flat lines a
downgraded server appended later. A new line is a superset of a version-1
record, so a downgraded server and `DirReader` (which never writes) read it as
before. What a downgraded server cannot do is address records by stored seqs
with gaps in them: it pages and forks by position, so in a history with a gap
its cursors and fork anchors past the gap name the wrong record. Reading is
what the compatibility promises.

Replay sends the seq without the version or the turn: the version belongs to
the file, not to the event, and no client reads turns yet.

**A fork's copy is renumbered.** `TruncateHistory` drops calls the cut left
unsettled, so the copy is not a prefix of the source, and the source's seqs are
addresses in the source. `WriteHistory` numbers what it writes from 1.

A fork keeps each copied record's `turn`: a turn id is not an address, and the
copy holds the same turns.

The one record carrying a seq that is not its own is the synthetic warning
`GetHistory` appends when the file was damaged: `NoHistorySeq` (0), "not
addressable", because it is in no file and the next real append takes the seq
it would otherwise appear to hold. A page never starts on it, since a page's
first seq is the cursor for the page before.

### Turn Identity

Every turn has an id, and history says where each one starts and which records
belong to it, so nothing reading a transcript has to infer turns from the
endings.

- **A turn starts with a record.** The moment a session goes from no turn to an
  open one, or an ending hands over to the next turn — `session.TurnTransition.Started`
  — a `turn_started` record is
  written carrying the new id, its origin and the opening message's id
  ([agent-event.md](../agent-event.md#a-turns-start-turn_started)). The id is
  a UUIDv7 minted by the sequencer and handed to the reducer
  (`TurnInput.TurnID`), which keeps it in `TurnState.TurnID` while the turn is
  open; like `OpenedAt` it is not stored, since no open turn survives a
  restart.
- **Every later record is tagged.** The envelope's `turn` is the turn's id for
  every record written while it is open, its ending included, and `null` for a
  record written while none is: a duplicate ending (Claude writes two
  `interrupted` for one Stop), `process_ended` — always, even when it aborts a
  turn, because it is about the process — and an expiry written after its turn
  ended or overtaken by a new turn's prompt.
- **A straggler is tagged with the turn that ended last.** Content Codex
  reports after its turn's ending — what a Stop did not kill
  ([Ending a Turn Exactly Once](#ending-a-turn-exactly-once)) — carries
  `TurnInput.AfterTurn`, and the reducer reports it as happening in
  `TurnState.EndedTurnID`, the turn this process ended last, even when a newer
  turn has opened since (a prompt sent right after a Stop). In-memory like
  `TurnID`, and cleared when a process starts or ends, since nothing a gone
  process ran can still report. Only Codex sets the flag, because only Codex
  names every turn before its content; Claude's content after an ending is the
  CLI resuming — a background subagent waking the session, or the answer to a
  queued message no handover opened a turn for
  ([Handing Over to a Queued Message](#handing-over-to-a-queued-message)) —
  and opens a turn of its own.
- **A tool result never opens a turn.** It answers a call the model made, so
  it belongs to the turn that call was made in, and it is never the CLI
  resuming — that is the model writing something new. The translation gives it
  its own signal, `SignalToolResult`: inside a turn it is output, and with
  none open the reducer reports it in `TurnState.EndedTurnID`, as a straggler,
  for every agent. Claude's Stop is the shape this is for, and it is most of
  them in real histories: the interrupt's acknowledgement ends the turn, the
  CLI then answers each call still in flight with a refusal ("The user doesn't
  want to proceed with this tool use"), and the aborted turn's result is a
  second `interrupted`. Read as output the refusals opened a phantom turn that
  only the second `interrupted` closed; now they are the stopped turn's, and
  the second `interrupted` is the no-turn duplicate. Claude's content after an
  ending still opens a turn — text, a tool call, thinking, whether a subagent
  woke the session or the model is answering a queued message no handover
  opened a turn for.
- **Every turn's ending is in the history.** A turn the agent ended has the
  agent's ending; a turn whose process stopped carrying it has
  `process_ended`, in no turn, which ends whichever turn was open. That record
  is written wherever such a turn ends: by the process going away, by restart
  repair for a run nobody saw end ([Restart Repair](#restart-repair)), by the
  sequencer when a successor's `SignalProcessStarted` aborts a turn or expires
  a prompt its predecessor never said it had stopped carrying — or when a
  process's stream closes without delivering its own (an agent failing on the
  way up, a panic in the read loop) and the manager's backstop
  `SignalProcessEnded` ends the turn instead — and by a fork
  cut inside a turn — the fork has no process, so it starts idle, and its copy
  says the same of the turn the cut went through. Readers therefore never treat
  a new `turn_started` as closing an open turn: a `turn_started` with a turn
  still open is a write-path bug, not a shape to read around.
  `projection.State.OpenTurn` reads the turn a history leaves open off these
  records, and `session.TurnSignal.EndsTurn` is which signals end one, held to
  `ReduceTurn` by a test.
- **Server readers of turns read the ids.** The fork's mid-turn cut is the one
  that used to find turns from the endings, and now asks the projection
  ([Session Forking](#session-forking)). The rest stay on the turn state,
  because their question is not about records: `ReduceTurn` is what produces
  the ids, restart repair asks whether the *process* was closed out (a turn
  idle on its background budget may still need its `process_ended`), and the
  work engine, permission review, the settler and leases read the live
  `TurnState`.
- **A `message` is the one record with no `turn` at all**, and so is every line
  from before version 3. The message is written before anyone knows whether it
  opens a turn; the `turn_started` naming it says it did.
- **Membership is not "which message this answers".** That stays the read
  point ([agent-event.md](../agent-event.md#the-read-point-message_ingested)),
  and the two disagree in real histories.
- **Older lines have their turns inferred when read, in one place.**
  `agent.InferHistoryTurns(records, agentType)` returns a history the way one
  written with turn ids holds it: each untagged line tagged, and a synthesized
  `turn_started` in front of each turn. Nothing is written back. Every reader
  that needs turns reads them through it rather than inferring them itself.
  It replays the old lines through the rule that tags new ones, so an
  inferred turn starts and ends where a live one would. That rule is the
  translation of records into signals (`agent.TurnInputOf`, which the live
  process uses too), `ReduceTurn`, and the sequencer's and expiries' tagging.
  The agent type is needed because the lines do not say whether content came
  after its turn. For Claude, content other than a tool result with no turn
  open opens one. For Codex,
  it is a straggler of the turn that ended. The one case the lines cannot
  settle is a straggler that lands after the next prompt, which is read as the
  new turn's. An inferred turn's id is `legacy-<seq>`, the seq of the record
  that opened it, so it is the same on every read. A synthesized `turn_started`
  is in no file and carries seq 0, which gives it no number. A line is old when
  it is untagged and not a message; a message goes with the records around it.
  So a fork's copy of an old session, which `WriteHistory` re-envelopes
  without tags, still reads as old. `agent.TurnInference` is the same
  inference one record at a time, for a reader handed a history as it grows
  (the projection below); `InferHistoryTurns` is it run over a whole history.
  A message is held until the record after it arrives, since that is what
  says which version wrote it, and `Settle` reads what is held as if nothing
  followed.

The tag is a fact about the record's position, and what makes it one is the
per-session lock of `chatstream.Sequencer`: every input that can open or end a
turn is reduced there (`Advance`), in the same step as writing the record that
caused it and any `turn_started`, and a plain `Append` reads the open turn under
the same lock. So a record tagged T always lies between T's `turn_started` and
its ending — or, for a straggler, after that ending. The question signals
reduce through the store directly; they never open or end a turn. A reduction the store applied but failed to write to the
index is carried out all the same — the store holds that state and retries the
write — so a turn it opened still gets its `turn_started`.

### The History Projection

A record says what was true at one moment; what is true *now* of the things
records talk about — which turns ran and how they ended, where each tool run
stands, how the agents of each workflow phase ended, what became of each
question, the current plan, which messages a Stop discarded and where the agent
read the others — is state, and `projection` is
the one place it is derived from records. Before it, each reader replayed the
records its own way; the server's read-backs now read it instead — the fork's
unanswered questions and open turn (a fold of the copy alone), the plan seed a
resumed process starts its Task fold from, and what became of a question a
refused answer names, every chat page and every live chat update. The web
client reads the items and derives none of it again
([frontend-state.md](frontend-state.md#the-transcript)).

**Chat pages are cut from it.** Every chat page and every subscription's
first page — `chat.messages.history`, `session_view.history`,
`ChatMessagesWatcher.Subscribe` — is a page of the projection's transcript
(`Source.Page`), so a session somebody has open is paged without reading
`history.jsonl` again; the wire shape is in
[agent-chat.md](../agent-chat.md#history-paging). While the wire carried raw
records, each of those requests read the whole file and cut its page out of
it: the projection held state, not records, and keeping the records beside it
would have held every active session's history twice over. Items are state,
so there is nothing beside it to keep. A fork still reads the file, for a
different reason: it copies the records it cuts, so it needs them. `FileStore`
counting a session's seqs on its first append is the store's own bookkeeping,
not a read-back of state.

- **A pure fold.** `projection.Fold(records, agentType)` folds a history,
  `Append` folds what is written after it, and `State` is what the records say
  so far. Folding a prefix and appending the rest is folding everything at
  once, and a `State` shares nothing the fold goes on changing — which is what
  lets a fork read the questions open at its cut off the prefix alone.
  `TestFold_AnyPrefix` holds both against every cut of a history that mixes old
  lines and new. In memory only; nothing is persisted.
- **Turns are read, not decided.** A `turn_started` opens one and an ending
  tagged with it (or a `process_ended`) closes it, as
  [Turn Identity](#turn-identity) has every turn written. Lines from before
  turn ids go through `agent.TurnInference` first, so they carry the turns
  `ReduceTurn` would have given them. `ReduceTurn` stays the authority for the
  live turn: `session.TurnState` is what the reducer holds now, and the
  projection is what the records say. They part where something moves without
  a record — held answers let go when a step advances (below), and a call's
  in-flight `tool_activity`, which is broadcast and never stored — so a reader
  of the live turn keeps reading `TurnState`, and the client still settles its
  rows against the live turn itself.
- **Questions follow the live list's rules, as far as records show them.** The
  unanswered list keeps `TurnState.Unanswered`'s order (a reopened question goes
  to the end), and an answer can be taken back by a discard only while its turn
  runs, or a turn it handed over to, and its question was not withdrawn —
  `TurnState.Delivered`'s lifetime. A
  step advancing or a work closing lets go of the held answers without a
  record, so there the projection reopens what the live list keeps answered:
  the fork's deliberate difference, described in
  [A Discarded Answer Reopens Its Question](#a-discarded-answer-reopens-its-question).
  A posted question's newest record holds; the CLI's own legacy question was
  never reopened, so whatever settled it first holds.
- **Legacy shapes are read once, where records enter.** `normalize` turns each
  record into facts in today's shape, and nothing past it knows an old shape
  existed: origin `work` is `system` (carried on the message for the readers
  of messages, the transcript's message items); an
  `ask_user_question` is one legacy question per entry under its request id,
  answered by a `question_response`'s flat map (labels joined by `", "`, free text behind `"Other: "`, a null map
  being the CLI's cancellation) and never on the unanswered list, since nothing
  can answer one any more; and the warning a Stop wrote before
  `message_discarded` existed is a discard that names no message, with the
  excerpt it quoted. A Codex patch's input (an `Edit`, the one tool the
  client reads either shape for) is read into one shape of its `changes` — the
  app-server channel's array of `{path, kind, diff}` — from the MCP channel's
  map of path to change that older records hold, on the call and on its
  permission request alike. Only that value is rewritten, every other byte of
  the input staying as recorded, and a map it cannot read is left whole, as the
  client's renderer leaves it.
- **One item per tool run.** Everything the records say about one call — its
  `tool_call` (and resends), the `permission_request` held on it and the
  answer, its result or results, the plan filed on it — is one `Item`, keyed by
  `tool_use_id`, whichever record arrives first: Claude announces a call before
  asking, Codex asks first, and a Claude subagent's request can precede its
  own call. The rules are the web reducer's, with what only its screen needs
  (cards taking a row's place, bubbles) left behind:
  - an allowed call runs from its answer; a denied one is `denied` until the
    engine reports the refusal, and a result recorded before the answer is
    what stands. A call asked about again — its first request expired or
    denied before anything ran — waits on the new request. A person's answer
    moves only a pending request; one naming who gave it (`by`) is the answer
    the server took and stands over a person's. An expired request keeps the
    first reason a record gives; a request naming no call is an item of its
    own.
  - a `background_started` parks the run in the background past its turn,
    the placeholder kept beside the outcome that later replaces it; a result
    reaching an interrupted run leaves it interrupted and says whether it
    finished after the Stop.
  - a turn ending other than completed interrupts every call still running,
    and one trailing in after it — the main agent's, or a subagent's whose
    subagent was still running; a finished subagent can be resumed, so its
    trailing work is still to report. Backgrounded work and what runs under it
    live on until `process_ended`, which also expires every pending request.
  - a subagent's calls are its item's `Children` (`parent_tool_use_id`, at any
    depth), including one recorded before its parent was, which the parent
    adopts; a parent the call is itself an ancestor of is ignored. Its
    settling settles what still runs under it, and a call trailing
    in after it was cut short is born interrupted — unless a turn has begun
    since, which resumed it. A `resumed` call is its run running again — not
    one still held on its request; one the history never saw made is not
    started.

  Not items: fetches (`origin_tool_use_id`) stay items of their own that name
  their origin, rather than being absorbed into it as the client draws them;
  a Codex plan with no call (`plan_id`) is the session's plan, not a run; and
  the CLI's legacy `ask_user_question` is a question, not its tool row.
- **The transcript is everything a chat draws, as items.** Beside the state,
  the fold keeps an ordered list of entries (`transcript.go`): one per tool
  run and per question — their state is the projection's own — and one per
  record that is an item by itself (a message, text, thinking, a read point, a
  plan filed on no call, a system line, a warning, an error, raw or command
  output). Each counts the records that named it and keeps the newest one's
  seq. An entry belongs to the turn its record is tagged with; a message,
  never tagged, to the turn open when it was sent, or to the turn whose
  `turn_started` names it as the opener. A handover's `turn_started` names a
  message already filed in the turn before, and leaves it there. `Page` cuts from it (`page.go`):
  - **A subagent's work is inside its call.** An entry naming a parent call the
    history holds is not listed at the top level but in that call's
    `children`, at any depth, so a page holds a run together with its nested
    work however the records interleaved — a backgrounded subagent writing
    between the main agent's lines for several turns included. Whether an
    entry is nested is read when the page is cut, not when the entry is filed,
    so a call recorded before its parent is adopted once the parent arrives,
    as the item's own `Children` are. An item is never split across pages, so
    a call and its work always arrive together.
  - **The budget is records, the unit is items.** A page lists the newest
    top-level items until the records that went into them, nested work
    included, reach the limit, and ends on the item that spends it — so a
    page weighs about what the record pages it replaced did, and an item larger
    than the budget comes whole rather than not at all. An item's place is its
    first record's seq, which is what the cursor names; an item in no file
    takes the place of the numbered record before it and is never a page's
    first, as its cursor would name nothing.
  - **A turn's stretches name the whole turn.** Consecutive items of one turn
    are one stretch carrying the turn as it stands now, with `continued` when
    the boundary cut it; an item outside every turn is in a stretch with
    none.
  - **Cut under the session's lock, without copying the state.** `Live.Page`
    builds the page from the projection it keeps, so a page costs the items it
    holds — the accessor of its own that `State`'s O(history) copy called
    for. Only a history ending on a message waiting on the record after it is
    read on a copy, as `State` reads one.

  `TestFold_AnyPrefix` holds the newest page to the same rule as the state:
  folding a prefix and appending the rest gives the page folding everything
  does, and a page already cut does not change as the fold goes on.
- **Live updates are what each record changed.** `Live` tracks what each record folded changes (`TrackChanges`, from its load): the
  entries a record named, and the ones moved without being named — settled by
  a turn's cut-off or a process's end, adopted by a parent that arrived after
  them, taken into the turn their message opened — with the turns and the
  plan. `TakeUpdate` renders those as items and starts over; the chat watcher
  takes one after every record it is handed (`update.go`, wire shape in
  [agent-chat.md](../agent-chat.md#live-updates)). Each item goes out on its
  own, a run without its children and with the runs it is nested in, so a
  record inside a long subagent run costs that record's items, not the run.
  That includes the run's `last_seq`, which counts its whole subtree: each
  entry keeps its subtree's newest seq (`subtreeLast`), raised along the runs
  it is nested in as a record names it or it is nested, so sending a run
  costs its depth. Walked instead, the subtree made every record cost what
  the run had grown to — about 35 µs with the 53k-record long session's
  subagent at a few hundred calls, 100 µs and 160 KB once it had 10k
  (`go test ./projection -bench LongSession`).
  An item's `id` is its entry's place in the transcript, which a fold of the
  same history gives the same entry every time; that is what lets a page and
  an update name one item alike. `TestUpdate_KeepsAPageCurrent` holds a page
  cut after any prefix, with every update after it applied, to the page cut at
  the end. Two consequences:
  - **A message is folded as it is written.** A message is untagged in every
    version, so reading a file the fold holds it until the record after it
    says which version wrote it (`agent.TurnInference`). A record `Live` is
    told of was written by this version, so it is folded at once
    (`AppendWritten`) and its update goes out with it, not with whatever the
    agent writes next. The two readings part only while a history is nothing
    but messages, which the file cannot date: there the file's reading opens a
    `legacy-` turn the live one does not.
  - **A projection let go while held breaks the updates.** A replaced history,
    a changed agent type: what changed between the last update and the
    re-read is in no update, so `TakeUpdate` reports itself not continuous
    once, and the watcher sends the session's subscribers `chat.resync`.
- **Turn ids are per session.** A fork's copy keeps its source's ids, so a
  projection is one session's and nothing is keyed across sessions.
- **Held live beside the store that writes it, for active sessions only.**
  Each loaded worktree keeps a `projection.Live` (`Worktree.Projections`) over
  its `FileStore`. A session is *active* while something holds it
  (`Source.Hold`, which returns its release): its process, from before its
  agent starts — the agent reads its plan seed as it starts — until its stream
  has drained, since an exiting process still writes history
  (`process.Manager.GetOrCreateProcess`); and its chat subscribers, from the
  first to subscribe until the last leaves (`ChatMessagesWatcher`). Holds are
  counted, so the process and a viewer, or two processes overlapping across a
  replacement, keep one projection. A held session is folded from the file the
  first time its `State` is asked for, and from then on each record is folded
  as it is appended. The last release does not let it go at once: it
  *lingers* (`projection.DefaultLinger`, two minutes), held by a timer of its
  own and kept current like any held projection, and a read of a session
  nobody holds starts the same linger; each read pushes its end back. A long
  history folds in tens of milliseconds — 300 turns, 53k records, about 85 ms
  — where a page of a kept projection is cut in about 0.1 ms, and without the
  linger a reconnect, the chat reopened, or every page asked for without a
  subscription paid the whole fold again (the file read and page cut it
  replaced were 14–27 ms). A linger adds sessions read in the last two
  minutes to what is kept, which the bound below leaves room for. Only a
  holder other than the linger makes a dropped projection a break
  (`TakeUpdate`'s `continuous`): a lingering one has nobody keeping a copy
  current from updates.

  The bound is the point: an item keeps its call's whole input and its newest
  result's text, which the client is to be served from, so a projection weighs
  about what its history does. Measured over 1,554 real histories (393 MB),
  the fold's heap came to 0.98× the file: 152 KB at the median, 579 KB at p90,
  4.6 MB at the largest. Kept for every session ever read, as it first was,
  that is a worktree's whole history in memory, growing for as long as the
  server runs; kept for active sessions, even the largest costs about 1% of
  the CLI process that makes it active (a Claude CLI runs at 370–410 MB
  resident), the median about 0.04%, so there is no further cap, LRU or
  otherwise. The linger keeps it that way only because every read of a
  session nobody holds is somebody's request — a subscribe, a page, a send's
  item id, a refusal's wording — or a process starting, never a sweep over
  sessions: what lingers is what was touched in the last two minutes. A
  reader that visits sessions in bulk would keep them all; it needs a read
  that does not linger, which `Live` does not offer today. Nothing is trimmed from items to save memory.

  The store reports every write to a `session.HistoryObserver` under the
  session's history lock, after the write reached the file and before
  `AppendToHistory` returns — so the fold takes records in file order with no
  lock of its own shared with the store, and a `State` read after an append
  returned has that record. The first read of a held session puts its entry in
  place *before* reading the file, which leaves a record either in what the
  read finds or reported to the entry afterwards; one that is both is told
  apart by its seq. A last release racing that read drops the entry being
  loaded: the read returns what it loaded, keeps nothing, and a hold taken
  meanwhile reads the file afresh. `Live`'s map lock is never held while a
  fold lock is taken, so neither the observer (under the store's lock) nor a
  holder (under the process manager's or the watcher's) waits behind a fold.
  Hooking the store rather than the `Sequencer` is deliberate: the store is the
  one place every write passes, the fork's `WriteHistory` included. A held
  projection is also let go when its history stops being the one it describes
  — the session deleted, its history replaced by `WriteHistory`, its id
  created again after a deletion, an append that may or may not have reached
  the file (`HistoryReset`) — and with the store; the next read folds the file
  again. A first read that raced a deletion — it found the session, then
  loaded the file after the reset — lets go of its entry once it sees the
  session unlisted, and the re-creation reset covers the case where the id is
  listed again by then. A session whose agent type changed since its fold is
  folded again, since legacy lines' turns are inferred by agent type. Nothing
  is persisted. `State` copies the whole state under the session's entry lock,
  so it costs O(history) and briefly holds up that session's next append; a
  reader that grows hot wants an accessor of its own on `Live` rather than
  more `State` calls.
- **Read-only views are kept while the file stays as it was.** A worktree
  that is not loaded has no `Live`: nothing here writes its directory, so no
  observer hears of a write, and anything else that may write it is not this
  server. `session_view.history` reads such a session through
  `worktree.Manager.SessionProjections`, which hands out a
  `projection.Folds` source over a `session.DirReader`. Folding the file per
  page, as it first did, cost the long session above about 87 ms a page; kept,
  a page costs a stat, an index read and the cut, about 0.12 ms. What makes
  keeping it safe is checking it: each read takes the history file's version
  (`session.HistoryVersion` — the file's identity, size and modification time)
  *before* reading, and folds the file again whenever the version differs from
  the one the kept fold came from. That is enough because a history changes
  only by appends, which grow the file, and by whole rewrites renamed into
  place, which make it another file; taking the version first means a write
  racing the read leaves a fold newer than its version, folded again next
  time, never one older. What is kept is bounded as `Live`'s linger is, by
  the same `DefaultLinger` pushed back on every read, and for the same reason
  — every read is somebody's request. One `Folds` per `worktree.Manager`,
  keyed by the history file, so the many short-lived sources it hands out
  share it. `projection.FromReader` is the same source with nothing kept, for
  tests and callers that read once. Both read the history as the file has
  it: a run that ended unseen has no `process_ended` until a server holding
  the worktree repairs it ([Restart Repair](#restart-repair)), so its turn
  reads open here while `DirReader.List` — which normalizes the stored turn
  state (`NormalizeTurn`) — reads it closed.

### The Session Index

`sessions/index.json` holds every session's `SessionMeta` in one file, written
whole through `filestore.WriteFileAtomic`. If it is nonetheless found corrupt at
startup, it is moved to `index.json.corrupt` and the store starts empty rather
than failing to boot.

**Not every change is fsynced before the call returns.** A rewrite costs a disk
round-trip, and a turn moves many times — a permission raised, answered, a
background task parked, the ending — across every session at once. Each
mutation therefore says how soon it has to reach the disk (`metaChange` in
`server/session/persist.go`):

| Class | Fields | Why |
|-------|--------|-----|
| durable — written and fsynced before the call returns | ID, title, creation and deletion, agent type, mode, model, effort, HTML-first, `Started`, fork and reviewer links, a helper's feature, the **first** `Activate`, every usage report, a turn **opening**, any change to `Unanswered` | Nothing can rebuild them. Settings and titles are the user's intent; usage reports are not in the history, and `session.ReadUsages` reads the file, promising it is never behind a usage notification; `Activated` is what forbids switching the agent of a session that has run; a posted question survives every restart and is read off disk by startup recovery ([work-system.md](work-system.md#input-8-startup)); an opening turn has to be on disk so that a crash mid-turn reads back as that turn aborted rather than as the previous turn's outcome |
| recoverable — written at most `recoverableFlushDelay` (1s) later, in one rewrite with everything else pending | every other turn move (phase, `Open`, `Since`, `Blockers`, `LastOutcome`), `UpdatedAt` from `Touch` and repeat `Activate`s, `Unread` | A crash loses nothing anyone is owed: see below |

Why each recoverable loss is harmless:

- **Turn moves are rebuilt by [Restart Repair](#restart-repair).** Startup reduces
  every stored turn with `SignalProcessEnded`, which expires every blocker and
  aborts an open turn whatever the file said, and gives a history not ending on
  `process_ended` that record. A lost raise or answer leaves its record as the
  history's last one, so the session reads back exactly as if the change had
  been written.
- **A lost ending reads back as `aborted`** instead of completed or failed. The
  flush delay is deliberately shorter than the [settle delay](#settling) (2s), so
  an ending has ordinarily reached the disk before the work engine acts on it,
  and one a crash takes is one nothing had acted on yet
  (`TestRecoverableFlushDelayIsShorterThanTheSettleDelay` holds the ordering).
  Ordinarily, not always: a disk that refuses the write, or a write queued
  behind a long `Delete`, can lose an ending the engine has seen — and the cost
  is then an outcome shown as aborted, nothing more.
- **`UpdatedAt` and `Unread`** fall back to their value of a second earlier: list
  order and a visual hint.

A durable write carries whatever recoverable changes are pending — the index is
one file. The timer is armed by the first pending change and never pushed back,
so a session that changes constantly still reaches the disk every second. A
write the disk refuses keeps the store dirty and re-arms the timer, so it is
retried even if the session goes quiet — until `Close`, after which it waits for
the next change. A deferred write — the background flush, `Close`, or a
recoverable change after `Close` — that finds the `sessions/` directory gone
drops its changes rather than recreate the directory: under a live store it
disappears only when its data was removed on purpose. A durable write still
goes through.

**`Close` ends the deferral.** `Worktree.Stop` calls `FileStore.Close` after
`ProcessManager.Shutdown`, so the endings of the processes it drained are on disk
once the stop returns. After `Close` every change is written as it happens: a
late event from a process still being torn down has no timer left to take it
there.

**Who may read the file while a store is live.** The file can trail a live store
by its pending recoverable changes, never by a durable one. So every reader of
turn state or metadata goes through the store when the worktree is loaded
(`worktree.Manager.SessionTurns`, `worktree.Manager.SessionReader`), and reads the
file only for a worktree that is not loaded, or at startup, before there is a
store. A worktree is taken out of the loaded set *before* it is stopped, so
for the length of its drain (up to `Shutdown`'s 10s) the file is read while the
old store is still live and not yet closed. That is the price of not building
or waiting on a worktree to answer a read, and it is small: turn state read off
disk is normalised on the way out (`NormalizeTurn`), so a stale open turn reads
as the aborted one it is about to become. What is left behind is at most a
second of changes: `UpdatedAt`, `Unread`, and a turn's ending, which reads as
aborted until it is written — the same trade a crash makes. `ReadUsages` and the startup reads of
`Unanswered` read the file at any time, because they read only durable fields.
These reads take no lock, so one made while a store is live can arrive just as
its flush renames a new index into place; `readIndexFile`, which all of them go
through, opens the file with `filestore.ReadFile` to wait out the moment Windows
refuses the open ([why](../projects/data-model.md#atomic-writes)).

**Readers never wait for a write.** A write may hold the store across an fsync,
and nearly every RPC lists or gets a session, so `List` and `Get` take no lock:

- Writers are serialized on `FileStore.writeMu`. Under it, a write is one step:
  change the working copy (`sessions`), write it to disk (or defer it, above),
  publish a snapshot, notify listeners. The background flush and `Close` take the
  same lock and publish nothing, having changed no session.
- Readers load the published snapshot, an `atomic.Pointer` to a slice that is
  never modified once stored. Sharing it without a copy is safe because nothing
  reachable from a stored `SessionMeta` is edited in place: the turn reducer
  clones `Blockers` and `Unanswered`, and usage folding replaces the `CostUSD`
  pointer rather than writing through it. A change that edits one in place
  breaks every reader silently. `List` still copies the slice, to sort it.
- **Publishing follows the disk write and precedes the notification.** A reader
  never sees a durable change before its write finished, nor half of one, and a
  listener that queues an event and later calls `Get` sees at least that event's
  state. A write the disk refuses is still published — the change stays in the
  store, dirty and retried — but listeners never hear of it, since the caller was
  told it failed. A failed insert is rolled back and publishes nothing.
- **Deletion is the one change shown early.** `Delete` publishes the list without
  the doomed sessions *before* removing their directories: a reader handed a
  session whose files are going could write an attachment or a page into it and
  leave an orphan directory. Nothing is owed back — a deletion that does not
  reach the index still stands in the store — and if removing the directories
  fails, the sessions are published again, since they are still in the index
  (and still tombstoned against late history writes).

The cost is a shallow clone of the session list per write that changes
something. Listeners are still called with `writeMu` held, so they see changes in
order; a new subscriber may receive a create or update for a row its first `List`
already showed. The watcher forwards it as it is; the client absorbs it, since
inserting a row it already holds re-places that row instead
(`web/src/lib/sessionStore.ts`).

#### One Writer per Data Directory

**At most one writer per worktree data directory, at any moment.** A writer is a
session store together with everything that can still write through it — its
flush timer, `Close`, and the event streams of its process manager — or a write
made with no store at all. Two writers on one directory lose changes: each
rewrites the whole index from its own copy, so whichever writes last undoes the
other, and a store's deferred write can put back a session deleted beneath it.

`worktree.Manager` holds the rule with one claim per directory
(`Manager.writers`), taken under its lock before anything writes and released
only once nothing it covered can write any more. Every writing path takes one:

- **Loading a worktree** (`Get`) claims the directory before its store opens. A
  second `Get` that finds a load in progress waits for it and is handed the same
  worktree — no duplicate store is built and discarded beside it. A load that
  fails gives the claim up; if the worktree got as far as `Start`, only after
  closing the store it opened and shutting down its process manager.
- **Unloading** releases the claim after `Worktree.Stop`, once its process manager
  reports `Stopped()`: every event stream has ended, including one `Shutdown`
  gave up waiting for at its drain timeout and that still writes what the CLI
  leaves in its pipe. A `Get` of the same name in the meantime waits for that,
  and its new store then reads the index the old one left.
- **Deleting a session of a worktree gone from git** (`Manager.DeleteSessions`,
  `session_view.delete`) goes through the store while one is still loaded — git
  can lose a worktree before Pockode unloads it — and waits while one is still
  stopping. Only with no store left does `session.DeleteInDir` rewrite the index
  on disk, under a claim of its own, so no store opens meanwhile.
- **Pruning a deleted worktree's empty directory** (`pruneEmptySessionData`)
  needs the claim too. The deletion above prunes before releasing its claim;
  `ForceShutdown` prunes only if it can take the claim at once, and otherwise
  leaves the directory for the next deletion.

A wait for a previous writer to release is bounded by `writerReleaseTimeout`
(30s), after which the load or the deletion fails rather than open a second
writer. Ordinarily it is over once the drain is: only a stream that outlives the
kill of its CLI runs it out.

Not covered by the claim: a write through a reference taken before
`ForceShutdown` — a connection still bound to the deleted worktree. Its requests
are refused from then on instead
([websocket-rpc.md](websocket-rpc.md#a-binding-whose-worktree-was-deleted)), so
only one already past that check can write after the claim is released.
Nested worktree names (`fix`, `fix/foo`) have separate claims, though one's
directory lies inside the other's; `Manager.dataDirMu` keeps pruning one from
removing a directory the other's store is opening under.

## Concurrency Safety

### Lock Strategy

| Mutex | Protected Resource |
|-------|---------------------|
| `stdinMu` | Subprocess stdin writes |
| `requestsMu` | Pending requests map |
| `processesMu` | Process map |
| `writeMu` | Session index writers; readers take no lock ([why](#the-session-index)) |

`processesMu` is held from the lookup that finds no process through to the one it
registers, `Agent.Start` included — that is what keeps two messages arriving at
once from launching two CLIs for one session. The cost is that a worktree-wide
lock is held while a CLI comes up, so a startup step that never returns does not
hang one session: it freezes every process operation in the worktree, behind a
frontend that can only spin. Every step of `Start` that waits on something
outside the process therefore owes a bound, which turns a hang into an ordinary
start failure: the lock is released and the request is answered, instead of
neither. Codex is the only agent that has any — the subcommand probe, and the
handshake plus opening the thread ([Startup](#startup)); Claude's `Start` spawns
and returns.

Those bounds are also a promise to the client. `chat.message` runs this path, and
so does `work.start`, whose kickoff (or restart) message goes out the same way and
is awaited before the work item's reply; both are given a client timeout sized
from the sum of these bounds
([Request Timeout](websocket-rpc.md#request-timeout)). A request that merely
queues behind the lock while a start drags on keeps the default clock, so there a
stalled start still surfaces as a plain timeout.

### Ending a Turn Exactly Once

Both agents promise exactly one `AwaitsUserInput` event per turn, and each gets
there differently.

Codex gets there for free: `turn/completed` is a notification the CLI sends once
per turn, and it is the only thing that ends a turn Codex started. Nothing has
to be correlated, because the ending is announced rather than inferred — which is
what the MCP channel could not do, where an aborted `tools/call` was simply never
answered and Pockode had to resolve the pending request itself. The one rule left
is that a `turn/completed` Pockode cannot parse still ends the turn: a turn left
pending waits for an event that is never coming.

**A refused `turn/start` ends a turn only when Codex has none.** Pockode's turn
opened with the prompt, so with nothing running on Codex's side no
`turn/completed` will come, and the refusal is an `ErrorEvent` that ends it. If
Codex is in a turn, or has accepted one it has not announced yet
(`acceptedTurnID`), that turn belongs to an earlier message and goes on: the
refusal is a `WarningEvent`, code `message_refused`, saying the message was not
taken and should be sent again. The message's record stays, with the warning
after it.

An interrupt does not end a turn by itself. `turn/interrupt` asks, and the turn's
own `turn/completed` — `status: "interrupted"` — is still what ends it. A turn
blocked on an approval is a separate case, since it is not reading its interrupt
at all; see [Approvals](#approvals).

**A stop can arrive before there is a turn to stop.** `turn/interrupt` has to name
a turn id, and that id arrives with `turn/started`, which trails the prompt by
however long the CLI takes to get going — measured at over two seconds on a loaded
machine, which is well inside the time a user takes to change their mind. A stop
in that window has nothing to name, so it is remembered and carried out by
`handleTurnStarted` on the turn it was meant for. It does not outlive that turn:
`turn/completed` clears it, because a turn that ended on its own leaves nothing to
stop and a stop carried forward would kill whatever the user sends next.

The turn id in the `turn/start` *reply* is deliberately not used for this, though
it is there. The turn it names has not begun, and what arrives before its
`turn/started` is not its own, so `acceptTurn` keeps the id apart from the
running turn's, only to judge a refusal (above). Replies are handled on the same
reader goroutine as notifications, in the order Codex sends them; a late reply
naming the turn that is running, or the one that ended last, is not taken for a
turn still to begin.

**What a stop did not stop goes on reporting after the ending.** Measured on
codex-cli 0.171.0: `turn/interrupt` is answered with an interrupted
`turn/completed` within milliseconds, while a running command — the main
thread's or a subagent's — is left to finish, and its `item/completed` (and the
subagent's own text and ending) arrive tens of seconds later. A subagent still
running when its parent's turn completes reports the same way. None of it is
inside a turn, and no `turn/completed` is coming for it, so read as output it
used to open a turn nothing ended: the session sat `running`, Stop showing, and a
second Stop found no turn to name. Since every turn of this thread names itself
with `turn/started` before its content, on the same reader goroutine that clears
it, `emitEvent` flags any content emitted with no turn recorded
(`agent.MarkAfterTurn`), and `process.turnInputFor` reads a flagged event as
noise. It is still recorded — tagged with the turn that ended
([Turn Identity](#turn-identity)) — and drawn under the call it settles. The results a
turn's own ending releases (held subagent results) go out before the turn is
cleared, so they are not flagged.

### Resource Cleanup Order

```go
func (s *session) Close() {
    s.closeOnce.Do(func() {
        s.cancel()        // Cancel context
        s.stdinMu.Lock()
        s.stdin.Close()   // Close stdin (triggers subprocess exit)
        s.stdinMu.Unlock()
    })
}
```

## Error Handling

### Graceful Degradation

**JSON parsing failure**:

```go
if err := json.Unmarshal(line, &event); err != nil {
    log.Warn("failed to parse JSON", "error", err)
    return []agent.AgentEvent{agent.TextEvent{Content: string(line)}}
    // Return raw text, not nil
}
```

**A line too large to buffer**:

One stdout line is one event, and `agent.MaxLineBytes` (8 MiB) caps how much of
one Pockode holds in memory. The lines that push on that ceiling are tool
results — an image's base64, the text of a large `Read`, a command's output —
which arrive whole, on one line. The limit was 1 MiB until it was hit in
practice; 8 MiB is sized for a screenshot handed over as base64 — a few MB of it
— with room left over rather than sitting just above the case that failed. That
is deliberately generous against what was measured of claude itself
([Why the Bytes Are Not in the Event](#why-the-bytes-are-not-in-the-event): it
re-encodes what it sends inline, and the largest base64 seen from it was
~650 KB) — the headroom is there for everything else a tool can return. What
still overflows is an outlier, and the rest of this section is what happens when
one does.

`bufio.Scanner` cannot be used for this. It stops for good on `bufio.ErrTooLong`,
and stdout is a session's only channel — so one oversized line took every later
event with it, including the `result` that ends the turn. Nothing was left to
report any outcome, and the transcript spun on a tool call whose result was never
coming. `agent.LineScanner` reads the same lines and keeps going instead,
returning the head of an oversized one with `Truncated()` set, and its last
`agent.LineTailBytes` (4 KiB) as `Tail()` — the last 4 KiB of the whole line,
overlapping the head when the line spilled less than that past the ceiling, so
fields that sit near the end are there however little or much overflowed.

Both CLIs report the gap rather than swallowing it. Claude does one more thing:
the head of a line is still readable, and two frame types are somebody's *only*
ending, so it answers in their place rather than leaving that somebody waiting.
One more is recognised before those and is no gap at all: the echo of a message
Pockode sent with images in it, which comes back with their base64. That frame
puts the message first and its `uuid` and flags after it (measured on claude
2.1.337), so it is read from the tail (`truncatedReplay`) and gives its
[read point](#the-read-point) like any echo, with no warning — the message is
Pockode's own and already in the transcript.

| Truncated frame | Answered with | Why |
|---|---|---|
| `tool_result` | `ToolResultEvent{IsError: true}` on **every** `tool_use_id` in the head | The result is lost and not coming; without one the call runs forever. Every id, because parallel calls come back as one message holding a `tool_result` each and the whole line is gone — the one that overflowed is the last block in the head, so taking only the first would fail a readable call and leave the real culprit spinning |
| `control_request` | `decline(request_id, ...)` | The CLI is blocked on the answer — unanswered, the turn stops dead |
| anything else | the warning alone | Nothing is waiting on it |

`ReadStderr` reads with the same scanner, for the same reason in a different
place: stderr is the CLI's own account of why it died, and a stack trace printed
on one long line used to stop that collection for good. An over-long line there
is kept up to the ceiling and carries a note of how much was dropped. That
ceiling is its own and much lower — `agent.MaxStderrLineBytes`, 64 KiB — because
stderr carries no payload, only prose: sizing it for base64 that cannot arrive
would just hand a bigger buffer to a process that is already failing.

The recovery reads those fields with a regexp, not a decoder: the line stops
mid-value (or, in the tail, starts mid-value), so nothing will parse it. That is safe against a false match inside
prose because JSON escapes a quote in a string value as `\"`, which the patterns
do not accept. The `tool_result` type is checked as well as the id, because
`tool_use_id` also rides on frames that say nothing about a call being over —
ending a still-running call on an oversized progress frame would be a new bug in
place of the old one.

### Fatal Errors

The following conditions send an `ErrorEvent` and end the session:
- Process crash (`Process.Wait()` returns non-context error)
- A handshake that never completes, on either channel
- Critical I/O errors

## Code Paths

| Module | Path |
|--------|------|
| Agent interface | `server/agent/agent.go` |
| Line reading (oversized-line tolerance) | `server/agent/lines.go` |
| Event types | `server/agent/event.go` |
| Event serialization | `server/agent/history.go` |
| Subprocess lifecycle | `server/agent/process.go`, `server/internal/proctree/` |
| Claude implementation | `server/agent/claude/claude.go` |
| Claude background waits | `server/agent/claude/background_tasks.go`, `background_loss.go` |
| Claude workflow runs | `server/agent/claude/workflow.go` (the launch receipt), `workflow_progress.go` (its agents), `server/agent/workflow.go` (the event and the agent's shape), `server/projection/workflow.go`, `server/watch/chat_streams.go` (pacing), `web/src/lib/workflowPhase.ts`, `web/src/components/Chat/WorkflowPhaseCard.tsx`; an agent's record opened: `web/src/lib/workflowAgentRecord.ts` (when to read, and the parts), `web/src/components/Chat/WorkflowAgentLevel.tsx`; its images: `web/src/lib/recordImages.ts`, `web/src/components/Chat/RecordImageEntry.tsx` |
| Workflow agents' records | `server/agent/claude/agent_record.go` (finding and opening the file), `agent_record_window.go` (paging), `agent_record_lines.go` (what a line means), `agent_record_image.go` (one image), `server/ws/rpc_workflow_agent.go` |
| Codex implementation | `server/agent/codex/codex.go` (process, JSON-RPC, thread lifecycle), `events.go` (notification mapping), `approval.go` (server requests), `resume.go` (`codex_resume.json`), `view_image.go` (the image an `imageView` item names), `tool_items.go` (web searches, image generations, sleeps, agent calls, dynamic tools) |
| Thinking | `server/agent/claude/thinking.go` (the `--thinking-display` gate, `thinkingClock`), `server/agent/codex/reasoning.go` |
| Content blocks and attachments | `server/agent/content.go` (block shapes), `server/agent/claude/tool_result.go` (Claude's blocks), `server/attachments/attachments.go` (per-session store), `server/ws/rpc_attachment.go` (`attachment.get`), `server/filetransfer/raw.go` (an image's bytes, `AttachmentImagePath`), `web/src/lib/contentBlocks.ts`, `web/src/components/Chat/AttachmentStrip.tsx` |
| One-shot requests | `server/agent/oneshot.go` (`OneShotRunner`, `RunStream`, `OneShotRecorder`), `claude/oneshot.go`, `codex/oneshot.go`, `server/agent/registry.go` (`OneShot`) |
| Helper sessions (recording a one-shot run) | `server/process/helper.go` (`StartHelper`, `HelperRun`, `HelperRecorder`), `server/session/helper.go` (feature values, titles), `server/session/store.go` (`CreateHelper`), `server/ws/rpc_read_only_session.go` (refusals) |
| Session forking | `server/agent/fork.go`, `claude/fork.go`, `codex/fork.go` |
| Codex protocol drift check | `server/agent/codex/schema_integration_test.go` |
| Fork capability over the wire | `server/ws/rpc_agent.go`, `web/src/lib/rpc/agent.ts`, `web/src/hooks/useForkSupport.ts` |
| Chat client | `server/chat/client.go` |
| Process management | `server/process/manager.go` |
| Process lease table | `server/session/lease.go` (the table), `server/process/manager.go` (acting on one) |
| Retiring a closed work's session | `server/process/manager.go` (`RetireSession`) |
| Session storage | `server/session/store.go` |
| Usage collection | `server/agent/usage.go`, `server/agent/claude/usage.go`, `server/agent/codex/usage.go` |
| Session usage record | `server/session/usage.go` |
| RPC Handler | `server/ws/rpc_chat.go` |
