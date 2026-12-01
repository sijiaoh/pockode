# Helper Sessions

Some of Pockode's features ask an AI CLI for something on the user's behalf,
outside any conversation: drafting a commit message (`git.commit.draft`,
[git.md](git.md#drafting-a-commit-message)) is the first. Each such call runs
the CLI once, through the execution layer's one-shot path
([agent-integration.md](code/agent-integration.md#one-shot-requests)), and
spends the user's tokens and money.

Until now such a call left no trace — not in the session list, not in the logs,
and not in any usage figure: the one-shot readers read the answer and dropped
the cost and token counts the CLI reported. More features of this kind are
coming. A **helper session** is the record of one such call: a read-only
session in the ordinary session list showing what Pockode sent, what came back,
and what it cost.

This document is the contract the server, the Codex recording and the frontend
build on. It fixes what a helper session is and what it holds; how the server
produces one is left to the implementation, which is described in
[code/agent-integration.md](code/agent-integration.md#recording-a-run).

## The contract at a glance

| What | Where | Section |
|---|---|---|
| `helper_for` | `SessionListItem`, `SessionDetail` | [The field](#the-field) |
| `data.reason: "helper"` | `InvalidParams` from the RPCs a person cannot send to a helper session | [Read-only](#read-only) |
| `exclude_helper_sessions` | `session.list.subscribe`, `session_view.list` params | [Finding them](#finding-them) |
| The prompt as a `message` with `origin: "system"`, then the CLI's own records | The helper session's history | [What is recorded](#what-is-recorded) |
| `usage` | `SessionDetail` (the existing session usage) | [Usage](#usage) |

## What it is

**One call is one session.** Every call a feature makes creates a new helper
session, and nothing else is ever added to it. Two commit drafts are two
sessions, even for the same staged change a second apart: the CLI is started
afresh each time with nothing of the previous run, so the runs share no
context, and putting them in one conversation would show the second run as if
it had read the first.

**Why "helper", not "one-shot".** One-shot is the *execution shape* — a process
started for one prompt and gone when it answers — and stays the name of the
execution layer: `agent.OneShotRunner`, `OneShotRequest` and the errors beside
them are unchanged. A helper session is what the *user* sees: the trace of a
feature Pockode ran for them. The two are named apart because one says how a
call runs and the other what it was for, and a later feature may need a call
that is not shaped as a one-shot run recorded all the same. The words task, work,
background and agent are avoided on purpose: each already names something else
in Pockode (work items, background tool waits, agent roles).

## The field

| Field | On | Meaning |
|---|---|---|
| `helper_for` | `SessionListItem`, `SessionDetail` | The feature that made the call, e.g. `"commit_draft"`. Absent on every other session. |

- **Fixed at birth**, modelled on `permission_reviewer_of`: which feature a
  call was made for is a fact about how the session came to be, not a state
  that changes. Server side it is `SessionMeta.HelperFor`, read through
  `SessionMeta.IsHelper()`.
- **The value names the feature, not the RPC or the package.** Today the only
  value is `commit_draft`. A new feature adds its own value; a client meeting a
  value it does not know still treats the session as a helper session and can
  fall back to a generic label.
- A helper session is never also a permission reviewer, and never gets one: a
  helper run has no tools, so it raises no permission request.

The rest of the session is filled in as for any session:

- `agent_type`, `model` and `effort` are the ones the call ran on — the trio
  the feature passed (`OneShotRequest.Model`/`Effort`; empty means the CLI
  chose). The stored `mode` is `default` and means nothing: a one-shot run has
  its own fixed restrictions ([No Tools](code/agent-integration.md#no-tools)).
- The title is the feature's, fixed text (`Commit message draft` for
  `commit_draft`), for the same reason the reviewer's is fixed: nothing the
  title could be built from stays true. The user may rename it.
- It lives in the session store of the worktree the call ran in (`WorkDir`), so
  it is listed where the feature was used.
- It is not marked unread. A helper session records something the user
  already got back where they asked for it (the draft is in the commit
  sheet's text box); lighting the unread badge for every draft would turn a
  record into a notification.

## Read-only

A helper session takes no input from anyone. The server refuses, with
`InvalidParams` and `data.reason: "helper"` (`rpc.ChatReasonHelper`), every RPC
through which a person would send it something or change how it runs — the
same set a permission reviewer refuses
([unattended-mode.md](unattended-mode.md#the-permission-reviewer-session)):
`chat.message`, `chat.html_action`, `chat.permission_response`,
`session.set_agent_type`, `session.set_mode`, `session.set_model`,
`session.set_effort` and `session.set_html_first`. The message says what the
session is and that it cannot be continued.

Two more differ from the reviewer, because a helper session has no conversation
on the CLI's side:

- **`chat.interrupt` is refused too.** The run belongs to the feature that
  started it, which owns its deadline and its cancel (`git.commit.draft.cancel`,
  closing the commit sheet); a second way to stop it from the session would be
  a second owner.
- **Forking is refused.** A fork resumes the CLI's own conversation at a cut
  ([Session Forking](code/agent-integration.md#session-forking)), and a
  one-shot run keeps none (claude `--no-session-persistence`, codex
  `--ephemeral`). Keeping one only so it could be forked would put a transcript
  on disk for every draft, in the CLI's own store, which the user cannot see or
  clean up from Pockode.

Reading it (history, detail, usage), `session.update_title` and
`session.delete` are allowed.

**No process lives for it.** The CLI runs for the duration of the call, as it
does today, and exits; there is nothing to resume, reap or restart afterwards,
and the session never enters `ProcessManager`. While the call runs the
session's turn is running, so a client watching the list sees it working; when
the CLI ends — answered, failed, cancelled or timed out — the turn ends. A run
the server did not see the end of (the server died mid-call) is settled the way
any session's interrupted turn is after a restart.

## What is recorded

Everything the user needs to see later what the call was, in the ordinary
history format, so the existing chat view draws it:

1. **The full prompt**, as the session's first record: a `message` with
   `origin: "system"` — Pockode wrote it, not the user — holding exactly the
   text sent on stdin. For a commit draft that is the instructions, the recent
   messages and the diff, as `commitdraft.buildPrompt` laid them out.
2. **The CLI's event stream, as history.** Each line the CLI prints is parsed
   into the same records a session of that agent produces — text, thinking,
   tool calls, warnings, errors — and appended as it arrives. Claude's one-shot
   already speaks stream-json, so its session parser is reused rather than a
   second one written. The answer is in the stream like any reply; the
   feature's own post-processing (stripping a code fence, refusing an empty
   message) is not recorded — the session shows what the CLI said.
3. **How it ended.** The turn ends with the records a session's turn ends with,
   and a run that failed says why in its history — the CLI's own account where
   it gave one, which is also what the feature's caller is told. Failed runs
   are the ones a user most needs to look into, so none is left out:
   - **auth refusal** — the CLI is not signed in (`OneShotAuthError`);
   - **tool-use abort** — the model called a tool and the run was killed
     (`ErrOneShotToolUse`). The tool call itself is in the history, since the
     reader killed the run on reading it: the user can see what the model
     tried;
   - **exit without an answer** — the CLI ended without saying how the run
     ended, or said it failed (`OneShotFailedError`), with its own words or the
     tail of its stderr;
   - **cancelled** and **timed out** — the feature's caller stopped it.

   A call that fails *before* the CLI starts — the binary is not installed, the
   agent is not registered, the profile cannot be launched, the feature's own
   checks (nothing staged) — creates no session: no AI was called, and nothing
   was spent.

Nothing recorded is new to anyone: the prompt and the answer are what was
already sent to and received from the model provider, and a session working on
the same change stores as much in its own history.

## Usage

What the CLI reported — tokens, and the cost where the CLI reports one — goes
into the session's existing `usage` ([usage-display-ui.md](usage-display-ui.md)),
by the same rules as a session's: Anthropic's token convention, the CLI's own
cost and never an estimate. The session panel shows it with no new UI. Context
figures, where the CLI reports them, are recorded as for a session; for a
conversation that never continues they only say how large the one prompt was.

## The feature does not point to it

The feature that made the call knows nothing of its helper session afterwards:
`git.commit.draft`'s reply carries no session id, and the commit sheet has no
link or jump to it. A helper session is a record to look at later, not part of
the feature's flow — the user drafting a commit is reading the draft, not its
transcript. Should a feature later want to link to its record, that is a new
decision with its own contract; nothing here should be built ahead of it.

Likewise there is no attribution of a helper session to a work item or an
agent session that caused it. That is out of scope, and no field is reserved
for it.

## Finding them

Through the session list, after the fact. `session.list.subscribe` and
`session_view.list` take `exclude_helper_sessions`, beside
`exclude_permission_reviewer_sessions` and for the same reason
([watcher.md](watcher.md)): the snapshot, the pages, every notification and
`has_unread` are narrowed by it on the server, which alone holds the whole
list. Absent sends everything, which is what the list always was — so a client
that does not know the parameter shows helper sessions as ordinary rows until
it does.

**Retention: none automatic.** Helper sessions stay until the user deletes
them, like any session (`session.delete`). They are deleted with nothing else:
no session owns them. Whether they should expire is left until there is
evidence of how many accumulate.

## How it relates to the permission reviewer

Both are sessions an AI runs in because Pockode, not a person, called it; both
are read-only to a person and can be hidden from the list by a parameter. They
stay separate kinds because almost everything else about them differs:

| | Permission reviewer | Helper session |
|---|---|---|
| Field | `permission_reviewer_of`: the main session it reviews for | `helper_for`: the feature that made the call |
| Lifetime | One per main session, reused for every request, deleted with the main session | One per call, owned by nothing, deleted only by the user |
| Process | A long-lived CLI process, leased and resumed like any session's | None after the call |
| Conversation | Grows: each review is a new message to the same conversation | One prompt, one run, never added to |
| Tools | `permission_verdict` only | None |
| Fork | Allowed (the fork is an ordinary session) | Refused: there is no CLI conversation to fork |
| `chat.interrupt` | Allowed | Refused: the feature owns stopping the run |

A single "Pockode-owned session" kind covering both would make every field and
every rule mean two things, each with an exception for the other. Two kinds
with one field each keep each rule stated once; what they share — refusing a
person's input at the RPC edge, narrowing the list on the server — can be
shared by the implementation without being one kind.

## The seams for the follow-up stories

The server story builds the session kind, the refusals, the list parameter and
the recording, and records Claude's one-shot runs end to end. Two follow-ups
build on it.

### Codex recording

Codex's one-shot runs (`codex exec --json`) must produce a helper session with
the same contents: the prompt, the event stream as history, the failure, the
usage. What the Codex story has to supply is the agent-specific part only:

- **Its events as session records.** `exec --json` is not the `app-server`
  protocol a Codex session speaks, so the session parser cannot be reused as
  Claude's is. Its items (`agent_message`, `reasoning`, `error`, `todo_list`,
  and the tool items that abort the run) have to be mapped onto the same
  record types a Codex session writes, so the history reads the same way.
- **Its usage.** The token counts `exec` reports, on the Anthropic convention
  (cached input subtracted out, as `agent/codex/usage.go` does for sessions);
  no cost, since Codex reports none.
- **Its failures**, which the reader already tells apart (auth refusal by its
  `401`, tool-use abort, turn failure, exit without a turn end), recorded as
  Claude's are.

Everything that is not agent-specific — creating the session, writing the
prompt record, ending the turn, refusing input, the list parameter — is the
server story's and is reused unchanged. Until the Codex story lands, a Codex
one-shot run is still performed but not recorded; that gap is
the only behaviour difference between the two agents.

### Frontend

The web app has to:

- **Draw helper rows in the session list**, recognisable as Pockode's records
  rather than conversations, labelled by `helper_for` (with a generic label for
  a value it does not know).
- **Decide where they are listed**, using `exclude_helper_sessions` — hidden by
  default, shown on request, or always shown — as it does for reviewer
  sessions.
- **Show a helper session read-only**: its history in the ordinary chat view,
  no composer and no controls the server refuses (mode, model, effort, agent
  type, HTML first, fork, stop), and a line saying what the session is. A
  refusal with `data.reason: "helper"` reaching it anyway is shown, not
  swallowed.
- **Show its usage** in the session panel, which already reads `usage`.

How each of these looks is [helper-sessions-ui.md](helper-sessions-ui.md).
