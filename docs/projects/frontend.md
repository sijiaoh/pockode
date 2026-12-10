# Frontend Integration

How the Project system is integrated into the React frontend: state management, real-time sync, and UI.

## State Management

### Zustand Stores

Three Zustand stores hold entity state:

| Store | State | File |
|---|---|---|
| `useWorkStore` | `works: WorkListItem[]`, `isLoading`, `error` | `web/src/lib/workStore.ts` |
| `useAgentRoleStore` | `roles: AgentRole[]`, `workRefCounts: Record<string, number>`, `isLoading`, `error` | `web/src/lib/agentRoleStore.ts` |
| `useScheduleStore` | `schedules: ScheduleListItem[]` (each with its latest run's row), `isLoading`, `error` | `web/src/lib/scheduleStore.ts` |

All three expose the same action pattern:

- `set[Items]` — Replace entire list (used for initial load and sync)
- `update[Items]` — Apply a transform function to the list (used for incremental updates)
- `setError` — Set error state
- `reset` — Reset to initial loading state

`useScheduleStore` adds `addCreatedSchedule`, which the create sheet calls with
the `schedule.create` reply and which never replaces a schedule already held.

### RPC Action Creators

Mutation operations are defined as RPC action creators, injected into `wsStore.actions`:

**Work** (`web/src/lib/rpc/work.ts`):
`createWork`, `updateWork`, `deleteWork`, `startWork`, `stopWork`, `reopenWork`

**AgentRole** (`web/src/lib/rpc/agentRole.ts`):
`createAgentRole`, `updateAgentRole`, `deleteAgentRole`, `resetAgentRoleDefaults`

**Schedule** (`web/src/lib/rpc/schedule.ts`):
`createSchedule`, `updateSchedule`, `deleteSchedule`, `runSchedule`

Each creator takes a `getClient` thunk that returns the JSON-RPC requester. The creator calls `requireClient()` to throw if not connected, then delegates to `client.request()`.

### Subscription Wiring in wsStore

`wsStore` (`web/src/lib/wsStore.ts`) owns the WebSocket connection and exposes subscribe/unsubscribe methods:

- `workListSubscribe` / `workListUnsubscribe` — `work.list.*` RPCs, callbacks in `workListWatchCallbacks` map
- `workDetailSubscribe` / `workDetailUnsubscribe` — `work.detail.*` RPCs, callbacks in `workDetailWatchCallbacks` map
- `agentRoleListSubscribe` / `agentRoleListUnsubscribe` — `agent_role.list.*` RPCs, callbacks in `agentRoleListWatchCallbacks` map
- `scheduleListSubscribe` / `scheduleListUnsubscribe` — `schedule.list.*` RPCs, callbacks in `scheduleListWatchCallbacks` map
- `scheduleDetailSubscribe` / `scheduleDetailUnsubscribe` — `schedule.detail.*` RPCs, callbacks in `scheduleDetailWatchCallbacks` map; `scheduleDetailRuns` reads an older page of runs against an open detail subscription, by its id

Incoming notifications are routed by method name in `handleNotification()`:

- `work.list.changed` → dispatches to the callback registered for that subscription ID
- `work.detail.changed` → same pattern
- `agent_role.list.changed`, `schedule.list.changed`, `schedule.detail.changed` → same pattern

wsStore splits its watch callbacks into two groups, mirroring where the server keeps the matching watchers:

- **Worktree-scoped** (file, git, git-diff, session list, session detail, chat messages) — the server tears down these watchers when the connection switches worktree. Which group a callback map belongs to follows the server's watcher, not the hook's `resubscribeOnWorktreeChange` — session detail is worktree-scoped and still does not resubscribe ([why](../code/subscription-system.md#why-sessiondetail-is-worktree-scoped-but-never-resubscribes)).
- **App-level / global** (work list, work detail, agent role list, schedule list, schedule detail, settings, worktree list) — these watchers are Manager-level and keep pushing across worktree switches.

On worktree switch, `switchWorktreeRPC()` calls `clearWorktreeWatchSubscriptions()`, which clears only the worktree-scoped maps. App-level callbacks are deliberately preserved: Work, AgentRole and Schedule subscriptions set `resubscribeOnWorktreeChange: false` (they never resubscribe on switch), so clearing their callbacks would leave the server pushing `work.list.changed` and similar notifications into a connection with no local handler — silently dropping updates.

On WebSocket close, `clearAllWatchSubscriptions()` clears every callback map (including app-level), since the connection and all its server-side subscriptions are gone. When the connection is re-established, `useSubscription` detects the `connected` status change and resubscribes automatically.

## Real-Time Sync

### useSubscription Hook

Every subscription hook here uses the generic `useSubscription` hook (`web/src/hooks/useSubscription.ts`), which manages the full lifecycle:

1. **Subscribe** — On mount (when `enabled && connected`), calls the subscribe function — which registers the callback under the id it generated *before* sending the RPC — and invokes `onSubscribed` with the initial data, replaying anything that arrived in the meantime ([why](../code/subscription-system.md#why-nothing-is-lost-while-a-subscription-is-being-opened))
2. **Receive notifications** — Routes incremental changes through the notification callback
3. **Unsubscribe** — On unmount, disable, or disconnect, unsubscribes and calls `onReset`
4. **Race condition handling** — Uses a generation counter to discard stale responses
5. **Worktree change** — If `resubscribeOnWorktreeChange` is true, invalidates and resubscribes on worktree switch

### Notification Handling

`useWorkSubscription`, `useAgentRoleSubscription` and `useScheduleSubscription` follow the same update pattern:

| Operation | Behavior |
|---|---|
| `sync` | Replace entire store (full snapshot from server) |
| `create` | Append to list; deduplicate if item already exists (race between subscribe and initial fetch) |
| `update` | Replace item by ID |
| `delete` | Remove item by ID |

`useScheduleSubscription` upserts on `create` as well as `update`, since
`addCreatedSchedule` may already hold the item the create sheet made.

`useAgentRoleSubscription` handles one more, `ref_counts`, which replaces
`workRefCounts` wholesale. It is never patched and `sync` never clears it: the
counts belong to the work store and move while no role changes
([why](../code/subscription-system.md#why-one-channel-carries-two-stores-changes)).

## UI Structure

The information architecture of these screens — which work the list holds, how
it is grouped, what a row shows and where creating work lands — is
[project-ui.md](../project-ui.md), and the state vocabulary the rows paint is
[lifecycle-ui.md](../lifecycle-ui.md). This section is what each component is
and what it reads, and it does not restate either.

### Navigation Flow

```
ProjectTab
  ├── "Stories"         → WorkListOverlay
  │                         ├── (tap row)     → WorkDetailOverlay
  │                         │                     ├── (tap task row) → WorkDetailOverlay
  │                         │                     ├── (row chat icon)→ Chat session
  │                         │                     └── "Open Chat"    → Chat session
  │                         ├── (row chat icon)→ Chat session
  │                         └── "New Story"   → CreateStorySheet → WorkDetailOverlay
  ├── "Schedules"       → ScheduleListOverlay
  │                         ├── (tap row)     → ScheduleDetailOverlay
  │                         │                     ├── (tap run row)  → WorkDetailOverlay (job)
  │                         │                     └── (row chat icon)→ Chat session
  │                         └── "New Schedule"→ CreateScheduleSheet → ScheduleDetailOverlay
  └── "Agent Roles"     → AgentRoleListOverlay
                             └── (tap role) → AgentRoleDetailOverlay
```

The schedule screens, and the paths between a run and its schedule, are
[schedule-ui.md §2](../schedule-ui.md#2-routes-and-navigation).

Creating a story always ends on its detail page: `CreateStorySheet` hands
its caller the created `id` and the caller calls the `onOpenWorkDetail` it
already has. No component routes itself — `AppShell` owns every navigation in
this app ([project-ui.md §4](../project-ui.md#4-creating-work-lands-you-on-its-detail-page)).

`ProjectTab` is the sidebar entry point. It renders three buttons that open their respective overlay screens via callbacks (`onOpenWorkList`, `onOpenScheduleList`, `onOpenAgentRoleList`). The tab keeps the name Project — it is the place — while its first entry is `Stories`, the list it opens ([schedule-ui.md §1](../schedule-ui.md#1-the-project-tab)).

The schedule data is app-wide, like the agent roles: `AppShell` mounts `useScheduleSubscription`, which fills `scheduleStore` (every schedule, each with its latest run's row), because the Project tab's dot reads it whichever screen is open. A schedule's detail and its pages of runs are `useScheduleDetailSubscription`, held by the page; the merge of the newest page into what is loaded is `lib/scheduleRuns.ts`.

Opening a work's chat (the `Chat` / `Open Chat` shortcuts) navigates to the session URL of **the work's own worktree** (`/w/<worktree>/s/<sessionId>`), not the currently active one — the list is global across worktrees, so a shortcut may switch worktrees. See [work-system.md](../code/work-system.md#cross-worktree-chat-navigation) for the rationale.

### WorkListOverlay

Activates both `useWorkSubscription` and `useAgentRoleSubscription`.

**What it draws:**

1. A `Current` / `Closed` segmented control under the header and outside the scroll area. The chosen segment is a prop, read from the URL by `AppShell` and written back by tapping ([why](../project-ui.md#5-where-the-segment-lives)); this screen holds none of it. The scroll area is keyed by the segment, so each segment gets a scroller of its own and opens at the top on its first paint rather than inheriting the other's offset ([why](../project-ui.md#21-the-segmented-control))
2. Inside `Current`, four inert sticky group headings — *Stopped*, *Needs you*, *In progress*, *Not running* — whose membership is the single `rowGroup()` function in the file, and whose order is the single `GROUP_ORDER` constant beside it. Every group is sorted `updated_at` newest first by `lib/workOrder.ts`, which is also the order the server cuts both its caps and the archive's pages along. `Closed` is the archive: closed stories, flat, same order, sorted by the server and never re-sorted here
3. Every row is a story drawn by `WorkRow` (below); no task is a row ([why](../project-ui.md#22-which-work-gets-a-row)). The screen draws no row of its own, nothing expands and no group collapses
4. Loading, subscription failure and both empty states are the scroll area's; the segmented control and the bottom bar stay usable through all three
5. A fixed `BottomActionBar` with `New Story`, which opens `CreateStorySheet`

**What the screen resolves for its rows**, because a row is given facts rather
than looking them up: the story's tasks (indexed by `story_id` into a
`Map<string, WorkListItem[]>`), the role name out of
`useRoleNameMap`, and `dateAt={work.updated_at}` — slot 7, the key both
segments are sorted by.

### WorkRow

One work as a row, and the only component that draws one: the project list and
the story detail's Tasks section both render it, so the glyph, the two icon
controls and the meta slots are decided once ([project-ui.md §3](../project-ui.md#3-the-row)).

`WorkRow` owns the row's lifecycle command: `useWorkCommand` is called here
rather than inside `WorkPrimaryAction`, because a failure has to be written
somewhere a glyph has no room for. The button is a pure control given
`{ action, busy, failed, errorId, workTitle }` and an `onActivate` — `workTitle`
because the name it is announced under is the only thing telling two rows'
identical glyphs apart, and `errorId` (the row's `useId`, passed only while
there is a message) because the button describes itself with a line the row
owns. The row renders both things the command can raise: the Stop confirmation,
and the error line that §3 calls line 3. The hook, the four-status table and
`StopConfirm` still live in `WorkPrimaryAction.tsx`, which `WorkDetailOverlay`
imports them from to write its own wider, labelled button — the hook itself
takes no title, because the title belongs to whichever control is being
announced rather than to the command.

The whole row opens the work — the title button covers it with an
`after:inset-0` overlay rather than the row taking an `onClick`, which would be
a second target over the same pixels and two `biome-ignore`s for the a11y rules
that say so. The two trailing controls and the `WorktreeBadge` lift themselves
back above that overlay with `relative z-10`, which is why `WorkListOverlay`'s
sticky group headings are `z-20`: at the same level, a control scrolling under
a heading would be drawn over it.

`WorktreeBadge` marks which worktree the work runs in — the list is global across
worktrees, so the badge is what tells rows apart; work whose worktree can still
change carries none. Whether it is visible is `useWorktreeBadgeVisible(work)`,
exported beside the badge because the meta line has to know whether the slot is
there before it can decide where the separator dots go.

The left edge's hue is `workEdgeClass(work)`, exported from `WorkRow.tsx` for
the schedule list, whose card edge is its latest run's.

Slot 7 is `dateAt`, a timestamp the screen picks rather than a flag: the
stories list passes `updated_at`, a schedule's Runs `created_at` — each the key
its rows are sorted by — and a story's Tasks nothing.

### WorkDetailOverlay

Shows the detail view for a single work item (story, task or job).

**What changes goes above what does not.** It is the list page's rule — what
needs the user comes first ([project-ui.md §2.3](../project-ui.md#23-four-groups-and-why-four))
— applied to one work: a user opens a running work to see where it has got to,
and that is the questions it is asking and the tasks it is moving through, not
the brief they wrote and the role they picked before it started. The rule draws
one line rather than ranking every section: above the Description is what a user
opens a running work for; the Description follows it, in full, because the brief
is what tells whether that progress is right; below it is reference — Steps and
Usage do move, but checking them is not why the page was opened, and Comments
is a log, read from the end it grows at. A task's page is a story's without
Tasks, not an order of its own:

1. **What it belongs to** — `BelongsToLink`, one element for both kinds of parent: a task's story, or a job's schedule (`CalendarClock` and the schedule's title, from `schedule` on the `work.detail` result). A job whose schedule has been deleted gets the muted `Its schedule has been deleted.` instead
2. **Title** — `ui/InlineEditableHeading` (tap the pencil; Enter saves, Escape cancels), the one page-title editor the work, role and schedule pages share. While the work is `active`, its editor carries a "Tell the agent" checkbox ([lifecycle-ui.md §6.2](../lifecycle-ui.md#62-detail-page))
3. **Status** — Read-only `ActivityBadge`, with a `WorktreeBadge` alongside it: the worktree binding isn't editable, but the badge is a link that navigates to that worktree's root (shown for both stories and tasks, since a task detail can be opened directly; hidden while neither the work nor its story has started, because only then can the worktree still change). Under them, the `child`-only wait line ([lifecycle-ui.md §6.2](../lifecycle-ui.md#62-detail-page))
4. **Unanswered questions** — A read-only block, present whenever `pending_questions` is non-empty, with one Answer button into the chat when the work has a session ([lifecycle-ui.md §6.2](../lifecycle-ui.md#62-detail-page))
5. **Tasks** (story only) — The story's child tasks as `WorkRow`s, the one place a story's tasks are listed. There is no control to add one: tasks are created by the story's agent with `task_create`, never by hand ([why](../project-ui.md#4-creating-work-lands-you-on-its-detail-page)). The rows differ from the list's in one slot only: they carry no date, because this list is in creation order and has no sort key to show (docs/project-ui.md §3.1). The heading carries `closed/total` and, whenever any child is `active`, an "{n} active" count — the same count that makes a refused `step_done` legible (docs/lifecycle-ui.md §6.2)
6. **Description** — Inline-editable textarea with Markdown rendering, carrying the same "Tell the agent" checkbox while the work is `active`. A job's carries a muted line saying it is this run's copy of the schedule's prompt. Shown in full in every status: it is the part users read most, and hidden behind one line it would cost a tap every time. The card scrolls wide content (a long code line, a table) sideways itself, since `.code-block` leaves that to an ancestor and the next one up is the whole page
7. **Role** — Inline-editable `RoleSelect` (tap to switch role), offering only roles that take the work's kind. A kept role that no longer takes it gets a muted line under its name rather than an error ([agent-roles-ui.md §8](../agent-roles-ui.md#8-which-kind-of-work-a-role-runs))
8. **Steps** — Step progress indicator showing current step position (if agent role has steps defined). Each step's text renders as Markdown, like the role page's copy of it ([lifecycle-ui.md §6.3](../lifecycle-ui.md#63-steplist))
9. **Usage** — Tokens and cost, this item's own beside the total over it and its tasks, from the same `work.detail` subscription and updating live as its sessions spend ([usage-display-ui.md](../usage-display-ui.md), [aggregation](../code/work-system.md#usage-aggregation))
10. **Comments** — Loaded via `work.detail.subscribe` (real-time), and read-only: the list is the record agents and the engine write about what happened, and nothing here writes or edits one. A comment carries no author field ([data-model.md](data-model.md#comment)), so an edit would leave nothing to tell a user's wording from the agent's — and the next agent to read the story with `work_comment_list` would take the rewrite as its predecessor's report

**Back is what the work belongs to**, worked out once by `backTarget` and handed
to both the header and Delete: a task's story, a job's schedule (or the
schedules list once it is deleted), else the stories list
([schedule-ui.md §2, §7](../schedule-ui.md#7-a-runs-own-page)). So deleting a
task lands on its story, and deleting a job on its schedule.

The page is keyed by work id inside the component (`WorkDetailOverlay` renders
`WorkDetailPage key={workId}`). Moving to a parent or child, or between two
details in history, renders the same element with another id, and a reused page
would carry the last work's scroll position, half-edited brief, open sheet and
error line onto the next one. A notification about the same work keeps the id,
so the reader's place survives it.

**Bottom action bar:**

| Position | Action | Condition |
|---|---|---|
| Left (primary) | **Start/Restart** | `status === "open"` or `"stopped"` |
| Left (primary) | **Stop** | `status === "active"` |
| Left (primary) | **Reopen** | `status === "closed"` |
| Left (primary) | **Open Chat** | `session_id` exists |
| Right (secondary) | **Delete** (icon-only, 44x44px) | `status !== "closed"` |

Every status therefore offers a way forward — `open` starts, `active` stops,
`stopped` restarts, `closed` reopens — so no status leaves the bar empty. Keep it
that way: a status with no button is a work item the user cannot act on at all.

**Which buttons exist is decided by the status, never by the activity.** A button
that appears and disappears as turns settle is a button the user cannot aim at,
which is exactly how a work stuck in a stale live status became unstoppable.
Stop is shown for every `active` work, including one waiting on its subtasks,
one owing the user an answer and one parked on a background task: `active` means the engine is driving it, and Stop
means stop driving it. What a *confirmation* says may read the activity — by then
the user has aimed, and what they are about to lose depends on what is happening
(docs/lifecycle-ui.md §3).

The delete button uses a subtle style (`text-th-text-muted`) to avoid accidental taps, switching to red (`text-th-error`) on hover to confirm intent. Confirmation dialog appears before deletion.

### CreateStorySheet

The one creation form, and it creates stories only: tasks are their story
agent's to create, and `work.create` refuses a `story_id`
([api.md](api.md#method-reference)). A shared `Sheet` holding the two fields the
server requires — title and role — and nothing else: the description is the
brief the agent reads, and its editor is on the page the user is about to land
on.

It reads the agent-role store as **three** states rather than one, because the
subscription is app-wide, starts out loading and returns to loading on every
reconnect: `error` reports the failure, `isLoading` says the roles are still
arriving, and only an empty list that is neither says "No agent roles
registered". Telling a user whose roles are in flight that they have none is the
kind of silent failure the project forbids. A list whose roles all take tasks
only is a fourth state with its own message ("No agent role takes stories.").
The four are drawn by `NoEligibleRoleSheet`, which `CreateScheduleSheet` opens
as too, so the two sheets word them alike.

On failure the sheet stays open with the error under the fields and the typed
title intact; on success it hands the new `id` to `onCreated` and leaves closing
and navigating to the caller. It stays `dismissible={false}` while the request is
in flight, and does not release its submit lock on success — the caller closes
it, and releasing early would allow a second work to be created.

### RoleSelect

The one control for choosing an agent role, used by every place that asks for
one: the Role fields of `CreateStorySheet`, `CreateScheduleSheet` (`workType="job"`)
and the work detail, and the default story role field of `AgentRoleListOverlay`. It reads the roles from
`useAgentRoleStore` itself, so a caller hands it the stored id and an
`onChange` rather than the list. `emptyLabel` adds a `""` choice under that
label — the `Select role...` placeholder while nothing is picked, or the
default story role field's `None`, which is a real answer there. An id with no role behind it is shown as
`Unknown role`, never as some other role
([agent-roles-ui.md §7](../agent-roles-ui.md#7-the-default-story-role-in-words)).
`workType` is required and limits the options to roles that take that kind —
`story` for the create sheet and the list's default story role — keeping a
stored role that does not as the selected option with its suffix (`PM — stories
only`)
([agent-roles-ui.md §8](../agent-roles-ui.md#8-which-kind-of-work-a-role-runs)).

### ScheduleListOverlay

Every schedule, read from the app-wide `scheduleStore`, sorted newest made
first (`compareNewestFirst` in `lib/scheduleRuns.ts`, the server's run order)
and never re-sorted by state
([schedule-ui.md §3](../schedule-ui.md#3-the-schedules-list)). Each card is
`WorkRow`'s card: the title button covers it and opens the detail, and the one
control lifted above it is the enable switch. Line 2 is the period in words
(`PeriodWords`, which adds the schedule's zone label when the device is in
another zone) and `Next in …` (`formatRelativeFuture`) or `Off`; line 3 is the
latest run — a failure, the run's activity, a deleted run, or none. The edge is
error while `last_failure` is set, otherwise `workEdgeClass` of `last_run`.
A one-time schedule that is done (`useIsScheduleDone`, which wraps `isDone`
and re-judges an off one-time the moment its time arrives) shows `Done` where
the switch was and no next run
([schedule-ui.md §6.6](../schedule-ui.md#66-done)).

The switch is `ui/Switch`, a `role="switch"` button sized by `touch-target`. It
sends `schedule.update {enabled}` and moves only when the store does, so it
shows what the server stored; a refusal is the card's last line, which the
switch is described by and which clears on a retry or when the value changes.

`New Schedule` sits in a `BottomActionBar`, usable while the list loads or
fails, and opens `CreateScheduleSheet`, which hands the new id back; the
overlay passes it to `onOpenScheduleDetail` and `AppShell` lands on the detail.

### ScheduleDetailOverlay

One schedule, from `useScheduleDetailSubscription`, keyed by id inside the
component (`ScheduleDetailPage key={scheduleId}`) for the work detail's reason
([schedule-ui.md §4](../schedule-ui.md#4-the-schedule-detail)). Top to bottom:
the title (inline edit), the `Switch` with the next firing (`formatRelativeDay` and
`formatRelativeFuture`) — or, on a done one-time, `Done · Was due …` — at most
one notice (a failed firing, a run going now, a skipped firing, a one-time
that passed while off), **Runs**, then the settings — Prompt, Period
(`PeriodField` behind a pencil; Save sends `period` only when it differs from
the stored one by `samePeriod`, never `time_zone`, and on a done one-time
`enabled: true` beside it as `Save and turn on`), Role (`RoleSelect workType="job"`,
applied on change), Worktree (git repositories only) — and `Delete schedule`
at the end. `Run now` is the bottom bar and stays on the page.

A schedule's own instants — the next firing, a notice's, the empty Runs line's —
are drawn in the schedule's `time_zone` (`formatRelativeDay`'s third argument). When
that is not the device's (`useDeviceTimeZone`, compared with `sameZone` from
`lib/scheduleZone.ts`), they and the list row's period carry `ZoneLabel`, and
the Period section adds the zone line and `Use {city} time`, a confirmed
`schedule.update {id, time_zone}`
([schedule-ui.md §6.5](../schedule-ui.md#65-time-zones)).

The runs are `WorkRow`s unchanged, at `headingLevel={4}` and dated by
`created_at`, so a run is stopped, restarted, reopened and opened exactly as a
story is. The first five show; `Show more runs` reveals twenty more and reads
the next page with `loadMore` once the loaded rows run out.

`Schedule not found` is read off the detail subscription and off the loaded
`scheduleStore` no longer holding the id — the detail subscription sends
nothing on delete, so the store is how a deletion reaches an open page; the
triggers are [schedule-ui.md §4.4](../schedule-ui.md#44-run-now-and-delete). The enable toggle is
`useScheduleEnabledToggle`, shared with the list's switch.

### CreateScheduleSheet

`CreateStorySheet`'s shape with the four fields a schedule cannot run without —
title, prompt, role and period
([schedule-ui.md §5](../schedule-ui.md#5-creating-a-schedule)). The role is
`RoleSelect workType="job"`, preselected by `resolveInitialJobRole`; the period
is `PeriodField`, and the sheet starts its period at `DEFAULT_PERIOD` because the
field reports nothing until it is touched. The worktree is the current URL's,
stated as `Runs in …` rather than asked; the zone is the device's
(`useDeviceTimeZone`), sent as `time_zone` and not shown. Once the form has
been shown it stays through a role reload (a reconnect empties the role
store): swapping to `NoEligibleRoleSheet` would remount `PeriodField` on its default period, so
when the swap does happen — the reload failed — the period goes back to the
default with it. On success the reply is added to `scheduleStore` before
`onCreated`, so the detail page it lands on does not read
the new id as deleted while the list notification is still on its way.

### AgentRoleListOverlay

The architecture of this screen and the detail page below it — what each slot
holds and why the controls sit where they do — is
[agent-roles-ui.md](../agent-roles-ui.md); this section describes the components.

Activates `useAgentRoleSubscription`. At the top of the scroll region, the
default story role `RoleSelect` with a line saying what a new story starts with
(from `resolveInitialRole`, the rule `CreateStorySheet` preselects with). Below
it the roles, grouped under `ListGroupHeading` by what they run — Story, Task,
Job, then roles for any work. Each role is one card, a single button opening the
detail page: name and a `Default` tag, the first line of its prompt
(`lib/markdownExcerpt.ts`), then its engine, step count and how many work items
use it. Deleting has one home, at the bottom of that detail page. Reset to
defaults closes the scroll region; the empty list offers it too.

`New Role` sits in a `BottomActionBar` and opens `CreateAgentRoleSheet` (name
and work type, Tasks preselected; `role_prompt` is empty), which hands the new
id back so the page navigates to its detail.

### AgentRoleDetailOverlay

Shows detail for a single agent role:
- **Name** — Inline-editable, with a read-only summary under it (`Default story
  role` tag, how many work items use it)
- **Runs** — `Stories` / `Tasks` / `Jobs` / `Any`, applied on tap
  (`AgentRoleWorkTypeField`, drawn with `components/ui/ToggleGroup.tsx`, which
  Settings' Session section uses too); making the default story role task-only
  or job-only asks first, because the server clears the default along with it
- **Engine** — Collapsed summary row opening a `ResponsivePanel` with Agent /
  Model / Effort choices (`AgentRoleEngineSelector`)
- **Role Prompt** — Inline-editable textarea with Markdown rendering
- **Steps** — Reorderable list editor
- **Delete** — Confirmation dialog

#### AgentRoleEngineSelector

The summary row and its three-section panel are `components/ui/EngineField.tsx`,
shared with the global defaults in Settings' Session section. It is controlled:
the selected dot follows the value passed in, and the caller supplies the three
`onSelect` callbacks. What goes on the wire differs per caller and so stays out of
the component — a role sends the one field that changed and lets the server clear
the rest ([API](api.md#agent_roleupdate-engine-fields)), while the global defaults
go out as one object and must carry an emptied model and effort with a new agent
([why](../code/agent-integration.md#session-models)). So does what an empty model
means: on a role that sits on the global agent the server fills it in from
Settings, so its Auto row names the inherited value (`From Settings: Opus`)
instead of claiming the CLI decides.

Settings' permission reviewer (`Settings/sections/PermissionReviewerField.tsx`,
[design](../unattended-mode-ui.md#7-settings-the-permission-reviewer)) is a third
caller, with one row — Claude's, the one agent with a reviewer — passing
`agentFixed`: the panel drops its Agent section and keeps Model and Effort,
since a reviewer runs on its main session's agent and there is no agent to
choose. `label` names the row and its panel, and `hideHeading` leaves the
heading to the field's own.

`AgentRoleEngineSelector` is the role-shaped wrapper around it: the
`Follow settings` row that leaves the agent unset, which only a role has
somewhere to defer to, and the inherited descriptions above.

Both callers read the global engine through `hooks/useGlobalEngine.ts`, the
frontend twin of `settings.Settings.Engine` — one page to display it, the other to
tell whether it is on the same agent and therefore inheriting. *Empty agent type
means the built-in default agent* is a rule of the server's that the UI has to
restate to draw an honest row before any write happens; restating it once, in a
hook, is what keeps it from being spelled `?? "claude"` in every panel that asks.

The chat's engine choices stay separate, deliberately: the session panel's
Engine section, whose default content is `Chat/EngineSections.tsx`. It is shaped
around a resolved, possibly running session — an agent locked by activation, a
CLI that restarts on a switch — and the whole section is replaceable through
`chatUIRegistry`'s `EngineSelector`, so `EngineSelectorProps` is an extension
contract. Merging it in would mean a component driven by boolean
switches. What it shares is the presentation of a pick-one list,
`components/ui/ChoiceList.tsx` (`Section`, `ChoiceRow`, `SelectionDot`), so the
touch-target floor and the radio semantics of those rows have one definition
rather than several that drift.

All of them read their options from `agentOptionsStore` and none fetches; the
single fetch is `useAgentOptions`, called once in `AppShell`. Selecting applies
immediately — there is no draft to save — and failures are reported inside the
panel, these pages having no channel outside it.
