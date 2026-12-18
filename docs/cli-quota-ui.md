# AI CLI Plan Usage UI

How a user sees, from a phone, how much of each account's plan limits is spent:
how far into each window it is, when the window resets, and whether it is
already used up. One line under each account in Settings → AI CLIs, and a sheet
with the detail.

> **Status:** built — the server's `cli_quota.read`
> ([code/cli-auth.md](code/cli-auth.md#plan-usage)), and the web client's
> formatting, reads, summary line and sheet. This document is their only
> specification.

Related: [cli-profiles-ui.md](cli-profiles-ui.md) — the account rows this adds
a line to, and the `⋯` sheet shape the detail reuses;
[cli-login-ui.md](cli-login-ui.md) — the card, its row box and its states;
[code/cli-auth.md](code/cli-auth.md) — the lock, the budgets and the work
directory the read shares with `cli_auth.status`;
[usage-display-ui.md](usage-display-ui.md) — the progress bar and the 75% / 90%
thresholds; [time-display-ui.md](time-display-ui.md) — how a reset time is
written.

## The rules

**Only what the CLI reported.** A window the CLI did not report is not drawn —
never as 0%. A read that failed is `unavailable`, never "no plan limits": a
failure folded into "nothing to show" tells the user their quota is untouched
exactly when nobody knows. The same reason `cli_auth.status` keeps
`unavailable` apart from `signed_out`
([code/cli-auth.md](code/cli-auth.md#failure-is-its-own-state)).

**Quota belongs to the account.** It is drawn only in the account's row in
Settings → AI CLIs: no section of its own, nothing in the chat header, nothing
in any list. A limit is a fact about one sign-in, and the row is where that
sign-in already lives; anywhere else it would need an account named beside it
to mean anything.

**Read, never pushed.** The quota is read when the section mounts, when the page
becomes visible again and on Refresh — never polled, and not again within a
minute unless the user asks ([How often](#how-often)). The reason is
`cli_auth.status`'s ([code/cli-auth.md](code/cli-auth.md#no-subscription)):
the quota is spent where Pockode cannot see it — a terminal, another project,
another machine signed in to the same account — so a push could only report
this server's share and would read as current when it is not.

**Never touch credentials.** The quota is read only through each CLI's own
interface. Pockode does not open the credential files and does not call the
quota endpoints itself: that would mean holding the tokens, and refreshing them
behind the back of a CLI that refreshes them too.

## The RPC

```
cli_quota.read { agent, profile_id? } -> { quota: CliQuota }
```

`profile_id` means what it means on `cli_auth.*`
([code/cli-auth.md](code/cli-auth.md#the-rpc)): absent is the current account,
`""` is Default, anything else a stored account. Like `cli_auth.status`, the
call does not fail for a read that went wrong — that is `state: "unavailable"`
with the reason — and only a request naming an unknown agent or profile is
refused.

```ts
interface CliQuota {
  state: "ok" | "not_applicable" | "unavailable";
  windows?: QuotaWindow[];  // shortest window first, then scoped ones; only windows the CLI reported
  credits?: { balance?: string; unlimited: boolean };  // Codex only
  workspace_limit?: WorkspaceLimit;  // Codex only; ok
  error?: string;           // unavailable
}

interface WorkspaceLimit {
  kind: "credits" | "usage";  // the workspace's credits ran out / a usage limit the workspace sets was reached
  role: "owner" | "member";   // the signed-in user's place in the workspace: who can lift it
}

interface QuotaWindow {
  duration_mins: number;    // 300 / 10080; the client derives the label from it
  scope?: string;           // model name, e.g. "Opus"; absent for the all-models window
  used_percent: number;     // for display, 0–100, not clamped
  resets_at?: string;       // RFC3339
  reached: boolean;         // decided by the server; the client never infers it from the percentage
}
```

- **`state`** — `ok`: the CLI answered with its limits (`windows` may still be
  empty). `not_applicable`: the account has no plan limits to report — an API
  key, Bedrock, Vertex. `unavailable`: the read failed, with `error` saying why.
- **`windows`** — ordered by the server: the all-models windows from shortest
  to longest, then the scoped ones, so the client draws them in the order given.
  The window's name is not sent: the client writes it from `duration_mins`
  ([below](#formatting)), so the two CLIs' words for the same window cannot
  disagree on screen.
- **`used_percent`** — the figure to show. It is not clamped: a CLI reporting
  more than 100 is shown as reported, as the context bar does
  ([usage-display-ui.md](usage-display-ui.md#the-panel-is-a-list-of-sections)).
- **`reached`** — whether the window is used up. The server decides it from the
  CLI's own signal; the client never compares the percentage with 100, because
  the percentage is not that signal on either CLI (below).
- **`credits`** — Codex's prepaid balance, sent only when it is above zero or
  unlimited; `balance` is the CLI's string, shown as given.
- **`workspace_limit`** — the account is stopped by its business workspace,
  not by a window: the workspace's credits ran out (`kind: "credits"`), or a
  usage limit the workspace sets was reached (`kind: "usage"`). It is a fact
  about the whole account, so it sits on `CliQuota` beside `windows` and no
  window is marked `reached` for it. `role` is not decoration: it is what the
  user can do — an owner can add credits or raise the limit, a member has to
  ask the owner — the split Codex's own messages make. Absent while nothing
  of the kind stops the account. It can come with no window at all: Codex
  said what stops the account, so that is an answer, not the empty one. The
  windows are still sent as read, with their real percentages: they are true,
  and they are what is left once the workspace is unblocked.

The plan's name is not repeated here: it is `account.plan` on
`cli_auth.status`, which the row already shows.

## Claude

**How it is read.** `claude -p --input-format stream-json --output-format
stream-json --verbose`, handed `initialize` and then the control request
`get_usage { skip_behaviors: true }` on stdin, which is then closed: the CLI
answers both and exits on its own, rather than being killed while it may be
writing back a refreshed token. `--strict-mcp-config` keeps the configured MCP
servers from starting and `--no-session-persistence` makes sure no session is
left behind. Measured on 2.1.346: about 2s, and no model call.

**What is read.** Only `rate_limits.limits[]`. Every other field in the answer
is an internal codename and is ignored, so a renamed or removed one changes
nothing.

- `group` gives the duration: `"weekly"` is 10080 minutes, as measured;
  `"session"` is 300 minutes, the 5-hour window, under the name the CLI's own
  schema gives its group ("e.g. 'session' or 'weekly'") — no measured version
  returns one yet. No other name is guessed at: a limit whose `group` the
  server does not know is left out and logged, not drawn under an invented
  duration and not a failure of the whole read — unless every limit is left
  out: limits the CLI reported, none of which can be drawn, are `unavailable`,
  not "no usage limits reported".
- `scope.model.display_name` is `scope`. A limit scoped to something other
  than a model (the schema also has a `surface`) is left out and logged the
  same way, rather than drawn as an all-models window.
- `percent_precise` is `used_percent`.
- `reached` is the integer `percent >= 100`, not `percent_precise`: accounts
  already cut off have been reported with a precise value stuck at 99.x, so the
  precise figure would say "not reached" to a user who cannot send anything.

**Its states.**

| Answer | `state` |
|--------|---------|
| `rate_limits_available: false` — API key, Bedrock, Vertex | `not_applicable` |
| `rate_limits_available: true` with `rate_limits: null` — the CLI failed to fetch its own limits, which users have reported | `unavailable` |
| A response subtype this version does not know, a shape that does not match, the time budget running out | `unavailable`, `error` naming which |
| `rate_limits.limits[]` read — empty, or with at least one limit placed | `ok` |

**An experimental API.** `get_usage` is not a public interface: the SDK names
its method `usage_EXPERIMENTAL_MAY_CHANGE_DO_NOT_RELY_ON_THIS_API_YET`. That is
why every surprise in its answer is `unavailable` with a reason rather than an
error: when it changes, one line in each account row says it could not read
the limits, and nothing else on the card is affected.

## Codex

**How it is read.** A fresh app-server per call, as every Codex auth call does
([code/cli-auth.md](code/cli-auth.md#codex-a-fresh-app-server-per-call)). The
handshake declares `experimentalApi`, then `account/rateLimits/read`. Measured on
codex-cli 0.172.0: about 2s, the app-server's start included.

**What is read.**

- Windows come from the `primary` and `secondary` of every snapshot in
  `rateLimitsByLimitId`. Each is classified by its `windowDurationMins`, never by
  being `primary` or `secondary`: which slot a window is in is not a promise
  about which window it is. A window without a duration is left out and
  logged, as Claude's unknown groups are — and, as there, windows of which
  none has a duration are `unavailable`.
- The `codex` snapshot is the all-models one. Every other key is a model's own
  limit, and its `scope` is the snapshot's `limitName`, else its
  `normalModelSlug`, else the key. A version answering with `rateLimits` alone
  (no `rateLimitsByLimitId`) has that one snapshot, read as `codex`.
- `rateLimitReachedType` is set on a snapshot, not on a window, and says why
  the account is stopped. Its values (the schema's closed enum on 0.172.0)
  divide in two:
  - `rate_limit_reached` — a window is used up. The snapshot's fullest window
    is the reached one (all of them, if they tie at the top). Whether anything
    is reached is Codex's word alone — a window at 100% with no
    `rateLimitReachedType` is shown at 100% and not reached; the percentage
    only says which window it was.
  - `workspace_owner_credits_depleted`, `workspace_member_credits_depleted`,
    `workspace_owner_usage_limit_reached`, `workspace_member_usage_limit_reached`
    — the workspace stopped the account, usually short of 100% on every
    window. These are `workspace_limit` with the `role` and `kind` the name
    carries, and mark no window: marking the fullest one would name a window
    that is not the cause ("5h limit reached" at 30%). The account's limit
    is workspace-wide whichever snapshot carries it; if several carry one,
    the `codex` snapshot's is taken, else the first by key, and any other
    that differs from it is logged.
  - Any other value is a type this server does not know. It still says the
    account is stopped, so it is read as `rate_limit_reached` — the fullest
    window marked — and logged: "a limit is reached" is what the user needs,
    and a new reason should not turn a stopped account into an untouched one.
- `credits` comes from the `codex` snapshot and is sent only when the balance
  is above zero or unlimited: a zero balance on a plan that does not use
  credits is not something to show. A balance that is not a number is not
  shown either.
- Never `not_applicable`: an account without a ChatGPT sign-in is refused the
  read ("codex account authentication required to read rate limits",
  measured), which is a failure like any other — and the client does not ask
  for such an account.

**When it goes wrong.**

- An empty answer — `primary` and `secondary` null in every snapshot — is
  asked again once on the same app-server, a second later and within the time
  budget; still empty, it is `unavailable`. One carrying a workspace limit is
  not empty. An empty answer drawn as "no limits" would be the
  failure-as-nothing the rules forbid.
- A version without the method (before 0.48.0) is `unavailable`, and `error`
  says to update Codex. Codex answers a method it does not know with `-32600`
  "Invalid request: unknown variant …", not JSON-RPC's `-32601` (measured on
  0.172.0), so both are read as "no such method".

## Common to both

- **The lock.** The read runs under the per-profile lock every auth command
  holds ([code/cli-auth.md](code/cli-auth.md#one-command-per-profile-at-a-time)):
  starting the CLI may refresh the OAuth token and write the credentials back,
  which must not race a sign-out of the same account.
- **Time budgets.** Claude 15s, Codex 45s — the status read's budgets
  ([code/cli-auth.md](code/cli-auth.md#timeouts)). The client sends
  `cli_quota.read` on the longer requester `cli_auth.status` uses, so the 20s
  lock wait on top of a slow Codex read still fits inside its timeout.
- **Where it runs.** In the server's work directory, as the status read does
  ([code/cli-auth.md](code/cli-auth.md#where-the-commands-run)): project-level
  settings there can put an API key in front of the sign-in, and the quota read
  has to describe the credentials the sessions actually use.

## Settings → AI CLIs

### The summary line

Every account row that reads *Signed in* gets one more line under its subtitle:
the several-account rows ([cli-profiles-ui.md](cli-profiles-ui.md#several-accounts))
and the one-account card's account row alike.

```
│ ●  Work  Current                              ⋯   │
│    ada@work.example · Max                         │
│    5h 12% · Week 3%                           ›   │  summary line
│ ●  Default                     [ Switch ]     ⋯   │
│    ada@example.com · Pro                          │
│    Week limit reached · resets Mon 09:00      ›   │  text-th-error
│ ●  Team                        [ Switch ]     ⋯   │
│    ada@corp.example · Business                    │
│    Workspace out of credits                   ›   │  text-th-error
```

- **What it says.** The all-models windows, in the server's order, short names
  and whole percentages: `5h 12% · Week 3%`. A scoped window joins them only at
  75% or more, or when reached — `Week (Opus) 81%` — so a plan with several
  models does not push the line past a phone's width while nothing is close.
  A CLI that reports only scoped windows, none of them close, still gets
  them all rather than an empty line.
- **A workspace limit comes first.** When `workspace_limit` is sent, the line
  is its title alone ([below](#formatting)) — `Workspace out of credits`,
  `Workspace usage limit reached` — in `text-th-error`, with no reset time:
  Codex gives none, and nothing lifts it but the workspace. It wins over a
  reached window by the same rule that picks among those: the stop with no
  known end is the one that says when the account is back. The role's advice
  is left to the sheet; on the line it would push past a phone's width.
- **Then a reached window.** When any window is reached, the line is
  that window alone: `<window> limit reached · resets <time>`, in
  `text-th-error`. With several reached, an all-models window wins over a scoped
  one, and among them the one that resets last — that is when the account can
  be used again; a reached window with no reset time counts as resetting
  last, since nothing says the account is back before it.
- **It opens the detail.** The line is a button, the whole line its hit area
  (`min-h-9`, `min-h-11` on a coarse pointer — a control that writes its own
  height meets both floors, [responsive-ui.md](responsive-ui.md)), with a
  `ChevronRight`; its accessible name is the line's text plus "Plan usage
  details" — "Work plan usage details" in the several-account list, where two
  rows can carry the same words, as each row's buttons name their account.
  The skeleton sits in the same box, so the row does not change height when
  the read lands.
- `text-xs`, `tabular-nums`, `truncate`. Colour is the reached state's only;
  the warning token does not reach text contrast on the light theme
  ([cli-login-ui.md](cli-login-ui.md#where-status-lives-settings--ai-clis)),
  so the thresholds are drawn on the bars in the detail, not on this text.

### The detail sheet

A `Sheet` titled with the CLI and the account — "Claude · Work", the account
menu's shape ([cli-profiles-ui.md](cli-profiles-ui.md#the-accounts-menu-)); the
one-account card, which names no account, titles it "Claude".

```
┌───────────────────────────────────────────────────┐
│ Claude · Work                                  ✕  │
│                                                   │
│ 5-hour                                       12%  │
│ ▓▓░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░  │
│ Resets in 2h 18m                                  │
│                                                   │
│ Weekly                                        3%  │
│ ░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░  │
│ Resets Mon 09:00                                  │
│                                                   │
│ Weekly · Opus                                81%  │
│ ▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓░░░░░░░░░  │
│ Resets Mon 09:00                                  │
│                                                   │
│ Credits                                      120  │  Codex, when sent
│                                                   │
│ Updated 2m ago                         ↻ Refresh  │
└───────────────────────────────────────────────────┘
```

- **A workspace limit** is the first block, above the windows, when sent:

  ```
  │ Workspace out of credits                          │  text-th-error
  │ Ask your workspace owner to add credits.          │  text-th-text-muted
  │                                                   │
  │ 5-hour                                       31%  │  the windows as usual
  ```

  The title in `text-th-error`, then the role's advice in
  `text-th-text-muted`, `text-xs`. No bar, no figure: Codex reports neither
  for it. The windows under it are drawn as ever — figure, bar, thresholds,
  reset — and none says "Limit reached" for it, so the sheet shows both what
  stops the account and how much of each window is left for when it is
  lifted.
- **One block per window**, in the server's order: the name and the percentage
  on one row, the bar, then the reset time in `text-th-text-muted`. A reached
  window says "Limit reached · resets …" there instead, in `text-th-error`.
- **The bar** is the context bar of
  [usage-display-ui.md](usage-display-ui.md#the-panel-is-a-list-of-sections),
  written the same way: `h-1.5 w-full rounded-full bg-th-bg-tertiary` with an
  inner fill, `role="progressbar"`, `aria-valuemin/max/now`, an
  `aria-valuetext` of "12% used, resets in 2h 18m". Its fill saturates at full
  width while the figure goes on past 100%, and `aria-valuemax` grows with an
  overshooting value, for the reasons given there.
- **Credits** — Codex only, when the server sends them: the balance as given,
  or "Unlimited".
- **The footer** — "Updated 2m ago" (`formatRelativeDate` of when this page
  received the read) and **Refresh**, which reads this account again; while it
  runs the blocks stay and the button shows a spinner.
- **Nothing to draw** — `ok` with no windows says "No usage limits reported."
  (not under a workspace limit, where it would read as nothing stopping the
  account), `not_applicable` "This account has no plan usage limits to
  report.", and `unavailable` "Couldn't read usage limits" with the error
  under it; the footer's button is then **Retry**.

### Formatting

- **Window names come from `duration_mins`.** 300 is `5h` in the summary and
  `5-hour` in the detail; 10080 is `Week` and `Weekly`. Any other duration gets
  the general form: whole days as `3d` / `3-day`, whole hours as `2h` /
  `2-hour`, otherwise minutes as `90m` / `90-minute`. A scoped window adds its
  model: `Week (Opus)` in the summary, `Weekly · Opus` in the detail. The words
  live in one place, beside the type, so the line and the sheet cannot drift.
- **Workspace limit words** come from `kind` and `role`:

  | `kind` | Title (line and sheet) | `role: "owner"` advice | `role: "member"` advice |
  |--------|------------------------|------------------------|-------------------------|
  | `credits` | `Workspace out of credits` | `Add credits to the workspace to continue.` | `Ask your workspace owner to add credits.` |
  | `usage` | `Workspace usage limit reached` | `Raise the workspace's usage limit to continue.` | `Ask your workspace owner to raise your limit.` |

  They say what Codex's own messages say, without naming Codex — the
  contract is the CLI's to fill — and without a link: Pockode does not know
  the workspace's admin page and does not guess one. They live in one place,
  beside the summary line that uses the title.
- **Percentages** are whole numbers, rounded down: a figure that rounds up to
  `100%` on a window that is not reached would contradict the line beside it.
- **Thresholds** are usage-display-ui's: the bar's fill is `th-accent` below
  75%, `th-warning` at 75–89%, `th-error` at 90% and above, and `th-error` on a
  reached window whatever its figure — read on the whole percentage shown, so
  the colour and the figure beside it change together. Colour is never the
  only carrier — the percentage and the "Limit reached" words say the same
  thing.
- **Reset times** follow [time-display-ui.md](time-display-ui.md): within 24
  hours, the time left, `in 2h 18m` (`in 45m` under an hour), rounded up to
  the minute so a user who waits that long finds it reset; further out, the
  weekday and the time on the device's clock, `Mon 09:00`. No window resets
  more than a week ahead, so the weekday names the day without a date. Both are new
  shapes and go into the modules that rule names — the duration into
  `utils/relativeTime.ts`, the weekday-and-time into `utils/dateTime.ts` — not
  into the call site. A missing `resets_at` leaves the reset words out.
- **Numbers** are `tabular-nums`, in the line and in the sheet.
- **Where it lives.** The names are `quotaWindowName` beside the RPC types in
  `web/src/types/cliQuota.ts`; the percentage, the threshold level, the reset
  time, the workspace limit's words and the summary line are
  `web/src/utils/cliQuota.ts`; the thresholds themselves are
  `web/src/utils/usageThreshold.ts`, which the context bar reads too. The reads are `web/src/lib/cliQuotaStore.ts`: `useCliQuota(agent,
  profileId)` is an account's last read (absent before the first — the
  skeleton; `reading` beside a held `quota` — a re-read that keeps it;
  `receivedAt` — the "Updated" time), and `cliQuotaActions.readQuota` is the
  sheet's Refresh and Retry. What follows the sign-in reads is the card that
  draws the accounts, `Settings/sections/CliStatusCard.tsx`: it listens to
  `cliLoginStore`'s `onSignInRead` — every read the store takes, an unchanged
  one included — keeps those its layout draws (`drawsQuotaFrom`, [Each layout
  follows the read it draws](#when-it-is-read)) and hands each to
  `cliQuotaActions.followSignIn`, which reads, reuses or drops. The section
  calls `cliQuotaActions.forgetUnlisted` with each profile list, since an
  account removed has no row left to drop its read. The line and
  the sheet are `Settings/sections/CliQuotaLine.tsx`, put under a row through
  `CliRow`'s `below`: `CliAccountRow` passes it in its *Signed in* state (not
  while updating), `CliProfileRow` when asked to with `showQuota` — Settings'
  list does, the chat's switch sheet does not — and the row reads *Signed in*
  as itself rather than under a wait.

### The states

| Situation | Summary line |
|-----------|--------------|
| Reading | A skeleton bar. Reserved only for accounts read as *Signed in*, so the row's height does not jump when the answer lands |
| `ok` with no windows | `No usage limits reported` |
| `ok` with `workspace_limit` | Its title, in `text-th-error` — whatever the windows say |
| `not_applicable` | `No plan usage limits` |
| `unavailable` | `Couldn't read usage limits`; the detail shows the error under the same words, and **Retry** |
| Not signed in, managed outside Pockode, not installed, being updated or installed, signing in, sign-in status unavailable | No line, and no request |

A re-read — Refresh, the page coming back, a switch, when it reads at all
([How often](#how-often)) — keeps the line it has until the answer arrives;
only an account with nothing read yet shows the skeleton. An `unavailable`
answer to a re-read replaces the line: a stale percentage shown as if current
is the failure the rules forbid.

### When it is read

- **Right after the account reads *Signed in*.** The status read decides
  whether there is anything to ask: a quota read for an account that is signed
  out, external or updating would start a CLI to learn nothing.
- **One request per account**, sent together, each row filled when its own
  answer lands — the same reason accounts are inspected one by one
  ([cli-profiles-ui.md](cli-profiles-ui.md#the-rules)): a slow Codex read must
  not hold up a fast Claude one.
- **Again** when the page becomes visible, on the section's Refresh and after
  a switch — each of which reads the sign-in state again, and the quota follows
  it — and on the sheet's Refresh or Retry, which read that one account's quota
  alone. All but the two Refreshes and Retry reuse a read under a minute old
  ([How often](#how-often)).
- Each request names its account explicitly, as every call from an account row
  does ([cli-profiles-ui.md](cli-profiles-ui.md#implementation-notes)), so an
  answer cannot land on a different account after a switch elsewhere. The newest
  read per account wins, as for inspections.
- **Only while the section is open.** The reads follow the sign-in reads only
  while Settings → AI CLIs is mounted — the card listening to them is drawn
  nowhere else: the chat reads sign-in status too, and a quota read there would
  start a CLI for a line nobody sees.
- **Each layout follows the read it draws.** The one-account card follows the
  CLI's status; the several-account list follows each row's inspection. The
  list's current account is read both ways on Refresh, often seconds apart,
  so there the CLI's status counts only when it names another account than
  before — a switch, which re-reads nothing else. A read still out for an
  account is as fresh as a new one, so none is added.
- **What was read is dropped** when the account reads signed out, managed
  outside Pockode or not installed, when a sign-in read names another email
  than the one it was read under, and when the account leaves the list. Signed
  in again, perhaps as someone else, the row starts from the skeleton rather
  than from the last sign-in's figures. A sign-in status that is unavailable,
  updating or signing in leaves it in place: the row hides the line then, and
  the next *Signed in* reads it again.

### How often

Every quota read starts a CLI, and the CLI asks its provider's usage endpoint,
which rate-limits: Claude's `get_usage` answers `rate_limits: null` once
claude.ai has answered it 429, and the row then reads *Couldn't read usage
limits*. A phone triggers the page-comes-back read every time the user flicks
back from another app, once per signed-in account, so the reads are limited:

- **A read under a minute old answers for the account.** When a sign-in read
  lands for an account whose quota was read less than `QUOTA_REUSE_MS`
  (60 seconds) ago, no request is sent and the held read stays, its "Updated"
  time saying how old it is. This covers the section mounting again, the page
  coming back, and a switch for every account whose email it leaves as it
  was. A minute because the windows run from five hours to a week: a figure
  a minute old is not misleading beside its age, while app-switching on a
  phone happens well inside it. A read that seems to have landed in the
  future — the device's clock set back since — is not reused: it would
  otherwise stand in until the clock caught up.
- **Refresh and Retry always read.** The section's Refresh expires every held
  read (`cliQuotaActions.expireAll`) before reading the sign-ins again, so each
  account's quota follows them as on first mount; the sheet's Refresh and Retry
  call `readQuota`, which never reuses. The user asked: answering with a held
  read would be the button doing nothing.
- **A failure is never reused.** An `unavailable` read is read again on the
  next trigger: what failed may have passed — a sign-in that was running, a
  rate limit — and holding it would hide figures the next read can show.
- **The other rules still come first.** A sign-in read naming another email
  drops the held read and reads anew whatever its age; a signed-out account has
  nothing held to reuse.

**Why the client and not the server.** The client is the only side that knows
which re-reads the user asked for: on the server, a Refresh and a page coming
back are the same `cli_quota.read`, and telling them apart would need a flag on
the RPC carrying exactly what the client already knows. The client also already
ties each held read to the email it was read under and drops it on a switch or
a sign-out, while a server cache keyed by profile could not see an account
changed in a terminal and would answer with another account's figures. What the
client cannot cover is two pages reading the same account — a phone and a
laptop, or two tabs — each within its own minute; that is two reads where the
server could make one, but not the burst a phone switching apps makes, which
is what ran into the rate limit.

## TODO

- **Claude's 5-hour window.** `get_usage` on 2.1.325–2.1.346 does not return
  `five_hour` (nor a `session` row in `limits[]`), so only the weekly limits
  can be shown for now. The server already maps `session` to 300 minutes, so
  when the CLI returns it again it appears with no change; if it comes back
  under another `group`, mapping that is the one change needed. The client
  already names a 300-minute window and places it first.
- **Times that do not advance.** "in 2h 18m" on the line and in the sheet,
  and the sheet's "Updated 2m ago", are written when the row renders and stay
  until something re-renders it — a read landing, the page coming back,
  Refresh — as every age and wait on the web is (a schedule's `in 5h`, an
  update's `Checked 4m ago`); only second-by-second countdowns tick. A page
  left open shows a reset time that has drifted; a shared clock to re-render
  on, if one is added, belongs in [time-display-ui.md](time-display-ui.md),
  not here.
- **`get_usage` leaving experimental.** When it is published under a stable
  name, follow it. Until then every surprise in it is `unavailable`, which costs
  one line per account and never the row.
- **Live updates from a running session.** Claude's `rate_limit_event` differs
  between versions, and Codex's `account/rateLimits/updated` sends only what
  changed. Doing it needs a store holding the quota per account, which those
  events update and the rows read — never quota read back out of a chat record
  ("Events are events, state is state", [AGENTS.md](../AGENTS.md)).
- **The quota in the chat's usage-limit notice.** Depends on the previous item.
- **Codex's free limit reset.** Neither showing nor using it, for now.
- **Claude's extra usage and overage billing.**
- **web-cluster.** It has no AI CLIs section
  ([cli-login-ui.md](cli-login-ui.md#cluster)).
