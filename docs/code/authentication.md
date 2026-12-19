# Authentication & Access Control

Pockode's job is to give a phone full read/write and AI-execution access to a
developer's machine over the internet. That makes the password the single
credential standing between a stranger and effectively arbitrary code execution on
the host. This document explains the trust model, where the password lives, what
the browser keeps in its place, and the deliberate boundaries around both.

## Trust Model

Pockode assumes **one developer, one machine, one password**. There are no user
accounts, roles, or per-request authorization — a caller either holds the
credential (and can do everything the developer can) or does not (and can do
nothing). This is the right shape for a personal dev tool, and it is the
assumption every decision below rests on: hardening focuses on *keeping the one
credential secret*, not on partitioning what its holder may do.

It is a **password**, not a token, and the name is load-bearing. The user chooses
it and types it on a phone keyboard, so it may be short, guessable, and — the
part that matters most — reused from somewhere else. Calling it a token invited
the assumptions that go with a high-entropy random string: no expiry needed, safe
to keep in `localStorage` forever. Both of those were made, and both were wrong.
The flag is `--password` for that reason (`--auth-token` is still accepted; see
[Where the Password Comes From](#where-the-password-comes-from)).

What follows from the name: tell users to generate this secret rather than reuse
one. A machine-local secret that also unlocks their email is the one failure mode
this model cannot contain, and no amount of hashing anywhere fixes it.

### Local code is inside the boundary

Code running on the host as the developer's OS user — the AI agents, the
commands they run, setup hooks, terminals, the cluster and its nodes — is inside
the trust boundary. It already has everything the password protects: it can
read the data directory, read another process's starting environment (on unix,
`/proc/<pid>/environ` or `ps -E`; on Windows `os.Unsetenv` does edit the live
environment block, but the process's memory is still the same user's to read),
and, in the usual per-user install, replace the `pockode` executable itself.
Pockode therefore adds **no mechanism whose only purpose is to stop local code
that goes looking for a credential**. Such a mechanism cannot hold, and it buys
its appearance of safety with extra keys, extra handovers and extra ways to
fail.

What Pockode does keep from local code is **passive spread**: a credential put
somewhere it travels on without anyone deciding to send it. An inherited
environment variable reaches every child, and from there an `env` dump, a crash
report, or an agent echoing its environment into a transcript the user later
shares. A secret in a URL reaches history, sync and logs, so one is put there
only when a browser leaves no other way, and is then made worth little. A secret
in a log line is in every copy of the log. These are not attacks; they are leaks
waiting for an ordinary action, so they are closed.

The test for a new safeguard: does it stop a credential from landing where it
would be carried on unasked? Keep it. Does it only make the credential harder to
obtain for local code that deliberately asks for it? Leave it out, and say so
here.

- **Kept on that test:** [scrubbing the password from the
  environment](#scrubbing-the-env-before-spawning-children-passwordload), the
  password in the environment rather than argv (on Linux argv is readable by
  *other* users, which is the boundary below), tickets and capabilities kept out
  of logs and — where a browser forces one into a URL — made single-use and
  short-lived (tickets) or bound to a session and scoped to what they name
  (capabilities), so the copy that spreads is worth little.
- **Left out on that test:** keeping the local API token (`server.json`) from
  the agents; it is handed to them on purpose. A local endpoint that hands out
  logins to a caller holding that token is acceptable for the same reason,
  provided the token never leaves the host (it is not sent over the network,
  logged or shown in the UI) and the route is one the relay refuses
  (`apiroute.IsLocalOnly`). The server listens on every interface, so on a LAN
  it is the token, not the address, that keeps a caller out. That endpoint
  exists: [a node can be logged in by its
  cluster](#a-node-can-be-logged-in-by-its-cluster).

The boundary that *is* defended runs elsewhere: callers reaching the server over
the network (relay or LAN), which need the password, a credential derived from
it, or — on the relay-refused local API only — the local token, which never
leaves the host; pages a browser loads, whose scripts are not the credential
holder (see [Raw
capabilities](#raw-capabilities-urls-a-browser-element-loads-by-itself)); and
other OS users on a shared host, which is what [Credentials on
Disk](#credentials-on-disk) and environment-over-argv delivery are for.

### The residual risk: plaintext HTTP on a LAN

Reached over the relay, both hops are TLS — phone to cloud, cloud to this
machine — so nobody on either network sees the traffic; the cloud that joins the
two is a trusted hop by construction. Reached directly on a local network,
`http://<LAN-IP>:<port>`, which is the common case at a desk, **nothing is
encrypted**: not the password on the way in, not the session token, not the
source code, chat transcripts and file contents afterwards. Anyone who can
observe that network sees all of it.

This is stated rather than papered over, because the obvious-looking fix does
not work. See [Why the browser does not hash the
password](#why-the-browser-does-not-hash-the-password): hashing in the client
would protect the authentication step, leave the whole session after it in the
clear, and break on exactly the deployments that have no TLS to begin with. The
honest mitigations are to reach the machine through the relay whenever the
network is not trusted, and to treat a LAN as trusted only when it is.

## Credential Surfaces

| Surface | How the credential is presented | Code |
|---------|---------------------------|------|
| HTTP API | `Authorization: Bearer <password or session token>`; `/api/raw` takes a capability instead (below) | `server/middleware/auth.go` |
| WebSocket | First RPC must be `auth { password }` or `auth { session_token }` — on a node server also `auth { login_ticket }`, with or without a session token ([the exchange](#sessions-what-the-browser-keeps)); all other methods are rejected until it succeeds | `server/ws/rpc.go`, `server/cluster/ws.go` |
| Relay | The relay tunnels the same HTTP/WS traffic; no separate app credential | `server/relay/` |
| Port preview | A session cookie, issued by posting the password to `/__pockode/preview/login` on the preview host, or by opening it with a one-time ticket the logged-in app got from `port_preview.ticket`; see [Port Previews](relay-system.md#logging-in) | `server/relay/preview_auth.go`, `server/authsession/ticket.go` |
| Local API | The `server.json` token, never the password: `Authorization: Bearer` on `/api/mcp/tools/call`, `X-Pockode-Local-Token` on `/api/pockode-local/*`; see [The local API](#the-local-api-uses-a-separate-token) | `server/mcp/handler.go`, `server/localapi/` |
| Raw content | A capability in the URL's path, `/api/raw/<capability>/<path>`, that the logged-in app got from `raw.capability`, or inside an image description's `raw_path`; see [Raw capabilities](#raw-capabilities-urls-a-browser-element-loads-by-itself) | `server/filetransfer/raw.go`, `server/authsession/capability.go` |

Both credentials are accepted on HTTP so that `curl` and scripts have something
to send: a browser exchanges the password for a session token and sends that
(see [Sessions](#sessions-what-the-browser-keeps)), while a shell one-liner can
keep sending the password. Every surface checks the password through
`password.Matches`, which uses `crypto/subtle.ConstantTimeCompare` to avoid
leaking it through response timing; session tokens are compared the same way.
The password is supplied by the operator; the server does not generate a
default and refuses to start without one.

A missing `Authorization` header, a malformed one and a wrong credential all get
the same `401 Invalid credentials`: telling an unauthenticated caller which of
the three it got wrong is information it has not earned. The one exception is a
password refused during a lockout, below — that reply has to say how long to
wait.

### Failed password attempts are rate-limited

Behind the password is arbitrary code execution on the host, the relay is on by
default and so puts `/ws` on the public internet, and the password is a
human-chosen one that may be short (see [Trust Model](#trust-model)). So
failed password attempts are slowed down (`server/authguard/`):

- **One global counter per process**, not per client IP. There is a single
  credential, so there is nothing to partition; and on the relay path every
  request arrives from the local relay client, so the remote address says
  nothing about who is guessing. The server builds one guard and shares it
  across every place that checks the password — WebSocket `auth`, HTTP Bearer,
  the port preview login — because separate guards would each grant their own
  round of guesses. The cluster process builds its own, for the same three.
- **The first 5 failures are free**, so typos never lock the owner out. Failure
  6 locks password attempts for 1 s, failure 7 for 2 s, and so on, doubling up to
  a cap of 15 minutes. Once at the cap a guesser gets about four tries an hour.
- **The count resets** on a successful password login, or once an hour has
  passed since the last failure. Attempts refused during a lockout are not
  counted and do not extend that hour.
- **While locked, a password is refused without being checked** — the correct
  one too. Checking it would let a guesser keep guessing straight through the
  lockout and learn the moment one was right. The refusal is immediate,
  not a sleep: a sleep holds a connection open per attempt and is bypassed by
  guessing concurrently. The check, the comparison and the count happen under
  one lock, so concurrent guesses cannot all get past the check before any of
  them is counted.
- **Session tokens, preview tickets, login tickets and raw capabilities never
  go through the guard.** None of them is something a person guesses at. A device
  already logged in keeps working while someone else is locked out; only a
  fresh password login waits. That is also the cost of the design: anyone who
  can reach the server can keep the *owner's* password login locked, in
  exchange for which the owner's existing sessions are untouched.
- **State is in memory only.** A restart clears it, which is the owner's way out
  of a lockout they cannot wait out.
- **Logging is one Warn when a lockout starts**, with the failure count and the
  lockout length, rather than a line per wrong password.

What a locked password attempt gets back, per entry point:

| Entry point | Reply while locked |
|---|---|
| WebSocket `auth` (server and cluster) | The usual auth refusal with `data.reason` `rate_limited` and `data.retry_after_ms` (integer milliseconds, rounded up), then the connection closes like any other refusal |
| HTTP Bearer | `429` with `Retry-After` in whole seconds, rounded up |
| Port preview login (`POST`) | `429` with `Retry-After`; the login page shows "Too many attempts. Try again in N s." |

The HTTP Bearer credential can be either a session token or the password, and
nothing on the wire says which. So the middleware tries it as a session token
first and only then as a password, through the guard: a valid token never
touches it. The flip side is that an expired or revoked token sent as Bearer is
indistinguishable from a wrong password and counts as one failure. The web app
logs out on its first 401, so a stale device spends only the requests it had
in flight, not the five free failures. A request with no Bearer credential at
all guessed no password and is not counted. On the WebSocket the two credentials are separate fields,
so an invalid `session_token` is never counted.

This slows online guessing; it does not make a weak password strong. Users are
still told to generate the secret rather than choose one.

### The local API uses a *separate* token

Two APIs are for code on this machine rather than for a browser, and neither
takes the user's password:

| Route | Caller | Token in |
|---|---|---|
| `POST /api/mcp/tools/call` | The MCP subprocess an AI CLI runs, forwarding tool calls | `Authorization: Bearer` |
| `POST /api/pockode-local/login-ticket` | The cluster that started this node, fetching a [login ticket](#a-node-can-be-logged-in-by-its-cluster) | `X-Pockode-Local-Token` |

Both check one token — a 256-bit hex string from `crypto/rand`, regenerated per
server start (`server/main.go` — `generateToken`) and written to `server.json`
inside the restricted data directory (`server/serverinfo/serverinfo.go`, see
[Credentials on Disk](#credentials-on-disk)) — through one comparison,
`localapi.TokenMatches`.

The login route does not take the token as a Bearer because of a node that
predates it: such a node does not know the route, sends it through the password
middleware, and would count a Bearer value there as a wrong password against
the lockout. In its own header the token is never read as a password, and a
Bearer sent to the route is refused.

**The token is the guard.** The server listens on every interface, so a caller
on the LAN reaches these routes as easily as one on the host; what keeps it out
is that the token never leaves the host — not sent over the network, logged or
shown in the UI. Around it:

- The auth middleware bypasses each route by **exact match**, so a future route
  under `/api/mcp/` or `/api/pockode-local/` is password-protected by default
  rather than silently exposed (`server/middleware/auth.go`).
- The token check **fails closed** on an empty token — an unset token never
  matches — rather than accepting all callers (`server/localapi/`).
- The relay refuses to forward either prefix before port selection, previews
  included (`apiroute.IsLocalOnly` holds the predicate, `server/relay/proxy.go`
  enforces it; [relay-system.md](relay-system.md#routing-rules) has why it must
  come first). This is **defence in depth, not the guard**: the refusal is the
  relaying server's, so it is only as current as that server. While an older
  Pockode is still running beside a newer one — each of a cluster's nodes
  moves to a new version only when it restarts — the older one's preview proxy does not know
  `/api/pockode-local/` and forwards it to whatever port it previews, which may
  be a newer node. The token is what that request still has to get past.

## Where the Password Comes From

The server resolves its `--password` value through the `password` package
(`server/password/`), which exists to keep the password out of places other local
users can read it.

### `--password` flag vs. `POCKODE_PASSWORD` env var

`password.Resolve` prefers the explicit flag and falls back to the
`POCKODE_PASSWORD` environment variable. The env var is not a mere convenience:
on Linux a process's argv is world-readable through `/proc/<pid>/cmdline` and
`ps aux`, so a password passed as a flag is visible to **every local user** on the
host. The environment (`/proc/<pid>/environ`) is readable only by the process owner
and root, so env-var delivery is the safer channel on a shared machine.

This is exactly why **cluster mode passes the password to spawned node servers via
`cmd.Env`, never argv** (`server/password/` — `WithEnv`). A cluster
host is explicitly multi-project and potentially multi-user, and each spawned node
enables the relay by default — leaking its password to a co-tenant would hand them
persistent remote control of that project. `WithEnv` also strips any inherited
password variable, under either spelling, so the child sees exactly one,
unambiguous value. A server or cluster that restarts itself hands the password
to its new run the same way, with `-password` emptied out of the replayed
command line ([self-restart.md](self-restart.md#handing-the-password-over)).

### The deprecated `--auth-token` / `POCKODE_AUTH_TOKEN`

Both old spellings are still read, so an existing launcher script keeps working
across the rename. Precedence is `--password`, `--auth-token`, `POCKODE_PASSWORD`,
`POCKODE_AUTH_TOKEN`; using a deprecated one logs a warning naming its
replacement and the release that drops it (`password.RemovalVersion`, three minor
releases after the rename).

Setting **both** spellings of a pair to *different* values is refused at startup
rather than resolved by precedence. The two names then disagree about what the
password is, and silently picking one would leave whoever typed the other locked
out with nothing to read. The same values under both names is fine — the warning
still says which one to drop.

### Scrubbing the env before spawning children (`password.Load`)

Using the environment to *receive* the password introduces a second hazard: the
server itself spawns many child processes — AI CLIs (`agent/claude`,
`agent/codex`), git, worktree setup hooks — and they inherit `os.Environ()` by
default. If the password stayed in the environment, it would sit in every
child's environment, where a routine `env` dump, a crash report or an agent
echoing its environment into a transcript carries it on without anyone choosing
to — the passive spread the [trust model](#local-code-is-inside-the-boundary)
closes. A process that goes looking can still find it, in the server's own
starting environment on unix; that is the line the trust model draws, not a
gap in this fix.

`password.Load` closes this at the source: it resolves the password and then
**unconditionally** `os.Unsetenv`s **both** variable names, once, at startup —
after flag parsing and before anything is spawned. The password survives in a
normal variable for the server's own use; every later child inherits an
environment that no longer contains it. The unset is unconditional (even when the
password came from the flag, even when resolution failed) so a stale value under
either spelling can never reach a child. This is a single choke point, which keeps
future spawn sites safe by default (DRY). The MCP subprocess is unaffected — it
authenticates with the separate `server.json` token, not this one.

## Sessions: what the browser keeps

The password is typed once and exchanged for a **session token**; the session
token is the only credential a frontend stores. `server/authsession/` issues and
validates them, on both the server and the cluster, out of
`<dataDir>/sessions.json`.

The reason is what a password in `localStorage` is: unexpirable, unrevocable,
and *the user's own secret*, possibly shared with accounts that have nothing to
do with Pockode. Any XSS takes it, and nothing the server can do afterwards
invalidates it. A session token is 256 bits from `crypto/rand`, means nothing
anywhere else, expires on its own, and dies when the password changes.

| Property | Value | Why |
|---|---|---|
| Token | 32 bytes from `crypto/rand`, base64url, 43 chars | Nothing to guess |
| Stored as | `sha256(token)`, hex | Never the token itself |
| Idle expiry | 30 days since last use | A session in daily use never asks again — the whole point of issuing it |
| Cap | 50 records, least recently *used* evicted | Runaway growth only; normal use holds a handful. By use, not by age: the first token issued may be the phone in daily use |
| `last_used_at` on disk | at most one write per hour | A write per request otherwise; a lost update costs at most an early expiry |

**Plain SHA-256 for tokens, not a slow KDF.** A token is 256 bits of randomness,
so there is nothing on disk to brute-force; a per-request KDF would cost hundreds
of milliseconds to defend against an attack that cannot happen. The password is
the opposite case and gets the opposite treatment — see below.

**The exchange.** A password issues a new token and returns it; a valid
session token is returned **unchanged**, never rotated — two concurrent
connections from one tab would otherwise invalidate each other's credential. So
a client stores `session_token` unconditionally without tracking how it logged
in. A password with any other credential is refused (`invalid_params`), so a
client cannot end up authenticated by a credential it did not think it was
using. The pre-rename `token` parameter is still accepted as a spelling of
`password`, because a PWA cached on a phone may still be sending it.

A node server also takes a `login_ticket`, alone or beside a session token —
the two are not alternatives, since a browser opened from the cluster carries
a ticket and may already hold a session from an earlier visit
([below](#a-node-can-be-logged-in-by-its-cluster)):

1. The ticket is **redeemed first**, before anything can refuse the request, so
   the first connect that carries it spends it whatever that connect's outcome —
   the `invalid_params` above included. The copy the URL left in browser
   history is then worthless.
2. A live session token is kept and returned unchanged; the ticket, valid or
   not, is merely spent. Issuing a session per Open would fill the cap and
   evict other devices.
3. A dead session token with no ticket is `session_expired`, as ever; with a
   ticket, the ticket decides.
4. A valid ticket issues a new session, like a password; an unknown, spent or
   expired one is `invalid_ticket`. The password branch is never reached, so a
   ticket request is never counted by the lockout.

The server issues the token only **after** the requested worktree is bound. A
client that keeps asking for a worktree that no longer exists would otherwise burn
a session slot per attempt and, after fifty, start evicting live sessions. The
cluster has no such step after the check and issues immediately.

**Refusals carry a machine-readable reason** in the JSON-RPC error's `data`, and
clients branch on that rather than on the prose message:

| `data.reason` | Means | Client does |
|---|---|---|
| `invalid_password` | The password is wrong | Stay on the password screen, show the error |
| `rate_limited` | Too many wrong passwords; passwords are refused unchecked — the right one included — for `data.retry_after_ms` more milliseconds (see [Failed password attempts](#failed-password-attempts-are-rate-limited)) | Return to the password screen without a "wrong password" error, count the wait down there and hold submit until it is over; never retry on its own |
| `session_expired` | The stored token is unknown or past its idle window | Drop it silently and ask for the password — the user did nothing wrong |
| `invalid_ticket` | The login ticket is unknown, spent or past `authsession.TicketTTL`, and no live session token came with it | Ask for the password; never resend the ticket, which the attempt spent |
| `not_authenticated` | Some other method arrived before `auth`; the connection is closed | A client that reaches this has a bug — nothing is sent before `auth` |
| `worktree_not_found` | The credential was fine; the worktree asked for is gone | Fall back to the main worktree and retry once — with a session token or the password; a login ticket was spent by the refused attempt |

`worktree_not_found` exists so that the retry is driven by a reason being
present rather than by the credential reasons being absent. A client that
retried on "a refusal with no reason" would silently stop retrying the day any
unrelated reason was added to this table.

**An install from before this existed is cleaned up.** Each frontend deletes the
`localStorage` key that used to hold the password (`auth_token` in the app,
`cluster_auth_token` in the cluster) on every start, so the plaintext secret does
not sit in a user's browser until they happen to log out. The removal is
unconditional and stays until the rest of the deprecations go
(`createAuthStore`'s `legacyPasswordKey`).

**Each origin holds its own token.** The same server reached over the LAN
(`http://ip:port`) and through the relay (`https://<subdomain>…`) are different
browser origins with separate `localStorage`, so each gets a session of its own.
Each port preview host likewise holds its own session, in a host-only cookie.
That is correct, and it is one reason the cap is 50 rather than 5.

**A preview tab can be logged in by the app.** So that a user already logged in
to the app does not type the password again for each port, the app can ask over
its authenticated WebSocket for a one-time ticket (`port_preview.ticket`) and
open the preview host's login endpoint with it; the host exchanges the ticket
for a session of its own. A ticket is not a credential of a new kind: it can
only be obtained by a connection that already authenticated, and all it buys is
an ordinary session from the same store. It is single-use, lives about 60
seconds (`authsession.TicketTTL`), is held only in memory and only as its
SHA-256, and anything that goes wrong with it falls back to the password page.
A browser that already has a session on that host keeps it. Why it is a
server-held ticket rather than a signed token, and the endpoint's rules, are in
[Port Previews → Logging In](relay-system.md#logging-in).

### A node can be logged in by its cluster

Opening a node from the cluster panel does not ask for the node's password.
The panel asks the cluster for a ticket (`node.login_ticket`); the cluster asks
the node for one on its [local API](#the-local-api-uses-a-separate-token), with
the token from that node's `server.json`; the browser opens the node with the
ticket and its WebSocket `auth` redeems it for an ordinary session. The wire
contract of each hop is in
[WebSocket JSON-RPC → Logging In from the Cluster](websocket-rpc.md#logging-in-from-the-cluster).

So **a cluster login now grants every running node.** That is no escalation,
because it already did: the cluster can stop any node and start it again with a
password of its own choosing, and it runs as the same OS user as every node, so
it can read each `server.json` — [local code is inside the
boundary](#local-code-is-inside-the-boundary). The ticket only spares the user
the detour. What the cluster's password guards has not changed in kind, only in
how directly it is used; it is one more reason to [generate that
password](../cluster.md#usage) rather than choose one.

The ticket is a set of its own (`appLoginTickets` in `server/main.go`), not
the preview tickets': each kind is redeemed only by what it was issued for, so
neither logs in as the other. Like a preview ticket it is single-use, lives
`authsession.TicketTTL`, is held in memory as its SHA-256, and redeems only on
the node that issued it. It has to travel in a URL — the browser is opened on
another origin with nothing else to carry it — which is why it is worth so
little once used ([Local code is inside the
boundary](#local-code-is-inside-the-boundary)). Anything that goes wrong falls
back to the node's password page.

The node's app takes it from the address fragment, `#login_ticket=<ticket>`,
which no server, relay log or `Referer` ever sees. It takes it out of the
address in `web/src/router.tsx`, before the router's history exists, because the
history trail copies the page it starts on into `sessionStorage` the moment it
is created (`web/src/lib/historyTrail.ts`); a statement there rather than an
import's side effect, which import sorting could move. From then on the ticket
lives only in memory (`web/src/lib/authStore.ts`) and is sent once, on the first
`auth`, beside the stored session token if there is one — the server keeps a
live session and spends the ticket regardless, so trying the session first
would only add a round trip. It is gone after that attempt whatever came of it:
a retry or a reconnect carries at most the session token. `invalid_ticket`
returns to the password screen silently, as `session_expired` does. The ticket
credential (`AppAuthCredential` in `web/src/lib/loginTicket.ts`) is the app's
own superset of the shared `AuthCredential`, so the cluster's connect cannot
send one — the cluster server would read an `auth` with a ticket and no
password as an empty password.

### Raw capabilities: URLs a browser element loads by itself

An `<img src>`, a `<video src>`, an `<audio src>`, an `<iframe src>` or an
`<a download>` makes its requests on its own, and none of them can carry an
`Authorization` header. Fetching the bytes into a Blob with the header instead
is the wrong shape for every one of them. A video has to download whole before
it plays, and sits whole in the phone's memory while it does; so does a file
being saved, which is why the app's downloads go through a capability too
([file.md](../file.md#downloading)). An image read that way bypasses the
browser's HTTP cache and needs a cache of the app's own
([file.md](../file.md#loading-image-bytes)). A page's relative stylesheets,
scripts and images have nowhere to load from at all. So the logged-in app can
ask over its WebSocket for a **capability** (`raw.capability`, see
[WebSocket JSON-RPC](websocket-rpc.md#raw-capabilities)): a URL on this
server that reads one file, or one directory and everything beneath it. The
element loads that URL, `/api/raw/<capability>/<path>`
([the endpoint](../file.md#transfer)), with no header. An image's never needs
asking for: the RPC that describes a raster image issues one and sends it as
the description's `raw_path`.

Like a preview ticket, a capability is not a credential of a new kind. Only a
connection that has already authenticated can get one. It is bound to the
session that connection authenticated as, and it buys read access to what it
names and nothing else.

| Property | Value | Why |
|---|---|---|
| Token | 32 bytes from `crypto/rand`, base64url | Nothing to guess, and safe as a path segment |
| Stored as | its SHA-256, in memory only — and, while it is still being handed out again (shared, below), the token itself as well | Hashed as a session token is; held in memory as a ticket is, so a restart revokes every capability. A shared capability has to be returned as itself to the next caller, which a hash cannot do; it is dropped from that index the moment it stops being handed out |
| Lifetime | 4 hours (`authsession.CapabilityTTL`), any number of uses | A video watched to the end or a page left open must not lose its next request partway. A client is expected to ask again when a load fails with `capability_not_found`, so a shorter life would cost only a re-issue, and a longer one is more time for a leaked URL to stay good |
| Bound to | the issuing session, asked on **every** request | A session ends by idling out as much as by anything done to it, and nothing fires when it does, so the session store is asked each time rather than told. Whatever ends the session — idle expiry, eviction, a changed password — ends its capabilities. Using a capability does not count as using the session, so it does not keep the session alive |
| Reuse | none, except an image's: the same session describing the same image (for an attachment, any image of the same store) gets the same capability back while it has at least 2 hours (half its TTL) left; past that, a new one, and the old one stays good until its own expiry (`IssueShared`) | The browser's cache is keyed by URL, so an image's URL has to stay the same across descriptions for the cache to hit ([file.md](../file.md#loading-image-bytes)). Half the TTL, so a URL handed out is never close to dying on its first load, and a leaked one still dies within 4 hours of its issue |
| Cap | 256 outstanding for players, pages and downloads, across all sessions, and a separate 1024 for images (`maxImageCapabilities`); in each, those expired or of ended sessions are dropped first, then the one handed out longest ago is evicted | Bounds what authenticated clients can make the server hold. A client needs one per file or page it shows, and in Chromium one per tree row pressed, at most every 5 minutes ([file.md](../file.md#dragging-out-to-download)), so 256 is far above normal use. Images get their own set so that a transcript or a folder of pictures never evicts a playing video's capability, and a larger one because browsing a project can describe a few hundred within one TTL. Evicting by last hand-out keeps an image that is still being described — still on screen — over one described once. An evicted capability costs its holder a re-issue |

A connection whose session has already ended is refused with the auth refusal's
`session_expired`. Issuing a capability that is dead on arrival would only hide
the real problem.

Logging out in the app drops the session token on the device; nothing tells the
server. So "dies with its session" means it dies when the session idles out, is
evicted, or the password changes. A capability issued just before a logout
stays good until its own 4 hours are up.

**It lives in the path, not the query.** A page's `./style.css` resolves against
the page's path and drops its query string. With the capability in the path,
every relative URL the page makes carries it, with no rewriting. The cost is
that the path is now a secret. The relay proxy's error log masks it
(`apiroute.LoggablePath`), and `Referrer-Policy: no-referrer` keeps it out of
the `Referer` of anything the page loads from elsewhere.

**A page can read its own URL — and, through CORS (below), what it
reaches.** A previewed page's scripts can read `location` (an agent's page, its
`document.baseURI` or its policy), capability included, and send it
to any host the reader has allowed for the page — or, after any tap in the
page, open a tab anywhere with it
([what a page can reach](../page-external-hosts-ui.md#known-limits)). They can
also fetch every file the capability reaches and send the bytes out the same
way, which matters even where the URL alone would not: a server kept to its
LAN is out of reach of whoever receives the URL, but not of the page running
inside it. So a capability a player or a page holds reaches one of two things:

- **One file** for a video, a sound, or a page the root scope withholds
  (below). A request for any other name is refused with `403 outside_scope`.
- **The whole work directory or commit, withheld names excepted** for an HTML
  page (`scope: "root"`, with no path; `filetransfer.RawScopeRoot`). The page
  is opened at its own path beneath the capability,
  `<capability>/docs/site/index.html`, so its relative stylesheets, scripts and
  images, its `../` links and its `fetch()`es resolve to the project files they
  name ([file.md](../file.md#html-pages)). A page an agent shows with
  `html_render` is drawn from `srcdoc` and has no path, so it gets the same
  capability as its `<base>` instead: its relative URLs resolve from the
  root — or, for a page drawn from a project file, from that file's directory
  beneath it — and its policy, which the app writes, names the capability's
  path ([tool-call-ui.md](../tool-call-ui.md#project-files)).
- An attachment is always one file. An attachment store is flat, not a tree of
  files that refer to each other.

**An image's capability** comes with its description, not from
`raw.capability`, and is narrower than a page's. A work-directory or commit
image gets a file scope on that one file. An attachment's description is the
one exception to "one file": it carries a capability on the session's whole
attachment store (`AttachmentImagePath`, a root scope on an attachment
origin), so a transcript of dozens of images costs one. The store holds that
conversation's own content, and an id is held to its flat names
(`attachments.Resolve`). `raw.capability` refuses that scope —
`RawHandler.Issue` itself does — so only a description hands one out. **No
`<img src>` ever holds a tree's root scope**: "copy image address" must not
hand out the whole project, and the app's `<img>`s are `draggable={false}`
for the same reason.

A third scope, `folder` (`filetransfer.RawScopeFolder`, work-directory origin
only), is no page at all: it serves one folder — `path`, or the work directory
for none — as a zip archive at the capability's own path, for the Files tab's
"Download as zip", which needs a link for the same reason a file's Download
does. Unlike a root scope it withholds nothing: the archive is what the Files
tab shows beneath the folder, dot names, the data directory and nested
worktrees included, and only a symlink is held back from being followed
([file.md](../file.md#folder-archive)). The reasons a root scope withholds
names are about a page — scripts that may not be the agent's, reading what
the scope reaches and able to send it out — and none applies to a download
the user started, onto their own device, of files they can already open. What
they can open they can download; the cost, a project root's archive carrying
the data directory's live tokens ([Credentials on
Disk](#credentials-on-disk)), is theirs to mind before passing it on. A folder capability is issued only through the
signed-in `raw.capability` RPC, so this is never something a page can ask for.

**The root, not the page's folder, because the page is the agent's.** A page
previewed here was written by the agent working in this project, and that agent
can already read every file in it. Holding the page to its own directory kept
nothing from the author that wrote it, and broke every page that reaches
`../shared/style.css` or a sibling folder's data. So the root scope reaches
the whole project and withholds only a short list. The session and worktree
binding above and the sandbox below hold as before.

**Why a short list, and not every dot path.** The list does not guard against
the agent, which reads the whole project anyway. It guards against a page the
agent did not write: an `.html` file previewed in Files may come from a cloned
repository, `node_modules`, someone else's commit or an upload, and its
scripts read what the scope reaches without any approval the agent's own reads
go through. What they read they can also send out: the
[external-host rule](../page-external-hosts-ui.md#the-policy) keeps a page off
other hosts until the reader allows one, but not every way out can be closed
([known limits](../page-external-hosts-ui.md#known-limits)). So the list is
what costs most once it leaks and what no ordinary page needs. Withholding
every dot-prefixed name would cost more than it buys: a build output inside a
dot directory (`docs/.vitepress/dist`, `.output/public`) could not load its own
stylesheets and scripts, while what is truly sensitive fits in a few names.

**What the root scope withholds**, each answered `403 outside_scope`:

- **`.git`, at any depth** — `.git/config`, `vendor/repo/.git/…`, a submodule's
  `.git` file. Under `--git` it holds the repository token
  (`.git-credentials`, [below](#credentials-on-disk)), and
  a page has no use for the repository's internals. Any depth, because a
  nested repository, a clone under `vendor` and a submodule each have one.
- **`.env` and `.env.*`, at any depth** — `.env`, `.env.local`,
  `site/.env.production`, and a `.env` directory too: the most common place an
  app keeps its secrets, and a page usually sits beside the `.env` of the app
  it belongs to.
- **`.envrc` and `.envrc.*`, at any depth** — direnv's `.envrc` is a shell
  script that exports secrets as often as a `.env` holds them, and
  `.envrc.local` is the usual name for the personal half it sources. The
  variants are matched by prefix as `.env`'s are, so `.envrc.example` is
  withheld along with `.envrc.local`: telling a harmless suffix from a secret
  one would take a list of suffixes that is never complete, and a user who
  means to read the example opens it with a file scope of its own. Only the
  name itself and names beginning `.envrc.` match; `.environment.json` is an
  ordinary file.
- **Pockode's data directory, wherever `--data` puts it** — `.pockode` by
  default, or `--data ./pockode-data` under a plain name: every session,
  `server.json` with the local API token, and the attachments. Its tokens take
  over the server.
- **Every other registered worktree inside this one.** A worktree's capability
  reads its own files only, whether the worktrees base directory is the
  default inside the data directory or a plain name inside the project. The
  list of worktrees is cached for up to three seconds, so one just added is
  readable for at most that long.

The names are matched on every component of the path, case-insensitively
on every platform (`sensitiveName`, `server/filetransfer/raw.go`): on a
case-insensitive file system — macOS by default — `.GIT/config` opens
`.git/config`, and the name resolved for it keeps the spelling it was asked by.
They are checked on the path asked for, for both origins, `%2eenv` once
decoded included. The data directory and the worktrees are directories on
disk, so they are held for a work-directory file only.

**Accepted risk.** A dot file outside the list is a file like any other: a
page can read `.npmrc`, `.github/`, `.well-known/`. A common secret-bearing
name found later is added to the list. A commit's root scope has no identity
check for the data directory, since a commit holds no live directory; a
commit that does contain the data directory's files — which its own
`.gitignore` keeps out by default — is readable by its pages.

For a work-directory file each rule is asked again of the name the file system
resolved the open file to (`contents.ResolvedName`,
`server/contents/realname_{unix,windows}.go`), because `os.Root` follows a
link that stays inside it, and on Windows a name can be another spelling of a
different one. On darwin and linux every link on the way is followed, so
`site/env -> .env` is `.env` and a link into another worktree is that worktree;
the resolving is by path after the open, and the file found there has to be the
one opened, so a link swapped in between is refused rather than believed. On
Windows the long final path of the open handle is used, which also turns an 8.3
short name such as `ENV~1` or `GIT~1` back into `.env` or `.git`, and a
trailing dot or space back into the name it decorates. A name that
cannot be resolved is refused the same way, with the host path kept in the log,
since the error body is readable by the page.

The data directory and the worktrees are matched by identity (`os.SameFile` on
each directory up the resolved path, `inWithheldDir`), not by spelling: a
case-insensitive file system opens `Worktrees/other` as `worktrees/other`, and
`--data` may give the data directory any name. For the default `.pockode` this
is the only check, since no name rule covers it. Only directories strictly
beneath the work directory are compared, so the main worktree, which a nested
one lies inside, never counts against the nested one's pages. A withheld
directory that is gone or cannot be stat'ed is skipped, logged unless it is
simply gone, so that one stale worktree does not refuse every page.

A withheld file the user opens on purpose still gets a file scope of its own.
A page that is itself withheld — an `.html` file under `.git`, or one named
`.env.html` — gets no fallback: the root scope refuses it and the app shows
the failure ([file.md](../file.md#html-pages)).

**Symlinks cannot widen a scope.** This is stricter than the rest of the file
surface, which follows a link that stays inside the work directory however it
is spelled ([symlinks.md](../symlinks.md#the-boundary)). The
difference is the holder: a capability may be in the hands of a page's script,
not of the developer. A work-directory file is opened through an `os.Root`, so
a link that leads out of the work directory is refused, and a link that stays
inside it lands on a name checked as above: it can lead elsewhere in the
project, never to what the root scope withholds. A file scope is held to the
work directory alone, so a file that is itself a link elsewhere in the project
still opens: that file is what the user opened. A commit needs none of this:
git looks a path up in the tree without following links — a link is a blob
holding its target's name — so the checks on the name asked for are all a
commit's root scope needs.

**Every response carries the same seven headers, errors included:**

| Header | Why |
|---|---|
| `Content-Security-Policy: sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox; <page policy>` | Content is served as what it is (`text/html` included), on the app's own origin. The sandbox gives a document opened from here an opaque origin, whether it is framed or opened top-level, so its scripts cannot reach the app's `localStorage` and the session token in it. `allow-scripts` and `allow-popups` are what a previewed page needs to run and to open its links, and `allow-popups-to-escape-sandbox` lets a link opened in a new tab be a normal page there, as from an agent's page in chat — one that opens `/api/raw` again is sandboxed by its own response; `allow-same-origin` is the one flag that must never be added. The page policy after it is below |
| `X-DNS-Prefetch-Control: off` | A host named in a page is not resolved ahead of a request the policy would refuse — a hostname can carry a secret as well as a path can |
| `X-Content-Type-Options: nosniff` | The browser takes the server's type and does not guess another. Without it, a file the server named harmlessly could be rendered as something else |
| `Referrer-Policy: no-referrer` | The capability is in the URL; see above |
| `Cache-Control: private, no-cache` | The content is the user's, and a work-directory file changes under the same URL whenever the agent edits it. Revalidation is what tells. Not `no-store`: players, pages and images alike are let into the browser's disk cache, which outlives the capability that read them — accepted, because the cache is what keeps an image from being read again each time it is described, and an entry is reached only by its URL, whose capability dies with its session or TTL ([file.md](../file.md#loading-image-bytes)) |
| `Access-Control-Allow-Origin: *` | A sandboxed page loads its module scripts, fonts and `fetch()`es in CORS mode from an opaque origin; see below. On errors too, or a page's `fetch()` sees a network failure rather than the status |
| `Access-Control-Expose-Headers: Accept-Ranges, Content-Range, ETag` | What a page's ranged reader (pdf.js, a video or wasm loader) needs to learn a size and revalidate, beyond the safelisted headers |

A response without the sandbox is a document that runs in the app's origin, so
"every response" is enforced in two places rather than trusted to each code
path. The route is answered in `server/main.go` (`newHandler`) ahead of both the
auth middleware and the `ServeMux`, so the mux's own redirects and 404s never
answer it. `/api/raw` without the trailing slash is included
(`apiroute.IsRaw`). A `ResponseWriter` wrapper sets the headers at the moment a
status is written, because `http.ServeContent` clears `Cache-Control` before a
`416`.

The sandbox does not stop a page from making requests; the **page policy**
does. Previewing a page means running its scripts, and what the sandbox ensures
is only that they run as nobody in particular, not as the logged-in app. Beside
it the CSP holds a policy built for each request from the capability
(`pagePolicy`, `server/filetransfer/raw.go`):

```
default-src <base>/api/raw/<capability>/ data: blob: <hosts>;
script-src 'unsafe-inline' 'unsafe-eval' <same>; style-src 'unsafe-inline' <same>;
frame-src <base>/api/raw/<capability>/ data: blob:; object-src 'none';
form-action <base>/api/raw/<capability>/
```

A document served here reaches its own capability and nothing else of this
server's — not `'self'`, which in the opaque origin names nothing it can be
held to — and no other host but those bound to the capability when it was
issued (`raw.capability`'s `hosts`, each over `http`, `https`, `ws` and `wss`;
[websocket-rpc.md](websocket-rpc.md#raw-capabilities)). `<base>` is the
`base_url` the app sent — where it loads the capability from, which a proxy in
between may not pass on as `Host` — or, without one, the request's own `Host`
over both schemes. The hosts are the reader's allowance, made in the app; they
are never read from the URL, which the page can navigate to anything it likes.
A host matching the request's `Host` on any port or with a trailing dot is
dropped when serving, as one matching the `base_url`'s host is refused at
issue, since a request there could carry the app's cookies. An unknown capability's error goes out with
`default-src 'none'`. Why the policy is what it is, the wrapper that keeps the
page from navigating out of its capability, and the script injected into a
framed page are in
[page-external-hosts-ui.md](../page-external-hosts-ui.md#how-it-is-built).

**Any origin may read; none with credentials.** The sandbox's opaque origin (`Origin: null`) is cross-origin even to the server
that served the page, so a page's `<script type="module">`, its `@font-face`
and any `fetch()` of its own assets are CORS requests to its own capability.
Without CORS a page's external module scripts do not load at all. So every response allows any
origin, and none allows credentials: there is no
`Access-Control-Allow-Credentials`, and the endpoint reads no cookie or
`Authorization` header anyway. The capability that authorizes a read is in the
URL, so a caller from any origin can read only what anyone holding the URL
could already fetch with a plain GET. What it does add — the page's script
reading the bytes rather than only the URL — is why the root scope withholds
what it does above.

A **preflight** (`OPTIONS` on any `/api/raw` path) is answered `204` before any
capability check: it reads nothing, so there is nothing for a capability to
authorize, and a dead one is reported by the request that follows. It allows
`GET, HEAD, OPTIONS` (also its `Allow`) and echoes back whatever `Access-Control-Request-Headers` asked for, with
`Vary: Access-Control-Request-Headers` and a one-day `Access-Control-Max-Age`.
Echoing is safe for the same reason: with no credentials and only reads
served, a request header can change nothing but what the page's own library
gets back — a multi-range `Range`, say, which is not safelisted. Any other
method is `405` (`file.md`'s [transfer table](../file.md#transfer)).

In development the Vite dev server's own CORS middleware is off
(`server.cors: false` in `web/vite.config.ts`): it runs ahead of the `/api`
proxy and would answer every preflight itself, so a page's preflighted `fetch()`
would fail in dev alone. Off, the backend owns this policy in dev as on the
relay and in production.

**Rejected alternatives**, recorded so they are not proposed again without a
new argument:

- **A cookie on the app's origin.** A sandboxed frame has an opaque origin, so a
  `SameSite=Lax` cookie is not sent with its requests. `SameSite=None` requires
  `Secure`, and the LAN path is plain HTTP.
- **A Service Worker that adds the header.** It is unreliable for media `Range`
  requests on iOS Safari, which is exactly where video has to work.
- **The port-preview subdomain** for a separate origin. It exists only through
  the relay, and the LAN path has to work too.

### The password fingerprint, and what it is *not*

`sessions.json` also holds a fingerprint of the password: PBKDF2-HMAC-SHA256,
600,000 iterations (OWASP's recommendation), a 16-byte random salt, 32-byte
output, with the algorithm and iteration count written into the file so a future
change of KDF does not have to guess how an existing record was computed. A
fingerprint that does not match, or that names an algorithm this build does not
know, drops every session and is rewritten. The iteration count read back from
the file is bounded (ten times the default) for the same reason it is written
there: startup blocks on this derivation, so a count from a corrupted file must
be refused rather than obeyed, and it is refused down the same path — re-derive,
drop the sessions, cost one re-login.

Its **only** job is to notice that the password changed, so that changing it
really does log the old clients out. It is **not** part of any online
authentication check: there the password is in memory, straight from a flag or
the environment, and `ConstantTimeCompare` settles it in microseconds. Deriving
this fingerprint takes a few hundred milliseconds, and it is paid once at
startup; per request it would defend nothing — the expensive hash exists because
something is on disk, and the only thing on disk is this fingerprint.

This is also the honest reading of "the backend only stores a hash". Before
sessions existed the backend stored *nothing*, so hashing was not a
strengthening, it was a new secret on disk. It pays for itself only because it
buys revocation on password change.

### Why the browser does not hash the password

Having the frontend hash the password and send the digest looks like an
improvement and is not. It was considered and rejected:

- **The digest becomes the password.** Whatever is on the wire is what the server
  accepts, so an eavesdropper who captures `H(pw)` logs in by replaying it.
  Against the two threats hashing appears to address — eavesdropping and replay —
  it buys nothing. Only TLS does, and on the relay path TLS is already there.
- **The browser withholds it exactly where it would matter.** `crypto.subtle`
  exists only in a secure context. The relay path is HTTPS and has it; the
  plaintext LAN path — the only deployment without TLS, the only one where
  hashing was supposed to help — does not. The result would be "logs in over the
  relay, cannot log in on the LAN": a half-working authentication path, the worst
  kind of bug this project can ship. (`crypto.getRandomValues` is unrestricted,
  which is why generating a node password in the cluster UI does work there.)
- **A salt would need an unauthenticated endpoint.** Per-user salt must be fetched
  before login, adding a pre-auth attack surface and a round trip across the
  public internet on the relay path. Deriving it from something fixed is the same
  as having none.
- **The real answer would be a PAKE** (SRP, OPAQUE), not a bare digest. But a
  PAKE is worth its complexity only when TLS is not trusted — and on the
  plaintext LAN path everything *after* authentication is still in the clear and
  the session is hijackable anyway. Hardening the handshake while the session
  rides naked is effort in the wrong place.
- **What remains is password reuse**, and that is answered by telling users to
  generate this secret (see [Trust Model](#trust-model)), not by a digest.

For the same reasons there is no `--password-hash` flag. If it took a
client-side digest, that digest would be a login-equivalent secret — no better
than the password it replaced; if it took the stored fingerprint, its salt is
generated by the node itself and no outside caller can compute the value to pass
in. Nodes keep receiving their password through `POCKODE_PASSWORD` in `cmd.Env`.

## Credentials on Disk

Five files hold secrets: `server.json` (the local API token), `relay.json` (the
relay token), `sessions.json` (the session hashes and the password fingerprint),
`cloud.json` (the machine token linking this machine to a cloud account, kept in
the OS user's configuration directory rather than a data directory — see
[Cloud Account Linking](cloud-account.md)) and, in `--git` mode,
`.git/.git-credentials` (a GitHub PAT in cleartext). They
are still written `0600`, but that mode is not what protects them. It is the
right permission attached to the wrong *unit*, and on Windows it is not a
permission at all.

### Why the directory, not the file

Go maps the `perm` argument of `os.WriteFile` to the Windows read-only attribute
and to nothing else — and `0600` has the write bit set, so it does not even do
that. A file on Windows gets whatever ACL it inherits from its parent directory,
and the default ACL below a drive root grants `BUILTIN\Users` read access. A data
directory at `C:\dev\app\.pockode` is therefore readable by **every account on
the machine**, while one under `%USERPROFILE%` is not, because the profile
folder's ACL is protected and names only the user, SYSTEM and Administrators.
Which of the two a user gets is decided by where they keep their projects —
something Pockode has no say in, and Windows developers commonly keep them
outside the profile to avoid long paths and cloud sync.

`server/internal/fsperm` therefore restricts the **directory** — `0700` on unix,
an explicit protected DACL naming the user, SYSTEM and Administrators on
Windows — and lets the files inside inherit it. Two properties follow that
per-file hardening cannot provide:

- **Files created later are covered.** The data directory also accumulates
  session transcripts, `server.log` and the work store, all written `0644`. One
  call at startup covers them; per-file hardening would have to be repeated at
  every write site and would still miss files written by other programs.
- **It survives atomic rewrites.** Both `filestore` and git's `store` credential
  helper replace a file by writing a temp file beside it and renaming over the
  target. The replacement carries the mode and ACL it was *created* with, so a
  per-file restriction is silently undone by the next write. A temp file created
  inside a restricted directory inherits the restriction instead.

The second point is what decides the `.git-credentials` case, which otherwise
looks like it wants per-file treatment. git's `store` helper rewrites that file
on **every successful authentication**, through a lock file it renames over the
target — so a mode or ACL set on the file is gone after the first push. The
helper's own `umask(077)` keeps the rewrite at `0600` on unix, but a umask means
nothing on Windows, where only an inherited ACL survives. So `.git` is restricted
as a directory, and only the one `git.Init` creates itself: `Init` returns early
when `.git` already exists, so a repository Pockode did not make is never
touched.

### Why SYSTEM and Administrators stay in the DACL

An administrator can take ownership of any object and read it regardless, so
excluding them would keep the secret from nobody. It would only break backup,
antivirus and run-as-a-service setups, while leaving the accounts this actually
guards against — ordinary co-tenants, who are in `BUILTIN\Users` but not in
`Administrators` — exactly where they were. This is the same principal set
Win32-OpenSSH accepts on a private key.

### Why a failure to restrict is a warning, not an error

Some filesystems have no permissions to express: FAT and exFAT on a removable
drive, some network mounts. Keeping a project on one is legitimate, and the
server started there before this hardening existed. Refusing to start would turn
a defence-in-depth layer into a new way for Pockode to fail, over something that
is not the control actually guarding the server. `fsperm` logs the path and the
underlying error and continues.

## Connection Lifecycle

Binding a worktree to a WebSocket connection races the connection's teardown when a
client disconnects mid-handshake. The atomic-bind design that prevents leaked
worktree references and orphaned subscriptions is documented in
[WebSocket JSON-RPC → Binding a Worktree vs. Disconnect](websocket-rpc.md#binding-a-worktree-vs-disconnect).

## Accepted Limitations

The following were reviewed and **intentionally left as-is** under the
single-credential trust model. They are recorded here so a future change of that
model (e.g. multi-user hosting) revisits them rather than rediscovering them:

- **`.pockode` data directory is not path-fenced.** `file.*` / `git.*` RPCs are
  confined to the worktree's work directory, but that directory contains the
  server's own `.pockode` state (work store, setup hooks, sessions, `sessions.json`)
  by default. A credential-holder can therefore read/modify server state through
  file RPCs. Under the single-developer model this is not a privilege escalation —
  the same developer
  already has shell and agent access — and the data directory can be relocated
  with `--data`. The raw endpoint is the exception: a page's script is not the
  credential-holder, so a root scope withholds the data directory wherever it
  is. `sessions.json` adds an *availability* consequence rather than a
  confidentiality one: neither the token hashes nor the password fingerprint can
  be read back into a usable credential, but anything that can write the file —
  including a prompt-injected agent — can log every other browser out. The
  recovery is to log in again with the password.
- **Traffic on a plaintext LAN deployment is not encrypted.** See
  [The residual risk](#the-residual-risk-plaintext-http-on-a-lan) for why the
  client-side hashing that looks like a fix is not one, and what actually is.

## Code Paths

| Concern | Path |
|---------|------|
| Password source, env scrubbing & comparison | `server/password/` |
| Failed-password lockout | `server/authguard/` |
| Session issue/validate, password fingerprint, one-time preview and login tickets, raw capabilities | `server/authsession/` |
| HTTP Bearer auth | `server/middleware/auth.go` |
| WebSocket `auth` gate | `server/ws/rpc.go`, `server/cluster/ws.go` |
| Port preview login (password & ticket) & cookie | `server/relay/preview_auth.go` |
| Preview ticket issue | `server/ws/rpc_port_preview.go` |
| Login ticket issue (node) and fetch (cluster) | `server/localapi/`, `server/cluster/node/login_ticket.go` |
| Raw capability issue | `server/ws/rpc_raw.go` |
| Raw endpoint: scope, path safety, CORS and response headers | `server/filetransfer/raw.go`; resolved names for what the root scope withholds in `server/contents/realname_{unix,windows}.go` |
| Raw endpoint routed ahead of auth; capability masked in logs | `server/main.go` (`newHandler`), `server/apiroute/`, `server/relay/proxy.go` |
| Wire types and refusal reasons | `server/rpc/types.go` |
| Frontend credential store | `packages/shared/src/stores/createAuthStore.ts`, `packages/shared/src/utils/auth.ts` |
| Local API token | `server/localapi/`, `server/mcp/handler.go`, `server/serverinfo/serverinfo.go` |
| Relay refusal of local-only routes | `server/apiroute/`, `server/relay/proxy.go` |
| Cluster node password delivery | `server/cluster/node/process.go` |
| On-disk restriction of credentials | `server/internal/fsperm/` |
