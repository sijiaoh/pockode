# Pockode

You are a world-class full-stack engineer specializing in mobile AI programming platform development with React + Go.

## Project Overview

Pockode is a mobile programming platform with the core philosophy of "AI editing first, manual editing second." Users interact with AI through natural language to complete development work, rather than operating a traditional editor on a small screen.

## Tech Stack

| Layer    | Technology                 |
| -------- | -------------------------- |
| Frontend | React + Vite + Tailwind    |
| Backend  | Go                         |
| Comm     | WebSocket JSON-RPC 2.0 ([design](docs/websocket-rpc-design.md)) |
| AI Calls | CLI subprocess (not SDK binding) |

## Project Structure

```
pockode/
├── packages/       # Shared frontend packages (pnpm workspace)
│   └── shared/     # Shared components, hooks, stores, and utilities
├── web/            # React frontend (see web/AGENTS.md)
├── web-cluster/    # Cluster mode frontend (lightweight, see docs/cluster.md)
├── server/         # Go backend (see server/AGENTS.md)
├── site/           # pockode.com website (Hugo, see site/README.md)
│   └── data/messaging.yaml  # Public copy: site, README and marketing assets read it
└── docs/           # Design documents (entry: docs/concept.md)
    └── code/       # Code explanation docs (see docs/code/AGENTS.md)
```

## Architecture Overview

```
React SPA (Frontend)
        │ WebSocket
        ▼
   Go Service (Backend)
        │ spawn + stream-json
        ▼
   AI CLI (claude / codex / ...)
```

## Development Guidelines

### Code Organization

