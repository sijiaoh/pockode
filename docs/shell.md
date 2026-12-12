# Shell

A **Shell** is the phone's way to type a command, run it on the PC and read what
it printed — `git status`, `npm test`, `npm run dev`. It is deliberately not a
terminal emulator: there is no screen to draw, no cursor to track, no keyboard
to emulate. A command goes in, a block of output comes back, and the block is
kept.

This document is the server side: what a Shell is, the process behind it, how
its output is cut into blocks and cleaned, what is written to disk, and the RPC
contract the frontend builds on. It is the contract the server is implemented
from. How the web app draws it is [shell-ui.md](shell-ui.md).

| Piece | Where |
|---|---|
| Shells of one worktree: list, processes, history | `server/shell/` |
| The integration scripts the shell loads | `server/shell/integration/` (embedded with `go:embed`) |
| PTY, termios, process groups | `server/shell/pty_unix.go` (`//go:build !windows` — `_unix` is not a file-name constraint) and `pty_windows.go` |
| The subscriptions | `server/watch/` — a Shell list watcher and a Shell watcher keyed by Shell id |
| The RPCs | `server/ws/rpc_shell.go` |
| Wire types | `server/rpc/types.go` |
| Ownership by the worktree | `server/worktree/worktree.go` — `Worktree.Shells` |

## What a Shell is

A Shell is a concept at the level of a session. It **belongs to a worktree**,
and a worktree can have several — a running dev server occupies one, the next
command goes in another. Shells are listed in the sidebar beside the sessions
and switched between the same way.

