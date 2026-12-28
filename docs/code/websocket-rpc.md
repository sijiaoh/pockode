# WebSocket JSON-RPC

Pockode's frontend-backend communication is based on the JSON-RPC 2.0 protocol over WebSocket. This document explains the design decisions and implementation mechanisms of this communication system.

## Why WebSocket

```
Mobile App ──WebSocket──▶ Relay Server ──WebSocket──▶ User PC (behind NAT)
```

Pockode needs to traverse NAT to access the development environment on the user's PC. Since hosts behind NAT cannot be directly accessed from outside, the PC must proactively establish a persistent connection to the Relay server. WebSocket natively supports full-duplex communication and server push, making it the natural choice for this scenario.

**Unified WebSocket**: Since real-time communication requires WebSocket, all communication is unified using WebSocket JSON-RPC, avoiding the need to maintain two separate protocols.

## Why JSON-RPC 2.0

1. **Simple protocol**: Only three message types: Request, Response, and Notification
2. **Mature ecosystem**: Go uses `sourcegraph/jsonrpc2`, TypeScript uses `json-rpc-2.0`
3. **Bidirectional peer-to-peer**: Unlike REST's client-server model, JSON-RPC allows bidirectional calls, enabling servers to proactively send notifications

## Namespace Design

Method names are organized using the `namespace.method` format, solving two problems:

1. **Avoid naming conflicts**: Methods from different functional modules are isolated in their respective namespaces
2. **Distinguish scope**: Clearly indicates whether a method is at the worktree level or app level

### Scope Classification

