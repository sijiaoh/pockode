# Connect UI

How a user finds the address to open this Pockode at from another device — a
phone on the same Wi-Fi, a tablet on the tailnet, a laptop anywhere — from the
top of Settings: the remote URL the relay serves, the machine's LAN addresses,
and a QR code for whichever one they pick. Settings is described in full; the
cluster panel will draw the same panel from `@pockode/shared` and differs only
where [The cluster panel](#the-cluster-panel) says.

The data is already served: the remote URL is `wsStore.remoteUrl`, kept current
by `useRemoteUrlSubscription`; the LAN addresses are `lan_addresses.*`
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
pointer, because what changes at the boundary is whether a 150 px tile fits
beside the list — a tablet in portrait still has room for it.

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
under it; **Hide QR code** takes the column away and the rows take the width.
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
- **URL** — `font-mono text-sm select-all break-all`, on its own line under the
  title. Never cut: the whole URL is the thing being given.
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
is not. The LAN part, under it, is one of:

| LAN read | The LAN part |
|---|---|
| `addresses`, non-empty | The LAN rows, and the HTTP note while one of them is `lan`. |
| `addresses`, empty | Nothing. |
| `reading` | A `Spinner` and "Reading network addresses…", `text-xs text-th-text-muted`, in a `min-h-11` box. |
| `failed` | A warning triangle in `text-th-warning`, "Couldn't read this machine's network addresses: <error>", and **Retry** (`retry` from the hook). |
| `{ kind: "dev" }` | The line in [Development mode](#development-mode). |

With no remote URL, one `text-xs text-th-text-muted` line follows the LAN part:
"Remote access is off, so only devices on a network this machine is on can
connect." Two exceptions, where that line would point at a route that is not
there:

- **No address at all** — no remote URL and an empty list. No rows and no QR
  button; the card is one line, `text-sm text-th-text-secondary`: "No address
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
connection is down.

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

## The cluster panel

Not built yet, but its shape is decided here so the shared part
is drawn once ([below](#what-is-shared)). The cluster panel shows the same
panel for the cluster's own address — its remote URL and its
`lan_addresses.subscribe`, with the cluster's port — with "this cluster" where
`web` says "this Pockode".

One thing that story needs first: the cluster does not give its panel its
remote URL today. Its socket serves no `remote_url.*` and its `auth` reply
carries none (`server/cluster/ws.go`); the URL reaches only the terminal. Fed
an empty `remoteUrl`, the panel would say "Remote access is off" with the relay
running. So the cluster serves the same `remote_url.subscribe` contract
([code/websocket-rpc.md](code/websocket-rpc.md#following-the-remote-url))
before the panel goes in — not a different prop that hides the row. Where it sits in the panel, and how a node's LAN URL
is offered (`lanUrl(address, node.status.port)`,
[cluster.md](cluster.md#lan-urls)), is that story's.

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
| `ConnectPanel` | `@pockode/shared`, `components/ConnectPanel.tsx` | The card: rows, radios, `QrCode` and caption, Show / Hide, the HTTP note, every state in [States](#states). Props: `remoteUrl`, `lan: ConnectPanelLan` (`LanAddressesRead \| { kind: "dev" }`), `onRetryLan`, `pageHostname` (defaults to `location.hostname`), `renderCopy(url)`. No icon library: the warning glyph is an inline SVG, as in `Sheet`. |
| The intro and the section | `web`: `ConnectSection` in `src/components/Settings/sections/`, registered in `extensions/builtin` | Writes the intro; reads `useWSStore((s) => s.remoteUrl)` and `useLanAddressesSubscription(!import.meta.env.DEV)` (`enabled`, as `useRemoteUrlSubscription` takes it); passes `{ kind: "dev" }` as `lan` in a dev build, and `CopyButton` as `renderCopy`. |

The copy control stays each frontend's through `renderCopy`: `web` has
`CopyButton` over `useCopyToClipboard` and lucide icons; web-cluster copies with
its own handler and inline icons, which its panel will pass. Promoting `CopyButton` would pull lucide into
the shared bundle for one button, which is the cost the cluster panel's rules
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
- Each LAN part of [States](#states), with and without a remote URL; the two
  exceptions to the "Remote access is off" line.
- The code holds its row when the relay comes up or the list reorders, and
  moves only when that row goes; hidden, it holds nothing — LAN rows first,
  the relay comes up, then Show gives Remote.
- The page's own origin is never added: with the page on `localhost`, no row
  says it. (Loopback never reaches the list at all — `server/internal/lanaddr`
  leaves it out.)
- `renderCopy` drawing nothing leaves the URL whole and in `select-all`.

Layout, in a real browser (jsdom has none): from `sm` up the code is a column
left of the rows with the button under both, and Hide gives the rows the width;
below `sm`, Show opens the code under the button, which moves by the radios' height at most; a copy
control's `touch-target` overlay stays inside its URL line, clear of the radio
label above.

Section (`web`): `CopyButton` absent where `canWriteClipboard()` is false; no
`lan_addresses.subscribe` in a dev build. Vitest runs with
`import.meta.env.DEV` true, so every section test of the ordinary path stubs it
false (`vi.stubEnv("DEV", false)`); left alone, a test of the LAN rows would
silently test the dev line.

On a real phone, once: open the LAN URL over Wi-Fi from the QR code, sign in,
send a message — a path no test here reaches.
Then the same over the remote URL.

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
- **Remembering Show / Hide.** The default by width is right far more often
  than a remembered choice from another window size.
