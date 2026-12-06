# Pockode Skills

The `pockode-*` skills ship inside the server binary. Pockode maintains them, so
they always match the MCP tools of the server they came with, and a user has
nothing to install or keep up to date. The first one is `pockode-lead`. In
Pockode's chat the user invokes one as `/pockode-<name>`, a
[Pockode command](pockode-commands.md): an ordinary message that the server
only checks, and the CLI expands.

This document covers what the skills say, how they are built, and how the
sessions Pockode starts are given them.

## The source

`server/pockodeskill` holds every built-in skill:

| Export | What it is |
|---|---|
| `Skills()` | Every built-in skill, as `Skill{Name, Summary, Body, NeedsGit}` |
| `Skill.Description()` | The frontmatter description: the shared explicit-use sentence followed by `Summary` |
| `Skill.SKILLMarkdown()` | The skill's whole `SKILL.md` |
| `FS()` | Every skill laid out as a skills directory — `<name>/SKILL.md` — for `os.CopyFS` or reading in place |
| `Prefix` | `pockode-`, the start of every skill's name |

`NeedsGit` is not part of the `SKILL.md`. Only Pockode reads it: the command
palette leaves such a skill out of a project that is not a git repository, and
the server refuses `/<name>` there
([pockode-commands.md](pockode-commands.md#when-the-server-refuses)).

The files are built in memory, not embedded: a skill's body can be rendered from
a template that lives beside the rules it has to stay in step with, which is how
`pockode-lead` stays in step with the work engine (below).

## One format for Claude and Codex

A `SKILL.md` is YAML frontmatter followed by a Markdown body. The frontmatter
carries only `name` and `description`: the two fields both CLIs require and
neither reads differently. The name is the same for every agent —
`pockode-lead`, never `pockode:lead` — lowercase letters, digits and hyphens.

The body never uses `$ARGUMENTS`. Claude would substitute it, but Codex would
leave it literal. Neither needs it: Claude appends the arguments itself when the
body does not mention them, and Codex passes along the message that invoked the
skill. A skill that takes arguments says in its body that whatever came with its
invocation is additional instructions.

## Used only when asked for

Every `pockode-*` skill hands the agent a way of working the user chose to ask
for. The agent must not pick one up because a conversation mentions planning or
splitting work. So every description opens with the same sentence — the agent
uses the skill only when the user names it or explicitly asks for it. The
sentence is `explicitUseOnly` in `server/pockodeskill`, and `Description()`
puts it in front of the `Summary`, so no skill writes its own. It comes first
so that it is the last thing lost should a CLI shorten a long description in
the list the model reads — how long a description Claude keeps there was not
measured, so the order is what is relied on, not a length.

This is a request to the model, not a switch. `disable-model-invocation` (Claude)
and `allow_implicit_invocation: false` (Codex) are deliberately not used: they
would also stop the skill loading when the user names it in plain words rather
than with the CLI's invocation syntax. For the same reason a `Summary` avoids
generic trigger words such as "plan" or "split tasks".

## How a session gets them

Every session Pockode starts with its MCP server is given the skills at launch,
from a directory of Pockode's own: `sessions/<id>/pockode-skills/` in the data
directory. Nothing is written into a CLI profile — the default profile is the
user's own `~/.claude` / `~/.codex` — and `CODEX_HOME` is left alone.

Never writing them into the CLI's own skills directory is deliberate:

- **It is the user's.** A `pockode-*` skill there would show up in every
  session the user starts in a terminal, where Pockode's MCP server — the tools
  the skill drives — is not connected.
- **It would outlive the server.** Files there stay after Pockode is stopped,
  upgraded or uninstalled, and nothing would own removing them.
- **It is shared.** Two Pockode servers of different versions (two checkouts,
  say) using one profile would overwrite each other's skills, and a session
  could be handed the rules of a server that is not the one it talks to.

A launch-time mount has none of these: what a session sees is what the server
that started it ships, and only that session sees it.

`process.Manager` hands `FS()` to every launch as `agent.StartOptions.Skills`,
so the agent packages, which only mount files, do not link the work engine the
skills are rendered from, and their tests use a stand-in. In the `agent`
package, `StartOptions.SkillsRoot` decides which sessions get the skills and
where, and `InstallSkills` writes them.

Every launch rewrites the session's directory with `InstallSkills`, so it always
holds what the running server ships: a skill since removed, an older version of
one, and whatever an agent wrote there are gone. It is per session, not shared, because
Claude gives the agent write access to it: an agent's change reaches no other
session and does not outlive its process.

| CLI | Layout under the root | How it is handed over |
|---|---|---|
| Claude | `.claude/skills/<name>/SKILL.md` | `--add-dir <root>`, beside the attachment store's |
| Codex | `<name>/SKILL.md` | `skills/extraRoots/set {"extraRoots": [<root>]}` on the app-server, after `initialize` and before the thread is opened |

Both were measured (claude 2.1.337, codex-cli 0.172.0) to list the skill by its
own name — `/pockode-lead`, `$pockode-lead`, or the name in plain words — on a
new conversation and on a resumed one; for Codex on a forked thread too. Only
Claude *invokes* it from `/pockode-lead`; Codex needs `$pockode-lead`, so the
Codex session rewrites the one into the other before sending
([pockode-commands.md](pockode-commands.md#how-the-cli-receives-it)).

- **Claude** names a skill after its directory. `--plugin-dir` would have
  prefixed it (`pockode:pockode-lead`), which is why it is `--add-dir`.
- **Codex** has no config key that adds a skill directory, and what
  `skills/extraRoots/set` sets lives in the app-server process alone, so every
  app-server Pockode starts is told again. The method is experimental: when
  Codex refuses it the session starts without the skills and shows a warning
  (`codex_skills_unavailable`) rather than failing. A `/pockode-lead` sent in
  that session still passes the server's check and reaches Codex as a
  `$pockode-lead` that invokes nothing
  ([pockode-commands.md](pockode-commands.md#how-the-cli-receives-it)).

Sessions that get none — `StartOptions.SkillsRoot` is `""` for them, so nothing
is written and no argument or request is added:

- **A session started without the MCP server** (`DisableMCP`). The skills drive
  Pockode's tools, and a skill pointing at tools the session lacks would only
  mislead it.
- **A permission reviewer.** It is kept from everything but its verdict, so
  that what it judges cannot steer it ([unattended-mode.md](unattended-mode.md)).
  It also runs with `--disable-slash-commands`, which was measured to turn off
  an added directory's skills too, so it would get none even if one were mounted.
- **Every one-shot call** — a commit message draft and the like
  ([helper-sessions.md](helper-sessions.md)). It sends one prompt and is
  refused if the agent calls any tool, so a skill could only take it off
  course. These calls are not session launches and are never handed
  `Skills`: Claude's runs with `--disable-slash-commands`, and Codex's
  `codex exec` is never told the root.

## `pockode-lead`

The body is `work.BuildPockodeLeadSkill()`, which renders the
`pockode_lead_skill` template in `server/work/prompts.yaml`. The template has no
placeholders: a skill is written once rather than at each invocation, so it
asks for nothing an invocation would have to fill in.

- **The branch.** The skill tells the agent to read the branch its worktree is
  on with `git branch --show-current`, and — when that prints nothing because
  HEAD is detached — to stop and ask the user before creating any story.
- **The arguments.** They reach the agent through the CLI's own invocation, and
  the skill says that whatever came with it is additional instructions.

The template lives with the work prompts so that it stays in step with the rules
the engine gives the stories it starts.
`TestBuildPockodeLeadSkill_ReadsTheBranchItself` (`server/work/prompt_test.go`)
holds the branch instruction. What the skill tells the agent, and its
[known limitation](pockode-commands.md#known-limitation-the-rules-live-only-in-the-leads-context),
are in [pockode-commands.md](pockode-commands.md#pockode-lead).

## Adding a skill

1. Add an entry to `Skills()` in `server/pockodeskill/pockodeskill.go`. The name
   starts with `pockode-`. `Summary` says what the skill does in one line, without
   generic trigger words; the explicit-use sentence is added for you.
2. Write the body where its knowledge already lives. A body whose rules have
   to stay in step with rules the server gives agents elsewhere is a template
   beside them, as `pockode-lead`'s is beside the work prompts, rather than a
   copy kept apart.
3. Run `go test ./pockodeskill` (from `server/`). It checks every skill's
   frontmatter is valid for both CLIs, opens with the shared sentence and
   holds no placeholder either CLI would leave literal. If the body is rendered
   from a template, also run the tests of the package that owns it (for
   `pockode-lead`, `go test ./work`).
   `go test ./process` holds that every launch is handed exactly `Skills()`.

Set `NeedsGit` if the skill means nothing outside a git repository. Nothing else
is needed for the sessions to get it, or for `/<name>` to work in Pockode's
chat: no CLI-specific code, no mount change, no client change. The directory a
skill is written to is named after `Name`, which is also the name Claude lists
it by, so the name is the same on every agent.