| Namespace | Scope | Handler |
|-----------|-------|---------|
| `chat.*` | worktree | `ws/rpc_chat.go` |
| `workflow_agent.*` | worktree | `ws/rpc_workflow_agent.go`; `workflow_agent.read` and `workflow_agent.image` ([agent-integration.md](agent-integration.md#reading-a-workflow-agents-record)) |
| `session.*` | worktree | `ws/rpc_session.go` |
| `session_view.*` | app | `ws/rpc_session_view.go` |
| `file.*` | worktree | `ws/rpc_file.go` |
| `attachment.*` | worktree | `ws/rpc_attachment.go` |
| `git.*` | worktree | `ws/rpc_git.go`; `git.commit.draft*` in `ws/rpc_git_draft.go` — its `.cancel` is connection-level, so it reaches a draft whose worktree was deleted or switched away from |
| `fs.*` | worktree | `ws/rpc_fs.go` |
| `shell.*` | worktree | `ws/rpc_shell.go`; the [Shell](../shell.md#rpc-contract) contract |
| `worktree.*` | app | `ws/rpc_worktree.go` |
| `command.*` | app | `ws/rpc_command.go` |
| `settings.*` | app | `ws/rpc_settings.go` |
| `work.*` | app | `ws/rpc_work.go` |
| `agent_role.*` | app | `ws/rpc_agent_role.go` |
| `schedule.*` | app | `ws/rpc_schedule.go` |
| `agent.*` | app | `ws/rpc_agent.go` |
| `cli_auth.*` | app | `ws/rpc_cli_auth.go` |
| `cli_profile.*` | app | `ws/rpc_cli_profile.go` |
| `cli_update.*` | app | `ws/rpc_cli_update.go` |
| `cloud_link.*` | app | `ws/rpc_cloud_link.go`; a cluster serves the same methods from `cluster/ws.go` ([cloud-account.md](cloud-account.md#the-cloud_link-rpc)) |
| `port_preview.*` | app | `ws/rpc_port_preview.go` |
| `raw.*` | app | `ws/rpc_raw.go` |
| `remote_url.*` | app | `ws/rpc_remote_url.go` |
| `lan_addresses.*` | app | `ws/rpc_lan_addresses.go`; a cluster serves the same methods from `cluster/ws.go` ([below](#lan-addresses)) |
| `server.*` | app | `ws/rpc_server.go` and `ws/rpc_server_update.go`; a cluster serves the same methods from `cluster/ws.go` |

`auth` and `ping` take no namespace: `auth` opens every connection
([Authentication Flow](#authentication-flow)), and `ping` is the client's
heartbeat, answered `"pong"` on an authenticated connection by both servers
([Liveness](#client-the-ping-heartbeat)).

- **Worktree scope**: Operations that depend on the current working directory (files, Git, etc.)
- **App scope**: Global operations across worktrees (settings, project management, etc.)

`session_view.*` is the one namespace built on reading a worktree other than the
bound one — its sessions outlive it, deletion included — so every method names the
worktree it reads from and binding one says nothing about which of them may be
called. Why that makes those sessions read-only, and what its single non-read is
for, is in [websocket-rpc-design.md](../websocket-rpc-design.md#method-naming-convention);
what a user does with them is [cross-worktree-session-ui.md](../cross-worktree-session-ui.md).
`raw.capability` does the same for an attachment, [below](#raw-capabilities), for
the same reason.

`port_preview.ticket` takes no params and answers `{ ticket }`: a one-time
ticket that logs a [port preview](relay-system.md#logging-in) tab in without
the password. It is refused with `CodeInvalidRequest` when the relay is
disabled or has stopped — the same signal as an empty `remote_url` in the
`auth` reply — since previews do not exist then.

### Server: Installed Version and Restart

`server.version` and `server.restart` are the process itself: the version
installed on disk, and restarting into it (`server/internal/restart`; the UI is
[restart-ui.md](../restart-ui.md)). A pockode server and a cluster serve both,
through one `ws.ServerControl`; the running version is not here, it is the
`auth` reply's.

| Method | Params | Result |
|---|---|---|
| `server.version` | none | `installed: { version?, error?, path }`; on a pockode server also `running_turns` and `running_shell_commands` |
| `server.restart` | none | `{}`, then the connection closes with `1012 Service Restart` |

`installed` is read by running `<path> --version` for every request — an
upgrade replaces the file without the server hearing of it, so nothing is cached
and nothing is pushed. `version` is what it printed (`0.21.0`, `dev`); `error`,
when it could not be read, says why in English, and is also why a restart would
be refused. `path` is the executable saved at startup, the one a restart runs.
`running_turns` counts the sessions, across every worktree, whose turn a
restart stops: one under way, running or blocked, or a permission request still
waiting for its answer after its turn ended. A question an agent posted is not
one — it belongs to the session and survives the restart.
`running_shell_commands` counts the Shell commands a restart interrupts
(`worktree.Manager.RunningShellCommands`; what is and is not counted is in
[shell.md](../shell.md#outside-the-namespace-serverversion)). A cluster's result
has neither count.

A refusal is `CodeRestartRefused` (`-32011`) with `data.reason`, and changes
nothing. The message is written to be shown as it is, with "Pockode" or "The
cluster" as its subject:

| `reason` | When | Message |
|---|---|---|
| `not_runnable` | `<path> --version` fails, or the working directory the process started in is gone — a restart runs there | "The installed pockode at `<path>` didn't run: `<why>`. Pockode kept running; nothing was stopped." |
| `already_restarting` | A restart was accepted already — another client, `kill -USR1` | "Pockode is already restarting." The connection drops for it shortly |
| `shutting_down` | The process is shutting down to exit | "Pockode is shutting down." |

A cluster's `node.restart` refuses with the same code, and `not_runnable` and
`already_restarting` mean the same of the node; it adds `older_node` and
`not_running` ([cluster.md](../cluster.md#restarting-from-the-cluster)).
`@pockode/shared`'s `restartRefusedReason` reads all five, so the code is known
in one place on each side.

**A success reaches the client before the process starts going down.** The
shutdown begins by stopping the relay, so a reply that has merely been written
to the socket may still be in the tunnel when it is torn down, and a client
that sees its connection drop without a reply cannot tell a restart from a
failure. So the request is accepted *held* (`Restarter.RequestHeld`): it is
pending and refuses every later request, but the shutdown loop does not see it
yet. The handler queues the reply, closes the connection with `1012` behind
it, and releases the hold only once the close handshake is over — the client
has answered the close frame — or after 10 s. A client that answers a close has
read every frame before it, and that holds end to end: the relay carries the
connection's frames in order, the close among them, through the local reverse
proxy that reaches `/ws`. `WebSocketStream.CloseAfterFlush` is the close that
can be waited on. The other connections end in the shutdown that follows: the
relayed ones when the relay stops, which comes first, and the direct ones with
`1001` ([Closing on Shutdown](#closing-on-shutdown)).

### Server: Updating to a Release

`server.update_check` and `server.update` install a published release over the
executable a restart runs; the restart into it is the client's ordinary
`server.restart` that follows, refused or accepted exactly as above. Both modes
serve them through the same `ws.ServerControl`, whose `Updater` is one per
process — `server/internal/release` finds the candidates,
`server/selfinstall` replaces the file. The screens are
[self-update-ui.md](../self-update-ui.md); the shapes on the client are
`@pockode/shared`'s, beside `InstalledVersion`.

| Method | Params | Result |
|---|---|---|
| `server.update_check` | `force?` | `{ checked_at?, candidates, latest_version?, check_error?, cannot_install?, installing?, platform, asset }` |
| `server.update` | `version` | `{}` once the file has been replaced |

The check's parts are independent, so each can be drawn on its own:

- **`candidates`** — `{ channel, version, notes_url, unavailable? }`, latest
  then alpha, never `null`. Each is newer than the running version (the
  release package's rule) **and** than the installed one, read afresh as for
  `server.version`: a release already on disk is a restart away, not an
  update. An installed version that is not a release (`dev`, unreadable) sets
  no floor. `unavailable` is `{ reason: no_asset | no_checksums, message }`
  for a release with nothing this platform can install.
- **`latest_version`** — the newest final release whether or not it is a
  candidate: what an alpha candidate is a prerelease beside when latest is
  not offered (the running or installed version is past it).
- **`checked_at`** — when the candidates were last confirmed. Absent with no
  `check_error` means this process has not checked yet: nobody has sent
  `force` since it started, or the first forced check is still running past
  the caller's own deadline. It is never "up to date".
- **`check_error`** — `{ reason, message }`: `dev_build` (never checked) or
  `unavailable` (the GitHub API and `releases.atom` both failed). The
  candidates of the last good check stay beside it.
- **`cannot_install`** — `{ reason, message, dir?, hint? }`: `dev_build`,
  `container` or `not_writable`, the last with the real file's directory and
  the OS-specific advice (`hint`, commands in backticks) that ends `message`.
  An error finding out — the executable at the saved path is gone, say — has
  `reason` `""`. Restarting is unaffected.
- **`installing`** — `{ version, channel, started_at }` for this process's
  install, whichever client asked for it; `{}` for one another Pockode of the
  same OS user runs (it holds the install lock).
- **`platform`**, **`asset`** — `linux/amd64`, `pockode-linux-amd64`: what
  this server downloads, for copy about a release without it.

Only `force` makes the server ask GitHub. Without it the answer is what the
process already knows — nothing at all on a fresh process — and the only wait
is for a check already under way, which the call joins (at most the check's
own 20 s) so that a second device asking during one gets its answer. With it
the server starts a check, unless one started less than a minute ago, whose
answer it returns instead (joined if still running): one real request a
minute per process at most, a failed one included — a failure is not retried
sooner. Nothing checks on a timer or on connect: every Pockode behind one
address shares GitHub's 60 unauthenticated requests an hour, and a
per-process floor cannot keep them inside it
([self-update.md](self-update.md#asking-github-rarely)).

`server.update` installs `version` only if it is a candidate of the cached
check, measured against the installed version as above — the client never
makes the server install something older, or what is already on disk. It
never checks by itself: until a forced check has answered on this process
there is nothing on offer, and every version is `release_gone`. It answers
when the install ends. The install belongs to the process, not the request:
a dropped connection does not stop it, and the next check shows how it ended;
only its 5-minute budget, counted from the request's arrival, does —
up to the replacement, which is not cut short once begun (on Windows it may
wait out antivirus). The shutdown before an exit or a restart, before it
closes the connections, stops an install still downloading, waits for a
replacement already begun, and keeps a later one from starting
(`Updater.Close`), so a process never goes down between Windows' two renames.
The stopped install answers with reason `""` if its connection still carries
it — a restart's own client sees its connection close either way — and the
next check, from whatever runs next, shows the file unchanged. A failure is `CodeUpdateFailed`
(`-32012`) with `data.reason`, and the message can be shown as it is:

| `reason` | When |
|---|---|
| `release_gone` | `version` is not a candidate (any more) — or, found under the install lock, the file on disk is already that version or newer: another install finished first |
| `not_installable` | This server cannot install at all (`cannot_install`'s reasons) |
| `already_installing` | An install of this process or of another Pockode of the OS user is under way |
| `no_asset` | No build for this platform: the candidate's own `unavailable`, or found while downloading — a 404, or `checksums.txt` not listing it — which is the only way to know when the check came from `releases.atom` |
| `no_checksums` | The release has no usable `checksums.txt`: likewise from the candidate, or from the download |
| `download_failed` | A file of the release could not be fetched or written |
| `checksum_mismatch` | The download is not what the release published |
| `not_runnable` | The download does not run here with `--version`, or reports another version |
| `replace_failed` | The new file could not be renamed into place |
| `restore_failed` | Windows only: the old file was moved aside and could not be put back; the message says where it is |
| `timeout` | The 5-minute budget ran out before the rename |
| `""` | Anything else, by its message |

Every reason but `restore_failed` leaves the executable as it was.
`@pockode/shared`'s `updateFailedReason` reads them, and `UPDATE_BUDGET_MS`
is the budget a client's request timeout has to exceed.

### Raw Capabilities

`raw.capability` answers `{ path, expires_at, worktree }`: a URL path under
`/api/raw/` that a `<video>`, `<audio>`, `<iframe>` or download link loads
without the session token, when it stops working, and the worktree it reads
from (`""` = main). Why it exists and what bounds it are in
[Raw capabilities](authentication.md#raw-capabilities-urls-a-browser-element-loads-by-itself).
An `<img>` never asks for one here: the RPC that describes a raster image —
`file.get`, `git.show.file`, `attachment.get`, `session_view.attachment` —
already carries its URL as `raw_path`, with no second round trip
([file.md](../file.md#loading-image-bytes)).
The params name the content the way the client already reads it, by `origin`
(the frontend's `ContentOrigin`), plus a `scope` of `file`, `root` or
`folder`. A `root` scope is the whole work directory or commit, for a page, and
takes no `path` — the page's own path goes on the URL instead. A `folder` scope
is a `file` origin's folder (`path`, none for the work directory) served as one
zip archive:

| `origin` | Params | Read from |
|---|---|---|
| `file` | `path` (none for `root`) | The connection's worktree |
| `commit` | `hash`, `path` (none for `root`) | The connection's repository; an abbreviated `hash` is resolved to the full one now, since the capability outlives the request and an abbreviation unique today need not stay so |
| `attachment` | `session_id`, `id`, `worktree` (`""` = main) | The worktree it names, which need not be the connection's — as for `session_view.attachment`. Always `scope: "file"`: a capability on a whole attachment store is handed out only inside an image's description |

A param that belongs to another origin is refused with `CodeInvalidParams`, not
ignored: a `worktree` sent with a `file` origin would otherwise read the
connection's worktree while the client believed it had chosen another. So are an
unknown origin or scope, a missing `session_id`, a file scope whose path is not
local or is the root itself, a root scope with any `path`, a folder scope
whose path is not local or whose origin is not `file`
([why](authentication.md#raw-capabilities-urls-a-browser-element-loads-by-itself)), a malformed, unknown, ambiguous or non-commit
`hash`, and an attachment `worktree` that cannot be a worktree's name; the
message says which. A `commit` origin outside a git repository gets
`CodeNotGitRepo`. A connection whose session has ended gets the `auth`
refusal's `session_expired`. Whether the content exists is not checked: content
comes and goes while a capability lives, so each request asks.

A capability for a page also takes `hosts` and `base_url`, for every origin
and scope. `hosts` are the hosts beyond this server that the reader has allowed
the page to reach, each as `URL.host` gives it; the server binds them to the
capability and every response under it carries a policy refusing every other
host ([why](authentication.md#raw-capabilities-urls-a-browser-element-loads-by-itself),
[the design](../page-external-hosts-ui.md)). `base_url` is what the app puts
the returned `path` under to load it (`getApiBaseUrl()`), which says where the
page's own requests go; without it the policy uses each request's `Host`. More
than 50 hosts, a host a CSP source cannot name (an IPv6 literal, a `_`, a
wildcard), the `base_url`'s own host on any port or with a trailing dot, and a
`base_url` that is not an `http(s)` URL are refused with `CodeInvalidParams`. A
`base_url` a policy cannot name (an IPv6 literal) is accepted and names
nothing: the page then gets none of its own files. A capability is a different one for each host set, so the
client's cache keys on it too.

`path` is where to open the content, already percent-encoded: the file for a
file scope, and for a root scope the root with a trailing `/`, a base for
relative URLs rather than something to load — there is no index file, and the
root itself answers `400`. For a folder scope it is the capability with a
trailing `/`, which answers the archive itself, named by its
`Content-Disposition` (only the server knows a work directory's name); `HEAD`
on it runs every check the archive would without sending it
([what a path under it may be](../file.md#transfer)). A page at project path
`docs/site/index.html` is opened at `path` + `docs/site/index.html`, each
segment percent-encoded the same way. A client must pass it
through `apiUrl()` like any other HTTP path. The method is dispatched ahead of
the bound-worktree gate, because an attachment needs no binding; a `file` or
`commit` origin applies the gate's check itself.

`worktree` is in the reply because a client cannot know it otherwise. For a
`file` or `commit` origin it is whichever worktree the connection was bound to
when the request was handled, and requests are handled concurrently: one sent
just after `worktree.switch` may still be answered under the worktree being
left. A download checks it, so a save never reads the same path from the other
worktree ([file.md](../file.md#downloading)).

### Following the Remote URL

`remote_url.subscribe` takes the usual `{ id }` and answers `{ remote_url }` as
it is now; `remote_url.changed` then carries `{ id, remote_url }` whenever the
relay moves the server or remote access ends. Every notification is the whole
current URL, never a delta, and `""` means remote access is over; the field is
never omitted. The `auth` reply keeps its `remote_url` so a client has the
address the moment it connects, before any subscription.

The reply is followed by a `remote_url.changed` carrying the URL as it is
then — sent to every subscriber, for whom it is a harmless repeat, since each
notification carries the whole value. The snapshot is read after the subscription is registered, so no change is
lost between the two — but a change notified in between reaches the client
before the reply, which would then overwrite it with the older URL. The
notification after the reply puts the current one back on top
(`watch/latest.go`, which `cloud_link.subscribe` shares).

A cluster serves the same namespace for its own address, through the same
`ws.RemoteURL`, and its `auth` reply carries `remote_url` as well; a node's
remote URL is not this one but the node's own, in its status.

The web client subscribes once per connection (`useRemoteUrlSubscription`,
mounted by `AppShell` and not re-subscribed on a worktree switch) and writes both
the snapshot and every notification into `wsStore.remoteUrl`, which is what
[port previews](../port-preview.md) read. Unlike other subscriptions, a reset
keeps the value instead of clearing it: opening a preview needs no connection,
and clearing would flicker the entry away on every reconnect. The snapshot that
follows the reconnect replaces it.

web-cluster follows the cluster's URL the same way: its own
`useRemoteUrlSubscription`, mounted once by `App`, writes the auth reply, the
snapshot and every notification into its own `wsStore.remoteUrl`, kept through
a reconnect for the same reason — the Connect panel would otherwise lose its
remote row on every drop. The wire types are `@pockode/shared`'s.

A subscribe that fails keeps the URL too. What auth or the last snapshot
reported is still the likeliest address to work; only whether it has changed
since is unknown. So each `wsStore` holds, beside `remoteUrl`, whether it is
being followed — `remoteUrlRead` (`RemoteUrlRead`: `following`, `reading`,
`failed` with the error) — and `retryRemoteUrl`, which the hook registers while
mounted: the hook lives at the top of the app, the Retry that calls it in the
Connect card. A snapshot sets `following`, a failure `failed`, a Retry
`reading` until it answers. A failure while disconnected is dropped — it says
nothing about the relay — so the reconnect's subscribe settles the status. It
is live state, the store's, kept beside the value it describes; what the card
draws from it is [connect-ui.md](../connect-ui.md#states). An old failure must
not greet the next sign-in: web-cluster resets it to `following` in
`disconnect`, where it also clears `remoteUrl`; `web` keeps `remoteUrl` on
sign-out and resets the status in the hook's `onReset`, which runs when the
subscription is disabled or the connection is gone, not on a reconnect.

### LAN Addresses

Both servers listen on every interface, so a phone on the same Wi-Fi can
already open them; what it lacks is the address. `lan_addresses.subscribe`
takes the usual `{ id }` and answers `{ addresses, port }`;
`lan_addresses.changed` carries `{ id, addresses, port }` whenever the list
changes. Each address is `{ ip, interface, kind }` with `kind` one of `lan`,
`tailscale`, `vpn`. The list is best first and `[]`, never absent, on no
network. Which addresses are offered — IPv4 only, no container bridges, no
link-local, no `hostname.local` — and why is the package comment of
`server/internal/lanaddr`.

The port is sent beside the list because a URL needs both and the page cannot
read it from its own location when it was reached through the relay. A client
builds each URL with `lanUrl` from `@pockode/shared` (`http://<ip>:<port>`);
the types are there too, so that web-cluster reads the same shape. A cluster
serves this namespace for its own machine, with its own port, through the same
`ws.LANAddresses`; how a node's LAN URL follows from it is
[Cluster Mode → LAN URLs](../cluster.md#lan-urls).

Push rather than a one-off request, because the addresses move under an open
screen — a DHCP lease, another Wi-Fi network, a VPN coming up — and a QR code
for a dead address is the failure this exists to prevent. No OS offers a
portable interface-change event, so a `lanaddr.Monitor` per process polls every
5 s and wakes the watcher (`watch/latest.go`, as for the remote URL, including
the resend after the reply); a subscribe reads the interfaces afresh, so a
screen that opens is current even between polls. A change of order alone is a
change: the first address is the one a client offers. The startup banner
reads the same monitor once and lists the URLs in that order
([connect-ui.md → The terminal banner](../connect-ui.md#the-terminal-banner)).

A frontend follows it only while a screen needs it
(`useLanAddressesSubscription` in each, which holds the read locally rather
than in `wsStore`; its states, `LanAddressesRead`, are shared). In `web` that
screen is Settings → Connect, and not in a dev build
([connect-ui.md](../connect-ui.md)); in web-cluster the node list follows it
for the Connect sheet and for the node cards' LAN links on a relay page
([connect-ui.md → The cluster panel](../connect-ui.md#the-cluster-panel)). A
reset keeps the list on screen; the next snapshot replaces it.

A LAN URL is plain HTTP, so the page it opens is not a secure context. That is
a path the app already runs on, not a new one: what the browser withholds there
and what stands in for it is documented where each is used —
`crypto.randomUUID` ([subscription-system.md](subscription-system.md#why-the-id-is-generated-by-hand-without-cryptorandomuuid)),
`crypto.subtle` ([authentication.md](authentication.md#why-the-browser-does-not-hash-the-password)), the clipboard
([cli-login-ui.md](../cli-login-ui.md#copying)). Port previews are not among
the things a LAN URL gives: a preview is a host under the relay's domain and
exists only while the relay does ([port-preview.md](../port-preview.md#limitations)).

### Frontend Implementation Pattern

```typescript
// web/src/lib/rpc/git.ts
export function createGitActions(
  getClient: () => JSONRPCRequester<void> | null,
): GitActions {
  const requireClient = (): JSONRPCRequester<void> => {
    const client = getClient();
    if (!client) throw new Error("Not connected");
    return client;
  };

  return {
    getStatus: async () => requireClient().request("git.status", {}),
    stage: async (paths) => { await requireClient().request("git.add", { paths }); },
    // ...
  };
}
```

Each namespace corresponds to a `createXxxActions` factory function. These actions are combined into the unified `useWSStore`.

## Message Format

Follows standard JSON-RPC 2.0; Pockode has no custom extensions.

### Request

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "git.status",
  "params": {}
}
```

### Response

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "result": { "staged": [...], "unstaged": [...], "submodules": {} }
}
```

### Growing a result

*Adding* a field to a request or a result needs **no coordinated deploy**, in
either direction. An older peer ignores what it does not read; a newer one
against an older peer sees the field absent, which `omitempty` already makes a
legal message. A reader must therefore treat a missing optional field as a
state it already knows how to be in, not as an error.

`chat.messages.subscribe` is the worked example. Its params grew `resume` and
its result grew `delivery` ([agent-chat.md](../agent-chat.md#live-updates)). A
client that sends no `resume` — an old tab — is answered with a snapshot whose
page fields are flat on the result, exactly as before `delivery` existed. A new
client against an old server sends `resume`, the server ignores it, and the
reply carries no `delivery`: the client reads anything but `"resume"` as a
snapshot (`useChatMessages`), which is what that reply is. Neither side has to
know the other's version.

Taking a field *away* is not the mirror image. A reader that relied on it is
left with nothing, and nothing on the wire says why. `chat.message` used to
answer `rpc.MessageResult` — the message's `seq`, its item id, the body the
server wrote — because the sender was left out of the broadcast carrying its
own record. Once the client minted the id and the sender was sent its record
like everyone else ([below](#sending-a-message)), the reply went back to
`{}`. That removal was safe only because the web client is served by
the same binary and moves with it; a tab cached from before is told of the
mismatch by `auth`'s `version` and reloads ([Authentication Flow](#authentication-flow)).

*Changing what a field means* is the opposite case and does need lockstep, with
nothing on the wire to reveal the disagreement. `session.fork`'s `anchor_seq` is
the example ([session-fork-ui.md](../session-fork-ui.md#data-contract)) — same
type, same name, different answer about which record it names. Do not reason
about the two kinds of change from the same rule.

### Sending a message

`chat.message` and `chat.html_action` carry a `message_id` the client minted,
and the reply to either is `{}`. The id is what makes the rest of the contract
work without the reply:

- **The sender is sent its own record**, in the same `chat.update` as every
  other subscriber ([agent-chat.md](../agent-chat.md#live-updates)). Its echo
  already has the id, so it becomes that item whenever the item arrives —
  before the reply, after it, or on a resume after a reply lost with the
  connection ([frontend-state.md](frontend-state.md#this-clients-own-messages)).
  When the server minted the id, the sender could learn it only from the
  reply, so it had to be left out of the broadcast and the reply had to carry
  everything the record did (the `seq`, the item id, the body written from an
  answer, the moment the reply began). A reply lost on the way left
  a message with no address.
- **A retry is safe.** A send under an id the session's history already holds
  writes nothing, sends nothing and is answered as sent; sends under one
  (session, id) run one at a time, so a retry racing the original waits for it
  and then finds its record. An attempt that was refused leaves nothing to
  find, and its retry is sent afresh. Two attempts leave history disagreeing
  with the agent, and are remembered instead. One handed over whose record
  could not be written is answered as sent again, so the agent does not read
  it twice. One that wrote the record and then failed to hand the message to
  the agent has its retry refused with `chat.ErrRecordedNotDelivered`
  (`InvalidParams`), because the record existing does not mean the agent read
  it, and sending it again under the same id would leave one record for a
  message the agent read later than it says. That memory lasts as long as the
  process — as long as the agent the message did or did not reach. A history
  that cannot be read leaves a retry unrecognisable; the message is sent
  anyway, a possible duplicate being the lesser harm than a disk hiccup
  refusing every message. The client does not retry automatically today; the contract is there
  so a send whose reply was lost (["Connection lost"](#request-timeout)) can
  be repeated without becoming two messages.
- **The id is validated at the boundary** (`checkMessageID` in
  `ws/rpc_chat.go`): a UUID in canonical form, or `InvalidParams` with nothing
  written. It goes into the record and is what a retry is matched on and what a
  read point names, so one message must have one spelling. Absent, the server
  mints one, which keeps a tab cached from before working.

### Notification (Server → Client)

```json
{
  "jsonrpc": "2.0",
  "method": "git.changed",
  "params": { "id": "g-abc123" }
}
```

> Notifications have no `id` field—this is the key difference from Requests.

## Subscription Pattern

For data that requires real-time updates, Pockode uses a subscription pattern rather than polling.

### Lifecycle

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                              Subscription Lifecycle                          │
├──────────────────────────────────────────────────────────────────────────────┤
│                                                                              │
│   Client                                Server                               │
│     │                                     │                                  │
│     │   *.subscribe { id, params }        │                                  │
│     │ ────────────────────────────────▶   │  Register under the client's id  │
│     │                                     │  Read initial state              │
│     │   Response { initial }              │                                  │
│     │ ◀────────────────────────────────   │                                  │
│     │                                     │                                  │
│     │                                     │  ┌──────────────────────────┐    │
│     │   *.changed { id, ... }             │  │ Watcher detects change   │    │
│     │ ◀────────────────────────────────   │  │ and sends notification   │    │
│     │                                     │  └──────────────────────────┘    │
│     │   *.changed { id, ... }             │                                  │
│     │ ◀────────────────────────────────   │  (Multiple notifications)        │
│     │                                     │                                  │
│     │   *.unsubscribe { id }              │                                  │
│     │ ────────────────────────────────▶   │  Cleanup subscription            │
│     │                                     │                                  │
│                                                                              │
└──────────────────────────────────────────────────────────────────────────────┘
```

1. **Subscribe**: Client generates the subscription id, registers its callback under it, then calls `*.subscribe` with that id; the server registers under it and replies with the initial data alone. The id is required — a subscribe without one is rejected as invalid params — and is unique only within the watcher it names, not across watchers ([why the client names it](subscription-system.md#why-nothing-is-lost-while-a-subscription-is-being-opened))
2. **Notify**: Server sends `*.changed` notification, stamped with that id, when changes are detected
3. **Unsubscribe**: Client calls `*.unsubscribe` with the same id to release resources

### Method Naming Convention

| Purpose | Pattern | Example |
|---------|---------|---------|
| Subscribe | `*.subscribe` | `git.subscribe` |
| Unsubscribe | `*.unsubscribe` | `git.unsubscribe` |
| Change notification | `*.changed` | `git.changed` |

### Backend Implementation

`BaseWatcher` provides common subscription management logic:

```go
// server/watch/base.go
type Subscription struct {
    ID       string // the client's, carried in the subscribe request
    Key      string // the one resource this subscriber follows; empty on list watchers
    Notifier Notifier
}

type BaseWatcher struct {
    subscriptions map[string]*Subscription
    // ...
}

func (b *BaseWatcher) NotifyAll(method string, makeParams func(sub *Subscription) any) int {
    for _, sub := range subs {
        params := makeParams(sub)
        sub.Notifier.Notify(ctx, Notification{Method: method, Params: params})
    }
}
```

Various Watcher types (`GitWatcher`, `FSWatcher`, `ChatMessagesWatcher`, etc.) inherit from `BaseWatcher` and only need to implement detection logic:

```go
// server/watch/git.go
func (w *GitWatcher) notifySubscribers() {
    w.NotifyAll("git.changed", func(sub *Subscription) any {
        return map[string]any{"id": sub.ID}
    })
}
```

### Frontend Subscription Management

The `useSubscription` hook encapsulates the complete subscription lifecycle:

```typescript
// web/src/hooks/useSubscription.ts
export function useSubscription<TNotification, TInitial>(
  subscribe: (callback) => Promise<{ id: string; initial?: TInitial }>,
  unsubscribe: (id: string) => Promise<void>,
  onNotification: (params: TNotification) => void,
  options: SubscriptionOptions<TInitial>,
) {
  // Handles: connection state, worktree changes, race conditions, cleanup
}
```

Key design points:
- **Generation counter**: Prevents race conditions in asynchronous operations
- **Worktree switch handling**: Automatically resubscribes when worktree changes (since the server cleans up subscriptions for the old worktree)
- **Connection state**: Triggers reset on disconnect, automatically recovers on reconnect

### Paging a Subscribed List

Three of the subscribed lists grow without limit — the session sidebar, the
project screen's closed archive and a schedule's runs — and none is sent whole. Each grew
a *fetch* beside its push: an ordinary request the client makes when it wants
more, answered once. Nothing here is a second subscription, and no page is ever
pushed.

| Method | Scope | Params | Result |
|---|---|---|---|
| `session.list.page` | worktree | `id`, `cursor?`, `limit?` | `sessions`, `next_cursor?`, `has_more?` |
| `work.list.archive` | app | `id`, `cursor?`, `limit?` | `items`, `next_cursor?`, `has_more?` |
| `work.list.earlier` | app | `id` | `items` |
| `schedule.detail.runs` | app | `id`, `cursor?`, `limit?` | `items`, `next_cursor?`, `has_more?` |

**`id` names a subscription, and is not a repeat of its parameters.** The
session list is narrowed by `exclude_work_sessions`,
`exclude_permission_reviewer_sessions` and `exclude_helper_sessions`, and that
narrowing is held
on the subscription for its whole life
([the filter is the server's](subscription-system.md#which-sessions-belong-to-work)).
A page asked for by repeating the filter is a page of whatever list the client
*said*, which is not necessarily the list its snapshot came from; a page asked
for by subscription id cannot be a page of a different list.

The work list is narrowed by nothing, and still takes the id, for the half of
the reason that applies to both: it makes a subscription the server has dropped
a *refusal* rather than a silently different answer, which is the signal the
client needs to subscribe afresh
([subscription-system.md](subscription-system.md#paging-and-pushing-on-one-list)).

- **`cursor`** is opaque. It comes from a previous `next_cursor` and goes back
  unread; empty asks for the first page. `next_cursor` is absent exactly when
  `has_more` is false, so "no next page" is one value on the wire and not two.
- **`limit`** is optional: zero takes the server's default (30 for sessions and
  for runs, 20 for the archive), and anything above the cap is clamped rather than refused —
  the same bargain as [history paging](../agent-chat.md#history-paging), where
  the page a client gets is still correct and the cursor still says there is
  more.
- **`work.list.earlier`** has neither, because a cap is not a page: one request
  lifts it, and there is no second one (§4.1 of
  [list-paging-ui.md](../list-paging-ui.md#41-current-is-loaded-whole-and-that-is-the-design)).
  It takes no group either, though `Current` has two capped groups: it re-sends
  the whole segment uncapped, so one press from either group's control lifts
  both. A lid, not a page.

**Three things are refused as `InvalidParams`**: a subscription id the server no
longer holds, a cursor it did not hand out, and a negative page size — the last
two only on the methods that take them. They are grouped because a client
does the same thing with all three, which is subscribe afresh, and the opposite
of what it does with any other error, which is offer a Retry. A Retry over a
request that will be refused the same way forever is a button that cannot work.

#### What the two lists grew

Adding a field to a result needs no coordinated deploy ([Growing a result](#growing-a-result)),
and everything here is an addition:

| Message | Field | What it says |
|---|---|---|
| `session.list.subscribe` result | `next_cursor?`, `has_more?` | Where the first page ends |
| `session.list.subscribe` result | `has_unread` | Whether anything in the **whole** list, narrowed by this subscription's filter, is unread |
| `session.list.changed` — `create` / `update` / `delete` | `has_unread?` | The same fact, re-answered. Absent means the server could not read it, and the client keeps the answer it has |
| `session.list.changed` — `sync` | `next_cursor?`, `has_more?`, `has_unread?` | A resync carries back as much of the list as that subscriber had loaded, not a first page |
| `work.list.subscribe` result | `stopped_hidden?`, `open_hidden?` | How many rows each capped group of `Current` — *Stopped* and *Not running* — held back, so each group's heading can still show that whole group's count. One field per group, because one number spanning two headings would make at least one of them wrong |
| `work.list.changed` — `sync` | `stopped_hidden?`, `open_hidden?` | The same, on a resync |
| `work.detail.subscribe` result, `work.detail.changed` | `children`, `parent?` | Every task under this item, and the story above it |
| `work.detail.subscribe` result, `work.detail.changed` | `work.type` | Which kind the item is, derived by the server from `story_id` the same way a row's is, so a client asks for a kind one way wherever it reads a work item. A client that derived it itself keeps working — the field it derived from is still there |

`has_unread` and the two hidden counts are the same kind of field and are there
for the same reason: **a count or an "is there any" may never be derived from a
page**, and both are read by a badge that is an *absence* of a signal. A sidebar
badge computed over one page tells a user nothing is waiting when the list has
merely not been read that far. They are facts that come *with* the list rather
than things a client counts for itself.

`children` / `parent` on `work.detail` are the archive's other consequence.
`work.list` is now the `Current` segment and holds no closed work, so a closed
story reached from the archive — or reloaded on, which is a daily act on a
shareable URL — would look childless while its own row states `{closed}/{total}
tasks` over exactly those children. The detail page therefore stops reading the
list for them and answers for its own subtree
([work-system.md](work-system.md#the-list-holds-rows-the-detail-page-holds-the-item)).

### Reconnection Recovery

During `reconnecting` state, `useSubscription` preserves existing data while invalidating subscription IDs. When the connection is restored:

1. **Subscriptions are re-established**: Each subscription hook automatically calls its subscribe function
2. **Initial data is refreshed**: The server returns current state via `initial` in the subscribe response
3. **`onSubscribed` callback fires**: Hooks use this to update their state with fresh data

This pattern ensures:
- **No data loss**: Cached data remains visible during brief disconnections
- **Eventual consistency**: Full state is restored when connection recovers
- **No manual intervention**: Recovery is automatic and transparent

#### Subscription Types and Their Recovery

| Subscription | Returns Initial Data | Recovery Strategy |
|--------------|---------------------|-------------------|
| `session.list.subscribe` | ✅ First page of the list | `onSubscribed` replaces state ([paging](#paging-a-subscribed-list)) |
| `session.detail.subscribe` | ✅ Full session metadata | `onSubscribed` replaces state |
| `work.list.subscribe` | ✅ The `Current` segment | `onSubscribed` replaces state ([why it is not paged](../list-paging-ui.md#41-current-is-loaded-whole-and-that-is-the-design)) |
| `work.detail.subscribe` | ✅ Full details, with `children` / `parent` / `schedule` | `onSubscribed` replaces state |
| `settings.subscribe` | ✅ Full settings | `onSubscribed` replaces state |
| `remote_url.subscribe` | ✅ Current remote URL | `onSubscribed` replaces state; a reset keeps it ([why](#following-the-remote-url)) |
| `lan_addresses.subscribe` | ✅ Current addresses and port | `onSubscribed` replaces state; a reset keeps it ([LAN addresses](#lan-addresses)) |
| `cli_profile.subscribe` | ✅ Every CLI's profile list and availability | `onSubscribed` replaces state |
| `agent_role.list.subscribe` | ✅ Full list | `onSubscribed` replaces state |
| `schedule.list.subscribe` | ✅ Full list, each with its latest run | `onSubscribed` replaces state |
| `schedule.detail.subscribe` | ✅ The schedule and its newest run page | `onSubscribed` replaces state ([run paging](../projects/api.md#schedule-runs)) |
| `chat.messages.subscribe` | ✅ What the client missed, or the newest history page | Resumes the copy it holds when the server instance is the same; otherwise the page replaces it ([below](#resuming-a-chat)) |
| `git.diff.subscribe` | ✅ Diff data | `onSubscribed` updates state |
| `shell.list.subscribe` | ✅ Every Shell of the worktree | `onSubscribed` replaces state |
| `shell.subscribe` | ✅ Live state, running output and the newest records | `onSubscribed` replaces state; there is no resume ([shell.md](../shell.md#notifications)) |
| `fs.subscribe` | ❌ Empty reply | `onSubscribed` triggers refresh |
| `git.subscribe` | ❌ Empty reply | `onSubscribed` triggers refresh |

For subscriptions that don't return initial data, hooks pass their refresh callback to `onSubscribed`, ensuring the latest state is fetched immediately after reconnection.

#### Resuming a chat

A chat is the one subscription that does not start over. A transcript can be
hundreds of items deep, a phone drops its connection every time it sleeps, and
the user may have scrolled back through older pages: replacing all of it with
the newest page on every reconnect re-sent what the client already had and
threw away the history it had loaded. So `chat.messages.subscribe` takes
`resume: {server_instance, after_seq}` — the instance the copy was read from
(`auth`'s `server_instance`) and the `through_seq` of the last page or update
applied — and answers `delivery: "resume"` with one `update` holding every turn
and item the records after `after_seq` changed, as each stands now. The client
applies it like a `chat.update` and keeps the rest of its copy.

The server decides, and never refuses: anything it cannot serve is answered
`delivery: "snapshot"`, the newest page, which the client installs as it always
did.

- **Another instance** gets a snapshot. Seqs are per history file, and a
  restarted server can number different records the same way (a power loss can
  drop a tail), so a seq from another process is no promise about this one.
- **A gap it cannot serve** gets one too: `after_seq` past the newest record,
  or more than `projection.MaxResumeGap` records behind it. That cap is the
  page size; past it, a page is the cheaper answer
  (`projection.ErrResumeUnavailable`). So does a history with lines the store
  had to skip, whose item ids a fold from the file again does not keep.
- **A resync** always takes a snapshot. The client sends no `resume` on
  purpose, because the hole `chat.resync` reports is one its copy cannot vouch
  past.

No replay log is kept to serve the gap. Every projection entry, turn and the
plan carries a stamp: the seq of the newest record handed to the projection
when its fold last changed it, and
`Projection.Since` collects everything stamped after `after_seq` with the same
builder `TakeUpdate` uses. That keeps working after the projection was let go
and folded again from the file, which a log in memory would not survive. How
the stamps stay right — and what the race between registering and cutting
means for a resume — is in
[subscription-system.md](subscription-system.md#chat-delivery).

## Authentication Flow

The first request after WebSocket connection must be `auth`:

```
Client                              Server
  │                                    │
  │   ws://host/ws                     │
  ├───────────────────────────────────▶│   WebSocket handshake
  │◀───────────────────────────────────┤
  │                                    │
  │   auth { password | session_token, │
  │          login_ticket?, worktree? }│
  ├───────────────────────────────────▶│   Validate the credential
  │                                    │   Bind to worktree
  │                                    │   Issue a session token
  │   { version, title, work_dir,      │
  │     worktree_name, remote_url,     │
  │     max_upload_size,               │
  │     max_attachment_size,           │
  │     max_image_preview_size,        │
  │     session_token,                 │
  │     server_instance }              │
  │◀───────────────────────────────────┤
  │                                    │
  │   (Authenticated - can send other requests)
```

- The credential is the password the user typed, the `session_token` a
  previous `auth` returned in exchange for it, or a `login_ticket` the cluster
  fetched ([below](#logging-in-from-the-cluster)); a session token and a ticket
  may come together. A password with either is `invalid_params`. How the
  combinations are decided is in
  [Authentication → Sessions](authentication.md#sessions-what-the-browser-keeps)
- Both are compared in constant time to prevent timing attacks
- The reply always carries a `session_token` — freshly issued for a password
  or a ticket alone, the same one back for a live token — so a client stores it
  unconditionally
- A refusal carries `data.reason`, and clients branch on that rather than on the
  message: `invalid_password` keeps the user on the password screen with the
  error, `rate_limited` returns there with no wrong-password error, holding
  submit until `data.retry_after_ms` has passed (see
  [Authentication](authentication.md#failed-password-attempts-are-rate-limited)),
  `session_expired` drops the stored token and returns there silently,
  `invalid_ticket` returns there too and does not resend the ticket,
  `not_authenticated` means a method arrived before `auth`, and
  `worktree_not_found` — the credential was fine, the worktree is gone — sends the
  client back to the main worktree for one retry
- Optionally specify worktree; uses main worktree if not specified
- Authentication response includes version number for detecting client/server version mismatch
- `max_upload_size` is the ceiling on one HTTP upload request in bytes, sent so a
  client can refuse an oversized file — or folder, whose files share one
  request and so one ceiling — before spending a slow link on it instead
  of keeping its own copy of the number ([File § Transfer](../file.md#transfer)).
  A client reads it from its own `auth` reply rather than hard-coding it: the
  server is free to change what it accepts, and the client that has to respect
  the number is the one furthest from the decision. It is the same value on
  every route — the relay tunnel streams a request body and imposes no ceiling
  of its own. That is the workspace upload's ceiling; `max_attachment_size` is
  the same thing for chat attachments (`POST /api/chat/attachments`), which have
  a lower one of their own ([File § Transfer](../file.md#transfer)).
- `max_image_preview_size` is the largest raster image the server serves to be
  drawn (`contents.MaxImageSize`); past it the server describes one as
  `too_large`. It is sent for the one image the server is never asked about — a
  file picked in the composer, previewed from a local `blob:` — so the client
  decodes no image the transcript would not draw either, without keeping its own
  copy of the number.
- `remote_url` is the address the server is reachable at through the relay, such
  as `https://abc123.cloud.pockode.com`, and empty when the relay is disabled or
  has stopped for good. It is current as of the reply and can change mid-run
  ([relay-system.md](relay-system.md#when-the-remote-url-changes)); a client
  follows it with `remote_url.subscribe`
  ([Following the Remote URL](#following-the-remote-url)). A client cannot
  derive it from its own location, which is `localhost` on a local connection.
- `server_instance` names the server process that answered and is new on every
  start; it is what tells a client whether the history seqs it holds can still
  be continued from or must be replaced by a fresh snapshot
  ([agent-chat.md § History Paging](../agent-chat.md#history-paging)).

For where the server's password comes from (`--password` / `POCKODE_PASSWORD`), how a session token is issued and expired, and the overall trust model, see [Authentication](authentication.md).

### Logging In from the Cluster

A browser the cluster panel opens on a node logs in with a one-time ticket
instead of the node's password. Three hops carry it; why this grants nothing
the cluster login did not already is in
[Authentication](authentication.md#a-node-can-be-logged-in-by-its-cluster).

**1. Panel → cluster: `node.login_ticket`.** Params `{ id }`, the node's id;
result `{ ticket }` (`rpc.NodeLoginTicketResult`). There is no URL in it: the
panel has the node's `local_url` / `remote_url` from its status already. A
refusal is `rpc.CodeNodeLoginTicketRefused` (`-32016`) with `data.reason`, and
its message can be shown as it is. Today's panel reads neither: on any failure
it opens the node's plain URL, where the node asks for its password
([cluster.md](../cluster.md#frontend-ux)).

| `reason` | When |
|---|---|
| `unsupported` | The node predates tickets: its `server.json` has no `token`, or the node answers 404 (no such route) or 401 (its password middleware guarding a route it does not know) |
| `not_running` | The node is stopped or stale |
| `restarting` | A restart this cluster asked for is not back yet: the `server.json` may still name the old start, whose ticket would die with it |

Any other failure — the node unreachable or past the 10 s timeout, an answer
with another status (a redirect included), a reply that is not a ticket — is
`-32603` with a message beginning `Couldn't log in to this node: ` that says
which, and is logged. An unknown node or a missing `id` is `-32602`, as for
the other node methods. The status and the token come from one read of
`server.json`, so the token belongs to the start the status describes
(`ProcessManager.LoginTicket` in `server/cluster/node/login_ticket.go`).

**2. Cluster → node: `POST /api/pockode-local/login-ticket`** (`localapi.LoginTicketPath`),
no body, the token in `X-Pockode-Local-Token` (`localapi.TokenHeader`), at the
node's `local_url` (`http://localhost:<port>` without one). The cluster never
follows a redirect, so the header cannot be carried elsewhere, and reads at
most 4 KiB of the reply.

| Status | Means |
|---|---|
| 200 | `{ "ticket": "<base64url>" }` (`localapi.LoginTicketResponse`), `Cache-Control: no-store` |
| 401 | The token is missing or wrong, or the node has none (it fails closed); a Bearer value is never read |
| 404 | A node too old to have the route |
| 405 | Not a `POST` |
| 500 | Issuing the ticket failed; the node logs why |

The route, and why the token is its guard, are in
[Authentication → The local API](authentication.md#the-local-api-uses-a-separate-token).

**3. Browser → node: `auth { login_ticket }`.** The ticket redeems once, within
`authsession.TicketTTL` (60 s), on the issuing node's WebSocket `auth` only —
not on another node, and not as a [port preview](relay-system.md#logging-in)
ticket. A client sends it on its first connect only — beside the session token
it already holds for that node, if any — because that attempt spends it
whatever the outcome. A reconnect after a successful `auth` sends the
`session_token` the reply gave it; a retry after a refusal —
`worktree_not_found` included — has no ticket left, and a resent one gets
`invalid_ticket`.

### Binding a Worktree vs. Disconnect

`auth` and `worktree.switch` both acquire a worktree reference (`Manager.Get`) and
then bind it to the connection, but they run on their own goroutines
(`jsonrpc2.AsyncHandler`) and can race the connection's `cleanup` when the client
disconnects mid-handler — a common case for a flaky mobile network. If the bind
completed *after* cleanup had already torn the connection down, two things went
wrong: the worktree reference was never released (its FS/git watchers, git polling,
and process manager kept running until the process exited — a slow leak that
accumulates under repeated reconnects), and subscribing on the now-nil state map
panicked and orphaned the new watcher subscription.

The fix funnels every state mutation through `rpcConnState.bindWorktree`, which
holds the connection lock while it checks a `closed` flag (set first thing by
`cleanup`), swaps `state.worktree`, and subscribes the notifier as one atomic step.
When `closed` is already set the bind is refused and the caller releases the
reference it acquired, so nothing leaks. `Subscriptions.Track` mirrors this: after
`Close` it immediately unsubscribes rather than storing into a map that will never
be cleaned up. The no-op check (already bound to this worktree) compares worktree
*pointers*, not names, so a stale instance left over from a force-shutdown +
same-name recreate is replaced by the live one instead of being silently reused.

`bindWorktree` makes each bind atomic; it does not order two of them. Two
`worktree.switch` requests in flight are two goroutines, so the connection ends
up bound to whichever finished last, which need not be the one the client asked
for last. Serializing them here would not help: a lock would decide only which
goroutine gets to bind first, and which binding is the one still wanted is
something only the client knows. So ordering is left to the client, and `wsStore`
imposes it — one switch in flight at a time, re-aimed at the current target after
each reply. What a stale bind did to the session list is in
[subscription-system.md](subscription-system.md#why-only-one-worktreeswitch-is-ever-in-flight).

Code: `server/ws/rpc.go` (`bindWorktree`, `cleanup`), `server/ws/subscriptions.go`
(`Subscriptions`, which a cluster connection uses too),
`server/ws/rpc_worktree.go` (`handleWorktreeSwitch`); regression coverage in
`server/ws/rpc_lifecycle_test.go`.

### A Binding Whose Worktree Was Deleted

A connection stays bound to a worktree that is deleted under it: the `Worktree`
object outlives the deletion, because connections still hold it and its session
store still reads. So the binding is where that has to stop meaning anything, and
every worktree-scoped method is refused for a worktree marked deleted
(`Worktree.MarkDeleted` / `Deleted`, checked in `ws/rpc.go` before the
worktree-scoped switch). Everything below that point would act on a working tree
that is gone — a message would spawn a CLI in a directory that does not exist, a
git command would fail halfway, a subscription would follow watchers that have
already stopped.

**Refused by the server, not left to the client that received `worktree.deleted`**,
because a client is not what makes it true. The rejection names the switch the
user has to make, and says that the worktree's sessions are still readable through
`session_view.*` — which needs no binding, and is the app-scoped namespace above.

The check is per instance rather than per name: a worktree recreated under a
deleted one's name is a new object, and only the instance that was deleted stays
deleted, for as long as anything still holds it.

### Handlers Wait for Connection State

The same connection state races again at the opposite end of its life — setup
rather than teardown. `jsonrpc2.NewConn` starts its read loop before it returns,
while `handleStream` only wires the state (`setConn`, which installs the notifier
and the connection's `Subscriptions`) once `NewConn` has returned. A request arriving in that
window is dispatched against a half-built state.

Two things then go wrong, neither of them gracefully. `handleAuth` would call
`bindWorktree` while the notifier is still `nil`, subscribing that nil to the
worktree; `cleanup` later unsubscribes the *real* notifier, so the nil entry is
unreachable, outlives the connection, and panics the next watcher that notifies
that worktree. Tracking a subscription would call a still-`nil` `Subscriptions` and panic
immediately — recovered, but the recover only logs, so the client gets no reply
at all and waits out its full timeout.

`rpcConnState.ready` closes this window: `setConn` closes the channel and `Handle`
waits on it before touching anything. One gate covers the whole class of
"half-built state" bugs, which is why it is preferred over nil-checking each field
as it is added. It cannot deadlock — `setConn` follows `NewConn` with nothing in
between that can block or panic — and `Handle` runs on its own `AsyncHandler`
goroutine, so waiting there never stalls the read loop.

The window is narrow — the client still has to finish its handshake before it can
send anything — but it is not empty, and a gate is cheaper than reasoning about
how narrow it stays.

Code: `server/ws/rpc.go` (`setConn`, `waitReady`); regression coverage in
`server/ws/rpc_lifecycle_test.go`
(`TestRPCMethodHandler_HandleWaitsForConnectionState`).

## Connection Management

### Connection Status

```typescript
type ConnectionStatus =
  | "connecting"   // WebSocket connecting
  | "connected"    // Authenticated and ready
  | "disconnected" // Intentionally closed (no auto-reconnect)
  | "reconnecting" // Connection lost, retrying with backoff
  | "auth_failed"  // Server rejected the credential
  | "error";       // No credential to connect with (needs user intervention)
```

**Key distinction**: `disconnected` indicates an intentional disconnect (user action), while `reconnecting` indicates an unexpected connection loss that triggers automatic recovery.

Besides the intentional `disconnected`, `auth_failed` and `error` are the only
states that stop retrying, so both are deliberately narrow. `error` means there is
no credential to retry *with*; a connection that merely keeps failing stays in
`reconnecting` indefinitely rather than escalating to either of them. A rejected
*session token* reaches neither: it is nobody's mistake, so the token is dropped
and the status goes to `disconnected`, which is the password screen with no
error on it.

A `rate_limited` refusal is not the password's fault either. The store keeps
when the wait ends as `authRetryAt` (epoch milliseconds) for the password screen
to count down to. The two frontends reach that screen differently: web sets
`auth_failed`, as for a wrong password, and logs out to it, while the cluster
drops the credential and goes to `disconnected`, as for an expired session, so
it does not land on its terminal `auth_failed` screen. Neither retries when the
wait ends; the user submits again.

### Auto-Reconnect

Retries after an unexpected disconnect with exponential backoff and **no attempt
limit** — for as long as the tab is open:

```typescript
const RECONNECT_BASE_DELAY_MS = 1000;
const RECONNECT_MAX_DELAY_MS = 30000;
const RECONNECT_JITTER = 0.2;
```

**Why unbounded rather than a fixed attempt count**: a phone that loses signal in
a lift, or a laptop whose lid was shut, has to recover on its own when the
network returns. So does a client on the relay, where the server's own uplink can
be down for the better part of a minute before its keepalive notices and then
reconnects on a backoff of its own. Any fixed budget of a few quick attempts
expires before the tunnel can possibly be back, so every outage ended on a dead
page that only a manual refresh cleared. Backoff keeps the cost of a long outage
at two attempts a minute while a brief blip still recovers in about a second.
Jitter spreads the retries so every client of a restarting server does not arrive
as one burst.

**Reconnection behavior**:
- Connection loss sets status to `reconnecting` (not `disconnected`)
- UI remains stable during `reconnecting` state (no page refresh or data clearing)
- Subscriptions are invalidated but data is preserved
- On successful reconnect, subscriptions are automatically re-established
- `auth_failed` and `error` states do not trigger reconnection and require user intervention
- web restarts the connection after a failed `worktree.switch` only when the
  switch failed on the connection that is still current. One that died with its
  socket — refused mid-`auth`, dropped, or superseded by a retry — is left to
  whatever handles that ending: restarting would retry a credential the server
  just turned away, cut short the backoff, or tear down the replacement. Auth
  binds `worktreeActions.getCurrent()`, so the next connection lands on the
  wanted worktree either way
- `online` and `visibilitychange` skip the rest of the current backoff: regained
  connectivity or a foregrounded tab both mean the timer is now pessimistic.
  Both frontends do this (`listenForRecovery` in each `wsStore`), and it is what
  finishes the job after going offline: the heartbeat takes `offline` as death
  ([Liveness](#client-the-ping-heartbeat)), the attempts made meanwhile fail
  into the backoff, and `online` ends the wait at once. The
  attempt counter is deliberately *not* reset, so a burst of recovery events
  cannot turn into unlimited retries — a failed immediate retry resumes the
  backoff where it left off
- Every retry timer is armed on the one `reconnectTimeout` handle — the backoff,
  and in web also the 100ms restart (`restartConnection()`) that follows a
  `worktree_not_found` refusal, a failed `worktree.switch`, or a connection
  the heartbeat found dead ([Liveness](#client-the-ping-heartbeat)). So `connect()`
  clears whatever is armed before it opens a socket, and calling it manually
  during `reconnecting` cannot leave a second socket opening a moment later;
  `disconnect()` clears it too, so nothing reconnects behind a user who left.
  The restart lets go of the socket before closing it, so its `onclose` finds
  it superseded and cannot arm a backoff beside the restart
- Only the socket that is still the current one may touch the store. `close()`
  *starts* a handshake rather than finishing one, and against a dead relay that
  drags on for seconds — while `restartConnection()` opens the replacement just
  100ms after asking for the close — so a superseded socket routinely outlives
  its successor's setup. `onclose` therefore returns immediately for a socket
  that is no longer current; without that check it would strip the live
  connection of its RPC client and subscriptions and demote it to
  `reconnecting`, leaving a healthy socket that nothing can reach and that
  `disconnect()` can no longer close. `disconnect()` does its own subscription
  cleanup for the same reason, rather than relying on `onclose` to pass by later.
- `connect()` lets go of whatever socket it still holds before opening a new
  one, and settles it the way `disconnect()` does. `reconnecting` is also the
  status of an attempt whose socket is open and still waiting on its `auth` reply, so a
  recovery event can start a second attempt over one that is not dead yet. Left
  open, the first socket's reply would either connect the store on a socket it no
  longer holds, or — since every socket's RPC client numbers its requests from 1 —
  arrive with the id the replacement's own `auth` is waiting on and answer it.
  Closing it is enough for the second case because a browser delivers no message
  once `close()` has been called; rejecting its pending `auth` settles the first,
  and does so without touching the store: the rejection carries
  `DefaultErrorCode` (0), which the next paragraph explains is not an auth
  failure, so the old attempt only closes its own socket. (web-cluster also
  detaches the old socket's handlers first; the rejection is what settles its
  `auth` all the same.)

**A timed-out `auth` is not an auth failure.** A socket can open and then go
silent — the relay tunnel behind it dies a moment later, or the phone's own link
stalls — so `auth` goes out and nothing ever answers. The stakes are high for getting this wrong: `auth_failed` is terminal, it
makes `AppShell` log the user out, and on the worktree-retry path it also discards
their selected worktree — all for what may be a passing network fault. So the store
distinguishes by error code:
a genuine rejection always carries a real (negative) JSON-RPC code, while every way
a request can die on this side of the wire carries `DefaultErrorCode` (0) — the
client-side timeout and the rejection an in-flight request gets when its socket
ends under it (both in [Request Timeout](#request-timeout)), and a send onto a
socket that is not open, which json-rpc-2.0 catches and turns into a code-0 response
carrying the thrown message. Only a real code counts as a rejection; everything else
falls back to the normal reconnect path.

### UI During Reconnection

When the connection enters `reconnecting` state, a non-intrusive banner is displayed at the top of the screen to inform users. The rest of the UI remains functional with cached data, avoiding disruptive full-page loading states.

The exception is a reconnect with nothing on screen yet — the app was opened while
the server was unreachable. There is no previous view to preserve and no terminal
state to fall into any more, so `AppShell` treats "reconnecting and nothing
rendered" as the cue to say the server is unreachable and that retries are running,
rather than showing a loading spinner indefinitely.

Because reconnection never gives up, the banner is the only thing that tells a
blip apart from an outage: after the fifth drop (about 15 s of accumulated
backoff) it escalates from "Reconnecting..." to "Can't reach the server" and
offers a manual retry. While the page waits on a restart it asked for
(`restartRequestedAt`, set by `restartServer` and cleared by the next
successful `auth`) the banner says "Restarting..." instead, and escalates on the
attempts or a minute after the reply, whichever comes first
([restart-ui.md](../restart-ui.md#while-it-restarts)). A restart whose
connection drops before its reply arrives is waited on the same way: the
reconnect's version says how it went. The escalation and the copy live in
`packages/shared/src/components/ReconnectBanner.tsx`, because web-cluster's
banner is the same one; `web/src/components/ui/ReconnectBanner.tsx` is the
wrapper that reads this project's store.

The tunnel between pockode and the cloud has its own, separate backoff, whose
ceiling is tied to the cloud's reconnect grace period — see the cloud's relay
design document.

### Inbound Message Size

`maxClientMessage` (`server/ws/rpc.go`) caps one message from the client at
16 MiB. It is a backstop rather than a limit anyone is meant to meet: the one
method that carries bulk by design is `file.write`, which has a ceiling of its
own and answers with an error, and this sits far enough above that ceiling to
stay out of its way. Both, and the arithmetic between them, are in
[file.md](../file.md#operations). For methods that set no ceiling — a chat
message, a work body — this is the only one that applies.

Setting it at all was a fix, not a tuning choice. Left at coder/websocket's
32 KiB default the transport limit sat *below* what `file.write` accepted — and
a transport limit does not reply, it closes the connection with
`StatusMessageTooBig`. Any limit here has to stay above every method's own, or
it silently takes over from it.

### Outbound Delivery

Every message the server sends on a connection — replies and notifications
alike, on `/ws` and on the cluster's `/ws` — goes through that connection's own
writer (`WebSocketStream` in `server/ws/stream.go`): a FIFO queue drained by one
goroutine. Sending only enqueues and never waits on the network; order on a
connection is preserved.

The reason is that one watcher notifies its subscribers in turn. With
synchronous writes, a client that stops reading without closing — a phone that
lost its network — fills its socket buffer, and the next notification to it
blocks the watcher, so every other connection subscribed to it stops receiving
updates as well. The queue moves that wait off the shared path.

A queue only moves the problem unless it is bounded, so a connection is closed
when either limit is reached:

| Limit | Value | Why this value |
|-------|-------|----------------|
| Queued bytes (`maxQueuedBytes`) | 16 MiB waiting behind the message being written | Equals `maxClientMessage` ([above](#inbound-message-size)): the server holds no more on the way out than a client can make it hold on the way in. Counted in bytes, not messages: a turn's deltas arrive as thousands of small messages a healthy client on a slow link must be allowed to fall behind on, while a single `file.get` reply can be megabytes, so a count says nothing about memory. An empty queue always accepts one message, so no single message is too large to send |
| One message write (`writeTimeout`) | 30 s | The web client's `RPC_TIMEOUT_MS` ([below](#request-timeout)): a client that has not taken a message in that long has already given up on what it was waiting for. It covers the whole message, so a link too slow to carry one large reply in 30 s is closed as well. The server's pong deadline and the client's silence window are built on it ([Liveness](#liveness)) |

Both are logged at Warn with the `connId` — `closing websocket: client is not
keeping up` and `closing websocket: write timed out`. After either, or any
other write failure, the stream drops its queue, closes the connection at once
and refuses every later message: accepting them would only lose them silently
in the moment before jsonrpc2 notices the connection is gone.

Closing is safe because nothing here was ever guaranteed to arrive: delivery is
at-most-once, the client reconnects and resubscribes — to full state, or for
a chat to what it missed ([Reconnection Recovery](#reconnection-recovery)), and a request whose reply
was lost fails at once with "Connection lost" rather than waiting out its
timeout ([Request Timeout](#request-timeout)).

A normal `Close` is different: it sends what is already queued, then closes
with a normal closure, so a reply sent just before closing — an auth refusal —
still reaches the client. It does not wait for that to finish, because jsonrpc2
calls it while holding the lock every send takes.

A watcher that can send the latest state instead of every update may also
ask how far behind a connection is: `WebSocketStream.QueuedBytes`, reached
through the notifier — `NewJSONRPCNotifier(conn, stream)` is given the stream,
and implements the optional `watch.QueueReporter` rather than widening
`watch.Notifier` for every notifier. The Shell watcher is the one that does: a
flush skips a subscriber with more than 256 KiB queued, far below
`maxQueuedBytes`, and asks for another flush ~100 ms later so the skipped one
catches up even on a Shell gone quiet
([shell.md](../shell.md#batching-and-subscribers)). Every other watcher sends
everything and leaves a slow client to the limits.

### Liveness

A connection can be dead while both ends still report it open: a phone that
slept or changed networks, a relay tunnel that dropped mid-stream. Nothing
notices until something is written, and a relayed connection is a stream inside
the tunnel with no TCP keepalive of its own. The tunnel's keepalive
([relay-system.md](relay-system.md#liveness)) covers the tunnel, not one stream
whose browser has gone. So each end checks the other, for its own reason: the
server to release what a dead connection holds, the client to get its user a
working connection back.

Both checks follow the rule the tunnel's keepalive taught: **congestion is not
death**. A probe queues behind whatever is already in flight, so a check that
times only the probe closes slow but live links, and it does so exactly when the
link is carrying the most data.

#### Server: a protocol Ping on an idle connection

The connection's writer (`WebSocketStream`, [above](#outbound-delivery)) sends a
WebSocket Ping once it has written nothing for `pingInterval` (30 s). The client
has `pongTimeout` (30 s) to answer. A client that does not answer is given up on
like one that hit a write limit, logged as `closing websocket: client did not
answer a ping`. Closing ends jsonrpc2's read loop, and the connection's cleanup
then releases its worktree reference and watcher subscriptions. So a dead idle
client is closed within about 60 s of the last write to it.

- **Only an idle connection is pinged.** coder/websocket gives a ping frame 5 s
  to be written and closes the connection if it is not, so a ping sent while a
  large reply is still draining would kill a slow link. A connection that keeps
  being written to needs no ping: if its client is dead, the buffers on the way
  fill up and `writeTimeout` closes it.
- **The pong deadline is `writeTimeout`.** The pong comes back behind whatever
  the client is still sending, such as an upload. Anything the client has been
  sending for longer than its own request timeout belongs to a request it has
  already given up on.
- **A ping that a message overtook does not count.** If the writer writes a
  message while a ping is outstanding, the ping may have gone out behind it, so
  a missing pong that round proves nothing and is ignored. The write is the check
  instead, and the next idle round pings again with nothing ahead of it.
- **Only a missing pong counts as dead.** Any other ping failure means the frame
  lock was held by a write, or the connection was already closing. Neither says
  anything about the client.

Pongs are read by the connection's reader, so whoever uses `WebSocketStream`
has to keep calling its `ReadObject`, as jsonrpc2 does. Otherwise every client
looks dead. The cluster's `/ws` builds its connections on the same stream, so
web-cluster's connections are pinged in the same way.

Browsers answer Pings themselves, so every frontend is covered, including old
ones. The exception is a page that iOS has suspended: it does not answer, and its
connection is closed about 60 s after the last write to it. That is intended. The
client finds the socket dead when the page returns (below) and connects again.
While a client is alive, its own heartbeat makes the server write (the `ping`
reply) about every 30 s. So protocol Pings mostly reach clients that have
already gone silent, which is who they are for.

#### Client: the `ping` heartbeat

A browser can neither send nor see WebSocket control frames, so the client
checks the connection with a request: `ping`, which both servers answer with
`"pong"` once the connection is authenticated. The rules live in one place,
`watchConnectionLiveness` (`packages/shared/src/utils/connectionLiveness.ts`).
Each frontend's `wsStore` starts one monitor per authenticated socket, reports
every inbound message to it, and stops it whenever it lets the socket go.

**When it probes.** After `LIVENESS_IDLE_MS` (30 s) with no inbound message, and
right away when the page comes back to the foreground (a *resume probe*, below)
or the browser comes back online. Those are the moments a socket is most likely
to have died unnoticed. `online` probes only when no probe is already out: that
one tests the connection as well, and restarting its clock would only delay the
verdict. Any inbound message counts as life, so a busy connection is never
probed. After an answered probe the next one goes out 30–35 s later, because the
timer that was armed for the silence deadline is the one that finds the idle
deadline has passed.

**What counts as dead: silence, not a missing pong.** The connection is declared
dead when nothing at all arrives for `LIVENESS_SILENCE_MS` (35 s) after a probe.
The pong queues behind every frame the server already has for this connection,
such as a large `file.get` reply or a burst of chat deltas. Each of those that
arrives resets the clock, so a slow link that is still delivering is never
mistaken for a dead one. The value is the server's `writeTimeout` plus 5 s.
`writeTimeout` equals web's `RPC_TIMEOUT_MS`, so the 30 s is a limit both ends
already hold every message to. A reply still on its way after that belongs
to a request that has already failed on its own timeout, so declaring death then
loses nothing. The 5 s covers the buffers between the two ends and the probe's
own trip. **If `writeTimeout` changes, `LIVENESS_SILENCE_MS` must change with
it.** Only comments connect the two.

Any reply counts as an answer, an error reply included. An older server without
`ping` answers "method not found", and that still proves the connection works.
Only a transport failure (a send onto a socket that is not open) counts as death
straight away.

**Uploads.** A request with a large body (`file.write`) can sit in the browser's
send buffer ahead of the probe, and while it does, the silence comes from the
client and not the server. If `bufferedAmount` has shrunk since the probe was
queued, the silence clock restarts. A buffer that has not moved at all does not
count as progress, because a dead socket holds its upload forever. The browser's
buffer is all the client can see, not the kernel's. The same 30 s argument
covers what it cannot see, and bulk uploads go over HTTP anyway
([websocket-rpc-design.md](../websocket-rpc-design.md)).

**Hidden pages and suspension.** Nothing runs while the page is hidden: a
background tab's timers are throttled or frozen, and the check that matters is
the one on return. Returning sends a fresh probe with a clock of its own, so a
probe left pending across an iOS freeze is not read as a death. A timer that
fires more than 5 s late (laptop sleep, or a freeze with no `visibilitychange`
before it) is a return too, and sends the same fresh probe. Silence measured
across a suspension says nothing about the connection.

**Resume probes: a short deadline.** A probe sent on return is declared dead
after `LIVENESS_RESUME_SILENCE_MS` (10 s) of silence, not 35 s. The steady-state
argument for 35 s does not hold at that moment: nothing was sent while the page
was away, so no replies queue ahead of the pong, and a socket that died
meanwhile (a network switch, a carrier or NAT idle timeout) is the likely case.
A false death costs one reconnect; waiting 35 s on a real one stalls everything
the user does on return: opening a file, sending a message, the chat's updates.
A backlog the server held for the client still arrives as inbound messages, and
each clears the probe, so a relay draining it is not mistaken for death. 10 s is
Ably's probe timeout and leaves room for a mobile radio waking up plus the
relay's round trip; graphql-ws's recipe uses 5 s.

A return is any of: `visibilitychange` to visible, the Page Lifecycle `resume`
event (Chrome does not reliably follow a freeze with a `visibilitychange`, which
is why Phoenix listens for it), `pageshow` with `persisted` (back/forward
cache), or the late timer above. They tend to arrive together, so the page is
probed once per return: further signals are ignored until it goes hidden again.
A second probe would only restart the first one's clock, or test a connection
the first one already found alive. The late timer is the exception, since
firing late is itself evidence of a new suspension.

**Going offline is death.** The browser's `offline` event ends the connection at
once, hidden or not, as Engine.IO, Ably and Firebase do: the browser knows the
link is gone, so there is nothing to wait for, and it is no timer reading a
suspension. The reconnect is then already under way when the user returns, and
the `online` retry ([Auto-Reconnect](#auto-reconnect)) connects again the moment
the network is back.

**Recovery is a restart, not `close()`.** Closing a socket that nothing answers
on can take seconds to complete, and only then would `onclose` start the backoff.
So web calls `restartConnection("unresponsive")`, which reconnects after 100 ms
([Auto-Reconnect](#auto-reconnect)). web-cluster calls its own
`restartConnection`, which opens the replacement at once through
`connectInternal`. Either way the stale socket is let go first, its pending
requests fail with "Connection lost" ([Request Timeout](#request-timeout)), and
the status goes to `reconnecting`, so the banner shows the drop and the data on
screen stays. The attempt counter is not raised. If the new attempt fails, the
normal backoff takes over. One consequence is that a server which keeps
accepting connections that then go dead is reconnected to about every 65 s
(idle plus silence), because each successful `auth` resets the counter.

**The trade-off accepted.** When the page returns onto a socket that died while
it was hidden, a request sent right away still waits for the resume probe's
verdict: death is declared about 10 s in, the restart follows, and the request
fails with "Connection lost" (in web, well before its own 30 s
`RPC_TIMEOUT_MS`). Detecting death sooner would mean declaring false deaths on a
radio still waking up. A socket that dies *while the page is visible*, with no
`offline` to announce it, is still found only by the steady-state probe, up to
30 + 35 s after the last inbound message, because sooner would mean false deaths
on congested links, the one mistake this design exists to avoid.

**Deliberately not done.** Reconnecting unconditionally on every return, or
after the page was hidden longer than some limit: no mainstream client does the
former, and the latter guesses wrong here, because a hidden page that was not
frozen still answers the server's protocol Pings, so its connection may be
perfectly alive. Nor does the client check, as Engine.IO does, the wall-clock
silence since the last inbound message across the hidden period: that relies on
server pings the client can see, and ours are protocol frames invisible to
JavaScript, so on an idle connection it would amount to reconnecting on every
return.

Tests: `web/src/test/connectionLiveness.test.ts` (the monitor; shared code is
tested from web), the `liveness` blocks in both `wsStore.test.ts`, and on the
server `server/ws/stream_test.go` (`TestWebSocketStream_*Ping*`) and
`server/ws/rpc_ping_test.go`.

### Closing on Shutdown

`http.Server.Shutdown` does not end a WebSocket: the connection was hijacked,
and the server stopped tracking it at that moment. Left alone, it lives until
the process exits, and so does every request running on it — a commit message
draft among them, whose AI CLI is killed only when its connection's context
ends. Where the process does not exit right away (a restart on Windows waits on
its successor, see [self-restart.md](self-restart.md#windows-a-successor)) a client would also stay attached
to a server that has stopped instead of reconnecting to the new one.

So both `/ws` handlers serve their connections through `ws.Connections`
(`server/ws/connections.go`). Shutdown calls its `Close` after `srv.Shutdown`:
every connection is closed with `1001 Going Away`, every request sees its
context end, and `Close` waits — up to 10 s, a backstop for a request that
ignores its context — for the connections and the requests that were running
on them. A connection that arrives after that is closed at once, and a request
that arrives after it is dropped — possible, because a handler that closes its
own connection (an auth refusal) lets the connection end while its read loop
may still dispatch one more request.

### Compression

`websocket.Accept` negotiates permessage-deflate with the browser
(`clientCompression` in `server/ws/rpc.go`). Nothing on the client side has to
opt in, and a client that does not offer the extension keeps working
uncompressed.

This is the last hop's only compression, and `/ws` carries most of what the
phone downloads, so the mode is a real decision rather than a tuning knob — why
context takeover, what it costs, and the measured numbers are in
[websocket-rpc-design.md](../websocket-rpc-design.md#compression).

The read limit is unaffected: it applies to decompressed bytes, so a compressed
message cannot expand past it.

### Request Timeout

RPC requests in web carry a client-side timeout, 30 seconds by default; in
web-cluster only `auth` and `server.update` do:

```typescript
const RPC_TIMEOUT_MS = 30000;
```

That clock is the fallback, not the normal way a doomed request ends. A request's
answer can only arrive on the socket it left by, so in both stores a connection
ending — `disconnect()`, an unexpected close, or a new socket replacing the old
one — rejects everything still pending on it at once with "Connection lost"
(`DefaultErrorCode`, 0). `onclose` cannot be the one place that does it: the
close that follows a deliberate release arrives for a socket that is no longer
current and returns early (see [Auto-Reconnect](#auto-reconnect)), so whatever
lets go of a socket (`releaseSocket()`) settles its requests itself. Without
this a request would sit out its remaining seconds in web, and in web-cluster,
whose node RPCs carry no timeout, it would hang for good.

So a request that polls in the background gets "Connection lost" whenever a
drop catches it in flight. The reconnect banner already reports the drop, so a
poller should keep what it last showed rather than turn it into an error:
web-cluster's `NodeList`, the one poller today, records a load error only while
the status is still `connected`, and refetches once reconnected. A user action
that fails this way still reports it, because whether it took effect is
unknown.

One exception is `AGENT_START_RPC_TIMEOUT_MS`, a longer clock for the requests
that start an agent CLI on their own path.
[Lock Strategy](agent-integration.md#lock-strategy) names those requests and the
deadlines the server bounds a start with before it answers. Give up first and
the reply naming the step that stalled is thrown away and the user is told
"Request timed out" instead; because both budgets are fixed, that is what happens
every time rather than now and then. So the rule is directional: a request's
client timeout must outlast the deadlines the server spends answering it. A test
pins those requests to a longer clock than the default, but nothing ties that
clock to the Go deadlines it is derived from — the two sides only name each other
in comments.

The other exception is `COMMIT_DRAFT_RPC_TIMEOUT_MS`, for `git.commit.draft`
alone, on the same rule: the server answers it only once the AI CLI has, after up
to 90 seconds of its own, and a client that gave up first would throw away the
`timeout` it says then while the paid run went on
([Drafting a Commit Message](../git.md#drafting-a-commit-message)). It is never
retried.

The update RPCs follow the same rule. `server.update` answers only once the
install has ended, within `UPDATE_BUDGET_MS` but for a replacement already
begun ([Server: Updating to a Release](#server-updating-to-a-release)), so
both frontends give it that budget plus minutes of margin: the shared
`UPDATE_RPC_TIMEOUT_MS` (`@pockode/shared`).
`server.update_check` can spend the installed-version probe and then the
release check before it answers, which together reach 30 s, so web gives it
`UPDATE_CHECK_RPC_TIMEOUT_MS`. Each constant's comment names the server
deadlines it is derived from.

**A timeout is not a failure the caller may retry blindly.** The server is likely
still working on the request, so a retry stacks a second copy of that work on top
of the first: with react-query's default budget one slow response becomes four,
each re-running the whole thing. `isRPCTimeout` exists so callers can tell "we
stopped waiting" from "this failed", and the queries that can carry megabytes of
file content — `useContents` for the working tree, `useCommitFile` for a blob out
of a commit — use it to skip the retry. What marks a timeout is its message, not
an error code of its own: code 0 is already spoken for above, and taking a second
meaning would cost more than it buys. The message is supplied through the
timeout's own error factory rather than left to json-rpc-2.0, so what
`isRPCTimeout` matches on is not a library default that an upgrade could reword.

## Error Replies

`replyInternalError` (`ws/rpc.go`) is how a handler reports a failure that is not
the caller's fault: it answers `-32603` with `<what failed>: <why>` and logs the
same failure with the ids that locate it (`connId`, plus a `sessionId` where the
handler has one), in one call so neither half can go missing. The person on the
other end is the developer running this server, and what keeps a session from
starting is an unwritable data directory or a full disk — something only the
server side can see. A bare "failed to create session" strands that failure with
no trace anywhere: nothing in the log, and nothing for the frontend to show but
the phrase repeated back. Every `session.*` handler replies this way, as does the
session lookup in `chat.messages.subscribe`; handlers written before the helper
still answer with a bare phrase or a bare cause. `session.fork` is the one
`session.*` method that does not, because it runs the chat client's work: its
distinctive failures — no such session, an anchor naming no record, an anchor
with nothing before it to keep, an agent that cannot be forked at all — are the
caller's, and it reaches for the chat helper below rather than grow a second
mapping of the same errors. The chat handlers
keep their own `replyErrorForChat`: what is not the server's fault (no such session, no live
process) becomes a client error, and anything else is logged there and forwarded
as the cause — a failing agent start has to leave a trace even when the client
stopped waiting for the reply. An attached file that cannot be read
(`chat.ErrAttachmentUnreadable`) is both: logged, since it is the server's fault,
but answered `InvalidParams`, since the message went nowhere and that is the code
on which the client gives its text and files back
([agent-integration.md](agent-integration.md#files-the-user-sends)). One of
those client errors carries a `data` member: a send refused because the turn is blocked on a permission request
(`chat.ErrTurnAwaitingAnswer`) is `InvalidParams` with `data.reason:
"awaiting_permission"` (`rpc.ChatErrorData`), so a sender that cannot show the
message — a page's `chat.html_action` — tells it from the rest without reading
the words ([tool-call-ui.md](../tool-call-ui.md#while-the-session-is-busy)).

**A refusal that is nobody's failure gets a code of its own.** `git.*` write
methods answer `-32001` (`rpc.CodeGitBusy`) when a git operation they would
collide with already holds that worktree: the request was never started, nothing
failed, and repeating it once the named operation ends will work
([git.md](../git.md#serialising-writes)). It is the first code here outside the
JSON-RPC standard set, and it is in the implementation-defined range
(-32000..-32099), avoiding -32000 itself because that is where libraries put
their own unspecified "server error". It travels through `replyErrorData` — the
one reply helper that carries a `data` member — because a code alone would say
"busy" and not *what to wait for*, and naming that in the user's own language is
the entire reason the code exists rather than a sentence to pattern-match. `data`
is the machine-readable half of the answer, never the only half: the message
still says the whole thing, for a client that only displays it.
`-32002` (`rpc.CodeNotGitRepo`) is the same kind of refusal for a project that
is not a git repository at all; it needs no `data`, since what would make the
request work — the repository appearing — arrives as `worktree.changed`
([git.md](../git.md#projects-without-a-repository)).
`-32003` (`rpc.CodeCLIInstallRefused`) refuses a `cli_update.install` before
anything ran, with `data.reason` — `already_installed`,
`installer_tool_not_found` or `busy` — because each asks the user for something
different: nothing, a shell or downloader on the server, or waiting
([cli-update.md](cli-update.md#refused-before-it-starts)).
`-32004` (`rpc.CodeCommitDraftFailed`) is not a refusal but a failure with
several causes the user acts on differently: a `git.commit.draft` that produced
no message, with `data.reason` (`timeout`, `auth_failed`, `cli_not_found`,
`tool_use`, `cancelled`, …) for the commit sheet to pick its sentence by
([git.md](../git.md#drafting-a-commit-message)).
`-32005` (`rpc.CodeGitHunkStale`) refuses a `git.hunk.stage` / `git.hunk.unstage`
whose hunk the file's current diff no longer has: nothing was written, and the
client rereads the diff rather than retrying ([git.md](../git.md#staging-hunks)).
`-32006` (`rpc.CodeGitOperationInProgress`) refuses a commit, checkout, new
branch, branch delete or pull while the repository is in the middle of a merge, rebase,
cherry-pick or revert, with `data.kind` naming it
([git.md](../git.md#writes-refused-during-an-operation)); `-32007`
(`rpc.CodeGitConflicted`) refuses a `git.add` (unless it says `resolve`),
`git.reset`, `git.hunk.stage`, `git.hunk.unstage` or `git.discard` naming
conflicted paths, with `data.action` and `data.paths`
([git.md](../git.md#writes-refused-during-an-operation)). Both mean nothing ran.
`-32008` (`rpc.CodeGitOperationChanged`) refuses a `git.abort` whose operation
is no longer the one in progress, with `data.current` naming the one that is
(empty when none): the user confirmed losing one particular merge or rebase, and
the client has to be able to say it already ended rather than show a git failure
([git.md](../git.md#aborting)).
`-32009` (`rpc.CodeGitBranchChanged`) refuses a `git.branch.delete` whose
branch no longer points at the tip the user confirmed, or — `data.gone` — no
longer exists (an inspect of a missing branch too): nothing was deleted, and a
moved branch is inspected again rather than retried; `-32010`
(`rpc.CodeGitBranchCheckedOut`) refuses deleting the current branch or one
another worktree has checked out, with `data.worktree`
([git.md](../git.md#deleting-a-branch)).
`-32014` (`rpc.CodeCLIProfileRemoveRefused`) refuses a `cli_profile.remove`
for a state the user can change — the profile mid-turn in sessions
`data.sessions` names, the CLI signing in or updating — with
`data.reason`; the profile is left as it was
([cli-profiles.md](cli-profiles.md#removing-a-profile)).
`-32015` (`rpc.CodeFileSearchSuperseded`) answers a `file.search` that a later
one on the same connection and worktree stopped. It is not a refusal to show:
the client asked a newer question and drops this reply
([file.md](../file.md#operations)). Which of two requests is later cannot come
from when their handlers run, so `ws.Connections`' handler numbers each request
on the connection's read loop, before its goroutine starts (`requestArrival`).
`-32016` (`rpc.CodeNodeLoginTicketRefused`) refuses a cluster's
`node.login_ticket` for a node that cannot give one — too old, not running,
restarting — with `data.reason`; the panel opens the node's plain URL on it, as
on any failure ([Logging In from the Cluster](#logging-in-from-the-cluster)).
`-32017` (`rpc.CodeShellRefused`) refuses a `shell.*` request for a state
the user can wait out or change — a busy Shell, a full queue, a worktree being
deleted, a server on Windows — with `data.reason`; nothing was run
([shell.md](../shell.md#errors)).

A server's error message is therefore text to put in front of a user, never a
value to branch on — it embeds an arbitrary error string, and its fixed half is
free to be reworded. Nothing on the client matches text against a server reply:
`isAuthRejection` ([above](#auto-reconnect)) reads the code alone, and
`isRPCTimeout` ([above](#request-timeout)) compares text only after code 0 has
established that the error never came from the server at all. The Git workspace's
`web/src/utils/gitErrors.ts` is where that rule pays off: a refusal is
recognised by `-32001` and never by its wording, so a git command that really
ran and failed with prose that happens to read the same is still shown as what
it is. A [Pockode command](../pockode-commands.md#when-the-server-refuses)
the server refused — its own refusals and the send's alike — is recognised the
same way, by `-32602` alone (`isInvalidParamsRejection`), and its message is
what the user is shown. Code 0 and `-32001` are the two ends of the same distinction — 0 means
the client gave up and the request may yet be running on the server, `-32001`
means the server never started it.

## Code Paths

| Component | Path |
|-----------|------|
| Server RPC handler | `server/ws/rpc.go` |
| Server method handlers | `server/ws/rpc_*.go` |
| Server WebSocket adapter (outbound queue, protocol Ping) | `server/ws/stream.go` |
| Connections closed on shutdown | `server/ws/connections.go` |
| Server watchers | `server/watch/*.go` |
| Client store | `web/src/lib/wsStore.ts` |
| Client heartbeat (both frontends) | `packages/shared/src/utils/connectionLiveness.ts` |
| Client actions | `web/src/lib/rpc/*.ts` |
| Subscription hook | `web/src/hooks/useSubscription.ts` |

## Extension Guide

### Adding New RPC Methods

1. **Define parameter and return types**
   - Go: `server/rpc/types.go` — only for a shape that is the wire's own: a
     struct, a deliberate narrowing of a domain type, or a domain type plus a
     value it derives rather than stores (`rpc.WorkDetailItem`'s `type`, which
     must not reach the file the domain record is marshalled into). A handler
     that replies with a domain value as it stands (`git.branches` →
     `git.BranchList`) defines nothing here. A
     `type X = domain.Y` alias is not a type — it narrows nothing and checks
     nothing, and a set of them that covers some methods and not others reads as
     a distinction where there is none. The domain package is the definition;
     describe the result in the namespace's own document
     ([git.md](../git.md), [file.md](../file.md),
     [projects/api.md](../projects/api.md)) so a reader can find it from the
     method name.
   - TypeScript: `web/src/types/*.ts`

2. **Implement backend handler**
   - Add handler in the corresponding `server/ws/rpc_*.go`
   - Register in the `Handle` switch in `rpc.go`
   - Report a failure that is not the caller's fault with `replyInternalError` (see [Error Replies](#error-replies))

3. **Add frontend action**
   - Add method in `web/src/lib/rpc/*.ts`
   - If its result is cached with react-query and scoped to a worktree, register the query key in `WORKTREE_DEPENDENT_QUERY_KEYS` (see [frontend-state.md](frontend-state.md#server-cache-vs-store))

### Adding New Subscription Types

1. **Create Watcher**
   - Inherit from `BaseWatcher`
   - Implement detection logic and `Subscribe` method

2. **Register Watcher**
   - Initialize in `RPCHandler` or `Worktree`
   - Add subscribe/unsubscribe methods in RPC handler

3. **Add frontend callback map and subscription methods**
   - Add callback map in `wsStore.ts`, in the group matching the watcher's owner — worktree-scoped maps are cleared on a worktree switch, app-level ones only on disconnect (see [subscription-system.md](subscription-system.md#why-app-level-subscriptions-survive-worktree-switches))
   - Handle notification in `watchNotificationHandlers`
   - Expose subscribe/unsubscribe methods

4. **Create business hook**
   - Use `useSubscription` to encapsulate subscription logic
