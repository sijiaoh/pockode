# Project API

The Project system exposes two API layers:

- **MCP (Model Context Protocol)** — Used by AI agents (Claude) via stdio subprocess. Sensitive fields (body, role_prompt) excluded from list operations to resist prompt injection.
- **WebSocket RPC** — Used by the React client. Full CRUD with real-time subscriptions.

## MCP Tools

The MCP server runs as a stdio JSON-RPC 2.0 subprocess, spawned per Claude session via `--mcp-config`. The subprocess is a **thin proxy**: it owns no state and forwards every tool call over HTTP to the running main server, which executes it in-process against the shared `work.Store` and `agentrole.Store` (the same stores the WebSocket layer uses). See [work-system](../code/work-system.md#mcp-server-architecture) for why.

**Process model**: The main Pockode binary has an `mcp` subcommand (`pockode mcp --data-dir <dir>`) that starts the stdio loop. Claude spawns it as a child process. `<dir>` is always the **main** data dir — the only place `server.json` is written — even when the session runs in a named worktree, so every agent reaches the same single server and its shared `work.Store` (see [work-system](../code/work-system.md#mcp-server-architecture)).

### Tool Reference

| Tool | Required Params | Optional Params | Returns |
|------|----------------|-----------------|---------|
| `story_list` | — | — | JSON array of `{id, type, story_id?, agent_role_id?, status, title, watched?}` |
| `task_list` | `story_id` | — | same array, for that story's tasks |
| `work_get` | `id` | — | `{id, type, story_id?, agent_role_id?, status, title, body?, pending_questions?}` |
| `story_create` | `title`, `agent_role_id` | `body` | Confirmation string with ID |
| `task_create` | `story_id`, `title`, `agent_role_id` | `body` | Confirmation string with ID |
| `work_update` | `id`, `notify` | `title`, `body`, `agent_role_id` | Confirmation string |
| `work_delete` | `id` | — | Confirmation string |
| `story_start` | `id` | `worktree`, `watch` | Confirmation string with session ID |
| `story_unwatch` | `id` | — | Confirmation string saying whether this chat's watch was released, or why nothing changed |
| `task_start` | `id` | — | Confirmation string with session ID |
| `story_wait` | `id` | — | Confirmation string |
| `work_reopen` | `id` | — | Confirmation string |
| `step_done` | `id` | — | Confirmation string |
| `work_comment_add` | `work_id`, `body`, `notify` | — | Confirmation string with comment ID |
| `work_comment_list` | `work_id` | `author` (a work ID, a session ID, `user`, `pockode` or `unknown`) | JSON array of `{id, work_id, author, edited_by?, body, created_at}`, oldest first; with `author`, only that [author](data-model.md#comment)'s |
| `work_comment_update` | `id`, `body`, `notify` | — | Updated comment as `{id, work_id, author, edited_by?, body, created_at}` |
| `agent_role_list` | — | `work_type` (`story` / `task` / `job`) | JSON array of `{id, name, work_type?}`; with `work_type`, only the roles that take it — unrestricted ones included |
| `agent_role_get` | `id` | — | `{id, name, work_type?, role_prompt}` |
| `agent_role_reset_defaults` | — | — | Confirmation string |
| `question_post` | `questions` (each: `question`, `header`, optional `options` — each `label`, optional `description`, `recommended` — and `multi_select`) | — | Confirmation string naming each question's header and `request_id` |
| `question_answer` | `request_id` | `answers`, `text`, `note`, `session_id` | Confirmation string |
| `question_cancel` | `request_id` | — | Confirmation string |
| `html_render` | `title`, and `html` or `path` | — | `Page <id> "<title>" is shown…`: the stored page's id (`p1`, `p2`, …) and the rule not to repeat it |
| `html_get` | `id` | — | `<id> "<title>"[, derived from <base>][, whose relative URLs resolve from <dir>/]. …`, a line listing every page as `<id> "<title>"`, oldest first, then a `----- HTML -----` line and the page's HTML, raw |
| `html_edit` | `base`, `edits` (each: `old`, `new`, optional `replace_all`) | `title` (default: the base's) | `Page <id> "<title>", derived from <base>, is shown…`: the new page's id |

### Security: Prompt Injection Prevention

`story_list` and `task_list` deliberately exclude `body` from their response. Work bodies contain user-authored instructions that could include adversarial prompts, so a listing that carried them would let every unrelated item in the project speak into the agent's context on a call it made to find one item. The summary it returns instead (shape in the table above) is metadata only, so listing is safe; reading a body has to be the deliberate act of naming that item, which is what `work_get` is. The narrowing lives in one place — `workSummary` / `newWorkSummary` in `server/mcp/executor.go`, which `work_get`'s reply also builds on, so the detail is the summary plus `body` by construction. (It is named apart from the WebSocket layer's `WorkListItem` below on purpose: that one is the web list's row and carries fields only the UI needs.)

Similarly, `agent_role_list` excludes `role_prompt` — use `agent_role_get` to retrieve it for a specific role.

An agent's *own* work and role are not what this keeps out: Pockode quotes both to it when it sets the work going ([work-system](../code/work-system.md#prompt-format)).

### Behavior Notes

- **`story_create` / `task_create`**: Both require `agent_role_id`, which must name a role that takes the kind being created ([Work Type Field](data-model.md#work-type-field)); a refusal lists the roles that would be accepted. Which kind is created is decided by the tool the agent picked, not by an argument: `task_create` takes the `story_id`, `story_create` has nowhere to put one. There is no `type` to contradict it.
- **`story_list` / `task_list`**: The two listings partition the project's story tree; a job is in neither — it is listed under its schedule ([data-model](data-model.md#jobs)). `task_list` requires its `story_id`: an empty one is what a story's own `story_id` is, so a listing that fell through would answer "which tasks?" with every story there is. A `story_id` naming a task or a job is refused through `ValidateStory` rather than answered with an empty list, which would read as "no tasks yet"; one naming nothing still returns `[]`.
- **`story_start` / `task_start`**: Require the work item to have an `agent_role_id`. Atomically transitions to `active` and attaches a session ID via `Store.Claim` (a fresh UUIDv7, or the existing session on restart), then creates the session and sends the kickoff via `WorkStartHandler` (in-process). The optional `worktree` names the git worktree to run in, and is settled *before* that transition so the session starts in it: the name is pinned via `Store.SetWorktree`, then `Registry.EnsureWorktree` creates the worktree (branch = name) if it does not exist yet, through the same path the `worktree.create` RPC uses — setup hook included, and a skipped hook is reported in the confirmation string. Only `story_start` takes it, and it is still refused on a task named to it — an id is a string, and the agent can reach for the wrong tool — because a task runs in the worktree of the story it belongs to. `task_start` refuses the argument rather than ignoring it: what is not on a schema is answered with a sentence, not discarded in silence. Naming a *different* worktree for an already-started story fails the call too, rather than starting it where it already lives ([work-system](../code/work-system.md#worktree-binding)). Both refuse a job before anything is pinned or claimed: a run is started by its schedule. In a project that is not a git repository any `worktree` is refused before it is pinned, telling the agent to omit it ([git.md](../git.md#projects-without-a-repository)).
- **`story_start`'s `watch`**: A flag, not a session id — it makes the **calling session** the story's watcher, recorded by `Store.Claim` in the same write as the start, and refused (without starting the story) on a call with no caller session. The watcher is sent a message when the story closes, is stopped, or posts a question of its own; its tasks' news is not reported. The watch ends when the story closes (the closing write clears it), so a reopened story is unwatched until a later watched start; it can end earlier only through `story_unwatch` or the watching session being deleted — there is no WebSocket method for it. Omitting it leaves any existing watcher in place ([work-system](../code/work-system.md#a-storys-watcher)).
- **`story_unwatch`**: Releases the **calling session's** own watch (`{session_id, worktree}` must match exactly) and touches nothing else on the story. A story watched by another chat, or by nobody, is left as it is and is not an error — the result says which; a task, a job, an unknown id, or a call with no caller session is refused. `story_list` marks the caller's own watches with `watched: true` (absent otherwise, including on a story another chat watches), so a watcher that lost track can find them ([work-system](../code/work-system.md#a-storys-watcher)).
- **`step_done`**: Calls `Operations.StepDone()`. Work items advance to the next configured step, or close when no steps remain. Use `story_wait`, not `step_done`, to pause while child work is still open. An advance **withdraws the questions posted during the step** (reason `step_done`): the agent has moved past what it was asking about. The step that closes the work does not — closing retires the session, which withdraws them with reason `work_closed`.
- **`story_wait`**: Calls `Operations.Wait()`. A story's wait on its subtasks, cleared by one of them closing. It can be **refused**: a child closing is the only thing that ends this wait, so a work with no child running would wait forever, and the error names which children could be started instead ([workflow-engine](workflow-engine.md#wait)). A task's or a job's id is refused too, naming its type, with only the ways out it has — never `task_create`, which would be a third level or a job holding tasks.
- **`work_reopen`**: Calls `Operations.ReopenWork()`. Transitions `closed → active`, for a story, a task or a job alike. Use when there is more to do on something that was finished — on a story, that includes giving it further tasks.
- **Accepted statuses**: `step_done` / `story_wait` only require that the work is started and not closed, so a stale `stopped` never blocks the agent. Both have a second condition that is about the work's *children* rather than its status: `step_done` is refused when it would close a work whose subtasks are still running, and `story_wait` when none of them is. `story_start` / `task_start` are the ones with a different rule: they also accept `open`, but reject a work that is already `active` — including one that is waiting, for which the user is offered Stop rather than Restart. See [workflow-engine](workflow-engine.md#status-transitions).
- **`work_update`**: Uses pointer fields (`*string`) to distinguish "not provided" from "set to empty". Only updates data fields (title, body, agent_role_id). A *changed* `agent_role_id` must take the work's type; naming the role the work already has is never refused, even if that role has since been restricted away from it.
- **`notify`** (`work_update`, `work_comment_add`, `work_comment_update`): Required. `true` tells the agent running the work about the change — at once, steered into its current turn if one is running (once the request is answered, if that turn is held by a permission request), and with the message that next starts, restarts or reopens it if it is not running (or at once, if a person's message or answer wakes it); `false` makes it a record only. `true` on the work the caller is running itself is refused. A role change is never delivered this way — a restart or reopen quotes the role's current instructions — and neither is a save that changed nothing ([work-system](../code/work-system.md#input-9-a-notified-change)).
- **`work_comment_list`'s `author`**: One string that names an author by the id it has (a work's or a session's) or else by its kind. A task's ID with its story's `work_id` gives what that task reported. It matches the author only, never `edited_by`. A name nobody commented under gives `[]`.
- **`question_answer`**: Answers a question **another** session posted, for the case where the answer is already known and the user need not be interrupted — a story answering its subtask ([work-system](../code/work-system.md#input-4-a-subtasks-question-reaches-its-story)). Any agent may answer any question except one its own session posted, which is a withdrawal (`question_cancel`) wearing the wrong name. The answer is recorded with who gave it and arrives in the asking session as a message that says so, so nothing there mistakes it for the user's. A question is named by the pair `(session_id, request_id)`, and `session_id` may be left out only while exactly one session is waiting on that id: refused when more than one is — a fork carries a question across with its id — and the refusal lists the candidates with the work running in each, since the work is the half an agent recognises. A `stopped` work is answered like any other and is woken by the answer, as it is by the user's ([work-system](../code/work-system.md#input-3-a-posted-question-was-answered)). It returns only once the answer has reached the asking agent, which may mean starting that agent's process first.

- **`question_post` / `question_cancel`**: The two tools that act on the **session the call came from** rather than on an id the model supplies, which is what the MCP caller identity is for ([agent-integration](../code/agent-integration.md#mcp-caller-identity)); a call that arrived without one is refused, because an agent started by hand has no chat to ask into. `question_post` returns immediately — each answer arrives later as an ordinary message — and takes every question the agent needs in one call, while still giving each its own `request_id` and record, so that declining one of several has a subject. It refuses only what would make an answer ambiguous, and sets no limit on counts or lengths ([agent-integration](../code/agent-integration.md#asking-several-at-once)). It is refused on a **closed** work: nobody is coming back to that chat. `question_cancel` withdraws a question the same session posted, sends nothing to the agent or the user — though a story the question was passed up to, or a story's watcher, is told when it may be asking the user a copy ([work-system](../code/work-system.md#input-5-a-posted-question-stopped-waiting)) — and is refused for a question that is already answered, declined or withdrawn — with what became of it in the error. There is deliberately **no tool that lists questions**: a list would only invite polling inside the turn the agent was told not to wait in. See [agent-integration](../code/agent-integration.md#posted-questions).

- **`html_render`**: `title` is required, and exactly one of `html` (a full document or a fragment) and `path` (an existing project HTML file, relative to the worktree root, read once into a snapshot, its directory recorded as the page's `dir`); the title or the HTML empty or whitespace-only is refused, as is HTML over 256KB and a `path` that is absolute, outside the worktree, never served to pages, missing, not a regular file, or not UTF-8. The page is stored as the calling session's next page, and the result begins with its id, which the server also stamps on the call's `tool_result` record as `html_page`; a call from outside a session is refused ([work-system](../code/work-system.md#rendering-tool)).
- **`html_get`**: Reads one of the calling session's pages. The HTML follows the marker line unescaped, so what the agent reads is byte for byte what an `html_edit` `old` has to match. An unknown id is refused with the list of the session's pages.
- **`html_edit`**: Derives a new page from `base` by exact-string replacements — the semantics of the agent's own file edits: each `old` must be non-empty, differ from its `new` (which must be present — an empty string deletes, an absent one is refused rather than read as a deletion), and occur exactly once unless `replace_all`; edits apply in order, each to the result of the ones before it, and either all apply or nothing is stored. A refusal names the edit by its 1-based position (`edit 2: old matches 3 places in the page…`, `edit 1: old was not found in the page…`). The result is held to `html_render`'s checks — the 256KB one after every edit, before it is applied, so no step builds a larger page — stored with `base` recorded and the base's `dir` kept, and its `tool_result` is stamped with `html_page` the same way; the base page is never changed ([work-system](../code/work-system.md#rendering-tool)).

## WebSocket RPC

All methods use JSON-RPC 2.0 over WebSocket. Work, agent_role and schedule methods are **app-level** (no worktree binding required).

### Method Reference

#### Work

| Method | Params | Result | Description |
|--------|--------|--------|-------------|
| `work.create` | `WorkCreateParams` | `WorkDetailItem` | Create a story. A person creates stories only; a task is created by its story's agent with MCP `task_create`, so a request naming a `story_id` is refused with InvalidParams rather than ignored — ignoring it would answer a request for a task with a new story. No method creates a job: a run is made by its schedule ([data-model](data-model.md#jobs)) |
| `work.update` | `WorkUpdateParams` | `{}` | Update data fields (pointer semantics). `notify` is required when `title` or `body` is set and says whether the agent running the work is told, as MCP `notify` does ([why, and what the page sends](../code/work-system.md#work-tools)) |
| `work.delete` | `WorkDeleteParams` | `{}` | Delete a work item (cascade-deletes children and sessions) |
| `work.start` | `WorkStartParams` | `WorkDetailItem` | Atomic claim + session creation; a job is refused while another run of its schedule is active ([why](#a-schedule-has-one-run-going)) |
| `work.stop` | `WorkStopParams` | `{}` | Stop a work item (any started, unclosed work → stopped) |
| `work.reopen` | `WorkReopenParams` | `{}` | Reopen a closed work item (closed → active); a job is refused as `work.start` refuses one |
| `work.detail.subscribe` | `WorkDetailSubscribeParams` | `{work, comments, usage, activity, pending_questions?, children, parent?, schedule?: {id, title}}` | Subscribe to a single work item + comments + the token usage of it and its tasks ([why usage is here and not on `Work`](../code/work-system.md#usage-aggregation)) and the relations its page draws ([why they are not read off the list](../code/work-system.md#the-list-holds-rows-the-detail-page-holds-the-item)): its tasks, the story above it, and for a job the schedule it is a run of — absent once that schedule is deleted. A schedule renamed reaches an open job page with the job's next change |
| `work.detail.unsubscribe` | `{id}` | `{}` | Unsubscribe from work detail |
| `work.list.subscribe` | `SubscribeParams` | `{items: WorkListItem[], stopped_hidden?, open_hidden?}` | Subscribe + get the **`Current` segment**, which holds no closed work and — on every path, pushes included — no job ([what a row carries](#work-list-rows-vs-work-detail), [why it is a segment](#the-list-is-two-segments)) |
| `work.list.archive` | `WorkListArchiveParams` | `{items: WorkListItem[], next_cursor?, has_more?}` | One page of closed work, served against an open list subscription |
| `work.list.earlier` | `{id}` | `{items: WorkListItem[]}` | The `Current` segment again with both group caps lifted |
| `work.list.unsubscribe` | `{id}` | `{}` | Unsubscribe |

Comments are read-only over WebSocket: they arrive with
`work.detail.subscribe`, and no method adds or updates one. Writing one is an
agent reporting on its own work, so it belongs to the MCP surface
(`work_comment_add`, `work_comment_update`). Each carries its
[author](data-model.md#comment), which the web does not show
([frontend.md](frontend.md#workdetailoverlay)).

#### Agent Role

| Method | Params | Result | Description |
|--------|--------|--------|-------------|
| `agent_role.create` | `AgentRoleCreateParams` | `AgentRole` | Create a role |
| `agent_role.update` | `AgentRoleUpdateParams` | `{}` | Update fields |
| `agent_role.delete` | `AgentRoleDeleteParams` | `{}` | Delete (with referential integrity check) |
| `agent_role.reset_defaults` | — | `{}` | Delete all roles and recreate defaults |
| `agent_role.list.subscribe` | `SubscribeParams` | `{items: AgentRole[], work_ref_counts: {[roleId]: number}}` | Subscribe + get current snapshot; `work_ref_counts` says how many work items name each role, and is refreshed whole by the `ref_counts` notification |
| `agent_role.list.unsubscribe` | `{id}` | `{}` | Unsubscribe |

#### Schedule

| Method | Params | Result | Description |
|--------|--------|--------|-------------|
| `schedule.create` | `ScheduleCreateParams` | `Schedule` | Create a schedule; `enabled` absent = `true`; `time_zone` required ([Schedule Time Zones](#schedule-time-zones)) |
| `schedule.update` | `ScheduleUpdateParams` | `{}` | Update settings (pointer semantics; a `period` is replaced whole); `next_run_at` is recomputed when `period`, `time_zone` or `enabled` changes |
| `schedule.delete` | `{id}` | `{}` | Delete the schedule alone; its runs stay |
| `schedule.run` | `{id}` | `WorkDetailItem` | Make and start a run now, enabled or not; the started job, as `work.start` replies |
| `schedule.list.subscribe` | `SubscribeParams` | `{items: ScheduleListItem[]}` | Subscribe + every schedule, run bookkeeping included, each with the row of its latest run |
| `schedule.list.unsubscribe` | `{id}` | `{}` | Unsubscribe |
| `schedule.detail.subscribe` | `ScheduleDetailSubscribeParams` | `{schedule, runs: ScheduleRunPage}` | Subscribe to one schedule and the newest page of its runs ([Schedule Runs](#schedule-runs)) |
| `schedule.detail.runs` | `ScheduleDetailRunsParams` | `ScheduleRunPage` | A page of older runs, served against an open detail subscription |
| `schedule.detail.unsubscribe` | `{id}` | `{}` | Unsubscribe |

Every refusal the user can act on is `InvalidParams` with a message that says
what to fix: `schedule not found`; `invalid schedule: …` for a missing field, a
malformed period (`invalid schedule: period: minute 61 is out of range 0-59`),
a one-time run whose time has passed ([Schedule Periods](#schedule-periods)),
a zone that is not an IANA name
([Schedule Time Zones](#schedule-time-zones)) or a role that does not take jobs;
`schedule.run` — and `work.start` or `work.reopen` on one of its runs — while
another run is still active (`previous run is still active: run <work-id> of
schedule <id>`). A run the work store refuses to make or start — a field it
requires that the schedule lacks, say — is `InvalidParams` too, with the
store's reason (`create run: invalid work: …`). Whether the schedule's role still takes jobs
is not checked on the way: the kind is checked when a schedule is saved, and a
role narrowed since goes on running the schedule's runs. Any other failure
to make or start a run is `InternalError` carrying the cause. Either way the
failure is also recorded on the schedule as `last_failure`, which is where a
firing nobody watched reports it. `schedule.create` and `schedule.update`
refuse a `worktree` that does not exist, rather than leaving every firing to
fail on it.

### Wire Types

```
WorkCreateParams          { title, agent_role_id, body? }   // always a story; a story_id is refused
WorkUpdateParams          { id, title?, body?, agent_role_id? }
WorkDeleteParams          { id }
WorkStartParams           { id }
WorkStopParams            { id }
WorkReopenParams          { id }
WorkDetailSubscribeParams { id, work_id }
WorkListArchiveParams     { id, cursor?, limit? }   // id names the subscription, not a fresh query
WorkListItem              { id, type, story_id?, agent_role_id?, title, status, activity, unanswered_questions?, wait?, session_id?, worktree?, updated_at }
WorkDetailItem            { id, type, story_id?, schedule_id?, agent_role_id?, title, body?, status, wait?, nudge_count?, session_id?, current_step?, worktree?, watcher?, created_at, updated_at }   // the whole item, on work.detail only
PendingQuestion           { request_id, header, question, options?, multi_select?, asked_at }
QuestionOption            { label, description?, recommended? }   // recommended absent = false

SubscribeParams           { id }   // the whole of a subscribe with no other arguments

AgentRoleCreateParams   { name, role_prompt, steps?, work_type? }
AgentRoleUpdateParams   { id, name?, role_prompt?, steps?, agent_type?, model?, effort?, work_type? }   // work_type "" clears the restriction
AgentRoleDeleteParams   { id }

Schedule                      { id, title, prompt, agent_role_id, period: Period, time_zone, enabled, worktree?, next_run_at?, last_run_at?, last_run_work_id?, last_skipped_at?, last_failure?: {at, work_id?, error}, created_at, updated_at }
ScheduleCreateParams          { title, prompt, agent_role_id, period: Period, time_zone, enabled?, worktree? }
ScheduleUpdateParams          { id, title?, prompt?, agent_role_id?, period?: Period, time_zone?, enabled?, worktree? }   // worktree "" = main
Period                        { kind: "once", at: "YYYY-MM-DDTHH:MM" }
                            | { kind: "hourly", every?: 1|2|3|4|6|8|12, minute?: 0-59 }   // absent = 1, 0
                            | { kind: "daily", time: "HH:MM" }
                            | { kind: "weekly", weekdays: (0-6)[], time: "HH:MM" }      // 0 = Sunday
                            | { kind: "monthly", day: 1-31, time: "HH:MM" }
ScheduleDetailSubscribeParams { id, schedule_id }
ScheduleDetailRunsParams      { id, cursor?, limit? }   // id names the detail subscription
ScheduleRunPage               { items: ScheduleRunItem[], next_cursor?, has_more? }
ScheduleRunItem               WorkListItem & { created_at }
ScheduleListItem              Schedule & { last_run?: WorkListItem }   // the row of last_run_work_id; absent when none or deleted
```

`Schedule` is the stored record as it stands — it derives nothing, so there is
no narrowing to put between it and the wire ([data-model](data-model.md#schedule)).
`last_run` is derived, and rides *beside* the record on a list item rather than
in it, the way `activity` rides beside a work on its detail: the record names
its latest run, the item says what that run is doing now. It is there because a
schedule's row draws the run's activity, status and questions, and no other
subscription a client holds carries a job's row — the work list leaves jobs
out.

### Schedule Periods

A period is one of a closed set of shapes (`Period` above); there is no rule
language, and a rule outside the set is unsupported until someone needs it.
Every time in it is a wall-clock reading in the schedule's `time_zone`.

- **One spelling per period.** A field that does not belong to the kind is
  refused (`period: weekdays does not apply to daily periods`). What is
  accepted is stored canonically and answered that way: times get two digits,
  `weekdays` ascend without repeats, a weekly period with all seven days is
  `daily`, an hourly one carries its `every`.
- **`hourly`** fires at `minute` past every `every`-th hour counted from
  midnight — only divisors of 24 are offered, so the spacing holds across
  midnight. **`monthly`** fires on `day`, or on the last day of a month that
  has fewer days, so `day: 31` is "the last day of every month".
- **`once`** fires once, at `at`, which must be in the future whenever it is
  saved: on create, on any change of `period` or `time_zone`, and when the
  schedule is switched back on
  (`invalid schedule: the one-time run at 2026-01-01T09:00 (Asia/Tokyo) has
  already passed; pick a later time`). Once its firing has been made — a run
  started, a failure or a skip, all alike — `next_run_at` goes and `enabled`
  stays: **a `once` that is `enabled` and has no `next_run_at` has fired**,
  and is *done*. (The client also draws an off `once` past its `at` as done,
  since it cannot be switched back on —
  [schedule-ui.md §6.6](../schedule-ui.md#66-done).) A done schedule can still
  be run by hand, and edited; a new future time arms it again. A run by hand
  before `at` does not use the firing up. A one-time firing missed while the
  server was down is made when it starts again, unlike a recurring one
  ([work-system.md](../code/work-system.md#schedules)).

### Schedule Time Zones

Each schedule's period is read on the wall clock of its own zone, `time_zone`
([data-model](data-model.md#schedule)) — never the server's, since a client
reaching the server through the relay may be anywhere. The client sends the
device's zone on `schedule.create`, where it is required. On `schedule.update`
it follows "absent = unchanged" like every other field: a new `period` keeps the
schedule's zone, and sending `time_zone` alone moves the schedule to that zone
with its period as written, so daily at `09:00` is then 09:00 there. Either change
recomputes `next_run_at`.

`time_zone` must be an IANA name. A missing one, an unknown one and `"Local"`
(Go's name for whatever zone the server is in) are refused, and a refused
update leaves the schedule as it was:

```
invalid schedule: time_zone is required (an IANA name such as "Asia/Tokyo")
invalid schedule: time zone "Local" is not an IANA name such as "Asia/Tokyo"
invalid schedule: unknown time zone "Mars/Olympus_Mons": expected an IANA name such as "Asia/Tokyo"
```

Zones are resolved against the tz database built into the server binary
(Go's `time/tzdata`), so they resolve on a host that has none, such as
Windows or a minimal container image. A system database, where there is one,
is tried first. A stored schedule whose zone cannot be resolved gets no
`next_run_at` instead of a guessed one, as one with a malformed period does.

The instants (`next_run_at` and the rest) are absolute RFC 3339 times;
`next_run_at` is written with the schedule zone's offset, but a client reads
it as an instant like any other.

### A Schedule Has One Run Going

At most one run of a schedule is active at a time, whoever starts it and
whichever run they start: a firing, `schedule.run`, `work.start` on a run that
failed to start or on an older stopped one, and `work.reopen` on a closed one
are all refused — a firing as a skip (`last_skipped_at`), the others with
`previous run is still active` — while another run of the schedule is
`active`. Every run is checked, not only the one `last_run_work_id` names: a
run can be active without being the latest (reopened, or woken by a message in
its chat).

The check, the start and the recording of the start are one critical section
per schedule, on the start path every caller shares (`work.Operations`), so a
`work.start` cannot pass the check while a firing is between its own check and
its start. A job that starts — fired, run now or started by hand — is recorded
there as the schedule's latest run: `last_run_at` and `last_run_work_id` move to
it and `last_failure` clears. A run that failed to start and is then started by
hand is therefore the schedule's current run from that moment, and the next
firing sees it going. A reopened run is checked but not recorded: the record is
of the latest run started.

A run woken by a message in its chat is the one way round the rule — the
message has been sent, and there is nothing to refuse. If it is an older run, it
is not `last_run`, so the list row does not show it; the firings it causes to
be skipped show as `last_skipped_at`, and the run itself, `active`, is on the
detail's run page.

Defined in `server/rpc/types.go`.

### The List Is Two Segments

`work.list.subscribe` does not answer with every work item. It answers with the
`Current` segment — the rows that screen draws plus everything those rows make
claims about — and never with closed work, which is fetched a page at a time
through `work.list.archive`. `stopped_hidden` and `open_hidden` say how many
rows each of the two unbounded groups had held back, so each group's heading can
still show that whole group's count rather than the number of rows that arrived.
One number per group: the headings are separate, so the counts have to be.

Both paging methods take the **subscription's** id rather than repeating a
query, and both refuse an unknown id, a malformed cursor and a negative limit as
`InvalidParams` — which a client answers by subscribing afresh, not by offering
a Retry. The design is [list-paging-ui.md](../list-paging-ui.md); the mechanics
are [code/subscription-system.md](../code/subscription-system.md#paging-and-pushing-on-one-list).

### Work List Rows vs Work Detail

`work.list.subscribe` carries `WorkListItem`, not the whole `Work`. Every
subscriber holds the whole project's list, and a change to any one work item
pushes that item's row to all of them, so a row carries only what drawing a row
needs:

| Field | Why the list needs it |
|-------|----------------------|
| `id` | identity |
| `type` | only stories are rows, and a story row counts its tasks. Derived by the server from `schedule_id` and `story_id` and sent because the row draws it; a client never sends one back |
| `story_id` | builds that tree, and is the story a task's worktree badge waits on ([`isWorktreeBound`](../code/work-system.md#displaying-a-works-worktree)) |
| `agent_role_id` | the role name shown on the row |
| `title`, `status` | the row itself |
| `unanswered_questions` | how many questions the work's agent has asked and nobody has answered — the second dimension of "needs you", beside `activity` rather than folded into it, since an agent can be running *and* waiting on an answer. A count only: the questions themselves are on the detail ([agent-integration](../code/agent-integration.md#posted-questions)) |
| `activity` | the row's glyph, and which group it is in — the one thing a row draws that a client cannot compute, since the list spans worktrees and a client holds turn state only for the one it has open ([lifecycle-ui](../lifecycle-ui.md) §1.3). It is also what the Project tab's attention dot is read off, and what the server's own `Current` cut consults so that a row needing a person is never held back |
| `wait` | what an active work is waiting for; the agent's stated reason belongs to the detail, where there is room to show it |
| `session_id` | the row's **Chat** shortcut |
| `worktree` | the row's worktree badge (the list spans every worktree) |
| `updated_at` | orders the closed group |

`body`, `current_step` and `created_at` are **detail-only**: no row renders them,
and `body` is unbounded user-authored prose — editing one work item's body would
otherwise push the whole of it to every subscriber, including the clients looking
at a different work item. A client that needs them subscribes to `work.detail`,
which carries the whole item as `WorkDetailItem`.

That item carries every stored field plus the same derived `type` a row does, so
a client asks a work item's kind the same way wherever it reads one, and
`rpc.NewWorkDetailItem` derives it in one place the way `NewWorkListItem` does
for a row.

The derivation stays on the wire and off the disk: the store marshals the domain
record straight into `index.json`, so a `type` on that record would be written
back beside the `schedule_id` and `story_id` it is derived from — the second
copy of the fact the two-level shape removed. That is why `WorkDetailItem` lists its fields instead of
embedding the record: a wire type is the only place the kind can be added without
it also being stored.

`work.create` and `work.start` answer with a `WorkDetailItem` too. They speak for
one item each, and it is the same item a detail reports, so it is reported the
same way: a caller that goes on to draw what it just created reads its kind off
the reply rather than deriving one of its own.

The narrowing lives in one place, `rpc.NewWorkListItem`, so that what a row
carries is decided once rather than at each producer. `rpc.NewSessionListItem`
does the same for the session list, for the same reason.

Nothing on the session side reads this list to find out which of its sessions
belong to work. Both of a session's subscriptions carry the relation themselves,
derived from `Work.SessionID` and stored on neither side:

| Where | Field | Why it is there |
|-------|-------|-----------------|
| `SessionListItem` | `work_id` | the row's link to the work page, and what `exclude_work_sessions` drops rows by |
| `SessionDetail` (`session.detail.subscribe`) | `work_id` | the open session's own link — the filter above hides exactly the sessions that have one, so the open session often has no row to read it off |

Why the relation is resolved on this side rather than inverted out of the work
list by the client is in
[code/subscription-system.md](../code/subscription-system.md#which-sessions-belong-to-work).

### Schedule Runs

A schedule's runs are its job works, listed on `schedule.detail` rather than on
a call of their own, because the page that shows them has to stay live: a run
starts, its agent goes from running to idle, it closes. They arrive as
`WorkListItem` rows — the row every work list draws, with the activity derived
on the server — plus `created_at`.

- **Newest made first, ordered by `created_at`**, not by `updated_at` as a work
  list is: a run list paged by its last change would reorder under the pager
  every time a run moved.
- **Paged, because runs accumulate.** A schedule firing every minute makes
  1,440 runs a day. The subscription carries the newest page
  (`session.DefaultListPageSize`, 30); `schedule.detail.runs` walks older ones
  with the opaque `next_cursor`, against the detail subscription, so a page
  and the detail it extends cannot name different schedules — and an id the
  server no longer holds is `InvalidParams`, telling the client to subscribe
  afresh. `limit` 0 takes the default; oversized is clamped.
- **A notification replaces the newest page; the client merges by id.** A new
  run pushes the oldest row off the first page, and a client that dropped it
  would lose the run between its first page and the page it loaded after it.
  Rows of older pages are not re-sent: they are almost all closed runs, and
  one that changes anyway stays as the client loaded it until it reads that
  page again — the cost of not pushing a schedule's whole history on every
  change.
- A run's own page is `work.detail`, as any work's is.

### `work.start` Atomicity

`work.start` performs a two-phase operation:

1. **Claim**: `Store.Claim` atomically transitions to `active` and attaches a session ID under the store mutex — a fresh UUIDv7 for a fresh start, or the existing session ID on restart (any work that already owns a session, so the chat history survives). Deciding restart and session under the lock prevents concurrent claims from racing.
2. **Session creation**: Calls `WorkStarter.HandleWorkStart()` to create the Claude session and send the kickoff (or restart) message.

If step 2 fails, `Operations.StartWork` calls `Store.RollbackStart` with the sessionID it claimed — fresh starts revert to `open` (clears sessionID); restarts revert to `stopped` (preserves sessionID).

A job adds a step on either side, under its schedule's lock: before the claim,
the refusal while another run is active; after a successful start, the record
on the schedule ([A Schedule Has One Run Going](#a-schedule-has-one-run-going)).

### `agent_role.update` Engine Fields

`agent_type`, `model` and `effort` follow the same "absent = unchanged" rule as
the other optional fields, with two additions:

- **Send `agent_type` alone when switching agents.** The server clears `model`
  and `effort` as part of that write; sending the trio would race its own reset.
- **An unavailable combination is rejected**, not silently reset. The error
  comes back as JSON-RPC `InvalidParams` and its message is the store's own,
  naming the offending id and the agent it was judged against — `invalid agent
  role: model "gpt-5.6-sol" is not available for agent "claude"` — so it can be
  shown to the user as-is. See
  [Engine Fields](data-model.md#engine-fields) for why a role is stricter than a
  session here.

`agent_role.create` takes no engine fields: a new role follows the global
defaults — agent type, and the model and effort set for it — which is the right
starting point.

### `work_type`

`agent_role.create` and `agent_role.update` take it; `agent_role.update`
follows "absent = unchanged", and `""` removes the restriction. A value other
than `story`, `task`, `job` or `""` is `InvalidParams` naming it, and the rest
of that update is not applied. `work.create` and `work.update` refuse a role that does
not take the work's type with `InvalidParams` and the reason as its message —
the same check and wording as MCP ([Work Type Field](data-model.md#work-type-field)).

Narrowing the default story role to `task` or `job` is accepted and clears
`settings.default_agent_role_id`, as deleting it does; `settings.update` refuses
a newly chosen default that cannot run stories with `InvalidParams` naming the
role ([why](data-model.md#work-type-field)).

### `agent_role.delete` Referential Integrity

Before deleting an agent role, the handler scans all work items and counts the references with the same `work.CountRoleRefs` the list subscription's `work_ref_counts` is built from — one count, so the number a client draws on a row and the number that refuses the delete cannot disagree. The status is not filtered: a closed work item still blocks the delete ([why](../agent-roles-ui.md#5-deleting-lives-on-the-detail-page)).

The refusal message is **user-facing verbatim** — the client prints it as it stands, with no prefix of its own — which is why it is a capitalised sentence rather than a lowercase fragment like its neighbours, and why singular and plural are spelled out:

```
Can't delete: 1 work item still uses this role. Change its role, or delete it, first.
Can't delete: 3 work items still use this role. Change their role, or delete them, first.
```

## Real-time Subscription System

`work.list`, `agent_role.list` and `schedule.list` support subscriptions for real-time updates; `work.detail` and `schedule.detail` follow one item each.

### Pattern

```
Store (mutation)
  → OnChangeListener callback (non-blocking)
    → eventCh (buffered channel, capacity 64)
      → eventLoop goroutine
        → NotifyAll → each Subscription's Notifier
          → JSON-RPC notification to WebSocket client
```

### Subscribe/Unsubscribe Flow

1. Client generates the subscription `id`, registers its local callback under it, then calls `*.list.subscribe` with that id.
2. Server registers a `Subscription` under the client's id (with the connection's `Notifier`), then reads the current list. Registration comes **before** the list read, so no event between the two is missed — and because the id was the client's to begin with, such an event is routed to a callback that already exists ([why](../code/subscription-system.md#why-nothing-is-lost-while-a-subscription-is-being-opened)).
3. Server returns the initial snapshot alone; the reply carries no id. `{items}` for `work.list`, `{items, work_ref_counts}` for `agent_role.list`.
4. Client calls `*.list.unsubscribe` with the same `id` to stop receiving notifications.

### Notification Format

**Incremental** (method: `work.list.changed` or `agent_role.list.changed`):

For `create` and `update`, the item is included — a `WorkListItem` row for
`work.list.changed`, the full object for `agent_role.list.changed`:
```json
{ "id": "<sub-id>", "operation": "create", "work": {...} }
```

For `delete`, only the deleted item's ID:
```json
{ "id": "<sub-id>", "operation": "delete", "workId": "<id>" }
```

For `agent_role.list.changed`, the fields are `role` / `roleId` instead of `work` / `workId`; for `schedule.list.changed`, `schedule` / `scheduleId`.

`schedule.list.changed` is sent for **every** change the store makes, the run
bookkeeping included — a firing moves `next_run_at`, a run moves `last_run_at`,
a skip or a failure records itself — so a row showing "next run" or "last
failed" never needs a refresh. Its `schedule` is a `ScheduleListItem`, and it is
also sent, as an `update`, when the schedule's latest run changes or is deleted
and when that run's session moves its row — a turn starting, say; the same
triggers the detail follows for its run page. A change to any other run sends
nothing here.

**Detail** (`schedule.detail.changed`) is always whole, like
`work.detail.changed`: `{ "id": "<sub-id>", "schedule": {...}, "runs": {...} }`.
It is sent when the schedule changes (settings or bookkeeping), when one of its
runs is made, changes or is deleted, and when a run's session changes in a way
that moves the run page — a turn starting, say; a session touched without
moving any row sends nothing. A deleted schedule sends nothing here; the
deletion arrives on `schedule.list`.

**Reference counts** (`agent_role.list.changed` only) — a fifth operation, sent
when the number of work items naming a role moves. Always the whole map, which
replaces whatever the client held:
```json
{ "id": "<sub-id>", "operation": "ref_counts", "work_ref_counts": { "<role-id>": 3 } }
```
A role nothing references is absent rather than present as `0`. This arrives on
the agent role list's own channel because the count lives in the work store, not
the role store — the watcher listens to both
([why](../code/subscription-system.md#why-one-channel-carries-two-stores-changes)).

**Full sync** (after event drop):
```json
{ "id": "<sub-id>", "operation": "sync", "works": [...] }
```
`roles` for `agent_role.list`, `schedules` for `schedule.list`. A detail
subscription's sync is simply its whole detail again.

### Backpressure Handling

The event channel has capacity 64. When it's full:

1. The event is dropped and a `dirty` flag (`atomic.Bool`) is set.
2. On the next successfully delivered event, the watcher checks `dirty.Swap(false)`.
3. If dirty was set, instead of sending the incremental change, the watcher sends a **full sync** notification with the complete current list.

This ensures clients always converge to the correct state, even under burst conditions.

`agent_role.list`'s *work* events are the one exception, because they are answered with a whole recomputed map rather than an increment — a dropped one costs nothing and sets no flag ([why](../code/subscription-system.md#why-one-channel-carries-two-stores-changes)).
