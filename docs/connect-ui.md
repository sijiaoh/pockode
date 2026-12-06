# Connect UI

How a user finds the address to open this Pockode at from another device — a
phone on the same Wi-Fi, a tablet on the tailnet, a laptop anywhere — from the
top of Settings: the remote URL the relay serves, the machine's LAN addresses,
and a QR code for whichever one they pick. Settings is described in full; the
cluster panel draws the same panel from `@pockode/shared` and differs only
where [The cluster panel](#the-cluster-panel) says.

The data is already served: the remote URL is `wsStore.remoteUrl`, kept current
by `useRemoteUrlSubscription`, which says beside it in `wsStore.remoteUrlRead`
whether it is still being followed; the LAN addresses are `lan_addresses.*`
([code/websocket-rpc.md](code/websocket-rpc.md#lan-addresses)), read with
`useLanAddressesSubscription`. This document is what the user sees of them.

Related: [cli-login-ui.md](cli-login-ui.md#copying) for the copy rules every
URL here follows, [cloud-link-ui.md](cloud-link-ui.md#waiting-for-approval) for
`QrCode` and why it is drawn dark on white, [responsive-ui.md](responsive-ui.md)
for the width ladder, [cluster.md](cluster.md#lan-urls) for how a cluster's and
a node's LAN URLs follow from the same subscription.

## The rules

**Only addresses another device can open.** `localhost` is never listed. The
user reading this page has already reached Pockode; and on the phone that would
scan it, `localhost` is the phone. A URL is listed because it can be opened from
somewhere else, or it is not listed. The server already leaves loopback out of
`lan_addresses`; the panel adds nothing of the page's own location.

**Remote first.** When the relay is up, its URL leads and is the QR code's
default: it is HTTPS and it opens from any network, where a LAN address opens
only from a network that reaches this machine. LAN addresses follow, the one
this page was opened on first (`preferredLanAddress(addresses,
location.hostname)`), then the server's order.

**Plain HTTP is said once, where it applies.** A LAN URL carries the password
and everything after it unencrypted across the network. That is a fact about
the `lan` rows, not a fault, so it is one muted sentence under them — not a
warning colour, not a confirm, not a banner on every visit. Tailscale rows do
not carry it: the tailnet encrypts underneath.

**One QR code, for one address at a time.** A code per address would stack
three 130–150 px tiles in a settings card. One code shows the selected address,
and a radio on each row says which; the caption under the code names it again,
so a user scanning from across the desk knows what they are about to open.

**The QR code is for the other device.** Below the regular tier (`sm`, 640 px)
the screen is most likely a phone, and the phone is most likely the device that
wants to *open* the address, not show it. So there the code starts hidden behind
**Show QR code**; from `sm` up it starts shown. The choice is read once, at
mount, from `MEDIA_QUERIES.atLeastRegular`: after that it is the user's, and a
window resized across the boundary does not take it back. Width rather than
pointer, because a wide screen has room to show a 150 px tile without the user
asking — a tablet in portrait still does. Whether the tile sits beside the list
or under it is the card's own width, not the window's
([below](#the-panels-width-comes-from-its-container)).

**Copy follows [the copy rules](cli-login-ui.md#copying).** Every URL is shown
whole in `font-mono select-all` — they are short enough — with **Copy** beside
it where the page has a clipboard and nothing where it does not. That is
exactly the LAN page: a user on `http://192.168.1.5:8080` sees the URLs, long-
presses one to select it, and sees no Copy that could only fail.

**Live, never stale — but never moving under a scan.** Both sources are
pushed. An address that disappears takes its row with it; if it was the one the
code shows, the code moves to the first row rather than keep drawing a dead URL.
Nothing else moves it once it is on screen: the row the code shows when it is
opened is held as if the user had picked it, so the relay coming up a few seconds after the page opened, or the
server reordering its list, does not swap the code while someone across the
desk is aiming a camera at it. The reason `lan_addresses` is pushed
at all is that a QR code for a dead address is the failure this exists to
prevent.

That rule is about an address *known* to be gone. A remote URL whose following
has failed is not known to be anything: it was right a moment ago, it is still
the likeliest route to work, and it may be the only one off this network. So
its row stays — code and Copy included — and a line under the rows says it may
have changed ([States](#states)). Not knowing is said on screen; it is not
turned into an absence.

## Where it lives: Settings → Connect

A built-in section, registered in `web/src/extensions/builtin/index.ts`:

| id | label | priority |
|----|-------|----------|
| `connect` | Connect | 5 — above Appearance (10). It answers the first question a new user has after the terminal: how do I get this onto my phone. |

Always visible: even with nothing to offer it says why, and that is the answer
to "where is the address".

The section body is one intro line and one card.

### Regular and up (≥ 640 px), QR shown

```
CONNECT
Open this Pockode on your phone or another device.
It asks for this Pockode's password.

┌─────────────────────────────────────────────────────────────┐
│  ┌───────────┐   ◉ Remote                                   │
│  │ ▓▓ ▓ ▓▓ ▓ │     https://abc123.cloud.pockode.com     ⧉   │
│  │ ▓ ▓▓ ▓  ▓ │                                              │
│  │ ▓▓ ▓ ▓▓ ▓ │   ○ Local network  en0                       │
│  │ ▓ ▓ ▓▓ ▓▓ │     http://192.168.1.5:8080              ⧉   │
│  └───────────┘                                              │
│   Scan to open   ○ Tailscale  utun4                         │
│   Remote           http://100.101.102.103:8080          ⧉   │
│                                                             │
│                  Local network links use plain HTTP: the    │
│                  password and your work cross the network   │
│                  unencrypted. Use them on networks you      │
│                  trust.                                     │
│ ─────────────────────────────────────────────────────────── │
│  Hide QR code                                               │
└─────────────────────────────────────────────────────────────┘
```

The code is a column of its own left of the rows, top-aligned, with the caption
under it — while the card itself is wide enough
([its width, not the window's](#the-panels-width-comes-from-its-container));
**Hide QR code** takes the column away and the rows take the width.
The button sits under the rows at every width, so it is in one place whether
the code is beside the rows or under the button.

### Compact (< 640 px), default

```
CONNECT
Open this Pockode on your phone or another device.
It asks for this Pockode's password.

┌───────────────────────────────────────┐
│ Remote                                │
│ https://abc123.cloud.pockode.com   ⧉  │
│                                       │
│ Local network  en0                    │
│ http://192.168.1.5:8080            ⧉  │
│                                       │
│ Local network links use plain HTTP:   │
│ the password and your work cross the  │
│ network unencrypted. Use them on      │
│ networks you trust.                   │
│ ───────────────────────────────────── │
│ Show QR code                          │
└───────────────────────────────────────┘
```

Pressing **Show QR code** opens the code *below* the button, centred, with its
caption; the rows gain their radios, and the button becomes **Hide QR code**.
Below, not above the list: the card grows downwards from the button, so the
button stays near the thumb that pressed it — it moves down only by the radios'
height, never by the code's — and the code comes into view underneath, instead
of the list being pushed down past it.

**Show QR code** / **Hide QR code** is a text button
(`min-h-9 pointer-coarse:min-h-11`, `text-th-accent`) with `aria-expanded` and
`aria-controls` naming the code's container, which stays mounted while closed
(`hidden`) so the reference always resolves. It is drawn whenever there is at
least one row — there is nothing to encode otherwise — and its open state
survives rows coming and going.

### The rows

One row per address, in the order of [the rules](#the-rules):

- **Title** — `text-sm text-th-text-primary`: **Remote**, **Local network**
  (`kind: "lan"`), **Tailscale**, **VPN**. Every row but Remote adds the
  interface name (`en0`, `Wi-Fi`, `utun4`) in `text-xs text-th-text-muted`
  after it: with two `Local network` rows — Wi-Fi and Ethernet — it is what
  tells them apart, and it is the name the user sees in their OS's network
  settings.
- **URL** — `font-mono text-sm select-all`, on its own line under the
  title. Never cut: the whole URL is the thing being given. It breaks only at
  its structure — a `<wbr>` after `://`, before each `.` of a DNS name (the
  next line starts with `.` and reads as a continuation) and before the
  port's `:` (so a port is never split, and `:19871` on a line of its own
  reads as one); an IPv4 literal stays whole, being what people read and type.
  At 320 px that gives `https://abc123.cloud` / `.pockode.com` and
  `http://192.168.100.123` / `:19871`, where `break-all` gave `…pocko` / `de.com`
  and `…123:198` / `71`. A segment still wider than the line falls back to the
  root's `overflow-wrap: anywhere`; a URL that does not parse, or an IPv6
  literal (which `lan_addresses` never sends), is left to that fallback whole.
  `<wbr>` is not text, so selecting, copying and a screen reader see the URL
  unchanged. The URLs here have no path, so this is not the Markdown inline
  code's break after `/` ([tool-call-ui.md](tool-call-ui.md), "Inline code
  wraps as a whole token"); the two rules are kept apart.
- **Copy** — the frontend's own copy control (`renderCopy(url)`), on the URL's
  line, right-aligned; its size and hit area are its own. The line is
  `min-h-9 pointer-coarse:min-h-11`, the floor that hit area is drawn to, so
  an area reaching past a small button stays on the line instead of lying over
  the radio label above it. In `web` that is
  `CopyButton`, icon-only, `touch-target`, named "Copy URL" for a screen reader.
  Absent with no clipboard.
- **Radio** — only while the QR code is shown and there is more than one row:
  with one row, or with no code, there is nothing to choose. The radio and the
  title are one `<label>`, `min-h-9`, `min-h-11` on a coarse pointer; the URL line is
  *outside* it, so selecting the URL by hand does not move the code. The group
  is a `role="radiogroup"` named "QR code shows".

### The QR code

- `QrCode` from `@pockode/shared` as it is: dark on white, 4 px per module, a
  remote URL comes out near 150 px and a LAN URL near 130 px. `aria-label`
  "QR code for <url>".
- **Caption** under it, `text-xs`: "Scan to open" in `text-th-text-muted`, then
  the selected row's title in `text-th-text-secondary` — the same words as the
  row, nothing added: the scheme is in the URL beside it, and the HTTP note
  under the rows already says what it means.
- Which row it shows: while the code is hidden, nothing is held, and it would
  show the first row — so a phone that opened Settings before the relay came
  up still gets Remote when it presses Show. When the code is drawn, the row it
  shows is held by `key`; a pick replaces the key; when the held row goes, the
  code shows the first row and holds that ([the rules](#the-rules)). The key lives in component state only
  and is not saved: the addresses it names change with the network.

### The HTTP note

`text-xs text-th-text-muted`, under the rows, shown while at least one `lan`
row is: "Local network links use plain HTTP: the password and your work cross
the network unencrypted. Use them on networks you trust."

Not shown for `tailscale` (WireGuard underneath) and not for `vpn` alone: a
VPN address is reached through the VPN's tunnel, which is normally encrypted,
and which VPN it is cannot be told from here, so a sentence either way would be
a guess.

Not said, deliberately: what a LAN page cannot do. Copy is already absent
there, and port previews still work from a LAN page while the relay is up: a
LAN URL has no previews of its own
([code/websocket-rpc.md](code/websocket-rpc.md#lan-addresses)), but the app
opened at one still opens them through the relay
([port-preview.md](port-preview.md#limitations)). There is nothing the user
would choose differently for knowing it.

## States

The remote row and the LAN rows come from two sources and fill in separately.
The card never waits for both.

The remote part is the remote row when there is a URL, and nothing when there
is not — while the URL is being followed. Under the rows, before the LAN part,
the remote URL's own status line, from `remoteRead` (`RemoteUrlRead`):

| Remote read | With a remote URL | With none |
|---|---|---|
| `following` | Nothing more. | Nothing more. |
| `reading` | The row as usual; a `Spinner` and "Checking the remote URL…", as the LAN `reading` line. | The same line. |
| `failed` | **The row kept**, with its code and Copy ([why](#the-rules)); a warning line "Couldn't keep the remote URL up to date: <error>. It may have changed." and **Retry**. | A warning line "Couldn't check for a remote URL: <error>" and **Retry**. |

`following` is where it starts and where every snapshot puts it: on first load
nothing says `reading`, since the auth reply already gave a URL. `reading` is
only a Retry in flight. The warning line and the reading line are the LAN
part's own, drawn by the same two pieces; with both failed, the card has two
**Retry** buttons, each described (`aria-describedby`) by the line beside it.

The LAN part is one of:

| LAN read | The LAN part |
|---|---|
| `addresses`, non-empty | The LAN rows, and the HTTP note while one of them is `lan`. |
| `addresses`, empty | Nothing. |
| `reading` | A `Spinner` and "Reading network addresses…", `text-xs text-th-text-muted`, in a `min-h-11` box. |
| `failed` | A warning triangle in `text-th-warning`, "Couldn't read this machine's network addresses: <error>", and **Retry** (`retry` from the hook). |
| `{ kind: "dev" }` | The line in [Development mode](#development-mode). |

With no remote URL while it is followed (`following`), one
`text-xs text-th-text-muted` line follows the LAN part: "Remote access is off,
so only devices on a network this machine is on can connect." Not while
`reading` or `failed`: that sentence is a claim about the relay, and then the
page does not know. Two more exceptions, where that line would point at a route
that is not there:

- **No address at all** — no remote URL while it is followed, and an empty
  list. No rows and no QR button; the card is one line,
  `text-sm text-th-text-secondary`: "No address
  another device can use: remote access is off, and this machine has no
  network address to offer." *To offer*, not "is on no network": the list
  leaves out IPv6, link-local and container bridges
  (`server/internal/lanaddr`), so a machine on an IPv6-only network has none.
- **Development mode** — see below.

"Remote access is off" covers `remote_url` being empty for either reason the
server has — the relay disabled, or stopped for good
([code/relay-system.md](code/relay-system.md#when-the-remote-url-changes)). The terminal says
which; the card cannot, and does not guess.

A dropped socket changes nothing on the card: both hooks keep what they last
read, and the next snapshot replaces it. The `ReconnectBanner` already says the
connection is down. A failure while the socket is down is not reported either —
it says nothing about the relay or the machine's addresses — so a **Retry**
pressed then stays `reading` until the reconnect's subscribe settles it. That
holds for the remote and the LAN line alike, in both frontends.

### Development mode

A page Vite serves (`import.meta.env.DEV`) is not one the Go server's port
can serve. A LAN URL is the server's port (`port` in `lan_addresses`), and what
is there is the embedded build (`server/static`, a bare `.keep` in a checkout
until `web` is built into it, so a 404) or, with `--dev`, no app at all. Vite
itself listens on `localhost` only. Either way the code would lead to something
other than this page or to nothing, which is the dead QR code this panel must
not draw.

So in a dev build the LAN part is replaced by one `text-xs text-th-text-muted`
line: "Local network links don't open the development build: Vite serves it on
localhost only." The hook is not followed (`useLanAddressesSubscription(enabled)`
with `enabled: false`, as `useRemoteUrlSubscription` takes it — a hook cannot be
left out of a render conditionally). With no remote URL either, that line is all
the card says: "Remote access is off" would point the developer at a LAN route
that does not open.

The remote row is drawn as usual. Whether it opens the dev build depends on how
the server was started — the relay sends the UI's paths to
`-relay-frontend-port`, which is the server's own port unless set to Vite's
([code/relay-system.md](code/relay-system.md)) — and the page cannot see that.
(`scripts/dev.sh` points it at Vite; a bare `pnpm dev` does not). It is a
developer's setup, not a user's, and the developer who set the flag knows; the
panel does not guess.

The test is the page's, not the server's: `import.meta.env.DEV` is a fact about
which build is showing, which is exactly what decides whether the server's
port serves it. The server's `--dev` flag would be the wrong fact even if the
auth reply carried it — `pnpm dev` runs the server without it.

## The terminal banner

Before there is a page to open Settings on, there is the terminal `pockode`
(or `pockode cluster`) was started in. Its startup banner
(`server/startup/banner.go`) lists the same addresses under the remote URL, so
the first screen a user sees already answers what this panel answers:

```
  ▸ Local  http://localhost:9870
  ▸ Remote https://abc123.cloud.pockode.com
  ▸ LAN    http://192.168.1.5:9870  Local network (en0)
           http://100.101.102.103:9870  Tailscale (utun4)
           Local network links use plain HTTP — use them on networks you trust
```

It follows [the rules](#the-rules), with the differences a terminal makes:

- **`localhost` stays.** The banner is read on the machine itself, where
  `localhost` is exactly what a browser here should open; the rule that drops
  it is about a page someone has already reached.
- **The order is the server's.** With no page there is no hostname to prefer,
  so `preferredLanAddress` comes down to the list's first — the panel's order
  for a page opened at `localhost` or through the relay. Each row is titled as
  the panel titles it: the kind and the interface.
- **The HTTP note** is one dim line after the LAN rows, the panel's sentence cut
  to a terminal line, and only while a Local network row is listed.
- **One QR code, no choice.** It is the panel's default: the remote URL, or with
  no relay the first LAN URL, for a phone on the same network. A LAN code is
  named in its caption (`Scan to connect · Local network (en0)`), since it is
  plain HTTP and opens only from that network. With neither there is no code.
- **Read once.** The addresses are read from the process's `lanaddr.Monitor` as
  the banner is printed and not reprinted when they change, unlike the remote
  URL (`PrintRemoteURLChanged`): a laptop moving between networks would keep
  scrolling the terminal, and this panel is the live view.
- **Dev mode leaves it out.** With `--dev` the port serves no app, so a LAN URL
  would open nothing. Here the server's flag is the right fact, though
  [the panel](#development-mode) goes by the page's build instead: the banner
  is about the server's own port, and the flag is what decides whether that
  port serves an app.
- **A failed read is shown.** "couldn't read this machine's network addresses",
  with the error, in place of the rows, rather than an empty section.

The marketing banner leaves the LAN rows out
([marketing-assets.md](marketing-assets.md#33-terminal-window-shot-1)).

## The cluster panel

The sheet is `web-cluster/src/components/Connect.tsx`; the node's Open is
`web-cluster/src/lib/nodeOpen.ts`. The cluster draws the same `ConnectPanel` for its
own address, in a sheet off the header; and since that panel puts the cluster
on phones that reached it over the LAN, it also decides where a node's **Open**
goes from such a page ([Opening a node](#opening-a-node-from-where-the-page-is)).

The cluster's remote URL reaches the panel through the same
`remote_url.subscribe` contract `web` follows
([code/websocket-rpc.md](code/websocket-rpc.md#following-the-remote-url)), not
through a prop that hides the row: fed an empty `remoteUrl`, the panel would
say "Remote access is off" with the relay running.

### Where it lives: a header button and a sheet

```
┌──────────────────────────────────────────────┐
│ Cluster                  [▯] [☁] v1.4  [+]   │
│ Connected                                    │
└──────────────────────────────────────────────┘
```

- **The button** — first in the header's button row, before the cloud button,
  and drawn like it: `size-11`, icon only, an inline phone SVG (no icon
  library — [cluster-ui.md](cluster-ui.md#what-is-shared-with-web-and-what-is-not)),
  `aria-label` "Connect another device". No badge and no state: there is
  nothing about connecting that waits on the user. Below `sm` the row's gap
  is `gap-0.5`, the 44 px boxes being their own spacing.

**The header at 320 px.** The root's `overflow-wrap: anywhere` (there for CJK)
lets a flex item shrink to one character, so a header short of room broke
words inside — "Reconnecting." / "..", "Cluste" / "r", "v0.12." / "3". The
budget says why no text layout fits: 288 px of content, 142 of it the fixed
buttons and gaps, 83 for "Reconnecting...", 8 between the halves — at most
55 px for the version, less than "v0.12.3" with a dot (66), with the arrow
(76), or a prerelease label (100+). So:

- The title and status block never breaks inside (`shrink-0
  whitespace-nowrap`), and the header keeps `gap-2` between its halves.
- Below `sm` the version button is a `size-11` icon box like Connect and Cloud,
  with no version text: the installed-differs arrow when there is one,
  otherwise a tag outline in `text-th-text-secondary` (it is the one way to
  the version, restart and update, and has to say "version"). A release out
  is a 6 px badge in the box's top-right corner, not an inline dot. The
  `aria-label` is unchanged, so a screen reader still hears the version.
  From `sm` up nothing changes
  ([restart-ui.md](restart-ui.md#web-cluster-the-header)).
- The switch is CSS (`hidden sm:inline`, `sm:hidden`), both forms always in
  the DOM — not `matchMedia`, which never matches in jsdom, so every test
  would see the narrow form.

Measured in Chromium and WebKit against the built CSS: every status ×
{nothing, arrow, dot, arrow and dot, `dev`, a prerelease} is one 61 px line
at 320 px with 11 px to spare, and unchanged at 640 px. Truncating the version
was refused (a half-shown version misleads), as was hiding the status line
below `sm` (the header keeps one so its height never changes), and tighter
padding saves about 12 px of the 21–45 needed.
- **The sheet** — the shared `Sheet`, titled **Connect**: a drawer below the
  expanded tier, a modal from it. Nothing inside it opens another overlay
  ([rule 3](cluster-ui.md#the-three-rules)).

Why a header button: the panel's job is getting into a project
([cluster-ui.md](cluster-ui.md#what-the-panel-is-for)), and connecting another
device is done once per device, like linking the cloud account — which is also
one icon. A card above the list would push every node down on every visit to
answer a question asked once. Not inside the Cloud account sheet: Connect works
with no account at all (the LAN), and the remote URL is the relay's, not the
account's.

### The sheet

```
Connect                                          ✕
Open this cluster on your phone or another device.
It asks for this cluster's password.

┌──────────────────────────────────────────────┐
│ ConnectPanel — rows, QR code, notes, states  │
└──────────────────────────────────────────────┘

There, Open on a running node signs you in to it:
its own password isn't needed.
```

- The intro is `web`'s with "this cluster" for "this Pockode"; `text-sm
  text-th-text-secondary`.
- The panel is the shared one, unchanged in behaviour: the same rows, order,
  fold by width, HTTP note and [States](#states). The fold is read from the
  viewport as in `web` — it is a question about the device — so a phone opening
  the drawer gets **Show QR code** and a computer gets the code.
- The closing line, `text-xs text-th-text-muted`, is the other half of the
  answer: it is why this sheet offers the cluster's address and no node's
  ([below](#no-address-or-qr-code-per-node)).

Its data:

- `remoteUrl` from the cluster's `remote_url.subscribe`, held in web-cluster's
  `wsStore` as `web` holds it.
- `lan` from web-cluster's `useLanAddressesSubscription`, which takes the
  `enabled` argument `web`'s does. In a dev build `lan` is `{ kind: "dev" }` and
  the hook is not followed, for [the same reason](#development-mode): Vite
  serves web-cluster on `localhost:5174` only, and the cluster's port serves the
  embedded build — a `.keep` in a checkout.
- One subscription for the whole page, held by the node list and passed to the
  sheet and to the cards (which use it on a relay page, below) — not one per
  card, and not one per opening of the sheet, so the sheet opens with the list
  already read.
- `renderCopy` is web-cluster's own copy control (`CopyUrlButton`, over the
  shared `useCopyToClipboard`): icon only, inline SVG, `touch-target`, "Copy
  URL" for a screen reader, and absent where `canWriteClipboard()` is false
  ([the copy rules](cli-login-ui.md#copying)).
  Its result is on the button, as `web`'s `CopyButton` puts it: a check named
  "Copied", or a cross named "Copy failed", for two seconds. Not a line of text
  as `StartNodeSheet`'s Copy writes one: there is no room for it on a URL's
  line, and nothing to add to a failure — the URL beside it is whole and
  selectable, where the generated password is masked and exists nowhere else.

### The panel's width comes from its container

Beside the rows from the `sm` *viewport* width would be the card's width in
`web`'s Settings, but not in a modal `Sheet` (`max-w-md`, about 416 px of card
at any viewport), where the code would squeeze the URLs into a column too
narrow for a remote URL. So **beside or under is decided by the card's own
width** — a container query, `@min-[35rem]` (560 px of card) — while **shown or
hidden at mount stays on the viewport**. In the cluster's modal the code is
therefore under the button, centred, shown at mount; in a phone's drawer it is
under the button, hidden at mount.

The number is measured, in Chromium and WebKit: beside a 132–148 px code, a
remote URL with a six-letter subdomain stays on one line from a 516 / 524 px
card, an eight-letter one from 548 px. Settings' card is about 590 px from the
640 px viewport up (`max-w-2xl px-4`, less a scrollbar), so it keeps the beside
layout from there. Docked beside a sidebar wider than about 420 px at `lg`, the
card is narrower and the code goes under — the right answer for a card that
narrow, which the viewport could not have given.

An arbitrary size rather than a named `--container-*` token like `web`'s: a
token is declared per stylesheet, and the stylesheet that forgot it would
compile the class to nothing — the silent failure `touch-target` already costs
every stylesheet compiling `packages/shared`.

### Opening a node from where the page is

Two facts decide it:

- **No Pockode server speaks TLS.** A page on `https:` reached the cluster
  through something in front of it — the relay, or a proxy of the user's own. A
  page on `http:` reached the machine itself, at a name or address that leads
  to it: `localhost`, a LAN or Tailscale IP, `mac.local`, a MagicDNS name.
- **A node is a process on that same machine, listening on every interface**
  (`netutil.ListenAvailable` binds `:<port>`). Whatever name reached the cluster
  directly reaches each node at its own port.

So the page's own scheme and hostname say where **Open** goes:

| The page is on | Open | Beside Open |
|---|---|---|
| `http:` (`localhost` included) | `http://<the page's hostname>:<node port>` | nothing |
| `https:`, the node has a `remote_url` | `remote_url` | **<title> ↗** — `lanUrl(preferred, node port)`, while the cluster has a LAN address |
| `https:`, no `remote_url` | `lanUrl(preferred, node port)` | nothing |
| `https:`, neither | — the card says "Running, but this device has no address to open it at." | — |

*preferred* is `preferredLanAddress(addresses, location.hostname)`; on an
`https:` page the hostname matches no address, so it is the list's best. The
`http:` URL is built from the page's location with the node's port swapped in,
so an IPv6 literal keeps its brackets. While the LAN list is still being read,
the LAN link is absent and the no-address line is not drawn yet; a failed read
counts as no address.
*title* is `connectTargetTitle(kind)` of that address — **Local network ↗**,
**Tailscale ↗**, **VPN ↗** — the same words as the Connect rows.

The whole decision is one pure function in web-cluster, from the node's status,
the LAN read and the page's `location`, unit-tested on its own; the card draws
what it returns.

Why each row is what it is:

- **`http:` → the page's own hostname.** It is the one name this browser has
  just proved reaches the machine. It is `local_url` on `localhost`, the same
  address `preferredLanAddress` would pick on a listed IP, and the only one that
  works on a name the list cannot hold (`mac.local`, MagicDNS, a Tailscale
  device away from home whose LAN address is unreachable). It needs no
  subscription. This is what fixes the phone on the LAN with no relay, whose
  Open went to `http://localhost:<port>` — the phone.
- **`localhost` no longer goes through the relay.** Open used to prefer
  `remote_url` everywhere. On the machine itself the relay is a round trip
  through the cloud to reach a process next door, and it fails whenever the
  relay does. Nothing is lost: port previews open through the relay from a
  local page too ([port-preview.md](port-preview.md#limitations)).
- **`https:` → the relay first.** The page cannot tell whether this device can
  reach the machine directly — a phone on mobile data cannot — and the relay
  opens from anywhere.
- **The LAN link only on a relay page.** That is the one place it means
  something: a phone at home that reached the cluster through the relay can
  open the node directly — faster, and still there when the relay is not. On an
  `http:` page Open already is the direct route.
- **What `http:` does not cover.** A plain-HTTP proxy of the user's own in
  front of the cluster (port 80 forwarded to it, say) puts the page on a host
  where the nodes' ports are not; Open there fails like any unreachable
  address. A setup the page cannot tell from a direct one, and rare enough not
  to bend the common case for.
- **One address, no chooser.** The card is for getting into a project; a list
  of addresses for an occasional need would sit on every running card. The
  list's best is the machine's default route; when that is not one this phone
  is on, Open still works.

**No `Local ↗`.** The card used to offer one, to the node's `local_url`. On a
relay page `localhost` is the phone, which is the bug; on an `http:` page Open
is already the direct route. Its one remaining use — a browser on the host that
opened the cluster through the relay — is served better by opening the cluster
at `localhost`.

Open is the primary button, the LAN link a text link (`touch-target`). An
outdated node puts Restart on the same row, and at 320 px Open, **Local
network ↗** and Restart are wider than the card: squeezed, Open broke into a
letter per line. So the row wraps (`flex-wrap`) and neither Open nor the link
wraps inside itself (`whitespace-nowrap`): Restart goes under Open, while the
shorter **VPN ↗** still fits beside it. Both log in the same way, with the same
rules: a plain click opens the tab and sends it on with
`#login_ticket=<ticket>`; the `href` stays the plain address, so a long press,
a copied link or a middle click carries no login; any failure lands on the
plain address and the node's password page ([cluster.md](cluster.md#frontend-ux)).
The card has no copy control and no QR code.

#### The ticket over the LAN

Checked against the server, which needed no change for it; a change there
must keep all of it true:

- The node's socket accepts a page at `http://<ip>:<port>`: it checks only that
  the `Origin` names the host it was reached at (`websocket.Accept` without
  `InsecureSkipVerify`), and the page and its socket share it.
- Nothing in the redemption needs a secure context: the ticket is read from the
  fragment and sent in `auth { login_ticket }` over `ws:`.
- `node.login_ticket` is the cluster asking the node at its `local_url`; where
  the browser is does not enter it.
- A node keeps a session per origin, so a node opened over the LAN and over the
  relay are two logins — each Open spends a fresh ticket anyway.
- Over plain HTTP the ticket and the session that follows cross the network as
  the password does on a LAN page. The ticket is one use within 60 s; the
  session is what the HTTP note under the Connect rows already describes.
- From a relay page the LAN link is an `https:` page opening an `http:` tab.
  That is a top-level navigation: not mixed content, and not what Private
  Network Access restricts (a public page's *requests* into the private
  network); once there, the node page talks only to its own origin. A
  browser's HTTPS-upgrade setting may try `https:` first and fall back, the
  fragment kept. It belongs on the real-phone check below all the same (iOS
  Safari).
- A firewall that admits the cluster's port and not the nodes' (a per-port
  rule; a per-program rule covers both, since a node is the same executable)
  leaves the node's tab unable to load. The page cannot see that, and says
  nothing about it.

### No address or QR code per node

The obvious design — a node's own Connect view, its URLs and a code — was
weighed and dropped. A node's address opened on another device asks for the
*node's* password: the one generated or typed at Start, which the panel keeps
nowhere and the user has usually not kept either
([cluster.md](cluster.md#frontend-ux)). The cluster's address asks for the
cluster's password, which they know, and from there Open signs them into any
node. One code, the cluster's, reaches every node.

A ticket in a code or a copied URL would skip the password, and is refused for
that: it is a login, valid for a minute, for anyone who photographs the screen.

## What is shared

The rule of [cluster-ui.md](cluster-ui.md#what-is-shared-with-web-and-what-is-not):
promote what genuinely has two consumers. Here the panel itself does — the
ordering, the selection, the fold, the note and the states are identical in
both, and only the words around it and the copy button differ.

| Piece | Where | What it is |
|---|---|---|
| `connectTargets({ remoteUrl, lan, pageHostname })` | `@pockode/shared`, `utils/connectTargets.ts` | The ordered rows: `{ key, kind: "remote" \| LanAddressKind, url, interface? }[]`. Remote first, then `preferredLanAddress`, then the rest in server order; `key` is `"remote"` or the IP, stable across pushes so a pick survives a reorder. `lan` is the `LanAddresses` last read, or `null` while there are none. Pure, unit-tested on its own. |
| `connectTargetTitle(kind)` | same file | "Remote", "Local network", "Tailscale", "VPN" — one set of words for both frontends. |
| `LanAddressesRead` | `@pockode/shared`, `utils/lanAddresses.ts` | What each frontend's `useLanAddressesSubscription` reports: `reading` / `addresses` / `failed`. The panel takes it as a prop. |
| `RemoteUrlRead` | `@pockode/shared`, `utils/remoteUrl.ts` | Whether the remote URL is being followed: `following` / `reading` / `failed`, kept by each frontend's `useRemoteUrlSubscription` in its `wsStore` as `remoteUrlRead`, with the retry beside it as `retryRemoteUrl` ([code/websocket-rpc.md](code/websocket-rpc.md#following-the-remote-url)). The panel takes it as a prop. |
| `ConnectPanel` | `@pockode/shared`, `components/ConnectPanel.tsx` | The card: rows, radios, `QrCode` and caption, Show / Hide, the HTTP note, every state in [States](#states). Props: `remoteUrl`, `remoteRead: RemoteUrlRead`, `onRetryRemote`, `lan: ConnectPanelLan` (`LanAddressesRead \| { kind: "dev" }`), `onRetryLan`, `pageHostname` (defaults to `location.hostname`), `renderCopy(url)`. No icon library: the warning glyph is an inline SVG, as in `Sheet`. Code beside or under the rows by its own width, a container query ([why](#the-panels-width-comes-from-its-container)). The URL's break points ([the rows](#the-rows)) are an internal `BreakableUrl`, not exported: it has one user. |
| The intro and the section | `web`: `ConnectSection` in `src/components/Settings/sections/`, registered in `extensions/builtin` | Writes the intro; reads `remoteUrl`, `remoteUrlRead` and `retryRemoteUrl` from `useWSStore` and `useLanAddressesSubscription(!import.meta.env.DEV)` (`enabled`, as `useRemoteUrlSubscription` takes it); passes `{ kind: "dev" }` as `lan` in a dev build, and `CopyButton` as `renderCopy`. web-cluster: a Connect sheet off the header, fed by the node list's one LAN subscription ([The cluster panel](#the-cluster-panel)). |

The copy control stays each frontend's through `renderCopy`: `web` has
`CopyButton` with lucide icons; web-cluster has `CopyUrlButton` with inline
icons, which its sheet passes. Both copy through the shared
`useCopyToClipboard`; only the drawing differs. Promoting `CopyButton` would
pull lucide into the shared bundle for one button, which is the cost the cluster panel's rules
exist to avoid. The control passed is absent without a clipboard (`web`'s
`CopyButton` is on its own), so the panel needs no `canWriteClipboard` of its
own.

Classes are `th-*` tokens only, which both stylesheets declare; buttons are
text buttons spelled out in the component (`min-h-9 pointer-coarse:min-h-11`,
`text-th-accent`), not `web`'s `loginParts` classes. `packages/shared/src` is
already under both stylesheets' `@source`.

## What to test

The tests live in `web`, as `Sheet`'s do: `src/test/connectTargets.test.ts`,
`src/components/ui/ConnectPanel.test.tsx` (jsdom) and
`ConnectPanel.browser.test.tsx` beside it (Chromium and WebKit), and
`src/components/Settings/sections/ConnectSection.test.tsx`.

Unit (`connectTargets`): order with and without a remote URL; the page's own
address first; `pageHostname` that matches nothing (the relay host) leaves the
server's order; empty everything gives `[]`.

Component (`ConnectPanel`):

- Initial fold by width: shown at ≥ 640 px, hidden below; resizing after mount
  does not change it.
- Show opens the code below the button and Hide removes it, with `aria-expanded`
  following; no button when there are no rows.
- Radios only with the code shown and more than one row; picking one changes the
  code's `aria-label` and caption; selecting the URL's text does not.
- The picked address disappearing moves the code to the first row.
- The HTTP note with a `lan` row, not with only `tailscale` / `vpn` rows.
- Each LAN part of [States](#states), with and without a remote URL; the
  exceptions to the "Remote access is off" line.
- The remote status, with and without a URL: `failed` keeps the row and its
  code and says it may have changed, and Retry calls `onRetryRemote`; `failed`
  or `reading` with no URL draws neither "Remote access is off" nor the
  no-address line; `reading` draws the spinner line.
- The URL's break points: a remote URL is `https://` | `abc123` | `.cloud` |
  `.pockode` | `.com`, a LAN URL `http://` | `192.168.1.5` | `:8080`; an
  unparseable URL and an IPv6 literal get no `<wbr>`.
- The code holds its row when the relay comes up or the list reorders, and
  moves only when that row goes; hidden, it holds nothing — LAN rows first,
  the relay comes up, then Show gives Remote.
- The page's own origin is never added: with the page on `localhost`, no row
  says it. (Loopback never reaches the list at all — `server/internal/lanaddr`
  leaves it out.)
- `renderCopy` drawing nothing leaves the URL whole and in `select-all`.

Layout, in a real browser (jsdom has none): in a card of 35rem and up the
code is a column left of the rows with the button under both, and Hide gives
the rows the width; in Settings' column at a 640 px viewport it is beside the
rows, the remote URL on one line; in a ≈ 400 px card at a desktop viewport (the
cluster's modal) it is under the button, shown at mount; at a phone's width,
Show opens the code under the button, which moves by the radios' height at
most; a copy control's `touch-target` overlay stays inside its URL line, clear
of the radio label above; at a 320 px viewport the remote URL and
`http://192.168.100.123:19871` wrap at the boundaries in [the rows](#the-rows),
the second line starting with `.` / `:`, and no text node is split.

Hooks (`useRemoteUrlSubscription`, both frontends): a failure keeps the URL and
says `failed`; Retry goes to `reading`, then to `following` with the new URL;
in `web`, disabling the hook (signing out) brings back `following` with the URL
kept. `useLanAddressesSubscription` (`web`): a failure while disconnected is
not reported.

Section (`web`): `CopyButton` absent where `canWriteClipboard()` is false; no
`lan_addresses.subscribe` in a dev build. Vitest runs with
`import.meta.env.DEV` true, so every section test of the ordinary path stubs it
false (`vi.stubEnv("DEV", false)`); left alone, a test of the LAN rows would
silently test the dev line.

web-cluster: the node-opening function over every row of
[its table](#opening-a-node-from-where-the-page-is) — `localhost`, a listed IP,
a hostname the list does not hold, `https:` with and without `remote_url` and
LAN addresses; the card draws no LAN link on an `http:` page and no `Local ↗`
anywhere; a plain click on the LAN link asks a ticket and its `href` is the
plain URL. The sheet (`Connect.test.tsx`): the remote and LAN rows and the
words around them, a copy and a refused one said on the button, no copy
control without a clipboard; and in `NodeList.test.tsx`, opening it starts no
second `lan_addresses.subscribe` (none at all in a dev build, held there for
the cards). web-cluster has no real-browser entry, and jsdom applies no `sm:`,
so the header at 320 px has no automated test: it was checked by building
web-cluster and rendering the header's markup with the built CSS in Playwright
(Chromium and WebKit) across every status and version state — pass is a 61 px
header with no text split across lines; the numbers are under
[the header at 320 px](#where-it-lives-a-header-button-and-a-sheet). A change to
the header's classes repeats that check.

On a real phone, once: open the LAN URL over Wi-Fi from the QR code, sign in,
send a message — a path no test here reaches.
Then the same over the remote URL. For the cluster: with the relay off, scan
the cluster's LAN code, sign in, Open a node — it opens signed in; with the
relay on, open the cluster through it on the same Wi-Fi and use the node's
**Local network ↗** (iOS Safari: an `https:` page opening an `http:` tab).

## Considered and not done

- **A QR code per address.** Three tiles in a card, on a page the user scrolls
  past to reach everything else. One code with a picker carries the same.
- **Tabs (Remote | Local network) instead of rows.** Two `Local network`
  addresses — Wi-Fi and Ethernet — would need two tabs with the same name, and
  the URLs, which the user may want to copy rather than scan, would hide behind
  a tab.
- **Showing `localhost`.** See [the rules](#the-rules).
- **A warning colour or a confirm on LAN URLs.** On a home network it is the
  normal way to use Pockode; a red sentence every visit trains the user to
  ignore red sentences.
- **Hiding the HTTP rows behind a toggle.** It would hide the one route that
  works with no relay.
- **Share (`navigator.share`) beside Copy.** It exists only in a secure context
  — the remote page, never the LAN page — so the LAN page, where a phone user
  most needs a way to pass an address on, would never have it; and where it
  exists, Copy already carries the URL to any app. A fair follow-up if asked
  for.
- **Opening the cloud account's list as another route.** When this Pockode is
  listed in a linked account, that is a third way in; it belongs to the Cloud
  section, which already says whether it is listed.
- **The code following the first row.** Simpler to state, but the first row
  changes by itself — the relay coming up, a reorder — and the code would swap
  mid-scan.
- **A node's Open always going to the relay when there is one** (what the
  cluster did before). On the host it sends a local hop round the cloud; see
  [Opening a node](#opening-a-node-from-where-the-page-is).
- **A Connect view, URLs and a QR code per node.** See
  [No address or QR code per node](#no-address-or-qr-code-per-node).
- **The cluster's Connect as a card above the node list.** See
  [Where it lives](#where-it-lives-a-header-button-and-a-sheet).
- **Remembering Show / Hide.** The default by width is right far more often
  than a remembered choice from another window size.
