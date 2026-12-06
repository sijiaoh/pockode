# Pockode Commands

A Pockode command is `/pockode-<name>`: a message that invokes one of the
[`pockode-*` skills](pockode-skills.md) built into the server binary. The first
one is `/pockode-lead [instructions]`: once the user and the agent have agreed
in a chat on what to build, it hands that agent the lead, and the agent drives
the work through Pockode stories.

Commands exist because users kept sending the same instructions by hand — how to
split work into stories, how to start them, what to leave alone — and a prompt
typed from memory drifts each time. A skill that Pockode maintains is the same
every time, and it means the same thing to every agent: Claude and Codex read
one `SKILL.md`.

Pockode does not expand a command itself. The message is an ordinary user
message, sent as typed; the CLI finds the skill by its name and loads it. What
Pockode adds is around the send: it refuses a name it does not ship before the
agent sees it, and the command palette offers the skills it does.

## The prefix is Pockode's

Every message that starts with `/pockode-` belongs to Pockode. A name that is
one of the skills is sent on. Any other name is refused with the list of
available commands, and never reaches the agent. Owning the whole prefix buys
two things:

- A typo such as `/pockode-laed` cannot reach the agent as a prompt, where the
  agent would try to guess what it meant.
- A user's own command or skill cannot hide one that Pockode adds later,
  because no name under the prefix was ever the user's to take.

There is deliberately no short alias like `/p-lead`. A prefix that short would
collide with commands users write for themselves.