| | Session | Shell |
|---|---|---|
| Belongs to | a worktree | a worktree |
| Talks to | an AI CLI | the user's own shell |
| Process | leased, reaped when idle ([lifecycle.md](lifecycle.md#process-a-lease-table)) | lives until `exit`, a Pockode stop or a deletion; never reaped |
| History | the conversation | a list of command blocks |
| Survives its worktree | yes, read-only ([cross-worktree-session-ui.md](cross-worktree-session-ui.md)) | no — deleted with it |
| Given to an AI | is the AI | never by Pockode |

A Shell **has no name of its own**. "Shell 3" would say nothing about what is
in it; the UI names a Shell by what it holds — the running command while it is
busy, otherwise the last element of the directory it is in — so the server
sends what that is drawn from (`command` and `cwd` on the
[list item](#other-types)) and stores no name. There is no rename in v1.

A Shell is not its process. The Shell — its history, the directory
it was last in — exists from `shell.create` until `shell.delete` or the deletion
of its worktree. The process comes and goes underneath it:

```
shell.create ──► Shell exists, no process
                    │
     first shell.run│
                    ▼
               ┌─────────┐   ready marker  ┌───────┐  command written  ┌──────┐
               │starting │────────────────►│ ready │──────────────────►│ busy │
               └─────────┘                 └───────┘◄──────────────────└──────┘
                    │                          │       ready marker        │
                    └───── process exits ──────┴───────────────────────────┘
                                               │
                                               ▼
                                         no process again — ended
                     (the next shell.run starts a new one, after a divider)
```

A Shell with no process is one of two things, and the live state tells them
apart with `ended` ([Live state](#live-state)): **never started** — created and
not yet run — or **ended**, a process ran and none runs now.

### When the process ends

Only three things end a Shell's process, and none of them is idleness:

- **The user** — `exit`, `exec` into something that ends, or [Kill](#kill)
  while the shell itself is the foreground process.
- **Pockode stopping** — a shutdown, a restart, a self-update, which is a
  restart ([self-restart.md](code/self-restart.md)).
- **Deleting the Shell or its worktree.**

There is no idle reaping. A Shell's process costs one shell and nothing else,
and the reason a Shell exists at all is often something long-running in it; a
budget would kill the dev server the user went to the trouble of starting.

All of these, and a [failed start](#records), are the same case to the Shell:
the process is gone, the Shell and its history stay, and the Shell is
**ended** — live state, not a record, so it is the same whichever ended it,
including an idle Shell whose process a Pockode restart took with it and which
nothing was written for. `ended` is derived from
`spawned` in `shells.json` (a process has run) and from there being no process
now, so it survives a restart of Pockode. `exit` does not delete the Shell; only
`shell.delete` does. Clear history does not change `ended`. The UI says so
before the next command is sent
([shell-ui.md](shell-ui.md#shell-ended)).

The next command after a process ended **starts a fresh shell in the directory
the last one was in** — the worktree root when that directory no longer exists
— and the history gets a [`restart` record](#records), drawn as a divider
([shell-ui.md](shell-ui.md#other-records)), so the user can see that `export`s, an activated venv, shell functions
and background jobs did not come along. There is no environment restore and no
detached holder process keeping a shell alive across a Pockode restart: both
were weighed and both are more machinery than the feature is.

That makes one limit worth stating plainly, and the UI repeats it where it
matters: **anything started in a Shell dies when Pockode stops**, including a
dev server and including a stop for a self-update. Something meant to outlive
Pockode has to be started outside it, or detached from the shell (`nohup`,
`setsid`), exactly as with a terminal window being closed.

### Worktree deletion

Deleting a worktree [stops](#how-a-process-is-stopped) its Shells **before** the
worktree is removed from disk, then deletes their data. That is earlier than the
rest of the worktree stops: `handleWorktreeDelete` (`ws/rpc_worktree.go`)
removes the tree with `Registry.Delete` and only then calls
`Manager.ForceShutdown`. A shell sitting in the tree, or a dev server writing
into it, would race the removal, so the handler — after its checks (the
unclosed-work refusal) and before `Registry.Delete` — calls
`Manager.StopShells(name)`, which:

1. marks the worktree as having its Shells deleted — from here on `shell.run`
   and `shell.create` on it are refused ([`worktree_deleting`](#errors)), so
   another client bound to the same worktree cannot start a shell in the window
   before the removal. The mark is kept by `Manager`, by worktree name, and
   checked whenever a Shell is created or its process starts, so it holds for a
   `Worktree` object loaded after it was set as well;
2. stops every Shell process and waits for them.

If `Registry.Delete` then fails, the Shells stay stopped, the mark is lifted,
and their history is kept. If it succeeds, `ForceShutdown` deletes the Shells'
data **after `stopUnloaded` returns** (a loaded worktree's stop must not write
`shells.json` again after the delete), and **unconditionally** — not inside the `tryClaimDataDir` branch that guards
`pruneEmptySessionData`: a worktree later recreated under the same name must not
inherit the old Shells and whatever they printed. It runs whether or not the
worktree was loaded, from the directory alone ([Files](#files) says what is
deleted). The mark is lifted once that is done, so a worktree created again
under the name starts with Shells allowed.

A worktree being loaded while this happens may have read `shells.json` before
the delete and be inserted after it. `ForceShutdown` therefore bumps a per-name
counter in the same critical section as its lookup of the loaded worktree, and
again once the data is deleted; a load that read the counter before, or reads
it odd, drops the Shells it read as it is inserted (`Store.Forget`), so it
never writes them back.

Unlike a session, a Shell does not outlive its worktree: its history is commands
that ran in a directory that is gone, there is no read-only Shell view to read
it from, and it is the one store here most likely to hold a secret a command
printed. Deleting it with the worktree is the conservative answer.

### Loaded worktrees

`worktree.Manager` unloads a worktree nobody is bound to and nothing runs in
(`shouldCleanupLocked`). A Shell's process counts as something running there,
beside `ProcessManager.ProcessCount()`: a Shell must go on running with the
phone in a pocket and every connection closed. Like the agent processes, whose
end calls `Manager.maybeCleanup` through `SetOnProcessEnd`, a Shell process
ending calls it too, or a worktree whose last shell exited would stay loaded
until someone next binds and leaves it.

## The process

### One shell, in a PTY

Each Shell runs **one persistent interactive shell in a pseudo-terminal**. One
persistent process is what makes `cd`, `export` and `source venv/bin/activate`
carry over from one command to the next, which is the whole difference between
a Shell and running each command with `sh -c`. The PTY is what makes programs
behave as they do for a person: colours on, line-buffered output, password
prompts that turn echo off.

The PTY has a **fixed size of 100 columns × 50 rows**, whatever the client. The
phone wraps long lines with CSS; resizing the PTY to a phone's width would make
programs format for 40 columns and every other client would see that too. Two
clients on different screens see the same output.

The process is started with `Setsid` and `Setctty`, so it is a session leader
with the PTY as its controlling terminal and a process group of its own, and
its working directory is the [start directory](#when-the-process-ends). The
master is opened close-on-exec. The PTY can be opened with
`golang.org/x/sys/unix`, already a dependency; a PTY library such as
`github.com/creack/pty` is an external dependency and needs the owner's
approval first (server/AGENTS.md).

### Which shell

1. `$SHELL` from Pockode's own environment, if its base name is `bash` or `zsh`
   and it is executable.
2. Otherwise `zsh`, looked up on `PATH`.
3. Otherwise `bash`, looked up on `PATH`.
4. Otherwise no Shell can start ([`no_supported_shell`](#errors)).

Only bash and zsh are supported because each needs its own
[integration](#shell-integration); a fish or nu user gets zsh, with zsh's own
startup files. Which one runs is in the [live state](#live-state) (`shell`), so
the fallback is visible rather than silent.

### Environment

The shell's environment is built from `cmd.Environ()`, not `os.Environ()`, so
`PWD` matches the directory it starts in (the reason is in `agent/command.go`).
That is **the same cleaned environment the AI CLIs get**: Pockode's own, from
which `password.Load` removed `POCKODE_PASSWORD` (and its deprecated spelling)
at startup and `restart.TakePort` removed `POCKODE_RESTART_PORT`. The password
never reaches a Shell. The CLI account variables an agent is launched with
(`cliprofile.Store.Launch`) are not added: a Shell is the user's own shell, and
`claude` typed into it runs as that environment says.

Pockode adds:

| Variable | Value | When | Why |
|---|---|---|---|
| `TERM` | `xterm-256color` | at spawn | what the [output filter](#escape-filtering) understands; programs pick colours by it |
| `POCKODE_SHELL_NONCE_FD` | `3`, the descriptor the [nonce](#markers-and-the-nonce) is read from | at spawn; unset by the integration before the user's files run | tells the integration there is a nonce to read |
| `ZDOTDIR`, `POCKODE_USER_ZDOTDIR` | the [shim](#zsh); the user's own `ZDOTDIR`, absent when they had none | at spawn, zsh only; both put back by the shim | how zsh is made to load the integration |
| `PAGER`, `GIT_PAGER` | `cat` | after the user's files | there is no screen to page on; `git log` would sit in `less` forever |
| `GIT_EDITOR`, `EDITOR`, `VISUAL` | `false` | after the user's files | an editor is a full-screen program; failing at once with git's "There was a problem with the editor" is better than a command that never ends |
| `GIT_MERGE_AUTOEDIT` | `no` | after the user's files | `git merge` and `git pull` would otherwise open that editor |

The variables of the last four rows are exported by the integration **after the last of the user's
startup files** has run, so an `export EDITOR=vim` there does not reintroduce
the hang. A user who types `export EDITOR=…` into the Shell gets what they
asked for.

### Shell integration

Pockode never edits the user's startup files. It starts the shell so that the
shell loads Pockode's integration, which **sources the user's own files first,
then adds its hooks**. The scripts are embedded in the binary and written to
`<dataDir>/shell-integration/` (`fsperm.RestrictDir`, then
`filestore.WriteFileAtomic`) the first time a Shell's process starts after
Pockode does, replacing what an earlier binary wrote, so they always match the
running binary. They hold no secret. VS Code's shell integration scripts (MIT)
were the reference for the details below, but no code is taken from them, so
they need no third-party notice. Code adapted from them later would: its
license notice has to be added to the third-party notices by hand, since
embedded scripts are not Go modules and the notices tool cannot find them
([scripts/README.md](../scripts/README.md#notices--third-party-notices)).

Both shells load **a login, interactive shell's files**, as macOS Terminal's
shells do (zsh is started as one; bash does the login part itself, below), so a `PATH` set in `.zprofile` / `.bash_profile` (Homebrew's
`shellenv`, version managers) is in effect.

#### bash

`bash --rcfile <dir>/bash-integration.bash -i`. `--rcfile` is ignored by a
login shell, so the script does the login part itself: `/etc/profile`, then the
first of `~/.bash_profile`, `~/.bash_login`, `~/.profile` that exists, as bash
would; then the hooks and the pager, editor and merge exports. A bash built with
`SYS_BASHRC` (Debian, Ubuntu) reads `/etc/bash.bashrc` before any `--rcfile`,
and those systems' `/etc/profile` sources it again; the file is written to be
read more than once, so the integration does not try to prevent it.

It has to run on **bash 3.2**, which is `/bin/bash` on macOS: no `PS0`, no
`PROMPT_COMMAND` array, no `declare -g`. "A command is starting" comes from:

- **bash 4.4 and later: `PS0`**, which bash shows once a line has been read and
  is about to run — not for an empty line, nor for one that does not parse. The
  integration makes sure it ends with `${__pockode_null[__pockode_started=1]-}${__pockode_s-}`:
  the subscript is arithmetic, evaluated for its side effect, so the line is
  marked started without a fork, and `__pockode_s` holds the S marker. Like
  `PS1`, it holds only names.
- **Before 4.4: a `DEBUG` trap** guarded by a flag that `PROMPT_COMMAND`
  re-arms, which fires once for the first simple command of each line. bash runs
  no `DEBUG` trap for a line that starts with a subshell or a function
  definition — `(cd sub && make)` — so such a line is recorded `not_run`, with
  its output lost: a known limit of the old versions. The trap replaces one the
  user's files set, also a known limit. It returns 0 on every path and ignores
  commands inside functions, since under `extdebug` a non-zero status skips the
  command and function tracing fires the trap inside the integration's own
  hooks.

If the user's files already loaded bash-preexec (it defines
`bash_preexec_imported`; older versions `__bp_imported`), the hooks go into its
`preexec_functions` / `precmd_functions` instead. Otherwise they wrap
`PROMPT_COMMAND`, which is then no longer exported: a child bash would inherit
names of functions it does not have. Nothing the integration assigns stays
exported under `set -a` either, and no unset variable is read bare, for a
user's `set -u`.

#### zsh

`zsh -l -i` with `ZDOTDIR` pointing at the shim directory, which holds a
`.zshenv`, `.zprofile`, `.zshrc` and `.zlogin` of Pockode's, read by zsh in that
order. Each one sources the user's file of the same name, with `ZDOTDIR` set to
the user's value while it runs, so the user's files see the `ZDOTDIR` they
expect:

- The user's directory starts as `POCKODE_USER_ZDOTDIR`, or `$HOME` when that is
  absent, and is **read again after the user's `.zshenv`**: a `.zshenv` setting
  `ZDOTDIR=~/.config/zsh` is the usual way to move the other files, and the
  shim has to follow it as zsh would.
- `.zshrc` adds the hooks after the user's `.zshrc`, and turns `PROMPT_SP` off:
  it pads a last line that did not end in a newline out to the terminal's width
  before precmd runs, so its padding would land inside every block, and a block
  already keeps such a line as it is.
- `.zlogin`, the last file zsh reads, sources the user's, then exports the
  pager, editor and merge variables and puts `ZDOTDIR` back to what the user had — **unset** when they
  had none, not `$HOME` — and unsets `POCKODE_USER_ZDOTDIR`. A `zsh` started
  from inside the Shell then loads the user's files, not the shim.

A system-wide `/etc/zshenv` (`/etc/zsh/zshenv` on some distributions) runs
before any of this; one that sets `ZDOTDIR` itself means the shim is never
read, no hooks are installed, and every start ends `start_failed` with
`no_ready`. That is a known limit: the user can set `SHELL` to bash for
Pockode.

#### Markers

The hooks emit three markers, as OSC sequences on the PTY:

```
ESC ] 6973 ; <nonce> ; R ; <gen> ; <cwd> BEL   ready: the line editor is reading a new line
ESC ] 6973 ; <nonce> ; S BEL                     started: the line read is about to execute
ESC ] 6973 ; <nonce> ; F ; <exit> ; <cwd> BEL    finished: it ended with this status, here
```

6973 is an OSC number no known terminal uses. `<cwd>` is the last field, so a
`;` in a path needs no escaping; `\` and every byte below 0x20 are written as
`\\` and `\xHH`, with parameter expansion only, so a prompt costs no fork.

- **F** is emitted by the first precmd hook (prepended to `precmd_functions` /
  `PROMPT_COMMAND`), which reads `$?` before anything else can change it. It is
  emitted only when S was emitted for the same line: an empty line or a Ctrl-C
  at the prompt finishes nothing.
- **R** says the line editor has started reading a line. `<gen>` is a counter
  the last precmd hook increments once per prompt; **the server acts only on an
  R whose gen is newer than the last one it acted on**, so a prompt redrawn
  without a new line being read — an async theme's `zle reset-prompt`, a
  transient prompt — is not taken for a new prompt.
  - zsh emits it from a `zle-line-init` hook, registered with
    `add-zle-hook-widget` so a user's own `zle-line-init` is kept. That is
    exactly "the editor is reading", and does not touch the prompt at all.
  - bash has no such hook, so the R rides on the prompt: the last
    `PROMPT_COMMAND` hook sets a non-exported variable to the whole marker and
    makes sure `PS1` ends with `\[${__pockode_r-}\]`, forcing `shopt -s
    promptvars`. bash decodes `PS1`'s backslash escapes *before* expanding the
    variable, and never re-expands what an expansion produced, so neither the
    escaped cwd nor a directory named `$(…)` is interpreted. `PS1` holds only the
    variable's name, never the nonce: a `PS1` the user exports hands a child
    shell a reference that expands to nothing.
- **S** is emitted by zsh's `preexec` and by bash's `PS0` (4.4 and later) or
  guarded `DEBUG` trap ([bash](#bash)).

#### Markers and the nonce

Program output can contain anything, including a forged marker. Each shell
process gets a **random nonce** (128 bits from `crypto/rand`, hex), written
to a pipe the shell inherits as **descriptor 3**; `POCKODE_SHELL_NONCE_FD=3`
says it is there. Not in the environment: a process's initial environment
stays readable by every process of the same user for as long as it runs
(`/proc/<pid>/environ` on Linux), unsetting the variable in the shell
notwithstanding. The integration reads the nonce into a **non-exported** shell
variable, closes the descriptor and unsets `POCKODE_SHELL_NONCE_FD` before any
of the user's files run. The system-wide files the shell reads before the
integration (`/etc/zshenv`; on Debian-family systems `/etc/bash.bashrc`) could
read the descriptor first; they are the administrator's, which is accepted.
Every marker carries the nonce; **a marker with any other nonce is not acted
on**, and is removed like every marker-shaped sequence.

A child process cannot read a non-exported variable, so only code running in
the shell itself can produce a valid marker — and that code could already do
anything the shell can. The case this mainly guards against is a nested shell:
a `zsh` that inherited a `ZDOTDIR` pointing at the shim — a `ZDOTDIR` exported
before the shim could put it back, by anything that captured the shell's
environment while it was starting — finds no `POCKODE_SHELL_NONCE_FD`,
installs no hooks, and could not sign a marker if it did.

The shell itself can print the nonce, though: `set`, `declare -p` or `typeset`
list the integration's variables, values included. So **the nonce is masked as
`<nonce>` wherever it appears in the output** — a block's lines and the startup
output a `start_failed` record keeps — before it is kept or sent. It is matched
on the text, so a colour change inside it (grep highlighting part of it) does
not hide it, and a line [cut](#caps) in the middle of one loses the part before
the cut;
otherwise it would sit in the history file and on every client, for a program
run later in that Shell to sign markers with.

**Every marker-shaped sequence is removed before anything leaves the server**,
valid or not. The parser is a byte-level state machine, since a marker can be
split across two reads of the PTY. A marker ends at BEL, and a real one holds no
other byte below 0x20 (its directory spells them `\xHH`), so any other one — the
ESC of the next marker, a newline — ends a sequence that was not a marker, and
is read again as what it is; so does one grown past 64 KiB. Otherwise a program
printing an unfinished `ESC ] 6973 ;` would swallow the shell's next real
marker.

### Commands

A command is the text the user submitted: **one line, at most 16 KiB, with no
control characters** — no C0 byte (tab included) and no DEL. A line break would
make one submission several lines; a tab would trigger completion, a `\x03` or
`\x15` would be read by the line editor as a key. `a && b` and `a; b` are one
line.

`shell.run` writes the command and `\r` to the PTY when the shell is ready and
nothing is queued before it. Otherwise it is **queued**, and the queue is
written one command at a time, each after the next R:

| State when `shell.run` arrives | What happens |
|---|---|
| no process | a process starts (after a `restart` record if one ran before); the command is queued |
| `starting` | queued |
| `ready`, queue empty | written now; the Shell becomes `busy` |
| `busy` with a non-empty queue | queued — the user is lining commands up |
| `busy` with an empty queue | refused, [`busy`](#errors): the user is typing into a running command, and that goes to its stdin with [`shell.input`](#input-while-a-command-runs) |
| `busy`, the block already ended (its F arrived, the next R has not) | queued, and written at that R |

A queue holds at most 16 commands. Each queued command is a block-to-be with its
`run_id`; when the queue is dropped — the start failed, the shell exited, the
Shell is being stopped — each of them is written as a `block` record with
`outcome: "dropped"`, so nothing the user submitted disappears without a
trace.

If no R arrives within **20 seconds** of the process starting, the start has
failed — a startup file waiting for input, an `exec fish` at the end of
`.zshrc`, a broken integration. The process is [stopped](#how-a-process-is-stopped)
and a `start_failed` record keeps the last lines it printed, which are usually
the reason; it is written before the `dropped` blocks of the queue, so it sits
above the commands it cost. A process that exits before its first R (a startup file calling
`exit`) is the same failure, with its exit status.

### A block's bounds

**Only the bytes between S and F belong to the block.** The prompt, the line
editor echoing the command, a theme's right-hand prompt, syntax-highlighting
redraws — all of it is outside S…F and is discarded without being parsed.

| What arrives | Means |
|---|---|
| command written, then S | the block starts running; `started_at` is the S |
| S … F | the block's output, then its exit code and the directory it ended in |
| S, then a new R with no F | the block ends `outcome: "exited"` with no `exit_code` — a precmd hook that did not run, which the user's own command can cause; `end_cwd` is the R's |
| command written, then a new R with no S | the line never executed: a syntax error, or an unfinished quote cancelled with Ctrl-C. Written with `outcome: "not_run"` and no output — the shell printed its error before any S, outside the block |
| S while `ready` (no command written) | a line the shell read that Pockode did not write: text [typed ahead](#input-while-a-command-runs) into a command that ended before reading it. A block with no `command` |
| process exits while `busy` | the block ends `outcome: "shell_exited"` (the user's `exit`, or Kill of the shell) |
| the Shell is stopped while `busy` | the block ends `outcome: "stopped"` |

An unfinished quote (`echo "a`) leaves the shell at its continuation prompt,
reading more of the same line: the Shell stays `busy` with no S, and
`shell.input` continues that line, which is what lets the user finish it.

Input typed into a command and left unread also shifts what follows. If a
command is queued, or sent the moment the shell is ready, the shell reads the
left-over line first: its S arrives while the Shell is `busy` with the queued
command, so that block shows the left-over line's output, and the queued
command itself then arrives as a block with no `command`. A known limit: bash
has no way to say which line an S is for without a fork, and the case needs
text typed into a command that then ended without reading it.

Output printed outside S…F is discarded: a background job's (`npm run dev &`)
while the shell is at its prompt, and anything the shell prints between
reading the line and running it — zsh's `setopt correct` asking "correct 'gti'
to 'git'?" is invisible, and its answer has to be typed blind. Something
long-running belongs in the foreground of a Shell of its own.

## Output

From the PTY to a client, every byte goes through one pipeline, in this order:

```
PTY read ─► marker parser ─► inside S…F? ─► escape filter + line model ─► caps ─► running block
                                                                                  │
                                              per Shell, every ~100 ms ◄──────────┘
                                              to each subscriber
```

### Line model

The output is kept as a list of **lines**, not as bytes, and a small line model
applies the movements that make progress bars and spinners work:

| Input | Effect |
|---|---|
| `\n` | next line, column 0 |
| `\r` | column 0 of the current line |
| `\b` | one column left |
| `\t` | to the next multiple of 8 columns, as spaces |
| `CSI K` (0, 1, 2) | erase to end of line / to start / whole line |
| `CSI A` / `CSI B` | up / down n lines, clamped to the 50-row screen |
| `CSI G`, `CSI C`, `CSI D` | to a column / right / left |
| text | overwrites cells from the cursor |

So `curl`'s progress or `npm install`'s spinner rewrites one line instead of
storing every frame. The line the cursor sits on after the last newline is not
counted until something is written on it, so `echo hi` is one line, not two.
Down never goes past the last line. Up is clamped to the 50 rows a real terminal of this size
could reach: **a line more than 50 rows above the cursor can no longer change —
it is frozen** — which is what lets the [caps](#caps) cut safely. Lines are
logical lines — a line longer than 100 columns is not wrapped by the model —
and a column is a rune, not a display cell. A program that moves its cursor by
counting wrapped rows or wide characters can therefore leave a line slightly
wrong. A known limit, in the direction of keeping the model small.

### Escape filtering

The output comes from programs Pockode does not trust, and goes to a browser.
**Every escape sequence is removed except SGR** (`CSI … m`: colour, bold,
underline, reset), which the client turns into styles. Even SGR is not passed
through: the model reads it into a style — the attributes 1–9 and 53, the 16
colours, 256-colour and truecolour foreground and background — and writes that
style out again in its own sequences, so codes it does not know and the
underline colour (`58`) are dropped. That removes, among
others: OSC 52 (writing the clipboard), OSC 8 (hyperlinks to anywhere), OSC 0/2
(window titles), DCS, private modes, and every other CSI once the line model
has read it. C0 control bytes other than those the line model reads are
dropped, and so are the C1 controls (U+0080–U+009F). Invalid UTF-8 becomes U+FFFD.

**A line on the wire is a string of text and SGR sequences only, and it starts
in the default style.** The model re-emits the active style at the start of
each line, so any line can be drawn alone — after a cut, on a page, in a
snapshot.

### Full-screen programs

Entering the alternate screen — `CSI ? 1049 h`, `? 47 h` or `? 1047 h` — means a
full-screen program (vim, less, htop) has started. They are not supported: the
Shell sets `full_screen` in its [live state](#live-state), the block is marked
`full_screen: true`, and nothing the program draws is kept until it leaves the
alternate screen (`… l`). The user gets a
[notice](shell-ui.md#the-running-block) and the Ctrl-C / Kill controls; the
program itself is not touched. `full_screen` and `masked_input` are both
reset when the block ends, since a program killed with SIGKILL never leaves the
alternate screen.

### Caps

| Cap | Value | Applies to |
|---|---|---|
| line length | 16 KiB of text, then `…` | every line |
| block head | the first frozen lines, up to 64 KiB | each block, running or written |
| block tail | the last lines, up to 192 KiB **or the last 50 lines, whichever is more** | each block, running or written |
| blocks per Shell | 300 records | the history file |
| history size | 16 MiB | the history file |

A block's output is **its head and its tail**: the start says what the command
was doing, the end says how it ended, and a build log's middle is what can be
lost. Lines between them are counted, not kept. The caps are applied while the
block runs, so a running `yes` holds a few hundred KiB and not a gigabyte.
**Only frozen lines are ever cut**: the tail always includes the 50 lines the
cursor can still reach, however long they are.

Lines are numbered from 0 at the block's start, and the numbers never change.
The running output is described by three numbers — head end `h`, tail start
`t`, total `n` — with lines `[h, t)` the omitted ones, and `h = t` while nothing
is omitted. Since only frozen lines are cut, every line that can still change
is at or after `t`.

### Batching and subscribers

Output is **sent at most every ~100 ms per Shell**, not per PTY read. For the
running block, each subscriber keeps one number between flushes: the lowest
line number that changed, or that it has not been sent, since its last update.
A flush sends it the kept lines from there to the end, so a progress bar
redrawn 100 times in 100 ms costs one line. The number starts over for each
block.

Live-state changes are coalesced the same way: a flush sends the live state as
it is now, if it changed since that subscriber's last one. **Records are never
coalesced or skipped**: each is sent, in order, at the next flush the
subscriber takes, before that flush's live state and output — they are a few
per command.

**A slow client gets the latest state, not every update.** A flush skips a
subscriber whose connection still has more than 256 KiB queued:
`WebSocketStream` (`server/ws/stream.go`) reports the bytes it has queued, and
`JSONRPCNotifier` (`server/ws/notifier.go`) is given the stream and exposes it
through the optional `watch.QueueReporter` the Shell watcher checks for, rather
than a new method on `watch.Notifier` that every notifier would have to
implement ([websocket-rpc.md](code/websocket-rpc.md#outbound-delivery)). A skipped
subscriber loses nothing: its records wait, its dirty line number stays, and the
next flush it takes sends everything that changed meanwhile. A flush that skipped
someone asks for another ~100 ms later even if nothing changes, so a Shell that
has gone quiet still reaches a client that catches up. A deleted Shell's last
records and `shell.deleted` go to every subscriber, behind or not, as nothing
follows them. The connection's
own limits ([websocket-rpc.md](code/websocket-rpc.md#outbound-delivery)) remain
the backstop.

**Several clients: snapshot, then updates.** `shell.subscribe` registers the
subscriber and takes the snapshot under the Shell's lock, so every change after
the snapshot is sent and none before it is — the same rule as a chat
([subscription-system.md](code/subscription-system.md#why-nothing-is-lost-while-a-subscription-is-being-opened)).

Both subscriptions are watchers built on `watch.BaseWatcher`
(`server/watch/shell.go`) — the Shell watcher keyed by Shell id, like
`SessionDetailWatcher` — and are in the worktree's watcher list, so
`ws.Subscriptions` drops them on disconnect and on a worktree switch like every
other worktree-scoped subscription. The list watcher is event-driven like the
other lists; the Shell watcher has no goroutine of its own and sends from the
Store's flush, under the Shell's lock
([subscription-system.md](code/subscription-system.md#why-the-shell-watcher-has-no-goroutine)).

## Input while a command runs

While a Shell is busy, the input box writes to the command's **stdin**, through
the PTY, as a person typing would. `shell.input` writes the text followed by
`\r`; the line discipline makes that a newline for the program. The text has
no control characters but tab, for the reason a [command](#commands) has none:
the line discipline would act on `\x03` or `\x15` itself. It is **at most 1000
bytes** (bytes, not characters), because a program reading the terminal line by
line gets at most `MAX_CANON` bytes of one line — 1024 on macOS — and the `\r`
that ends the line has to fit too: a full queue discards it, and the line never
completes.

| Control | Writes / does |
|---|---|
| Ctrl-C | `\x03` — the line discipline sends SIGINT to the foreground process group, and flushes the terminal's input queue. Once the command has started (after S), it goes ahead of any input still waiting to be written, which it drops, and the queue is flushed just before it: input a program is not reading can fill that queue, and a full one has no room even for the `\x03`. Before S the reader is the line editor: if the Enter after the command has not been written yet it never is, and the `\x03` cancels the line (`not_run`); either way it is written only once the editor has read everything before it, since the flush would otherwise leave half a command in the editor — and zsh, interrupted with input still unread, drops the line but draws no prompt until another key arrives, which would leave the Shell busy. zsh reads a 16 KiB line slowly (about 2 s on an idle machine), so the wait lasts as long as the editor goes on reading, and gives up only after 10 s with nothing read. A known limit: zsh interrupted while still working through what it has already read can be left the same way, which a heavily loaded machine and a very long command bring about; a second Ctrl-C ends the line — once the first has been written: one sent while the first still waits for the editor arrives together with it and is lost the same way. A Ctrl-C that lands just as the line starts is the shell's to handle — zsh ends the line with status 1 and draws its prompt once more, taking a command sent in that instant for a line that never ran. One that lands after S but before the command has been started is [passed on to it](#a-ctrl-c-that-reaches-the-shell) |
| Ctrl-D | `\x04` — end of file for a program reading the terminal |
| Kill | SIGKILL to the foreground process group ([below](#kill)) |

Text that the command never reads stays in the terminal's input queue when it
ends, and the shell reads it as its next line — and runs it, as any terminal
would. The server sees an S it did not write a command for, and the block has
no `command`. If that text was a password, it is now in the shell's own history
file (`HISTFILE`), which is the shell's and not Pockode's. A known limit,
shared with every terminal.

### Masked input

A password prompt is told apart by the terminal state the program set, not by
its words. While the Shell is busy, the server **polls the PTY's termios every
~200 ms** (`tcgetattr` on the master; on macOS and Linux it reflects the flags
the child set on its side, which was verified; there is no event for a change).
**ECHO off and ICANON on** means a program is reading a line it does not want
shown — `sudo`, `ssh`, `git` asking for credentials, `read -s` — and the live
state's `masked_input` becomes true; the client turns the input box into a
masked field. ECHO off with ICANON off is a program reading keys, not a secret.
The poll runs from the block's S to its end; the same poll watches who holds
the terminal, to [pass on a Ctrl-C](#a-ctrl-c-that-reaches-the-shell) that
reached the shell.

The flags are **ignored while the shell is at its prompt**: zsh's and bash's
line editors always run with echo off, and that is not a password prompt. They
also say nothing about another machine: a `sudo` prompt inside an `ssh` session
is the remote's, while the local terminal is in raw mode for ssh, so it is not
masked here.

**Input typed into a running program is never stored by Pockode** — not in the
history, not in a log, not in anything an agent is given. There is no rule
about which input is secret: input typed with echo on already appears in the
output, where the program echoed it; input typed with echo off is a secret. So
nothing typed into a running program needs to be kept, and none is. Request
parameters are not logged by the RPC layer (`ws/rpc.go` logs the method only),
and `shell.input`'s handler logs that input was written and nothing about it —
not even its length.

### Kill

Kill sends **SIGKILL to the PTY's foreground process group** (`tcgetpgrp` on the
master), and only once the command has started (after S): before it, the
foreground group is the shell's own and there is nothing but the shell to kill.
With job control on — it is, in an interactive shell — a command runs in a
group of its own, so this ends the command and whatever it started in its
group, and the shell prints its next prompt. When the foreground group is the
shell's own during a command (a builtin such as `read`, a shell loop between
its children, or the instant after S before the shell has handed the terminal
to the command's group), Kill ends the shell, and the next command starts a new one after
a divider. A loop whose current child is killed may go on to the next
iteration; Ctrl-C is the way to stop a loop. Background jobs are not in the
foreground group and are not touched.

Unlike a Ctrl-C, a Kill that reaches the shell is not passed on: the shell is
gone with it.

### A Ctrl-C that reaches the shell

A command's S comes from the shell's hook (zsh's `preexec`, bash's `PS0` or
[`DEBUG` trap](#bash)) **before** the shell has started it: the shell then
forks, the child takes the terminal for its own group, and only at exec does it
stop running the shell's code. A Ctrl-C written in between does not reach the
command — and Pockode writes one there routinely, since a Ctrl-C pressed while a command is
being written is held until the line editor has read the line
([above](#input-while-a-command-runs)): if the Enter was already written, it
goes out just as the shell starts forking. It is lost in one of three ways:

| It reaches | What the shell does | What the user sees |
|---|---|---|
| the shell, before the child has taken the terminal | bash lets the forked command run to its end | the command runs on; its status is 130 |
| the forked child, holding the terminal but not yet exec'd | bash's own SIGINT handler catches it, and exec forgets it | the command runs on; its status is 0 |
| bash 5.3 as it forks | `throw_to_top_level` takes the terminal back for the shell, while the command, already exec'd, runs on in a group of its own | the command runs on, and no later Ctrl-C reaches it either: the terminal's foreground group is the shell's |

So each Ctrl-C written is tagged with the block it was for, and just before it
is written the server looks at who holds the terminal (`tcgetpgrp`). If it is the
shell, or a process the shell forked moments ago that still runs the shell's
program (same process name), the Ctrl-C is recorded as possibly missed. The
[terminal poll](#masked-input) then settles it:

- **A command that has exec'd now holds the terminal** — the Ctrl-C is written
  again, now reaching it. That command must have been forked within
  `missedWindow` (500 ms) of the Ctrl-C if it was the shell that held the
  terminal; a later one is a command the shell started after dealing with the
  Ctrl-C itself (zsh ending the line, a user's `trap`), which the Ctrl-C was
  not for.
  A pipeline whose first command has already ended is recognised by the rest of
  its group.
- **The forked copy gave the terminal back without exec'ing** — it ran the line
  itself (a subshell, a nested shell) and took the Ctrl-C as its own; nothing is
  passed on. Nor is it for a program that is itself a shell (`bash deploy.sh`)
  forked long before the Ctrl-C: it takes the Ctrl-C as its own.
- **The shell holds the terminal and is waiting** (not runnable: `/proc/<pid>/stat`
  on Linux, the running thread count from `proc_pidinfo` on macOS, since the
  macOS process record says running for every live process) **while a child it
  started within `missedWindow` of the Ctrl-C has exec'd and leads a group of
  its own that does not hold the terminal** — the third case. That group, the
  newest such one, is sent SIGINT directly with `kill(-pgrp)`. Never the shell
  or the shell's group, and never a job started before. A shell that is still
  runnable is running the user's trap, and the jobs it starts are not stray.

Known limits: a shell waiting in `wait` or `read` that starts a background job
within half a second of the Ctrl-C is indistinguishable from the third case, and
that job receives the SIGINT. In that third case, a command that changed its
user (`sudo`) refuses the SIGINT sent to it, which the terminal would have
delivered; that Ctrl-C stays lost and Kill is left. The pass-on of a forked
copy relies on the 200 ms poll seeing the exec within `missedWindow`. A command
that takes the terminal between the server's look and the write receives the
Ctrl-C itself and then the pass-on, so it gets two — a program that reads a
second Ctrl-C as "force quit" quits that way. Windows has no Shells, so none of
this runs there.

## How a process is stopped

On shutdown, restart, Shell deletion, worktree deletion and a failed start, the
same steps for each Shell with a process:

1. The queue is dropped and a running block is ended `outcome: "stopped"`; both
   are written.
2. The foreground process group is read (`tcgetpgrp`) while the master is still
   open.
3. SIGHUP is sent to that group, and the master is closed. A hangup reaches the
   shell, as the session leader, and an interactive shell passes SIGHUP on to
   its jobs — what happens when a terminal window is closed.
4. After **2 seconds**, SIGKILL to the shell's process group and to the group
   read in step 2, if either is still there.
5. The shell is reaped (`cmd.Wait`), so no zombie is carried into unix's
   in-place restart (`exec`, same PID).

**On shutdown, every Shell of every worktree is stopped at once.**
`Manager.Shutdown` stops worktrees one after another (`stopUnloaded` in turn);
if each waited out its Shells' grace period, ten worktrees would hold a restart
up for twenty seconds. So `Manager.Shutdown` first starts steps 1–3 for all
Shells, then waits for them all, then stops the worktrees.

Whatever is outside both groups and is not reached by the hangup, or ignores
it — a `nohup`ed or `disown`ed background job, anything `setsid` started —
survives, as it would a closed terminal. A `nohup` command in the foreground
does not: it is in the group step 4 kills. The master being
close-on-exec means an in-place restart cannot hand a PTY to the next Pockode.

## Persistence

### Files

Everything is in the worktree's own data directory (`Worktree.DataDir` — the
data dir itself for the main worktree, `<dataDir>/worktrees/<name>/` for
others):

```
<worktree data dir>/
└── shells/                  fsperm.RestrictDir (0700)
    ├── shells.json          the Shells of this worktree           0600
    └── <shell id>.jsonl     one Shell's history                   0600
```

The `0700` directory is the protection, as `internal/fsperm` documents for every
store holding something sensitive: what is created in it is the owner's alone,
whatever its own mode, and it survives the write-to-temp-and-rename that every
rewrite is. The files are owner-only as well: `shells.json` and every rewrite
of a history file go through `filestore.WriteFileAtomic(…, 0600)`, and a history
file is created that way, empty, when its Shell is — `filestore.AppendJSONL`
creates files `0644`, but appending to one that exists keeps its mode.

Deleting a Shell, or the Shells of a deleted worktree, removes **only the files
the Shell store knows** — `shells.json`, each `<id>.jsonl`, and the `.lock`,
`.tmp` and `.corrupt` files `filestore` keeps beside each (a `.tmp` a crash left
mid-rewrite holds history too). A worktree's deletion knows a history file by
its name being a Shell id, not from `shells.json`, which may itself be the
damaged file. Then it `os.Remove`s the directory, which
fails harmlessly when anything else is in it. Never `RemoveAll`: a worktree may
be named `<name>/shells`, and its own data directory is then this directory.

`shells.json` is the Shells' own state, rewritten whole:

```json
{
  "shells": [
    {
      "id": "01a26047-...",
      "created_at": "2026-12-10T09:00:00Z",
      "cwd": "/Users/me/project/web",
      "spawned": true,
      "next_seq": 42
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `id` | UUIDv7, the Shell's identity everywhere |
| `cwd` | the directory the shell was last known to be in (the last R or F). Where the next process starts. Live state, owned here, and updated as markers arrive — never read back out of a record |
| `spawned` | whether a process has ever started for this Shell; the next one gets a [`restart` record](#records), and while there is none the Shell is `ended` |
| `next_seq` | the next record's seq |

A `shells.json` that does not parse is quarantined as `.corrupt`
(`filestore.ReadJSONOrQuarantine`) and the worktree starts with no Shells. One
that cannot be read at all (a permission, an I/O error) is not written over:
the worktree's Shells are unavailable until it is loaded again —
`shell.list.subscribe` answers with an internal error naming the read error,
`shell.create` refuses with it, and the Store holds no Shell for any other
method to name — while its sessions load as usual.

Earlier versions also wrote `number`, the N of a "Shell N" name; it is ignored
and dropped at the next write.

`cwd`, `spawned` and `next_seq` are written when they change, which is a few
times per command, not per byte. A record is appended and `shells.json`
rewritten as two writes, not one, so on load `next_seq` is taken as the larger
of its stored value and one past the last record's seq: a crash between the two
must not hand out a seq twice.

### Records

The history file is JSON Lines, one record per line: `filestore.AppendJSONL` to
add one, `filestore.ReadJSONL` to read (a damaged line is skipped, not fatal).
**A record is an event: it says what happened, and is never rewritten** except
by the cap and by clearing, which drop records whole. Nothing in a record is
live state: whether a block is running, whether input is masked, whether a
full-screen program is up are the Shell's, in memory, and never appear in one
("Events are events, state is state", [AGENTS.md](../AGENTS.md)).

Every record has `type`, a time, and `seq`: per Shell, **assigned when the
record is written**, strictly increasing in the file, never reused — across a
clear too. A block that runs while other records are written (a clear) gets
its seq when it ends, after theirs, so file order, seq order and the order
things ended are one order.

A block is identified before it has a seq by its **`run_id`** (UUIDv7), given
when it is submitted: the `shell.run` result, the queue, the running block and
the written record all carry it, which is how a client matches the record to
the block it was drawing.

**`block`** — a command that was submitted, or a line the shell read, and is
over. Written when it ends; until then it lives in memory only.

```json
{
  "type": "block",
  "seq": 41,
  "run_id": "01a26048-...",
  "command": "npm test",
  "cwd": "/Users/me/project/web",
  "submitted_at": "2026-12-10T09:01:00Z",
  "started_at": "2026-12-10T09:01:00.2Z",
  "ended_at": "2026-12-10T09:01:07Z",
  "outcome": "exited",
  "exit_code": 1,
  "end_cwd": "/Users/me/project/web",
  "output": ["\u001b[32m✓\u001b[0m 12 passed", "…"],
  "omitted": { "after": 830, "lines": 5120 },
  "full_screen": false
}
```

| Field | Meaning |
|---|---|
| `command` | the line as submitted; absent for a line Pockode did not write ([bounds](#a-blocks-bounds)) |
| `cwd` | the shell's directory when it was submitted — or, for a line Pockode did not write, when its S arrived |
| `submitted_at` | when `shell.run` took it; absent for a line Pockode did not write |
| `started_at` | the S; absent when it never ran |
| `outcome` | `exited` (F arrived), `not_run` (a new R without S), `dropped` (still queued when the queue was dropped), `shell_exited` (the process ended under it), `stopped` (Pockode stopped, or the Shell or its worktree was deleted) |
| `exit_code` | from F; only with `exited` |
| `end_cwd` | from F; only with `exited` — a `cd` changes it |
| `output` | the kept lines, head then tail, [as on the wire](#escape-filtering). Absent when there are none |
| `omitted` | when lines were cut: `output[after]` is the first tail line, and `lines` were left out before it. Absent when nothing was |
| `full_screen` | a full-screen program ran in the block and its screen was not kept. Absent when false |

**`restart`** — a new process started for a Shell that had one before: the
divider. Written once the process has actually started, so a shell that could
not be executed leaves no divider with nothing after it.

```json
{ "type": "restart", "seq": 42, "at": "…", "cwd": "/Users/me/project/web" }
```

`cwd_missing: true` is added when the remembered directory was gone and the
worktree root was used instead.

**`start_failed`** — a process started and never became ready
([Commands](#commands)).

```json
{ "type": "start_failed", "seq": 43, "at": "…", "reason": "no_ready", "output": ["…last lines…"] }
```

`reason` is `no_ready` (20 s with no R) or `exited` (the process ended before
its first R; `exit_code` then holds its status, 128 plus the signal for one
killed by a signal). `output` is the last 20 lines
the process printed, filtered like any output. A shell that could not be
executed at all writes no record: that is a failed `shell.run`
([errors](#errors)).

**`cleared`** — the user cleared the history.

```json
{ "type": "cleared", "seq": 44, "at": "…" }
```

### Caps and clearing

When the file holds more than 300 records or 16 MiB, it is rewritten without
its oldest records, down to 250 records and 12 MiB, so the rewrite happens once
per many commands rather than on every one.

**Clear history** rewrites the file as the single `cleared` record. It removes
every record of that Shell from disk, which is the point: the history is where
a secret printed by a command would stay. A running or queued block is not
affected; it is written after the `cleared` record when it ends. Clearing is
per Shell.

### What a restart of Pockode finds

On load, a Shell has no process; `shells.json` says where the next one starts,
and the history file says what happened. One that had a process before is
`ended` (its `spawned` is stored), so the user is told before the next command,
not by the divider after it. A block that was running when Pockode
was killed without a graceful shutdown (`kill -9`, power loss) is simply not
there: it was never written. That is the cost of writing a block when it ends,
and it is accepted.

## RPC contract

All methods are **worktree scoped** — `shell.*` in `ws/rpc_shell.go`, bound to
the connection's worktree like `session.*`
([websocket-rpc-design.md](websocket-rpc-design.md#method-naming-convention)).
Two subscriptions follow the existing shape: a list (like `session.list.*`) and
one Shell (like `session.detail.*`, keyed by Shell id). Subscription ids are
chosen by the client ([websocket-rpc.md](code/websocket-rpc.md#lifecycle)).

### Live state

What a Shell is doing now. It is held in memory, sent in snapshots and in
`shell.live`, and never written into a record.

```ts
type ShellProcess = "none" | "starting" | "ready" | "busy"

type ShellLive = {
  process: ShellProcess
  ended: boolean          // process is none because a process ran and ended (exit,
                          // Kill reaching the shell, a Pockode stop, a failed
                          // start), not because none ever started; false while
                          // one runs
  shell?: "zsh" | "bash"  // what actually runs, while a process exists
  cwd: string             // the last known directory (shells.json `cwd`)
  queued: QueuedCommand[] // in the order they will be written
  running?: RunningBlockHead  // while busy
  masked_input: boolean   // only ever true while busy
  full_screen: boolean    // only ever true while busy
}

type QueuedCommand = { run_id: string; command: string; submitted_at: string }

type RunningBlockHead = {
  run_id: string
  command?: string        // absent for a line Pockode did not write
  cwd: string
  submitted_at?: string
  started_at?: string     // absent until S
}

type RunningOutput = {
  run_id: string
  head_end: number        // h
  tail_start: number      // t; equal to h while nothing is omitted
  total: number           // n
  lines: string[]         // lines [0, h) then [t, n)
}
```

### Other types

```ts
type ShellListItem = {   // no name: named by command while busy, else by cwd's last element
  id: string
  created_at: string
  process: ShellProcess
  ended: boolean          // as ShellLive's
  command?: string        // the running block's command, while busy
  cwd: string             // as ShellLive's; a change is a shell.list.changed update
}

type ShellRecord = BlockRecord | RestartRecord | StartFailedRecord | ClearedRecord  // as on disk
```

### Methods

| Method | Params | Result |
|---|---|---|
| `shell.list.subscribe` | `{ id }` | `{ supported: boolean, shells: ShellListItem[] }` |
| `shell.list.unsubscribe` | `{ id }` | `{}` |
| `shell.create` | `{}` | `ShellListItem` |
| `shell.delete` | `{ shell_id }` | `{}` |
| `shell.subscribe` | `{ id, shell_id, limit? }` | `{ shell: ShellListItem, live: ShellLive, output?: RunningOutput, records: ShellRecord[], has_more: boolean, server_time: string }` |
| `shell.unsubscribe` | `{ id }` | `{}` |
| `shell.records.page` | `{ shell_id, before_seq, limit? }` | `{ records: ShellRecord[], has_more: boolean }` |
| `shell.run` | `{ shell_id, command }` | `{ run_id: string, queued: boolean }` |
| `shell.input` | `{ shell_id, text }` | `{}` |
| `shell.control` | `{ shell_id, key: "interrupt" \| "eof" }` | `{}` |
| `shell.kill` | `{ shell_id }` | `{}` |
| `shell.clear` | `{ shell_id }` | `{}` |

- **`shell.list.subscribe`** — every Shell of the worktree, oldest first. The
  list is never long, so it is not paged. `supported` is false on a platform
  without Shells (Windows), with an empty list; the client says "not
  supported" from it rather than from a failed call.
- **`shell.create`** — makes a Shell with no process. The process starts on the
  first `shell.run`, so creating a Shell costs nothing until it is used.
- **`shell.delete`** — [stops](#how-a-process-is-stopped) its process, then
  deletes its history file and removes it from `shells.json`, in that order so
  a failure in between never leaves a history file nothing names. Its subscribers
  get `shell.deleted`.
- **`shell.subscribe`** — the live state, the running block's output while
  busy, and the newest `limit` records (default 50, at most 200), oldest first,
  with whether older ones exist. `shell.records.page` fetches the records
  before a seq, the same paging as a chat's history
  ([agent-chat.md](agent-chat.md#history-paging)). `server_time` is the
  server's clock as the result was built, as the chat's history sends it: a
  running block's `started_at` in the snapshot is counted against this reading
  plus however long ago the result arrived, never against the phone's own
  clock. A page from `shell.records.page` holds only finished records, so it
  needs none.
- **`shell.run`** — [as above](#commands): writes, queues, or starts a process
  and queues. `queued` says it is waiting.
- **`shell.input`** — `text` and then `\r` to the PTY. Only while busy.
  `text` may be empty: a bare Enter is how a program's "Press Enter" or a
  `[Y/n]` default is answered. Never logged, never stored.
- **`shell.control`** — `\x03` or `\x04`. While busy or starting (a startup
  file waiting for input can be interrupted).
- **`shell.kill`** — SIGKILL to the foreground process group. Only after the
  running command's S.
- **`shell.clear`** — writes the `cleared` record, as [above](#caps-and-clearing).

### Notifications

All are sent to the subscribers of one Shell, `{ id, … }`, except
`shell.list.changed`.

| Notification | Params | When |
|---|---|---|
| `shell.list.changed` | `{ id, operation: "create" \| "update" \| "delete" \| "sync", shell?: ShellListItem, shell_id?: string, shells?: ShellListItem[] }` | a Shell was created, deleted, or its `process`, `ended`, `command` or `cwd` changed. `shell` on create and update, `shell_id` on delete. `sync` carries the whole list in `shells` and replaces what the client holds — what an event-driven list watcher sends when its buffer overflowed ([subscription-system.md](code/subscription-system.md)) |
| `shell.record` | `{ id, record: ShellRecord }` | a record was written. A `block` record ends the running or queued block with the same `run_id`. A `cleared` record means everything before it is gone: the client drops every record it holds with a smaller seq |
| `shell.live` | `{ id, live: ShellLive }` | the live state changed |
| `shell.output` | `{ id, run_id, head_end, tail_start, total, from, lines }` | the running block's output changed |
| `shell.deleted` | `{ id, shell_id }` | the Shell was deleted; the subscription carries nothing more. The `stopped` / `dropped` records written while stopping it are sent before it |

**Applying `shell.output`.** `lines` are the kept lines numbered `from` and up:
those in `[from, head_end)`, then those in `[max(from, tail_start), total)`.
The client drops every line it holds numbered `from` or more and every line in
`[head_end, tail_start)`, then puts `lines` in. Lines it holds below `from` are
unchanged.

`shell.live` and `shell.output` are the [coalesced](#batching-and-subscribers)
ones; `shell.record` is never coalesced. Within one flush the order is records,
then live state, then output, so the `block` record that ends a run arrives
before the live state that no longer shows it running.

Reconnecting is resubscribing: the snapshot is the whole state, so there is no
resume.

### Errors

Refusals that are nobody's failure use one code, `-32017`
(`rpc.CodeShellRefused`), with `data.reason`, following the
convention in [websocket-rpc.md](code/websocket-rpc.md#error-replies):

| `data.reason` | From | Means |
|---|---|---|
| `unsupported_platform` | every method but `shell.list.subscribe` / `shell.list.unsubscribe` | this server runs on Windows |
| `no_supported_shell` | `shell.run` | neither `$SHELL`, `zsh` nor `bash` could be found |
| `busy` | `shell.run` | a command is running and nothing is queued; type into it with `shell.input` |
| `queue_full` | `shell.run` | 16 commands are already waiting |
| `not_running` | `shell.input`, `shell.control`, `shell.kill` | nothing is running to send it to — the command ended in between, or (Kill) it has not started |
| `worktree_deleting` | `shell.create`, `shell.run` | the worktree is being deleted |

A Shell id that names no Shell of the worktree is `InvalidParams` ("shell not
found"), as for a session; so is a command that is empty, too long or has a
control character, and input that is too long or has one, a negative `limit`, and
a `before_seq` that is not positive. Failures that are the
server's — a PTY that cannot be opened, a shell that cannot be executed, a
history file that cannot be written — are `replyInternalError` with the Shell
id, so they are in the log as well as on the phone.

### Outside the namespace: `server.version`

Anything running in a Shell dies when Pockode stops
([above](#when-the-process-ends)), so the Restart and Update confirmations say
how many Shell commands they will stop, beside the AI turns. On a pockode
server the `server.version` result
([websocket-rpc.md](code/websocket-rpc.md#server-installed-version-and-restart))
carries `running_shell_commands` next to `running_turns`:

| Method | Params | Result |
|---|---|---|
| `server.version` | none | `installed: { version?, error?, path }`; on a pockode server also `running_turns` and `running_shell_commands` |

`running_shell_commands` counts the Shells, across every worktree, whose
process is `busy`: a command written to it and not yet ended, started (S) or
not — what `ShellListItem.process` says. That is one running command per
Shell; the commands queued behind a running one, and those waiting for a `starting`
process, are recorded `dropped` by a stop rather than interrupted, and the
confirmation names what will be interrupted. Every busy Shell is in a loaded worktree, since a Shell
process keeps its worktree [loaded](#loaded-worktrees), so the count is
`worktree.Manager.RunningShellCommands`, beside `RunningTurns`, over the loaded
worktrees only. It is `0` on Windows. A cluster's `server.version` does not
gain it, as it has no `running_turns`: a cluster runs no Shell, and its
confirmations for a node's restart count nothing.

## Platforms

macOS and Linux. **Windows is not supported in v1**: ConPTY behaves differently
enough to be its own project, there is no bash or zsh by default, and no
termios to poll. The Windows build compiles the package's types with a
`pty_windows.go` that refuses, `shell.list.subscribe` answers `supported:
false` with an empty list, `shell.list.unsubscribe` works as anywhere, and
every other method answers `unsupported_platform`
([platforms.md](platforms.md#shells-on-windows)).

## Security

A Shell adds **no new capability**. Anyone holding the Pockode password can
already have an agent run any command on this machine; a Shell lets them type
it instead of asking for it.

It adds two risks, and the design answers each:

- **Secrets in the history.** A command that prints a token, an `env` dump, a
  `.env` cat. The history is owner-only on disk (`0600` files in a `0700`
  directory), each Shell has "clear history", and **Pockode never gives the
  history to an AI**: no prompt includes it, no tool exposes it, nothing
  summarises it. It is not hidden from an agent's own file access, though: the
  default data directory is `<project>/.pockode`, owned by the same OS user an
  agent runs as, so an agent told to read it can. Input typed into a running
  program is [never stored by Pockode at all](#masked-input).
- **Untrusted output.** Anything a command prints — a file, a server response,
  a compromised dependency's postinstall — reaches a browser. Every escape
  sequence but colour is [stripped](#escape-filtering) on the server, so output
  cannot write the clipboard, plant a link or retitle anything, and a forged
  block marker without the [nonce](#markers-and-the-nonce) is plain text that
  is then removed. Nothing a command prints, and no directory name, is ever
  interpreted by the shell's prompt ([Markers](#markers)).

## Out of scope for v1

- Windows.
- Full-screen programs (vim, less, htop, tmux) — [detected and refused](#full-screen-programs).
- Restoring environment variables after a restart.
- An askpass helper; a password is typed into the [masked input](#masked-input).
- Sending a block's output to a chat. The user can copy it.
- Renaming a Shell.
- Multi-line commands.
- Output printed outside a command: background jobs at the prompt, the shell's
  own questions between reading a line and running it.

## Where to read further

| Document | Covers |
|---|---|
| [shell-ui.md](shell-ui.md) | How the web app draws Shells: the sidebar, the block list, the input box and its modes |
| [lifecycle.md](lifecycle.md) | The session process's lease table — the model a Shell's process deliberately does not follow |
| [code/subscription-system.md](code/subscription-system.md) | Watchers, snapshot-then-updates, backpressure |
| [code/websocket-rpc.md](code/websocket-rpc.md) | Wire conventions, error codes, outbound queue limits |
| [port-preview.md](port-preview.md) | Opening the dev server a Shell started from the phone |
