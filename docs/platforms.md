# Platform Support

Which prebuilt binaries exist, how to install them, and what each platform needs
around them. Build details for the release artifacts are in
[scripts/README.md](../scripts/README.md).

## Release Binaries

Every [release](https://github.com/sijiaoh/pockode/releases/latest) attaches one
binary per platform, plus a `checksums.txt` covering all of them and a
`THIRD_PARTY_NOTICES.txt`. Each binary embeds the frontend, so it is the only
thing you need to download; the checksums file is what the install scripts check
it against. The binary embeds the third-party notices too, and serves them at
`/THIRD_PARTY_NOTICES.txt` ([where they come from](../scripts/README.md#notices--third-party-notices)).

| Platform | Architecture | Artifact | Install |
|----------|--------------|----------|---------|
| macOS | Intel (`amd64`) | `pockode-darwin-amd64` | `curl -fsSL https://pockode.com/install.sh \| sh` |
| macOS | Apple silicon (`arm64`) | `pockode-darwin-arm64` | same |
| Linux | `amd64` | `pockode-linux-amd64` | same |
| Linux | `arm64` | `pockode-linux-arm64` | same |
| Windows | `amd64` | `pockode-windows-amd64.exe` | `irm https://pockode.com/install.ps1 \| iex` |

There is no `windows/arm64` artifact; ARM64 machines get the x64 one. Windows 11
on Arm runs x64 binaries, and it runs them without a WOW64 layer — no filesystem
or registry redirection, and system binaries are Arm64X PE files that x64 and
Arm64 processes load from the same locations. That is the part that matters here,
more than speed: everything Pockode does differently on Windows is a path lookup
(finding the `bash.exe` inside Git for Windows, stepping around the WSL `bash.exe`
in the system directory, resolving an AI CLI that is not on the inherited `PATH`).
Under emulation those resolve exactly as they would natively. The CPU cost lands
on a process that is idle almost all the time — Pockode is a WebSocket server that
shells out, and the two things that actually burn CPU, `git.exe` and the AI CLI,
are separate processes running natively (Git for Windows has shipped a native
Arm64 build since 2.47.1).

Windows 10 on Arm emulates x86 only, never x64, so it is not supported.
`install.ps1` stops with an error there rather than installing a binary that
cannot start.

What would change the decision: a bug that only reproduces under emulation, or
someone actually asking for a native build. Neither the build script nor CI is an
obstacle — `windows/arm64` is a first-class Go target and GitHub has offered
`windows-11-arm` runners since August 2025. Until then a second artifact only adds
a choice to the download page and a variable to every bug report, in exchange for
something emulation already provides.

## Browsers

The oldest browser versions the app runs in are listed once, as `browsers` in
[`site/data/messaging.yaml`](../site/data/messaging.yaml); the README and
[pockode.com/docs/install](https://pockode.com/docs/install/#browsers) show
that list, and nothing here repeats the numbers. On an iPhone or iPad, Safari's
version is the iOS version, and on an iOS older than the listed one every other
browser runs on Safari's engine too, so no browser there can open the app: the
fix is an iOS update.

The floor is not chosen here. It is, per browser, the newest of Vite's default
build target and the versions Tailwind compiles its CSS for, so upgrading
either can raise it; `web/tests/browserFloor.test.ts` fails until the list
matches the toolchain again. It covers syntax only: a browser API newer than the
floor is feature-detected before use ([web/AGENTS.md](../web/AGENTS.md#浏览器底线)).

## Verifying the Download

Both install scripts check the file they downloaded against the `checksums.txt`
published with the same release, and they do it before anything is installed.
Nothing reaches the install directory unless the hash matches: the download is
discarded, the copy you already had stays where it is, and on Windows your
`PATH` is left alone. All of the failures below go to stderr and end the run
with a non-zero status. The three that can happen on either platform are worded
the same way on both and say `Nothing was installed:` outright; the fourth is a
macOS and Linux case that stops before there is anything to install at all.

**The download does not match the checksum.** This is a security event, not a
flaky download to retry your way past. The file you were served is not the file
that was released — it was corrupted on the way, or something changed it — and
the message names the file, the hash that was expected and the one that arrived.
Do not run it.

There is one benign explanation, and it only applies to a default install — not
to a named version, and not to `install.ps1 -Url`: the binary and `checksums.txt`
are two separate requests for `latest`, so a release published between them pairs
the binary you were served with the checksums of the release that replaced it. The script adds a line saying so in
exactly that case, and a second run then succeeds. If it fails again the
mismatch is real — stop there and
[report it](https://github.com/sijiaoh/pockode/issues).

**`checksums.txt` could not be downloaded.** Almost always this means the release
predates checksums — `v0.16.0` is the first one that ships them. **Releases made
before that cannot be installed by these scripts at all**, because there is
nothing to check the download against — install a newer release. The message
carries the URL it tried and the underlying network error, so a genuine network
or mirror problem is distinguishable from an old release.

**`checksums.txt` does not list your platform's file.** That is a broken release
rather than a broken machine, and there is nothing to fix on your side: please
[report it](https://github.com/sijiaoh/pockode/issues) and install a different
version meanwhile.

**Neither `sha256sum` nor `shasum` is installed.** A macOS and Linux case only,
and the one failure that is about your machine rather than about the release: it
stops the run before anything is downloaded, and the way out is to install either
tool — see [Installing on macOS and Linux](#installing-on-macos-and-linux).

### Checking it yourself

`checksums.txt` is a release asset like the binaries, so it sits beside them:

```
https://github.com/sijiaoh/pockode/releases/latest/download/checksums.txt
https://github.com/sijiaoh/pockode/releases/download/v0.16.0/checksums.txt
```

Each line is a 64-character lower-case hex hash, two spaces, then the bare asset
name — the same name you downloaded, with no directory in front of it:

```
8f45b48ec1d48a1d7654c59bd3c6b33047cfbf9d20c925fc8ac0c08e85374cb9  pockode-darwin-amd64
```

That is the standard `sha256sum` format, so a binary you downloaded by hand can
be checked with the tools you already have:

```bash
sha256sum pockode-linux-amd64        # or: shasum -a 256 pockode-linux-amd64
grep pockode-linux-amd64 checksums.txt
```

```powershell
(Get-FileHash pockode-windows-amd64.exe -Algorithm SHA256).Hash
Select-String pockode-windows-amd64.exe checksums.txt
```

`Get-FileHash` prints upper-case hex while the file is lower-case; compare
case-insensitively.

## Installing on macOS and Linux

```bash
curl -fsSL https://pockode.com/install.sh | sh
```

Then run `pockode` from the project directory you want to work in — that is what
it operates on by default (`-work`) — and scan the QR code it prints:

```bash
pockode -password YOUR_PASSWORD
```

The script downloads the binary for your OS and architecture into
`~/.local/bin/pockode`. Nothing about it needs `sudo`: the directory is yours, and
the script creates it if it is not there yet.

Many systems do not have `~/.local/bin` on `PATH`, so a first install often ends
by saying so, with the line to add for your shell and the full path to start
this copy with meanwhile:

```
/home/you/.local/bin is not on your PATH. To add it, run:
  echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc
and open a new terminal.

Done! Until 'pockode' finds this copy, start it with its full path:
  /home/you/.local/bin/pockode -password YOUR_PASSWORD
```

The file it names follows your login shell: `~/.zshrc` for zsh, `~/.bashrc` for
bash on Linux and `~/.bash_profile` on macOS, `fish_add_path` for fish, and
`~/.profile` for anything else. Once `pockode` resolves to the installed copy the
script just says `Done!`.

**Upgrading** is re-running the same command; it replaces the file in place.
A Pockode that is already running keeps running the old version until it is
restarted — from the app, without a terminal; see
[Restarting into a New Version](#restarting-into-a-new-version). A newer
release can also be installed from the app itself; see
[Updating from the App](#updating-from-the-app).
**Uninstalling** is `rm ~/.local/bin/pockode` — the `.pockode` directory in each
of your projects, with its sessions, settings and work items, is left alone.

Before any of that the download is verified, so a file that fails never reaches
`~/.local/bin` — see [Verifying the Download](#verifying-the-download). The check
needs `sha256sum` or `shasum`; Linux and busybox ship the first, macOS the
second. Which one you have is looked for *before* the download, because a machine
that cannot verify should not install: with neither, you get an error naming the
tools — install coreutils or perl — and not a single byte is fetched.

If the script stops with `Nothing was installed: you cannot write to` your
`~/.local` or `~/.local/bin`, an earlier command run with `sudo` left that
directory owned by root. The default install will not reach for `sudo` to get
past it; the message prints the `sudo chown` that gives the directory back to
you — run it and install again — or install elsewhere with `--install-dir`.

### Moving from `/usr/local/bin`

Installs made before `~/.local/bin` became the default put `pockode` in
`/usr/local/bin`. That directory is on every default `PATH`, often ahead of
`~/.local/bin`, so the old copy can keep running after an upgrade. The script
checks which `pockode` your shell actually finds, and when it is not the one just
installed it says so on stderr, with the command that removes it:

```
Warning: 'pockode' runs /usr/local/bin/pockode, not the copy just installed at /home/you/.local/bin/pockode.
It comes first on your PATH, so it will keep running instead of this one.
If it is an older install, remove it with:
  sudo rm /usr/local/bin/pockode
```

Run that once and the old copy is gone; the warning does not come back. The
same warning appears for any other `pockode` that shadows the new one, which is
why it asks you to check that it really is an old install first. If
`~/.local/bin` already comes first on your `PATH` there is no warning — the old
copy is simply never run — and `sudo rm /usr/local/bin/pockode` tidies it away.

### Installing somewhere else

To keep `pockode` in `/usr/local/bin` or any other directory, name it:

```bash
curl -fsSL https://pockode.com/install.sh | sh -s -- --install-dir /usr/local/bin
curl -fsSL https://pockode.com/install.sh | POCKODE_INSTALL_DIR=/usr/local/bin sh
```

A relative path or a leading `~` is resolved against your current directory and
home. If you can write to the directory, it is installed exactly like the default,
without `sudo`. If you cannot, the script says `You cannot write to DIR, so
installing there needs sudo.` and uses it — only after the download has passed
verification, so a bad download never gets as far as a password prompt. That is
the one case the script ever uses `sudo`, and it is always one you asked for.

Name the directory again on every upgrade: the script does not remember it, and
a plain run installs a second copy into `~/.local/bin` — with the warning above
if your directory comes first on `PATH` and keeps the old version running.
Uninstalling is `rm` — or `sudo rm` — of the file you put there.

### Installing a specific version

By default you get the latest release. Ask for a particular one — any tag
`v0.16.0` or newer from the
[releases page](https://github.com/sijiaoh/pockode/releases), since
[older ones ship no `checksums.txt`](#verifying-the-download) — when a new
version broke something and you need the previous one back, or when several
machines have to run the same version:

```bash
curl -fsSL https://pockode.com/install.sh | POCKODE_VERSION=0.16.0 sh
curl -fsSL https://pockode.com/install.sh | sh -s -- --version 0.16.0
```

The two are equivalent, and the flag wins if both are set — the same holds for
`--install-dir` and `POCKODE_INSTALL_DIR`. There are two because a pipe gives the
script no arguments of its own: `sh -s --` is the shell's way to hand them over,
and the environment variable is the shorter thing to type in front of it.
`v0.16.0`, `0.16.0` and `latest` are all accepted — the same
spellings `install.ps1` takes for `-Version`. Anything else is rejected before
the download, since the version is pasted into a release URL.

Confirm what you ended up with:

```bash
pockode -version
```

A version that has no release, a release with no binary for your platform, or a
download that fails verification all fail with the URL they tried rather than a
bare 404 — nothing is installed, and the copy you already had stays where it is.

The two options, `--version` and `--install-dir`, combine freely. `install.ps1`
also has `-Url` and `-Uninstall`; on macOS and Linux each of those is already a
single command — `curl -o` plus `chmod +x` installs a binary from anywhere, and
`rm` uninstalls. The full usage text:

```bash
curl -fsSL https://pockode.com/install.sh | sh -s -- --help
```

## Installing on Windows

```powershell
irm https://pockode.com/install.ps1 | iex
```

Then start it in your project directory and scan the QR code, exactly as above:

```powershell
pockode -password YOUR_PASSWORD
```

The script puts `pockode.exe` in `%LOCALAPPDATA%\Programs\Pockode` and adds that
directory to your user `PATH`. None of it needs administrator rights — like
`install.sh`, it installs into your own user directory; unlike it, it puts that
directory on `PATH` for you rather than printing the line to add.
**Open a new terminal afterwards**: the one you ran the command in resolved its
`PATH` when it started.

Re-running the same command upgrades in place — once Pockode is stopped:
Windows does not let a running `pockode.exe` be overwritten, and the script
says so and asks you to stop it first. Updating from the app has no such step,
since it renames the running file out of the way instead of overwriting it —
see [Updating from the App](#updating-from-the-app).

The download is verified here as well — see
[Verifying the Download](#verifying-the-download). Nothing has to be installed
for that: `Get-FileHash` comes with PowerShell, so unlike `install.sh` this
script has no missing-tool case to report.

Piping into `iex` cannot pass arguments, so anything but a default install goes
through a script block instead:

```powershell
& ([scriptblock]::Create((irm https://pockode.com/install.ps1))) -Version v0.16.0
& ([scriptblock]::Create((irm https://pockode.com/install.ps1))) -InstallDir D:\tools\pockode
& ([scriptblock]::Create((irm https://pockode.com/install.ps1))) -Url https://mirror.example/pockode-windows-amd64.exe
& ([scriptblock]::Create((irm https://pockode.com/install.ps1))) -Uninstall
```

`-Url` takes the binary from somewhere other than a GitHub release — a mirror, or
a build that has not been released yet. A mirror has to carry a `checksums.txt`
beside the binary, listing it under the file name the URL ends in, or the
download is refused. Both files come from the mirror, so the check catches a
copy that arrived corrupt or truncated — not a mirror that is serving you
something else on purpose. For a mirror you do not control, compare the hash
against the release's own `checksums.txt`. `-InstallDir` has to be repeated on every later run, `-Uninstall`
included: the script only knows about the directory it is given. Leave it off
and an upgrade installs a second copy in the default location while `pockode`
keeps resolving to the first one — the custom directory went onto `PATH`
earlier, so it still wins.

Uninstalling removes `pockode.exe` and the `PATH` entry, plus the install
directory itself if nothing else is left in it. It deliberately leaves
the `.pockode` directory in each of your projects alone — sessions, settings and
work items stay where they are.

There is no winget, scoop or chocolatey package. All three would point at the same
release asset this script downloads, so none of them replaces it — each only adds
a manifest to keep current with every version, one of them through a pull request
to a repository this project does not own. Worth revisiting once the Windows build
has users.

`install.sh` still covers macOS and Linux only, but under Git Bash, MSYS or Cygwin
it now points at the command above instead of failing with `Unsupported OS`.

Downloading `pockode-windows-amd64.exe` from the
[latest release](https://github.com/sijiaoh/pockode/releases/latest) and running
it directly still works if you would rather not run a script. Nothing in the
server depends on the file name or where it lives.

## Updating from the App

Settings → Pockode — and, for a cluster manager, the version button in the
cluster panel's header — lists the releases newer than both the running and
the installed version: **latest**, the newest final release, and **alpha**, the
newest prerelease when it is newer still. **Update** does what the install
scripts do: it downloads this platform's file from that release and checks it
against the same release's `checksums.txt`. It also runs the file with
`--version`, and only then renames it over the executable Pockode was started
from. If that is a symlink, the file it points to is replaced and the link
stays. Pockode then restarts into the new file as in
[Restarting into a New Version](#restarting-into-a-new-version). Every failure
before the rename leaves the installed file as it was. What each screen says,
and each failure's wording, is in [self-update-ui.md](self-update-ui.md).

- **The releases come from GitHub.** Pockode asks only when you press Check
  again — at most once a minute — and never on its own. It honours
  `HTTPS_PROXY` like any other download, and a machine that cannot reach
  `github.com` shows that it couldn't check. It never says "up to date" in
  that case. How it caches, and how it copes with GitHub's rate limit, is in
  [code/self-update.md](code/self-update.md#asking-github-rarely).
- **No downgrades, no version picker.** To go back, or to pin a version, run
  the install script with a version
  ([Installing a specific version](#installing-a-specific-version), `-Version`
  on Windows), then press Restart in the app.
- **The file is shared.** Every Pockode started from the same executable — a
  cluster manager and its nodes, or several servers — runs the new version
  only after its own restart. In cluster mode, **Restart all outdated** does
  that for the nodes. Only one install runs at a time per OS user.
- **On Windows it works while Pockode runs.** The running `pockode.exe` is
  renamed to `pockode.exe.<timestamp>.old` beside it, and the new file is
  renamed into its place. A later start of Pockode deletes each `.old` file
  once nothing runs it any more; until then a node still running it keeps it.
  Antivirus scanning the new file can hold the update up for a while; each
  rename waits for it for up to 30 seconds.
  If the old file cannot be moved back after a failed rename, the app says
  where it is.

Update is not offered in the cases below, and the app says why. **Restart**
is still offered in every one of them:

| Case | What to do instead |
|---|---|
| A development build: a version that is not a release, such as the `dev` that `scripts/build.sh` gives by default — also the repository's own Docker image, which is built from source | Rebuild from source (a newer image, for Docker), or install a release with the install script. No release check is made |
| Pockode cannot write to the executable's directory — `/usr/local/bin` installed with `sudo`, say, or a directory under Program Files | The app shows the command for this OS. On macOS and Linux, run `install.sh --install-dir <dir>` from a terminal and then Restart from the app; or reinstall into the default `~/.local/bin` and start Pockode from there, so that later updates work from the app. On Windows, install with the default `install.ps1` and start Pockode from there; or replace the file from an administrator PowerShell after stopping Pockode |
| A release build runs in a container (Docker, Podman, Kubernetes) | Pull or build a newer image: a file replaced inside a container is gone with it |
| The release has no file for this platform, or no usable `checksums.txt` | Only that release loses its Update. Install another release with the script, or wait for the next one |

## Restarting into a New Version

Installing a new version replaces the file on disk; the process that is running
goes on running the version it started with. [Updating from the
App](#updating-from-the-app) ends with this restart. After an install from a
terminal, there are two ways to make Pockode use the new file without going
back to the terminal:

- **From the app**: Settings → Pockode shows the running version beside the
  installed one and offers **Restart**. In cluster mode the version button in
  the panel's header does the same for the cluster manager, and the panel
  restarts the nodes — each from its card, or every outdated one at once —
  without their passwords; a node started by a build from before that is
  stopped and started once instead, with its password. Each node still has its
  own Settings → Pockode too. What the screens say is
  [restart-ui.md](restart-ui.md).
- **On macOS and Linux**: `kill -USR1 <pid>`. A server's PID is the `pid` in
  its project's `.pockode/server.json`; a cluster manager writes no such file,
  so find it with `pgrep -f 'pockode cluster'` or `ps`.

Either way Pockode first runs the installed file with `--version`; if that
fails — the file is gone, truncated, or built for another architecture — the
restart is refused and Pockode keeps running as it was. Otherwise it shuts down
as it does on Ctrl+C — running AI turns are stopped, sessions and their history
are kept — and starts the installed file again with the same options, in the
same directory, with the same password and the same environment — a `PATH`
changed since is not seen; that takes starting Pockode from a new terminal. The
password is passed through `POCKODE_PASSWORD`, never the command line, so a
`-password` you typed is not on the new process's command line.

How the old process makes way differs:

- **macOS and Linux** replace the program inside the same process: the PID,
  the terminal and whatever started it (a shell, `systemd`) stay the same, and
  Ctrl+C in that terminal still stops it.
- **Windows** starts a new process, with a new PID. Started from a terminal,
  the old process stays until the new one ends and then hands back its exit
  code, so the prompt does not come back while Pockode is still running and
  Ctrl+C still reaches it; started any other way (a cluster node, Task
  Scheduler, a service wrapper), the old process exits at once. A restart
  there delivers a new version only after
  [Updating from the App](#updating-from-the-app): the install script cannot
  overwrite a running `pockode.exe`, so after it you stop Pockode and start it
  again yourself.

**One thing cannot be checked in advance:** whether the new version accepts the
options the old one was started with. If a release removes or renames an option
you use, the restart is accepted and the new version exits with an error about
that option; the app says it has not come back. The reason is on the
process's stderr — the terminal it was started in — not in `server.log`, which
the new version had not opened yet.
Read the [release notes](https://github.com/sijiaoh/pockode/releases) before
upgrading, and start Pockode again with the options changed. (The deprecated
`-auth-token` is the exception: it is carried over as `-password`, so a restart
into a version that has dropped it still works.)

How it is implemented is [code/self-restart.md](code/self-restart.md).

## Git on Windows

Pockode's git and worktree features shell out to the `git` CLI. macOS and Linux
usually already have it; on Windows install
[Git for Windows](https://git-scm.com/download/win) and make sure `git` is on
`PATH`.

Git for Windows matters for a second reason: it is also where Pockode finds the
`bash` it needs for the worktree setup hook. That part is optional — without it
worktrees are still created, only their setup script is skipped, and Pockode says
so in the app rather than only in the log (see below).

## AI CLIs on Windows

Pockode runs `claude` and `codex` as subprocesses on every platform, so at least
one of them has to be installed and reachable. The startup banner reports what was
found:

```
    ▸ Agents claude  codex (not found)
```

If neither is found the banner says so and points at the fix, because otherwise
the first sign would be a session failing to start days later.

Finding them is where Windows differs, in three ways:

- **A CLI installed inside WSL is invisible.** WSL and Windows have separate
  filesystems and separate `PATH`s, and `npm install -g` inside WSL installs into
  the Linux one. Install the CLI on the Windows side.
- **Restart Pockode after installing a CLI** — from a new terminal: a restart
  from the app keeps the old environment too
  ([Restarting into a New Version](#restarting-into-a-new-version)). A process keeps the environment it
  was started with, so the `PATH` entry an installer appends is not visible to an
  already-running `pockode.exe` — the CLI is right there, but the `PATH` Pockode
  inherited is stale. To soften that, a CLI that is not on `PATH` is also
  looked for where its installer writes — `%USERPROFILE%\.local\bin` for
  Claude Code, `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin` for Codex, and
  `%APPDATA%\npm` for either — and its directory is added to the end of the
  CLI's own `PATH`
  ([details](code/agent-integration.md#finding-the-binary)). The "not found"
  error lists every directory it tried, so the conclusion is checkable from
  your side.
- **A `%VARIABLE%` in your project path can be rejected.** `npm install -g`
  installs the CLIs as `claude.cmd` / `codex.cmd`, and Windows runs batch files
  through `cmd.exe`, which expands `%NAME%` even inside quotes. Pockode hands the
  CLI a path under your project directory, so if that path contains a `%NAME%`
  naming a variable that is actually defined, it refuses to start the session and
  names the variable instead of silently passing a different path. A path with a
  lone `%`, such as `C:\50% done\proj`, is fine. Rename the directory, or install
  the CLI as a native `.exe`.

## Worktree Setup Hook on Windows

The setup hook is a bash script: `worktree-setup.sh` in the data directory
(`.pockode/` unless `-data` says otherwise), run after a new worktree is
created.

Windows has no bash of its own, so Pockode looks for the `bash.exe` bundled with
Git for Windows — first in the installation that the `git.exe` on `PATH` belongs
to, then in the default install locations
(`%ProgramFiles%\Git`, `%ProgramFiles(x86)%\Git`, `%LocalAppData%\Programs\Git`).
A portable or relocated install therefore wins over a stale copy under
`Program Files`.

`bash.exe` is deliberately not resolved through `PATH`: Windows 10 and later ship
one in the system directory that launches WSL, which would run the hook inside a
Linux VM where the Windows paths it is handed do not resolve.

**If no bash is found, the hook is skipped and the worktree is still created** —
and you are told in the app, not just in the log. The New Worktree sheet says up
front that the setup script will not run and why; after creation it stays open on
"this worktree was created, but its setup script did not run" until you dismiss
it; and the same notice sits under Settings → Worktree → Setup Hook for as long as
the condition lasts. Each of them names the two ways out: install Git for Windows,
or delete `worktree-setup.sh` so Pockode stops trying to run it.

The server log still carries the same `worktree setup hook skipped` warning, with
the full list of paths that were tried. That list is what makes a non-standard git
install diagnosable — scoop, chocolatey shims or a portable copy unpacked
somewhere custom can keep `bash.exe` outside the locations above.

Hooks are bash scripts on every platform; there is no PowerShell (`.ps1`) hook.
A second hook format would mean the same setup knowledge lives in two files that
drift apart quietly — and the failure mode it introduces is worse than the one it
removes: today the hook is skipped and says so, whereas a `.ps1` alongside a `.sh`
would run different logic on Windows that a macOS colleague would never see go out
of sync. The gap it would close is also narrow: on Windows, installing git
essentially means installing Git for Windows, which brings `bash.exe` with it.
Worth revisiting only for a case that installing Git for Windows cannot fix, such
as a policy that forbids it, or a hook that genuinely needs PowerShell.

## Shells on Windows

[Shells](shell.md) — a terminal per worktree, run from the app — are macOS and
Linux only. A Pockode server on Windows has none: the Shell list says it is not
supported there, and every request that would make or use a Shell is refused as
`unsupported_platform`. The app then offers no New shell button, and a Shell
link opened from another machine says Shells aren't available on Windows
([shell-ui.md](shell-ui.md#not-supported-windows)). Worktrees, sessions and
everything else work as usual.

Installing Git for Windows does not change this, though it brings a `bash.exe`.
A Shell is a bash or zsh in a pseudo-terminal, and Windows' own (ConPTY)
behaves differently enough to be a project of its own
([why](shell.md#platforms)).

## Paths on Windows

Anywhere Pockode takes a directory from you — the `-work`, `-data` and
`-log-file` flags, a cluster node's path, the worktree base directory setting —
both separators work, and a leading `~` is expanded to your home directory.

That last part is worth stating because it is not the shell doing it. `bash` and
`zsh` expand `~` before the server ever sees it; neither `cmd.exe` nor PowerShell
does, so on Windows `-work ~\projects` reaches the server verbatim. Pockode
expands it itself, which is why the same value behaves the same on every
platform.

## File Permissions on Windows

Unix mode bits are not access control on Windows — Go maps them only to the
read-only attribute, and a file inherits the ACL of its parent directory
instead. That matters because the default ACL below a drive root grants every
local account read access: a data directory at `C:\dev\app\.pockode` would be
readable by everyone on the machine, while the same directory under
`%USERPROFILE%` would not.

So Pockode does not rely on mode bits there. At startup it replaces the data
directory's ACL with one naming only you, SYSTEM and Administrators, and the
files inside — `server.json`, `relay.json`, session transcripts, `server.log` —
inherit it. In `-git` mode the `.git` directory Pockode creates is restricted
the same way, so the PAT in `.git\.git-credentials` stays covered even though
git rewrites that file after every push. Administrators stay on the list
deliberately: they can take ownership of any file regardless, so removing them
would break backup and antivirus tools without keeping anything secret.

Two consequences worth knowing:

- **Another Windows account cannot use the same data directory.** That is the
  point of the change, and it matches how `0700` behaves on unix — but if you
  previously shared a project directory between two accounts, the second one
  will now be denied.
- **On FAT or exFAT there is nothing to restrict.** A project on a removable
  drive has no ACLs at all. Pockode logs a warning naming the path and starts
  anyway rather than refusing to run; treat the credentials there as readable by
  anyone with access to the drive.

The reasoning behind restricting a directory rather than each file, and behind
each of the choices above, is in
[Authentication → Credentials on Disk](code/authentication.md#credentials-on-disk).

## Running in the Background on Windows

Task Scheduler with "run whether user is logged on or not" is the way to keep
Pockode running without a logged-in session, and it works. A Windows service works
too, but only behind a wrapper such as NSSM or WinSW: `pockode.exe` is an ordinary
console program and does not speak the service control protocol `sc create`
expects.

Both of those launch with no console at all, which used to matter in cluster mode:
asking a node to exit relied on a Ctrl+Break console event, so exactly the
always-on setups the product is aimed at would have gone straight to a forced
kill. A node is signalled through a named kernel event now, which has nothing to
do with consoles — see
[Asking a node to exit on Windows](cluster.md#asking-a-node-to-exit-on-windows).

Three things that are easy to get wrong here:

- `Start-Process -WindowStyle Hidden` is *not* running without a console. It still
  gets one; only the window is hidden. Console-based shutdown always reached those
  processes, as it did when starting from a terminal or with `-NoNewWindow`. Only
  services and logged-off scheduled tasks were ever affected.
- Starting an AI CLI does not flash a console window. Pockode gives it a console
  of its own with no window attached, in every mode. In cluster mode the same
  holds for everything a node starts — git, hooks, and what those start in turn —
  because the node itself runs on a windowless console they inherit; see
  [cluster.md](cluster.md#asking-a-node-to-exit-on-windows).
- Closing the terminal a cluster was started from no longer takes its nodes down
  with it. Stop a node from the UI instead; see the same section above for why the
  behaviour changed.

## Developing Pockode on Windows

The scripts in `scripts/` are bash, run only on macOS and Linux. Use WSL on
Windows.

That is a decision, not an oversight. Release artifacts are cross-compiled by CI
on macOS, and what a Windows user downloads is a single `.exe` with the frontend
embedded, so whether the build chain is portable never reaches them. `build.sh`
may well work under Git Bash — MSYS rewrites the `-o` path it hands to the native
`go.exe` — but that has never been verified, and WSL is the supported answer.

The server test suite does run on `windows-latest`; the frontend one does not, and
deliberately. The realistic Windows-only frontend failure is a lockfile missing a
platform-specific optional binary, and the workspace's one lockfile carries the
full set of `win32` artifacts. What is left — case sensitivity, line endings —
is stricter on Linux, so a Windows leg would catch nothing the existing one
misses. The release-path shell suite runs on `ubuntu-latest` alone; Windows is
out of scope for it for the same reason as for the scripts it tests.

This was decided while the project took no code contributions. It now accepts
them ([CONTRIBUTING.md](../CONTRIBUTING.md)), so "frontend development on Windows
has never been exercised" is no longer hypothetical and this section should be
re-evaluated; until then, contributors on Windows use WSL.
