# Pockode Concept

Pockode is a mobile-first development platform where AI agents do the coding and users direct the work through natural language.

## The Problem

Traditional IDEs assume a keyboard-and-mouse workflow. On a phone, typing code is painful — small screens, no keyboard shortcuts, no multi-cursor. But reading code, reviewing diffs, and describing what you want in words? That works fine on a phone.

## The Approach

**AI edits, you direct.** Instead of fighting a tiny editor, you talk to AI agents that write and modify code on your behalf. Manual editing exists as a fallback, not the primary workflow.

This flips the traditional IDE model:

```
Traditional:  Human writes code  →  AI assists (autocomplete, suggestions)
Pockode:      Human directs work →  AI writes code  →  Human reviews
```

## Architecture

The system runs as a **local server on the user's PC**, accessed from a phone through a relay that handles NAT traversal:

```
Phone (React SPA) ──► Relay Server ──► User's PC (Go server) ──► AI CLI
```

The Go server spawns AI CLI processes (Claude Code, Codex) as subprocesses, streaming their JSON output back to the frontend over WebSocket JSON-RPC 2.0. No SDK bindings — just process management and stream parsing. This keeps AI integration loosely coupled: adding a new AI backend means implementing a process adapter, not integrating an SDK.

Infrastructure docs: [lifecycle.md](lifecycle.md) (what a process, a session and a work each own, and how long each of them lives — the entry point for all three), [websocket-rpc-design.md](websocket-rpc-design.md) (RPC layer), [relay.md](relay.md) (NAT traversal), [port-preview.md](port-preview.md) (opening any port on the PC from the phone through the relay — the address, logging in, and what does not work), [cluster.md](cluster.md) (multi-project node orchestration), [cluster-ui.md](cluster-ui.md) (why the cluster panel is shaped the way it is), [agent-event.md](agent-event.md) (event stream), [watcher.md](watcher.md) (real-time subscriptions), [platforms.md](platforms.md) (which binaries ship, and what Windows needs installed alongside one).