- **Locate before you code** — Determine where code belongs before writing it; especially for reusable logic, proper placement enables discovery and reuse
- **Everything in its place** — Utility functions go in utility modules, business logic goes in business modules, follow the existing project structure
- **Public copy has one source** — The README, pockode.com and the marketing assets say what Pockode is in words from `site/data/messaging.yaml`; change them there, never in a consumer (see [site/README.md](site/README.md#where-the-words-come-from)); after editing the README or anything under `site/`, run `pnpm run check:messaging`
- **Events are events, state is state** — An event record is immutable history: it says what was true at one moment. Live state belongs to the store that owns it. Never put state into an event record, and never read current state back out of one — the record cannot change when the state does, so it starts lying (worked example: [docs/code/work-system.md](docs/code/work-system.md#work-messages-in-chat))

### Shared Code (`@pockode/shared`)

The `packages/shared` package contains UI components, hooks, stores, and utilities shared between `web` and `web-cluster` projects via pnpm workspace.

**When to add code to shared**:
- Component or hook is **identical or near-identical** in both projects
- Code is **stable** (not under active experimentation)
- Code has **no project-specific dependencies** (peer dependencies: React, ReactDOM, Zustand)

**When NOT to share**:
- Code has **significant behavioral differences** between projects
- Code is **tightly coupled** to project-specific features
- Code is **experimental** or likely to diverge

**Available exports**:
- Components: `Spinner`, `ConfirmDialog`, `Sheet`, `ReconnectBanner`, `CoveredSurface`, `InPlaceFullScreen` (draws its children in place and, while `fullScreen`, over the whole viewport as the same nodes — an iframe inside keeps its document; a layer, under the scroll lock and closed when covered, like a `Sheet`. Its caller hides nothing around it while it is full screen (the top layer still inherits an ancestor's `display: none` / `visibility: hidden`; an ancestor made `inert` closes it), marks an Escape taken inside with `preventDefault`, and keeps what opened it mounted for focus to return to; the rest is in its doc comment, its one use in [docs/tool-call-ui.md](docs/tool-call-ui.md#full-screen-in-place)), `QrCode` (an SVG drawn dark on white in every theme, from `uqr`'s module matrix), `ErrorBoundary` (keeps a render-time throw inside its subtree; `resetKey` draws the children afresh when what they show changes), `CrashScreen` (the whole-page fallback for a throw nothing nearer caught — web's router error component and web-cluster's root boundary), `ConnectPanel` (the card listing the addresses another device opens this Pockode or a cluster at, with one QR code for the picked one; the frontend passes its own copy control as `renderCopy` and writes the words around it — see [docs/connect-ui.md](docs/connect-ui.md))
- Hooks: `useMediaQuery`, `useOutsideClick`, `useIsExpanded`, `useHasCoarsePointer`, `useHasFinePointer`, `useCoverPage` (with `LayerHistoryContext`, and `CoverLayerContext` — the layer a caller draws its content in, given around it so a frame inside asks `useIsDrawnOver` about what is over *that* layer rather than taking the layer itself for a cover), `useIsPageCovered`, `useIsDrawnOver` (whether a layer went up over the caller — over the page, or after the `Sheet` it is drawn in, or after a layer passed in; what a page's frame shields itself on, and what a `document` key listener of a layer's own stands down on), `useSecondsUntil`, `useCopyToClipboard` / `CopyState` (copy with an idle / copied / failed state, optionally back to idle after a delay — every copy control in both frontends uses it; whether to draw one at all is `canWriteClipboard`'s), `useIsInSheet` (whether a `Sheet` is around — something that would open a sheet of its own offers something else there, since sheets do not nest), `useOverlayRoot` (the container an overlay portals into, in place of `document.body`) and `showModalBelowOverlays` (what a modal `<dialog>` is shown with, in place of `showModal()`)
- Stores: `createAuthStore` (factory function for the auth store, with configurable localStorage keys)
- Utils: `createLayerHistory` (the layers' history entries, over an app's own history — see `useCoverPage`), `getWebSocketUrl`, `watchConnectionLiveness` / `LIVENESS_IDLE_MS` / `LIVENESS_SILENCE_MS` / `LIVENESS_RESUME_SILENCE_MS` (the client heartbeat that notices a WebSocket dead while still OPEN; each frontend's `wsStore` starts one per authenticated connection, feeds it every inbound message and restarts the connection when it reports death — see [docs/code/websocket-rpc.md](docs/code/websocket-rpc.md#liveness)), `BREAKPOINTS`, `MEDIA_QUERIES`, `hasCoarsePointer`, `credentialParams` / `authFailureReason` / `authRetryAfterMs` (the `auth` RPC contract both frontends share with the server — see [docs/code/authentication.md](docs/code/authentication.md)), `InstalledVersion` / `restartRefusedReason` / `RESTART_NOT_BACK_MS` (the `server.version` / `server.restart` contract, likewise — see [docs/restart-ui.md](docs/restart-ui.md)), `ServerUpdateCheck` / `UpdateCandidate` / `updateFailedReason` / `updateFailureKind` / `updateCandidateName` / `UPDATE_BUDGET_MS` / `UPDATE_RPC_TIMEOUT_MS` (the `server.update_check` / `server.update` contract, and what each failure reason means for the row in both frontends — see [docs/self-update-ui.md](docs/self-update-ui.md)), `CloudLinkStatus` / `CloudLinkFlow` / `isFlowRunning` / `newerFlow` / `isCloudLinkUnavailable` / `hostOf` / `displayUserCode` / `spokenUserCode` (the `cloud_link.*` contract and the rules both frontends read it by — see [docs/code/cloud-account.md](docs/code/cloud-account.md#linking-from-the-ui)), `RemoteUrlSubscribeResult` / `RemoteUrlChangedNotification` / `RemoteUrlRead` (the `remote_url.*` contract both servers serve and both frontends follow, and whether a frontend is following it — what `ConnectPanel` draws a failed or repeated subscribe from — see [docs/code/websocket-rpc.md](docs/code/websocket-rpc.md#following-the-remote-url)), `LanAddress` / `LanAddresses` / `LanAddressesChangedNotification` / `LanAddressesRead` / `lanUrl` / `preferredLanAddress` (the `lan_addresses.*` contract both servers serve and both frontends read, the one way a URL is built from an address and a port, and which address to offer first; a cluster's node is a cluster address with the node's port — see [docs/code/websocket-rpc.md](docs/code/websocket-rpc.md#lan-addresses) and [docs/cluster.md](docs/cluster.md#lan-urls)), `connectTargets` / `connectTargetTitle` (the remote URL and LAN addresses as the ordered rows `ConnectPanel` draws, and their titles — see [docs/connect-ui.md](docs/connect-ui.md#what-is-shared)), `openDeferredTab` (opens a tab during the click and sends it on once an async step has its address — a login ticket's, say — or to a fallback the caller names when that step fails; false when the browser blocked it), `isPlainClick` (whether a link's click is the plain primary one such a tab is for; any other is left to the link's plain `href`), `canWriteClipboard` (whether the page has a clipboard to write to at all — none outside a secure context, a LAN address over plain http; a copy control is left out there rather than drawn to fail, and its value stays on screen to select; the rules every copy control follows are in [docs/cli-login-ui.md](docs/cli-login-ui.md#copying))
- `@pockode/shared/fonts.css`: the self-hosted Geist / Geist Mono faces and the `--font-sans` / `--font-mono` stacks that name them, for a project stylesheet Tailwind compiles to `@import`. The files go through the bundler into the hashed assets; why the stacks say "Geist Variable", and what CJK text fetches, is in the file's own comment. Both frontends' stylesheets import it and declare no stack of their own — `web/tests/fontStack.test.ts` holds that, since a stack naming a family nothing loads just falls back silently.
- `@pockode/shared/vitest`: `vitestRuntimeOptions` — the worker and timeout settings every Vitest config spreads in (both `vitest.config.ts` files and `web/vitest.browser.config.ts`), including the wait timeout the projects' test setup reads through `inject("waitTimeout")` — see [docs/testing.md](docs/testing.md#frontend-which-timeout-is-talking-to-you). A separate subpath because it needs Node types, which the browser entry must not pull in; it lives outside `src` for the same reason. It is the one plain-JavaScript file here: vite leaves a config's bare imports external, so Node loads this one itself. That once ruled out `.ts`, while the frontends' `engines` admitted a Node older than 22.18; their floor is now 22.22.2, so staying JavaScript is now a choice rather than a constraint.

These components carry Tailwind classes, which puts two obligations on the
projects rather than on this package: each stylesheet has to name
`packages/shared/src` in an `@source` (automatic source detection stops at the
project directory and never enters the workspace link), and each has to declare
every project `@utility` a shared component uses — today `touch-target`. Both
failures are silent: the class stays on the element and compiles to nothing, in
one project while the other is fine. `web/tests/sourceScan.test.ts` and
`web/tests/responsiveTokens.test.ts` hold both.

`Sheet` puts a third on each page that renders it: the viewport meta in the
project's `index.html` has to carry `interactive-widget=resizes-content`. A
sheet is a `fixed` overlay sized in `dvh`, and by default a soft keyboard
shrinks only the visual viewport, so on Android it covers the bottom of the
drawer — the field being typed in and the buttons under it. This one fails
silently too, and only on a phone. `web/tests/viewportMeta.test.ts` holds it for
every page listed in `PAGES` in `web/tests/sourceScan.ts`; a new frontend adds
its `index.html` there.

`useLockBodyScroll` is deliberately *not* exported: it is one counter shared by
`Sheet` and `ConfirmDialog` so that two overlays up at once cannot restore each
other's `overflow` — whether they close together or in the order they opened —
and leave the page permanently unscrollable.
Anything in this package that locks the page uses it; exporting it would invite
a third, separate counter, which is the bug itself.

Whether something is drawn over the page is a separate registry, because not
everything that covers the page locks it: a dropdown or a drawer can leave the
page scrollable and still be what a key press — and the back gesture — is meant
for. `useCoverPage(active, { onBack, refuse? })` registers a layer:
`useIsPageCovered` reads whether any is up, for a listener that has to stand
down while one is, and the layer holds a history entry of its own while up, so
Back closes the topmost layer by calling its `onBack` — its plain close, and
nothing else, since a held navigation calls it too
([docs/project-ui.md §5.2](docs/project-ui.md#52-back-closes-the-topmost-layer)).
`Sheet` and `ConfirmDialog` call it themselves (Back is ✕ and Cancel, refused
while a sheet is not dismissible or a dialog's action runs); a panel of a project's own calls it with its close. The
entries go through whatever the app puts in `LayerHistoryContext` —
`createLayerHistory` over an adapter to its history; without one, a unit test,
a layer holds no entry and is still counted. It *is* exported, and that is
safe where the scroll lock is not: the export is the one registry, balanced by
each caller's own effect cleanup, so there is nothing to write by hand. The
rule it carries is the converse — a panel tracking "open" anywhere else is
invisible to the listener reading this one, and Back leaves the page under it.
"Covered" here is not `CoveredSurface`'s: that one is a surface taken off the
screen.

`CoveredSurface` marks a subtree that something else can be drawn over, and
every overlay this package portals out of the page closes when it is: a
portal is the one child that has left the DOM, so the `visibility: hidden` and
the `inert` a covered surface puts on itself reach everything *but* the sheet it
raised, which goes on floating over whatever the user navigated to. Its hook,
`useCloseWhenCovered`, is deliberately *not* exported — a sheet is covered by
having been written as a sheet, and nobody should have to register one. Covered
means off the screen, never merely dimmed: a layer belonging to the surface
itself (the chat's answer panel) leaves the user where they were, and a sheet
they opened is still theirs to finish. The one surface that uses it today, and
what the distinction costs there, is in
[docs/answering-ui.md](docs/answering-ui.md#who-owns-the-dismissing-click).

Every overlay is portalled into one element, the overlay root
(`useOverlayRoot(active)`), never straight to `document.body`, and every modal
`<dialog>` is shown with `showModalBelowOverlays(dialog)`, never with
`showModal()`. A modal dialog is in the browser's top layer: above anything
z-index can reach, and everything outside it inert — so a sheet opened from
inside one, or already open when it went up, would be drawn under it, dead,
while still holding its Back entry and the scroll lock. The root is a
`<dialog>` that is laid flat — *closed*, and drawn anyway by an inline
`display: contents`: no box, the overlays stacking by z-index with the page
exactly as from the body — until an overlay is up while such a dialog is open;
then it is raised into the top layer above that dialog, overlays and all,
without moving them. Flat means closed, never opened by its attribute: an open
`<dialog>`, modal or not, holds a close watcher, and Android Firefox gives the
back gesture to a page holding one as a close request instead of going back,
so Back silently stops working on every page. The rule is the page's, not the
root's — no open `<dialog>` while nothing is modal (`InPlaceFullScreen` keeps
to it too) — and `web/src/components/ui/overlayRoot.test.tsx` holds it
([docs/project-ui.md](docs/project-ui.md#no-open-dialog-while-nothing-is-modal)).
Bypassing either half is silent until the two meet: a portal to the body draws
under the dialog, and a bare `showModal()` draws over every overlay. `Sheet`,
`ConfirmDialog` and the project's own overlays already use the root; the design
is in the module's own doc comment (`packages/shared/src/hooks/useOverlayRoot.ts`).

Two obligations come with a raised root. An overlay that closes on Escape marks
the key with `preventDefault`, not only `stopPropagation`: an unmarked Escape is
also a close request to the root, which refuses it only so often before the
browser forces it shut (it is raised straight back, but focus jitters); any
other close request to it is Android's back, which it refuses and makes the
`history.back()` it was, so the topmost layer closes as on Back. And a
dialog shown through it is closed before it is taken out of the document — a
removed dialog sends no `close`, so the overlays stay raised over nothing until
they next change. `web/tests/overlayRoot.test.ts` holds the routing across all
three source roots — every `createPortal` target, every `fixed` box, every
append to `<body>`, every `showModal()` — with its exceptions (in-page portal
slots, the app shell's own fixed parts) listed in that file with a reason each;
`web/src/components/ui/overlayRoot.browser.test.tsx` holds the stacking itself
in Chromium and WebKit.

`useOutsideClick` hands its callback the event beside the target, and an overlay
with no backdrop of its own has to `stopPropagation` on the press it closes on:
without a backdrop that press carries on to whatever is behind, which may read a
press there as its own dismissal too, so one press puts away two panels. Only
the caller knows a click was a dismissal at all — and only on the press it
actually closes on, since a click it lets through is not its to take — so
claiming has to be the caller's; the hook filters nothing. The convention, and
which surfaces are exposed to it, live in
[docs/answering-ui.md](docs/answering-ui.md#who-owns-the-dismissing-click).

Escape is the same convention with nothing to do the claiming for it: a press
lands on one element, a key lands on every listener up the path, so an overlay
that closes on Escape claims the key itself or something below closes with it.
`Sheet`, `ConfirmDialog` and `InPlaceFullScreen` all do, which is why an
overlay here needs no arrangement with whatever it was opened over — see
[docs/answering-ui.md](docs/answering-ui.md#who-owns-escape).

The responsive exports are the single source for the width ladder and the two
pointer gates; both stylesheets are checked against them. Width decides where
things go, pointer decides whether they can be reached — see
`packages/shared/src/utils/responsive.ts`.

**Usage**:
```typescript
import { Spinner, ConfirmDialog, useIsExpanded, createAuthStore, getWebSocketUrl } from "@pockode/shared";
```

**Workflow**:
1. Add shared code to `packages/shared/src/`
2. Export from appropriate index file
3. Run `pnpm install` to link workspace
4. Import in consumer projects

### Code Style

- Frontend: Use Biome (Linter + Formatter), follow React best practices (see web/AGENTS.md)
    - Biome runs from the repository root — `pnpm run lint` / `pnpm run format` cover
      `web`, `web-cluster` and `packages` in one pass, so `packages/shared` (which ships
      inside both frontends) is not left to a project that does not own it. The root
      `biome.json` holds the settings; each project's `biome.json` is `extends: "//"`
      plus only what genuinely differs. The three directories are named rather than
      passing `.`, because a root-level sweep walks into `site/` — Biome panics on
      Hugo's Go templates — and into data files such as `signatures/version1/cla.json`
      that it has no business reformatting. `format` is `biome check --write` with the
      linter off, not `biome format`: import order is an assist action, so plain
      `biome format` leaves a failure that `lint` reports and cannot fix itself.
    - What the root `biome.json` turns off, since JSON leaves no room to say why
      there: Markdown is excluded, because nearly all of it (`docs/`, `site/`) lies
      outside the three directories and would otherwise follow two styles;
      `noComponentHookFactories` is off in `*.test.*`, because a component declared in
      a test body is declared once per test, not once per render; and
      `noSvgWithoutTitle` is off for standalone `.svg` files, which are named by the
      `alt` or label of what shows them, never by a `<title>` inside.
    - The projects deliberately have no `lint` / `format` script of their own. A
      forwarding script would quietly check the *other* frontend too, so instead
      `pnpm run lint` inside `web/` fails with `Missing script: lint` — and pnpm's
      own error already names `pnpm -w run lint`, which is the answer anyway.
- Backend: Use `gofmt`, follow idiomatic Go
- Run linter and formatter before committing

### Comment Guidelines

- **Use English** — All code comments, TODOs, and docstrings must be in English
- **Only write what code cannot express** — Function names, types, and code structure usually don't need comments
    - ❌ Describe what code does (What) — The code already says this (except for overly complex or unusual logic)
    - ✅ Explain why it's done this way (Why) — Design decisions, non-obvious reasoning
    - ✅ Describe when to use it (When) — If usage scenarios aren't self-evident
    - ✅ Document where values come from (Where) — Magic numbers, external dependency connections
- **Avoid noise** — Self-evident comments and redundant descriptions of types/function names are noise
- **Keep in sync** — Outdated comments are worse than none; update comments when changing code
- **TODOs need context** — e.g., `// TODO: Remove after upstream API supports X`
- **Design docs go in docs/** — System-level architecture explanations don't belong in code comments

### Public Repository Boundary

This repository is public; the cloud service it connects to is developed in a separate private repository. Everything written here — code, comments, docs, commit messages — is published.

- **Never disclose the private repository's internals** — its file paths, file names, design document names, directory layout, or internal technology choices (which edge proxy, which database, ...). They are worthless to a reader who cannot open them, and they expose the closed-source layout.
- **Do document the interoperability contract** — transport protocol, authentication scheme, timeout and grace-period values, compression negotiation. Anyone self-hosting the other side needs these facts, and they are the reason the constants here have the values they do.
- **Refer to the other side neutrally** — "the cloud's relay implementation", "the cloud's relay design document", "the cloud's tunnel grace period". Keep the fact and the number, drop the path.

### Git Guidelines

- **Do not use the `-C` option**
- Branch naming: `feature/xxx`, `fix/xxx`, `refactor/xxx`
- Commit messages should be concise and clear, describing "what was done" not "how it was done"
- Keep commit granularity reasonable, one commit does one thing

### Testing

- **Follow the testing pyramid** — Many unit tests > some integration tests > few E2E tests; lower-level tests should be more numerous, faster, and more stable
- **Test specifications, not coverage** — The purpose of testing is to verify behavioral contracts, not to blindly increase coverage numbers
- **Don't test trivial code** — Simple getters, constructors, and single-line delegation methods don't need tests
- **Test public interfaces** — Testing public methods naturally covers internal implementation, no need to separately test private methods
- **Keep it lean** — Each test should have a clear purpose; redundant tests are a burden, not an asset
- Ensure tests pass before committing
- **A red test is a diagnosis, not a verdict** — Before assuming the code broke, tell apart a contended machine, a timing assumption, a fabricated state, and a test that silently never ran; [docs/testing.md](docs/testing.md) has the checks, the timeout knobs, how to reproduce a macOS- or Windows-only failure on Linux (and a Linux-WebKit-only one on macOS), `web`'s real-browser entry for what needs real layout and the streaming-cost benchmark beside it, the two suites neither test entry point runs (one of them spends real money per turn), and which "passing" commands check nothing

### Error Handling

- **No silent failures** — All errors must be reported to users; users are developers who need to know what's happening
- **Provide meaningful error messages** — Error messages should include enough context to help locate problems
- **Distinguish user errors from system errors** — User operation errors get guidance, system errors get technical details
- **Don't over-defend** — Trust the type system and internal data; only validate at system boundaries

## AI Assistant Guidelines

1. **Think in English, communicate in user's language** — Use English for internal reasoning for better logic, but communicate with users in their language
2. **Read existing code first** — Understand context before making changes
3. **Just-right design** — Design well within current requirements with clear structure and thorough consideration; but don't do speculative development beyond requirements
4. **Follow existing patterns** — Stay consistent with the project's existing code style
5. **Don't reinvent the wheel** — Reuse existing components and utility functions
6. **Security first** — Mind OWASP Top 10, avoid introducing security vulnerabilities
7. **Never edit generated files directly** — Files like `pnpm-lock.yaml`, `go.sum` and other lock files must be generated or updated through proper commands (`pnpm install`, `go mod tidy`)
8. **DRY principle** — Follow The Pragmatic Programmer philosophy; code, tests, and documentation should have no duplication; every piece of knowledge should have a single, unambiguous representation in the system
9. **Step back and see the big picture** — Don't blindly fix problems; first consider the root cause and whether the design is sound, then decide on action
10. **Follow best practices** — Be aware of and follow industry best practices in all work
11. **Keep code explanation docs in sync** — When modifying core modules (WebSocket, Agent, Work, Subscription, Relay), check if `docs/code/` needs updating

## References

**Reference projects** (clone to `./refs/` as needed):

- [happy](https://github.com/slopus/happy) — Schema and implementation reference
- [claude-code-chat](https://github.com/andrepimenta/claude-code-chat) — stream-json implementation reference
- [anthropic-sdk-go](https://github.com/anthropics/anthropic-sdk-go) — API type definition reference

**Schema reference**: [Claude Agent SDK](https://platform.claude.com/docs/en/api/agent-sdk/typescript) — Authoritative definition for stream-json message structure
