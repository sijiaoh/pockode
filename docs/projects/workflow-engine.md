# Workflow Engine

The workflow engine manages work item lifecycles through status transitions and automatic session management.

The work item is the topmost of three layers that each own part of "what is going on", and the other two — the session's turn state and the process's lease — are what this engine reads. The model all three share is [lifecycle.md](../lifecycle.md).

## Statuses

| Status    | Meaning                                       |
| --------- | --------------------------------------------- |
| `open`    | Created, not yet started                      |
| `active`  | The engine drives it                          |
| `stopped` | The engine does not touch it; a person must act |
| `closed`  | Work completed                                |

Every one of them is an intention. What the agent is *doing* — running, waiting
on an answer, parked on a background task — is derived
([work-system.md](../code/work-system.md#activity)) from the status, the wait
below and the session's turn state, and is never stored.

### Wait

An active work may declare what it is waiting for. The wait is orthogonal to the
status: a waiting work is still active — the engine still owns it — it simply
must not be nudged.

| Wait | Set by | Cleared by |
|---|---|---|
| none | every transition into active | — |
| `child` | `story_wait` | a child work closing, or a user message — or the engine, when no child is left that could close |

**Waiting on a person is not a wait.** An agent that needs something from the
user posts a question (`question_post`); the question lives on the session, the
agent carries on working, and the answer arrives as an ordinary message. The
engine reads the session's unanswered list directly, so a turn ending with one
outstanding is not nudged either ([work-system.md](../code/work-system.md#input-1-a-turn-ended)).
The `user` wait and its `wait_reason` are gone.

`NudgeCount` is how many times in a row the engine has told the agent to carry on
with nothing to show for it.

A wait on children is ended by a child closing and by nothing else, so it is
checked at both ends: `story_wait` is refused when no child of the work is
running, and a wait whose last running child leaves *without* closing is cleared
by the engine with a message saying what became of it. Either case would
otherwise leave a coordinator waiting forever, and waiting quietly — the engine
does not nudge a waiting work
([work-system.md](../code/work-system.md#input-6-a-child-work-left-active)).

## Status Transitions

`active` and `stopped` — the **live** statuses — reach each other freely. Only
`open` and `closed` gate anything, so a stale status can never lock a work item
out of being advanced or finished. See
[work-system.md](../code/work-system.md#state-machine) for the diagram and for
why the pair is shaped that way.

### Transition Table

| From      | To        | Trigger                                    |
| --------- | --------- | ------------------------------------------ |
| `open`    | `active`  | `Store.Claim` (fresh start — no session yet) |
| `active` / `stopped` | `open`    | `Store.RollbackStart` (fresh start failed) |
| `active` / `stopped` | `stopped` | `Store.RollbackStart` (restart failed)     |
| live with an active child | `active` + `child` | `Store.SetChildWait` (`story_wait`; refused when no child is running) |
| live      | `stopped` | `Store.Stop` (user Stop, aborted turn, nudge limit, deleted session, startup recovery) |
| live      | `active`  | `Store.Activate` (a user message, a child closing) |
| `active`  | `active`  | `Store.ClearNudges` (an answer to a posted question — the allowance only) |
| `active` + `child` | `active`  | `Store.ClearChildWaitIfStranded` (the last child that could close left active without closing) |
| `stopped` | `active`  | `Store.Claim` (restart — the work already owns a session, which is reused) |
| live      | `active`  | `Store.StepDone` (steps remain — the advance also repairs a stale status) |
| live      | `closed`  | `Store.StepDone` (no steps remain)         |
| `closed`  | `active`  | `Store.Reopen` (reopen closed item)        |

Every transition into or out of `active` clears the wait and the nudge count, so
no path leaves a stale wait for the next one to trip over.

> Source: `server/work/validation.go` — `ValidateProgress` (may the agent move this work along?) and `ValidateStartable` (may a session be started for it?). The code holds no transition table of its own: with the live statuses mutually reachable, those two predicates say everything an edge list would, and a second copy would only be one more thing to keep in sync. The table above enumerates the *triggers*, which the predicates do not name.

### SessionID Management

SessionID changes are encapsulated in intent-based Store methods:

- **`Start`** — sets a new sessionID (fresh start or restart)
- **`RollbackStart`** — clears sessionID on fresh-start failure; preserves on restart failure (→ `stopped`). It takes the sessionID the failed start claimed, because that is what identifies the start being undone: a failed kickoff deletes its session and the engine stops the work of a deleted session, so the stop and the rollback race and both orders have to converge ([work-system.md](../code/work-system.md#intent-driven-transitions))
- **`Claim`** — reuses the work's existing sessionID when it has one (a restart preserves chat history); generates a fresh one otherwise
- **`Activate`** — preserves the existing sessionID
- All other transitions leave sessionID unchanged

A work leaving `active` loses its session's *process*, never its session: the id
and the transcript stay, which is what makes Restart and Reopen resume rather
than start over. See
[work-system.md](../code/work-system.md#the-session-lease).

> Source: `server/work/store.go` — intent-based transition methods.

## Step Completion

Work items transition through `StepDone`; there is no intermediate `done` state.
Any work item with remaining steps advances to the next step and stays `active`.
When no steps remain, the work item closes. Waiting for child work is handled
explicitly through `story_wait`, not `StepDone`.

When a child work closes, the engine tells its parent — and clears the parent's
wait if it was waiting on its children — so the coordinator can review results
and continue orchestration.

> Source: `server/work/store.go` — `StepDone`.

## The Work Engine

`work.Engine` is the only thing that moves a work item without being asked to. It
has nine inputs and no special cases beside them:

| Input | What it does |
|---|---|
| A turn ended | aborted → `stopped`, with a comment when its process died unasked; otherwise read in order — changes made with `notify` that could not be told mid-turn are sent as `work_updated` in place of anything else, spending no allowance and clearing no wait; a question of its own leaves it alone, an *active* subtask's unanswered question earns its own nudge, a `child` wait leaves it alone, nothing at all earns the ordinary nudge; `stopped` once the shared allowance runs out |
| A user message | back to `active`, wait and nudges cleared |
| A posted question was answered, by the user or by another agent (`question_answer`) | nudges cleared and a `stopped` work woken, the same either way; a `child` wait deliberately left standing — no subtask closed |
| An agent posted a question | passed up to an *active* parent story as `child_question`, which clears nothing and is never retried; a story's own question goes to its watcher, if any, as `watched_story_question` |
| A posted question stopped waiting — answered, declined, or withdrawn by `question_cancel`, `step_done` or a close | passed back down the path it went up, as `child_question_settled` / `watched_story_question_settled`, so a copy forwarded to the user can be withdrawn; only to one that may hold a copy, never for its own answer; clears nothing, is never retried; a close reaches a watcher as `watched_story_ended` instead |
| A child work left `active` | a child that *closed*: tell an *active* parent and clear a `child` wait; a child that left any other way: clear a `child` wait nothing is left to end, and wake the parent to decide; a watched story closing or being stopped tells its watcher |
| The session was deleted | → `stopped`; every story it was watching is released |
| Server startup | `active` with no wait → `stopped` + comment; a work with an unanswered question is preserved; a work waiting on children is preserved only while one of them is still `active`, and otherwise `stopped` + comment |
| A work was changed with `notify` | an `active` work is sent `work_updated` at once, steered into a running turn — except a turn held by a permission request or by an aborted or auth-failed ending still settling, which is retried on its next turn change; a notice steered into a turn then aborted is put back; a work not `active` gets its changes with its next kickoff, restart or reopen, or at once when a person's message or answer wakes it |

The full reasoning for each — including why a work with a question outstanding
survives a restart and a driven one does not, why a stranded wait stops the work
even so, and why startup *stops* the parent that a running server would *wake*
— is in [work-system.md](../code/work-system.md#the-work-engine). Two properties
worth naming here:

- **It hears a *settled* turn ending**, from `session.TurnSettler`, not a process
  state change. Every rule that used to read a process state turned out to be a
  rule about a turn ending.
- **The nudge count lives on the work record**, so a restart does not hand a
  stuck agent a fresh allowance. `DefaultMaxNudges` is 3, and the stop it ends in
  leaves a comment saying so.

> Source: `server/work/engine.go`.

## Commands

The six things a person or an agent can ask for live in `work.Operations`, and
both transports go through it — the WebSocket handler (user actions) and the MCP
`Executor` (AI actions) — so a user-triggered command and an AI-triggered one
have identical effects.

| Command | Store transition | Side effect |
|---|---|---|
| `StartWork` | `Claim` | `WorkStartHandler` creates the session and sends the kickoff; rolls back on failure. Detached context, so a caller timeout cannot orphan a half-created session |
| `StopWork` | `Stop` | the process ends with the transition |
| `ReopenWork` | `Reopen` | reopen nudge (`NotifyReopen`) |
| `StepDone` | `StepDone` | next-step prompt while steps remain (`NotifyStepDone`); an advance withdraws the questions posted during the step |
| `Wait` | `SetChildWait` | refused when no subtask of the work is running |

Process termination is deliberately not one of these side effects: it belongs to
the transition rather than to the command that caused it, so the engine's own
stops end a process exactly as a user's Stop does
([work-system.md](../code/work-system.md#the-session-lease)).

> Source: `server/work/operations.go`.

## WorkStarter

`WorkStarter` implements `WorkStartHandler` and performs the session initialization sequence for work items that have already been claimed (`status=active`, `sessionID` set).

**Fresh start sequence:**
1. Acquire the work's worktree (`w.Worktree`; empty = main), so the session, its
   process, and cwd live in the worktree the work is bound to.
2. Check if a session with the `sessionID` already exists.
3. Read the work (`Opening.Read`) and its role. A work without an
   `agent_role_id`, or whose role cannot be read, fails the start. This comes
   after the steps that can take time, so the message quotes both as they are
   when it is built ([work-system.md](../code/work-system.md#input-9-a-notified-change)).
4. If there is no session (fresh start), create one on the role's engine and set
   its title (best-effort).
5. Send `BuildKickoffMessageWithSteps`. On failure, the session is cleaned up (deleted).

**Restart sequence** (session already exists, e.g. stopped work restarted):
1–3 same as above, but the existing session is detected, so:
4. Send `BuildRestartMessage` to the existing session instead of creating a new one.

### Role Engine to Session Engine

A session started for a work item takes its engine from the work's agent role
([engine fields](data-model.md#engine-fields)):

| Session field | Comes from |
|---|---|
| `agent_type` | `role.agent_type`, or the global default agent if the role set none |
| `model` / `effort` | `role.model` / `role.effort`, or the global defaults — see below |
| `mode` | `settings.DefaultMode` — always global, never the role |

Mode is the one launch-time setting a role does not carry — it stayed global
when the other three moved onto the role, so there is no `role.mode` to look
for.

The model and effort fall back to `settings.DefaultModel` / `DefaultEffort` field
by field: a role that names a model but no effort keeps its model and takes the
global effort. Two branches are easy to miss:

- **Only while the session stays on the global agent.** A role naming a
  *different* agent than the global default gets neither the global model nor the
  global effort — both were picked from the global agent's lists and mean nothing
  in another's, so its empties go to the CLI. This is all-or-nothing: it is the
  agent that decides, not whether the individual value happens to exist on both.
- **An unset `DefaultAgentType` counts as the built-in default agent**
  (`session.DefaultAgentType`) for that comparison, since that is the agent these
  sessions will actually run on. So a role that explicitly picks that agent
  inherits the global model from a user who never touched the agent setting — the
  two agree, whatever the stored strings look like. (The role's own empty agent
  type is never resolved this way; see [Engine
  Fields](data-model.md#engine-fields).)

`settings.Settings.ResolveEngine` is the single implementation of all of this.
`handleSessionCreate` hands it an empty role engine, so a session created by hand
is the case where Settings supplies every field, and the two kinds of session are
born the same way.

All four go to `SessionStore.Create` as a `CreateSpec`, which checks the model
and the effort against the agent type before the session exists. A rejection
therefore means no session was made at all, and the error has a path all the way
out: `WorkStarter` wraps it with the role's name and id — adding *"with the
global defaults applied"* when the engine did not come from the role alone —
`Operations.StartWork` rolls the claim back, and the ws and MCP callers surface
the text. That chain is what makes a retired model a reportable failure rather
than a silent one, and the wrapping names every place the value could have to be
fixed: pointing only at the role would send the user looking for a model that
lives in Settings.

**Only a fresh start reads the role.** The restart path leaves the existing
session's engine alone, so editing a role changes what the *next* session gets,
never a conversation already running; the chat's engine selector is what changes
an existing one.

> Source: `server/worktree/work_starter.go`.

## Prompt Builders

The prompt builders generate messages for different lifecycle events. All but the
`watched_story_*` ones share a common base structure:

**Base (`buildBase`):**
- Agent role reference (its ID, and `agent_role_get` for an agent that does not have its instructions)
- Work context (title, ID, and `work_get` for an agent that no longer has the description)
- What differs by work type — derived from `schedule_id` and `story_id`, so the
  three cases below are the only ones there are (any other panics):
  - **Story:** Coordinator rules — break the story into tasks, start them, do not implement anything yourself, do not call `step_done` on a task; a task reports as a comment on the story, and the message that it closed carries what it wrote.
  - **Task:** Which story it belongs to, by title and ID, and that results are reported there with `work_comment_add`, because the story agent does not read this chat.
  - **Job:** One run of a scheduled prompt — do the work yourself; there is no story above and no tasks below, so create none and report to none; say in this chat what you did and found, because whoever checks on the run reads it ([work-system.md](../code/work-system.md#jobs)).
- The lifecycle rules (`lifecycle_rules`), identical for every work Pockode
  drives: what the four statuses mean, that `question_post` is how the agent
  reaches a person (one sentence, leaving when and how to the asking guidance
  and the tool's own description), that a turn ending with a question
  unanswered is not nudged, that a story waits for its subtasks with
  `story_wait`, that a story shown one of its subtasks' questions must settle
  it — `question_answer` if it knows the answer, `question_post` to the user
  if it does not, and ignoring it is not a third way — that the same rule stops at a *stopped* subtask, whose question is
  not the story's to answer, that neither of the two touches its own wait, that
  a turn ends cleanly with `step_done` or with something outstanding, and that a
  turn ending with neither is nudged and stops the work after the allowance. It
  is written once here so no send site can drift into its own version of the
  rules — see
  [work-system.md](../code/work-system.md#prompt-format).

**Opening (`buildOpening`):** the base of the kickoff, restart and reopen
messages. In place of the role reference and work context it quotes the role's
instructions and the work's description in full, and for a task it adds the
instruction to read its story's comments (`task_story_comments`). Why the two
forms differ, and how the texts are quoted, is in
[work-system.md](../code/work-system.md#prompt-format). Each of the three
messages ends with the comments changed with `notify` since the agent was last
told, if there are any.

### BuildKickoffMessageWithSteps

Used when a work item is first started, or restarted after its session is gone.
Opening + step section if the agent role has steps; without steps, the opening
alone. Format with steps:
```
[Opening]

## Current Step
Step 1 of N

<step instructions>
```

### BuildStrandedWaitMessage

Base + the news that the wait on children has nothing left that could end it,
and what became of the last child: deleted (create a replacement — there is no
id left), stopped (restart it by id), or never started (start it by id). The
wait is already cleared by the time this
arrives, and the message says so — the work has no wait now and is nudged as
usual. It never left `active`; a waiting work is active, which is what the
lifecycle section in the same message says.

### BuildChildQuestionMessage

Base + the questions one `question_post` call of a subtask posted, in the order
it asked them, each quoted whole — header, question, options, and its
`request_id` — with the subtask's `session_id` once, since it is the other half
of every one of them. One call is one message, so a subtask asking three things
costs the story one turn rather than three. They are quoted rather than
referenced because the story cannot fetch them: a question lives on the
subtask's *session*, not on its work item. Both halves of each question's
identity travel because a fork can leave one `request_id` waiting in two
sessions, and one id costs less than the refused call the story would otherwise
spend finding that out
([work-system.md](../code/work-system.md#question-tools)).

The story is offered the two ways forward for each question — answer it, or ask
the user itself — and told which two are not on offer: guessing, and leaving it.
Asking the user comes with the duty to pass the answer on and to withdraw the
copy if the original is settled first, which the message below is for.
The last line says the message changed nothing else, because an agent handed
something to do otherwise assumes its wait is over, and this one clears no wait.

### BuildChildQuestionSettledMessage

Base + the questions of a subtask that one act settled, each with its
`request_id` and one line saying how it was settled, and the instruction to
withdraw any copy the story forwarded. What it says, which settlings are sent
and to which stories are all
[work-system.md](../code/work-system.md#input-5-a-posted-question-stopped-waiting).
`BuildWatchedStoryQuestionSettledMessage` is the watcher's counterpart, without
the base, as every `watched_story_*` message is.

### BuildChildQuestionReminderMessage

Base + every question the story's *active* subtasks are still waiting on, each
quoted whole with its `request_id` and `session_id`, for the same reason one is
in the message above: the story cannot fetch them, and it is being asked to
decide about each.

It is a **nudge**, not news — it spends the story's allowance and a run of them
ends in a stop — which is why it is sent with the `auto_continue` subtype rather
than `child_question`, and why the engine builds it from the live list at the
moment a turn ends rather than from anything it remembered
([work-system.md](../code/work-system.md#input-1-a-turn-ended)).

### BuildChildCompletionMessage

Base + the news that a task closed, the comments it wrote on the story, and — when
the story was waiting — that the wait is cleared. What is quoted, what is cut and
what it says when there is no comment are in
[work-system.md](../code/work-system.md#prompt-format).

### BuildRestartMessage

Opening + a restart nudge appropriate to the work type + the current step, if the
role has steps ([work-system.md](../code/work-system.md#prompt-format)):
- **Story:** "Your story was stopped and is now being restarted. While a story is stopped Pockode sends it nothing…" — the story has to re-read `task_list` and `work_comment_list`, and its tasks' unanswered questions with `work_get`, because a stopped story is never told that a task closed or that one asked something.
- **Task:** "Your task was stopped and is now being restarted. Review what you have done so far…"
- **Job:** the same, pointed at this chat and the worktree, since a job reports nowhere else.

### BuildReopenMessage

Opening + a reopen nudge appropriate to the work type + the step the work was
closed on, if the role has steps. The nudge says the work was closed and someone
wants more from it, and sends the agent to review what was done: a story its
tasks, their reports and their unanswered questions, a task its previous work, a
job this chat and the worktree.

### BuildAutoContinuationMessage

Base + a nudge appropriate to the work type, which names the three things the
engine was looking for and did not get:
- **Story:** "Your last turn ended without moving this story along: no step_done, no story_wait, and no question waiting for an answer — yours or a subtask's…"
- **Task:** "Your last turn ended without moving this task along: no step_done, and no question waiting for an answer…"

### BuildAutoContinuationMessageWithSteps

For work items with steps, base + current step section + step completion check:
```
[Base message]

## Current Step
Step N of M

<step instructions>

That turn ended on step N of M without saying where the work stands.
Check if you have completed the current step:
- If YES: Call step_done with ID xxx to proceed to the next step or close the work.
- If NO and you are blocked on the user: Ask them with question_post, then carry on or end the turn.
- If NO and you are blocked on your tasks: Call story_wait with ID xxx.   (stories only)
- If NO: Continue working on this step.
```

The `story_wait` line is left out for a task, for the same reason the lifecycle
section leaves it out: a task has no tasks to wait for.

Falls back to `BuildAutoContinuationMessage` when no steps are defined, or when the current step index is out of range.

### BuildStepAdvanceMessage

Used when a step advance is sent (`NotifyStepDone`). Format:
```
[Base message]

Step N-1 of M completed. Proceeding to the next step.

## Current Step
Step N of M

<step instructions>
```

> Source: `server/work/prompt.go`.

### System-Origin Tagging

Every builder's output reaches the agent through `chat.Client.SendSystemMessage` (not the user path), tagging the `message` event with `origin: "system"`, a per-builder `subtype`, and a `{work_id, work_type, title, step?, child?}` meta summary. The frontend renders each prompt as a one-line work event at the point in the transcript where it was sent, rather than as a user bubble; `work_id` is what its *Details* link opens. See [code/work-system.md](../code/work-system.md#work-messages-in-chat) for the subtype catalog and rendering flow.