Feature docs: [agent-chat.md](agent-chat.md) (chat), [lifecycle-ui.md](lifecycle-ui.md) (how the three lifecycles are drawn — one derived activity, the attention strip, the second dimension of unanswered questions, and which buttons exist when), [project-ui.md](project-ui.md) (the project page's information architecture — the two segments, the four groups, which work gets a row, and where creating work lands), [agent-roles-ui.md](agent-roles-ui.md) (the agent-role screens — what a row says about a role, where deleting lives, and the footer that owns the default role), [schedule-ui.md](schedule-ui.md) (the schedule screens — the list, the detail page and its runs, the period input and its time zones, and the way from a job run back to its schedule), [answering-ui.md](answering-ui.md) (how a user answers the questions an agent asks — the drawer that shows itself on the bottom of the conversation without taking it off the screen, the strip above the composer, and why the card in the stream is only a record), [session-fork-ui.md](session-fork-ui.md) (branching a new session off a chosen message), [unattended-mode.md](unattended-mode.md) (the `unattended` session mode — YOLO plus a permission reviewer session answering what YOLO still asks — and the server contract the frontend builds on), [unattended-mode-ui.md](unattended-mode-ui.md) (how the web app draws it — the mode and its confirmation, who answered a permission card, reviewer sessions in the list, and the reviewer's read-only page), [helper-sessions.md](helper-sessions.md) (the read-only session that records each AI call Pockode makes for a feature, such as a commit message draft — the prompt, the CLI's output, the failure and the cost — and how it differs from a permission reviewer), [helper-sessions-ui.md](helper-sessions-ui.md) (how the web app draws them — the third filter checkbox, the row's `Helper` label, and the read-only screen with its collapsed prompt row), [html-first-session-ui.md](html-first-session-ui.md) (the Chat / HTML first choice a new session offers until its first message — the switch on the empty state, the row's glyph, and the panel line once it is fixed), [discarded-messages-ui.md](discarded-messages-ui.md) (a message a Stop threw away before the agent read it — the ending drawn on its bubble, the count under `Interrupted`, and restoring it to the input without losing a draft), [pockode-commands.md](pockode-commands.md) (the `/pockode-*` slash commands that invoke Pockode's built-in skills — who owns the prefix, what the server checks and what the CLI expands, Codex's `$` form, how a refusal is shown, and how to add one), [pockode-skills.md](pockode-skills.md) (the `pockode-*` skills built into the server binary — one SKILL.md format for Claude and Codex, the shared explicit-use sentence, how every session Pockode starts is given them from a directory of its own, how `pockode-lead`'s body is rendered from a work prompt, and how to add one), [cross-worktree-session-ui.md](cross-worktree-session-ui.md) (reading a conversation that belongs to another worktree, or to one that no longer exists), [file.md](file.md) (file ops), [symlinks.md](symlinks.md) (how symbolic links are listed, opened and kept inside the project, and how one view's render failure stays in that view), [file-actions-ui.md](file-actions-ui.md) (the one layout every file screen's controls follow — the toolbar for how a file is read, the actions for what to do with it, their order, the four kinds of control, and where the actions go at each width), [git.md](git.md) (git ops), [git-ui.md](git-ui.md) (the Git workspace — `/git`'s segments and layers, the top bar and its sync chip, the automatic fetch, and the four everyday operations), [shell.md](shell.md) (the design of Shells — typing a command from the phone into a persistent bash or zsh on the PC and reading its output back as kept blocks rather than a terminal screen: the process and its integration, the markers that cut output into blocks, what is filtered, capped and stored, and the `shell.*` RPC contract), [shell-ui.md](shell-ui.md) (how the web app draws them — the collapsible Shells section pinned to the bottom of the Sessions tab, the Shell page and its blocks, the input box's command / input / masked modes, and what the user is told when a command is not taken), [agent-handoff-ui.md](agent-handoff-ui.md) (the prefill handoff every entry outside the chat uses to put a message in a session's composer without sending it), [sidebar-ui.md](sidebar-ui.md) (the rules the sidebar's tabs share, and the Git tab's list at every width and which of its presses close the drawer), [list-paging-ui.md](list-paging-ui.md) (how the session sidebar and the project archive stop being fetched whole, and what paging does to the live updates pushed onto them), [responsive-ui.md](responsive-ui.md) (the width ladder, the pointer gates, and the hit-area floors — including where they currently stop), [usage-display-ui.md](usage-display-ui.md) (what a session and a work item report having spent, and the section contract of the session panel), [tool-call-model.md](tool-call-model.md) (one model for a tool call across both engines: the records a run is made of, why progress is the one event that is never recorded, and how work that outlives its call is reported), [tool-call-ui.md](tool-call-ui.md) (how one tool call is drawn — status, a live background row, and where a truncated command actually goes), [subagent-transcript-ui.md](subagent-transcript-ui.md) (a subagent's work opened as a transcript of its own over the chat's — the ⤢ on its Process, the breadcrumb and one Back per level, and following its live tail), [turn-progress-ui.md](turn-progress-ui.md) (the folded `Thought for 12s` row, the tail line that says a turn is still working and for how long — and why it says nothing else — and the plan and agents chips in it, with the panel they open and the `plan` record they read), [time-display-ui.md](time-display-ui.md) (how every date and time is written on the screen — one module, its shapes, the device's clock and the one exception, and the scan that holds it), [cli-login-ui.md](cli-login-ui.md) (seeing and completing the Claude Code / Codex sign-in from a phone — the settings cards, the device-code and pasted-code sheet, every failure's wording, and the way in from a chat that failed to authenticate), [cli-profiles-ui.md](cli-profiles-ui.md) (more than one account per AI CLI — the account list in Settings, adding, switching, signing out and removing an account, and switching from a chat turn that failed on its credentials or a rate limit), [cli-quota-ui.md](cli-quota-ui.md) (each account's plan usage limits in Settings — the `cli_quota.read` contract, how each CLI is read, the summary line and its detail sheet), [cloud-link-ui.md](cloud-link-ui.md) (linking this machine to a cloud account from Settings or the cluster panel, and unlinking it — the card's two rows, the link sheet and its phases, and what unlinking costs), [connect-ui.md](connect-ui.md) (opening this Pockode from another device — the Connect section at the top of Settings, the remote and LAN URLs and the one QR code that shows the picked address, the plain-HTTP note, the part the cluster panel will reuse, and the same addresses in the terminal's startup banner).

Working docs: [testing.md](testing.md) (telling a contended machine apart from a broken test, which timeout knob owns which message, the real-browser entry for tests that need real layout, the two suites neither test entry point runs, what the agent-CLI one costs to run, and the commands that pass without checking anything).

## Agent-Centric Workflow

The [Project system](projects/README.md) lets users manage work through AI agents:

1. **User creates a story** — a high-level goal like "Add dark mode support"
2. **A coordinator agent** breaks the story into tasks and assigns agent roles
3. **Worker agents** execute each task, reporting results back
4. **The coordinator** reviews results and continues until the story is complete

Each agent runs in its own CLI session. The server handles lifecycle management — starting, stopping, retrying, and reactivating agents as needed. Users can monitor progress and intervene at any point from their phone.

Agents interact with the Project system through **MCP (Model Context Protocol)** tools exposed via a stdio subprocess, allowing them to create tasks, report progress, and coordinate with each other.

## Supported AI Backends

| Backend | CLI | Status |
|---------|-----|--------|
| Claude Code | `claude` | Primary |
| Codex | `codex` | Supported |

The `agent/` package defines a common interface. Each backend implements process spawning, output parsing, and message sending. The architecture supports adding new backends without touching the core system.