Only a message that *starts* with the prefix counts, since that is the only
place a CLI reads a slash command. The name runs up to the first whitespace —
Go's `unicode.IsSpace`, the same reading the server's check and the Codex
rewrite ([below](#how-the-cli-receives-it)) both use. Everything after it is
the skill's arguments, which reach the agent as part of the message.

## Where it is checked

The check is on the server, in the `chat.message` handler
(`server/ws/rpc_chat.go`, `command.CheckPockode`), not in the client, so every
client gets the same answer, and the list of names is the one the server
ships. It runs before anything is sent, so a refused command leaves no trace:
nothing is written to history, nothing reaches the agent, no question is
resolved, and the command palette does not record it as used.

A command only invokes a skill. It never acts on the server. When a skill
needs something done, it tells the agent to do it through MCP. This keeps a
command's meaning the same for every agent, and keeps anything the agent does
on the ordinary, visible path.

## How the CLI receives it

The message the CLI receives is what the user typed:

- **Claude** expands `/pockode-lead args` natively from the skills directory it
  was given at launch ([pockode-skills.md](pockode-skills.md#how-a-session-gets-them)),
  and hands the skill the arguments.
- **Codex** invokes a skill by `$<name>`, not `/<name>`. Measured on
  codex-cli 0.172.0 with the skill mounted through `skills/extraRoots/set`:
  `$name args` in a turn's text has app-server put the skill's body in front of
  the model; `/name args` is only text to it — the model may read the
  `SKILL.md` itself with a shell command, which in Pockode waits on the user's
  approval, or may not; a `{"type":"skill"}` input item beside the text did no
  better. So the Codex session's `SendMessage` rewrites a leading `/<name>` to
  `$<name>`, arguments kept, when `<name>` is a skill that session was given
  (`skillMention`, `server/agent/codex/skills.go`). Only the text handed to
  Codex changes; the record keeps what the user typed, so the user types
  `/pockode-lead` whichever agent the session runs.

A session that was not given the skills — Codex refused `skills/extraRoots/set`
and the session warned `codex_skills_unavailable`, or the session runs without
Pockode's MCP server — still passes the check, since the check knows only the
names Pockode ships. The command then reaches the agent as text that invokes
nothing. Before commands were skills, the server's expansion made the command
work even there; this is the cost of letting the CLI load it.

## What is recorded

A command message is **the user's message**, and nothing else: its `content` is
what the user typed, its `origin` is the user's (empty), so it can be forked,
and the work engine takes it as a user message (`HandleUserMessage`) like any
other. See [agent-event.md](agent-event.md#message-origin-user-vs-system). The
skill's body is not in the record; it is in the CLI's own context, as the CLI
loaded it.

Records written while the server still expanded commands carry a `command`
field (`{name, args?}`) beside a `content` holding the expanded prompt. The
field is no longer read: such a line decodes as a plain user message whose
content is the prompt the agent read then. There is no migration
(`TestDecodeRecord_ReadsAMessageExpandedFromACommand`, `server/agent`).

## How it is drawn

A command message is an ordinary user bubble showing what was typed, from the
first frame of the local echo to the record that replaces it. An old record's
bubble shows the expanded prompt it holds.

Reusing the message — a fork's draft, the fork sheet's quote, *Send again*,
restoring a discarded message — gives back its `content`, which for a new
message is `/name args` as typed, so the command runs again rather than a copy
of the skill. An old record gives back the expanded prompt it holds, and is
reused as the plain message it now is. A command runs only when it starts the
message, so restoring a discarded one keeps its guard: it is restored on its
own from its message's `…` menu, and only into an empty input
([discarded-messages-ui.md](discarded-messages-ui.md)). The web client tells a
command by its prefix alone (`invokesPockodeSkill`,
`web/src/utils/pockodeCommand.ts`); whether the name is a skill is the
server's to say.

## The command palette

`command.list` returns Pockode's skills beside the CLI's builtins and the user's
custom commands. Each entry has `isBuiltin` and `isPockode`, and at most one of
them is true — neither means a custom command. A Pockode entry carries the
skill's `Summary` as its `description` — the same sentence its `SKILL.md`
describes it with, minus the explicit-use opener. The palette shows a `Pockode`
chip and the description on a second line. Custom commands keep their
`(custom)` mark, and builtins look as they always did.

Order (`command.Store.List`):

1. Recently used commands of every kind, newest first
2. Pockode commands not yet used
3. Builtins not yet used

A recently used name under the prefix that is no longer a Pockode skill — one
sent before the prefix was reserved, or a skill since removed — is left out.
So is a skill that needs git (`NeedsGit`), recently used or not, in a project
that is not a git repository ([below](#when-the-server-refuses)). Offering
either would only lead to an error. Because the list depends on whether the
project is a repository, the client drops its cached copy when that answer
changes ([frontend-state.md](code/frontend-state.md#store-patterns)); otherwise
a `git init` would leave `/pockode-lead` missing from the palette until the
next send.

Recording happens **only after the message has reached the agent**, for every
slash command. A command that was refused, or a send that failed because the
session was gone or the turn was waiting on a request, was not used, and would
otherwise rise to the top of the palette. The client's cached `command.list` is
dropped at the same point — when the send is accepted, not when Send is pressed
— so a list fetched while the send is still in flight is not kept.

## When the server refuses

The command's own refusals are `-32602` (`CodeInvalidParams`), and each message
is written to be shown to the user as-is:

| Case | Message |
|---|---|
| Unknown name | `Unknown Pockode command "/pockode-foo". Available: /pockode-lead` — only the commands the project could run, as the palette lists them; with none, the `Available:` part is left off |
| A skill that needs git, in a project that is not a git repository | ``/pockode-lead needs a git repository. Ask the AI to run `git init`, then send it again.`` |
| Sent together with `answering` | `Answers are sent on their own: the message the agent reads is written from them. Send the answers first, then the rest as a message of its own. If you did not type anything beside them, reload the page — this client is out of date.` |

The last is not the command's own: the server refuses any content beside
answers, since the message the agent reads is written by the server from the
answers, so the content has nowhere to go, and which of the two the user meant
is not the server's to guess. The web client cannot produce this case — the
answer panel sends empty content — so the check protects the server from other
clients and from a stale page.

Whether the project is a repository is the worktree registry's answer, the
same one the client hides its git UI on ([git.md](git.md#projects-without-a-repository)),
so "git is missing" lands in that refusal too: the registry counts a git that
cannot run as no repository. The palette leaves such a command out, so the
refusal is what answers one typed by hand or resent from a draft.

A detached HEAD is not refused. The server no longer reads the branch; the
`pockode-lead` skill reads it itself and, when HEAD is detached, stops and asks
the user which branch to work on ([below](#pockode-lead)).

A command can still be refused by the send itself, like any message: no such
session, a turn holding a permission request open, and the rest of the client
errors `replyErrorForChat` maps. Those are `-32602` too, and they too mean that
nothing reached the agent.

On the client, **only a `-32602` refusal takes the echo back**
(`isInvalidParamsRejection`), and only for a message that may be refused — one
that starts with the prefix, or carries files. The echo and its reply
placeholder are removed, `sendUserMessage` throws, and `ChatPanel.handleSend`:

- puts what was typed back into the input of the session it was sent from,
  unless the user has already started typing something new there;
- shows the server's reason in `ComposerErrorBar`, above the composer, and only
  while that same session is on screen. A refusal that arrives after the user
  has switched sessions is not shown in the wrong conversation;
- does not use a refused command to name a new session. Only a command the
  server accepted becomes the title, so a typo is not left behind as one.

Any other failure — a timeout, a dropped connection — takes the ordinary path.
The bubble stays, and the placeholder under it says the send failed. In that
case the server may already have given the command to the agent, and handing
the draft back would invite running `/pockode-lead` twice.

## `/pockode-lead`

Where the skill's body comes from, and how it gets the branch and the
arguments, is in [pockode-skills.md](pockode-skills.md#pockode-lead). It is
fixed in code. Users cannot edit it.

What the agent is told, in short: read the branch the chat's worktree is on
with `git branch --show-current` — the branch finished stories are merged into
— and stop and ask the user if HEAD is detached; split the agreed work into
stories sized as single units; create each with a role from `agent_role_list`
filtered to `work_type` `story`; start each with `story_start`, with `watch`
set and a new worktree; leave the stories' tasks alone; do not edit or comment
on a story once it has started; answer a story's questions when the discussion
or the project settles them, and otherwise leave them, since the user is
already being asked; merge each closed story into the branch; release with
`story_unwatch` a story it no longer needs to follow before it closes —
dropped, or taken over by the user — finding its watches through
`story_list`'s `watched` if it has lost track; report when all are merged. The
template itself is the source of truth, and this summary does not replace it.

**Rule 5 is temporary.** A running story is not told when its title or body
changes or a comment is added, so the rule forbids doing either. A TODO next to
the template says to remove it once a running story is notified of such
changes.

### Known limitation: the rules live only in the lead's context

The lead's rules are in its context only, where the CLI loaded the skill. The
messages that wake the lead later — a watched story closed, stopped, asked a
question, or stopped asking one (the `watched_story_*` subtypes, see
[code/work-system.md](code/work-system.md#a-storys-watcher)) — say what
happened and how to act on that one event. They do not repeat the lead's rules.

So a lead that loses its context can forget how to lead. This happens when the
conversation is compacted, or when the session could not be resumed and a new
one was started in its place. It may then merge without judgement, re-review
work in detail, or start implementing the rest itself.

The skill is still mounted in every session Pockode starts with its MCP
server, a resumed or replacement one included, so the rules are one load away.
**The workaround is for the user to send `/pockode-lead` again, or to ask the
agent to reload the `pockode-lead` skill**, in the same chat. The rules come
back, and the discussion still in context — or restated in the arguments —
says what is left to do. This is accepted for now and not handled in code.

## Adding a command

A command is a skill: add one as [pockode-skills.md](pockode-skills.md#adding-a-skill)
says, with a name under the prefix, and `NeedsGit` if it means nothing
outside a git repository.

Nothing else changes, on the server or the client. The check and the palette
read `pockodeskill.Skills()`, the Codex rewrite reads the skills its session was
given, and the client learns the names from `command.list`.

The prefix is defined once on each side — `PockodePrefix` in
`server/command/pockode.go` (which is `pockodeskill.Prefix`),
`POCKODE_COMMAND_PREFIX` in `web/src/utils/pockodeCommand.ts` — and each names
the other.

## Where it lives

| Concern | Path |
|---|---|
| The skills, `NeedsGit` | `server/pockodeskill/pockodeskill.go` |
| The check and its refusals | `server/command/pockode.go` (`CheckPockode`) |
| Palette order and recording | `server/command/store.go`, `server/ws/rpc_chat.go` (`recordCommandIfSlash`) |
| Checking before the send, replying | `server/ws/rpc_chat.go` (`handleMessage`) |
| Codex's `$<name>` rewrite | `server/agent/codex/skills.go` (`skillMention`) |
| `pockode-lead`'s body | `server/work/prompts.yaml` (`pockode_lead_skill`), `server/work/prompt.go` |
| Client prefix | `web/src/utils/pockodeCommand.ts` |
| Echo, reply, take-back | `web/src/hooks/useChatMessages.ts`, `web/src/lib/rpc/chat.ts` |
| Refusal UI | `web/src/components/Chat/ChatPanel.tsx` (`ComposerErrorBar`) |
| Palette | `web/src/components/Chat/CommandPalette.tsx` |
