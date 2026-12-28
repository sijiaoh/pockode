# Reading a Failing Test

A red `go test ./...` or `pnpm run test` on a machine several agents share is
not, by default, evidence that anything is broken. It is also not, by default,
evidence that nothing is. Telling those apart took four tasks and a lot of
reports that opened by proving "it was already like that" — this document exists
so the next person can skip that part and go straight to the check that
separates the cases.

Start here, not with a bisect.

## Four kinds of red

Three of them are red. The fourth is the dangerous one, because it is green.

| Kind | How it looks | What to change | Seen here |
|---|---|---|---|
| **The machine is oversubscribed** | More failures the busier the box; a different file fails each run; every failure is a timeout, none is an assertion; serial runs are all green | The runner's own concurrency. Give the timeout enough room for scheduling, not for slow tests — for the one measured exception, see [A test that really is slow](#a-test-that-really-is-slow) | frontend vitest; the `ws` 12 MiB deflate test |
| **The test assumes a schedule** | Only fails under load, but always at the same line; there is a `time.Sleep` waiting out something, or real time elapsing where a debounce or timer is counting, or a wait that is satisfied by [something drawn before what is asserted on](#frontend-wait-for-what-you-assert-on) | Wait for the signal instead — or, for a timer the code under test owns, [move its clock yourself](#frontend-a-debounce-is-yours-to-run-out). **Not** a longer sleep — unless the budget is a backstop rather than the subject, as in the `relay` case below | `agentrole` `TestExternalChange_NotifiesListener`; `relay` `TestUplinkDialOptionsDoNotTruncateTheTunnel`; `permreview` `TestRoute_FailureDenies`, `TestRoute_IgnoresOtherModes`; `worktree` `TestRefresh_TimedOutReadBacksOffForTTL`, `TestShellProcessKeepsTheWorktreeLoaded`; `shell` `TestProcessInterruptAndKill`, `TestProcessInterruptWhileACommandIsWritten`; `ws` `TestShell_Refusals`, `TestHandler_WorkUpdate_Notify`; `web` `FilesTab search`; `web` `InputBar` command palette |
| **The test fabricates an unreachable state** | Barely correlates with load; fails at a stable rate even on an idle machine running that package alone | Make the test drive a state the implementation can actually reach | `agent/claude` `TestBackgroundWait_OutputPushesTheDeadlineOut` |
| **Silent pass** | Green. Always green | Make the test assert the precondition it depends on, then mutation-verify | `agent/claude` `TestBackgroundWait_SurvivesAnEmptyTaskList` |

The first three are distinguished by two cheap measurements, in this order:

1. **Run the package alone, several times, on an idle machine.** A kind-3 failure
   survives this; kinds 1 and 2 vanish. `-count=50` finds it faster than
   `-count=1` repeated, but only if the whole package runs — running the single
   test with `-run` can be too fast to lose the race at all.
2. **Add load and watch the shape.** Kind 1 stretches smoothly and in proportion:
   the `ws` deflate test takes a few seconds alone, roughly triples with every
   core pinned by busy loops, and spans a wide band under `go test -race ./...`
   (the measured spread is in its `opTimeout` comment) — no fixed stall anywhere.
   Kind 2 is fine until one specific wait runs out, and then fails at the same
   line every time.

Silent pass has no symptom to measure. The only way to find it is to break the
implementation on purpose and check that the test notices — see
[Verification that verifies](#verification-that-verifies) below.

## Frontend: which timeout is talking to you

Three different timeouts produce three different messages, and they are
unrelated. Match the message before touching a number.

| Message | Knob | Where |
|---|---|---|
| `Test timed out in <n>ms` | `testTimeout` / `hookTimeout` | `packages/shared/vitest-runtime.js` |
| `[vitest-pool-runner]: Timeout waiting for worker to respond` | `maxWorkers` — the worker pool is starved, no individual test is slow. `poolOptions` and `fileParallelism` are the other levers, both left at their defaults | `packages/shared/vitest-runtime.js` |
| The wait's own failure — testing-library's `Unable to find an element …` with a DOM dump from a `findBy*` / `waitFor`, or the last assertion error from `vi.waitFor`, `vi.waitUntil` or `expect.poll` | `WAIT_TIMEOUT_MS`, 5000ms, deliberately below `testTimeout`. Each of those waits defaults to 1000ms on its own however high `testTimeout` is, and enforces it itself, not through vitest's test clock. `expect.poll` reads it from config; the rest are set by `web/src/test/waitPolicy.ts` (and `web-cluster/src/test/setup.ts`), which get it through `provide`. `expect.element` is the exception: under the Playwright provider vitest gives it what is left of `testTimeout`, less 100ms | `packages/shared/vitest-runtime.js` |

The third one catches people out: raising `testTimeout` does nothing for a
wait that already gave up, and the reverse holds too.

A test gets the wait timeout without asking: both of `web`'s setup files import
`waitPolicy.ts`, which configures testing-library and wraps `vi.waitFor` /
`vi.waitUntil` (vitest has no setting for those two). A config that does not
spread `vitestRuntimeOptions` provides no value, and `waitPolicy.ts` throws at
setup rather than let every wait fall back to 1s.

The same split applies to the overrides written on a test, and mixing them up
is how a file ends up carrying both numbers without saying which is which:

- `describe(name, { timeout: n }, …)` or `it(name, fn, { timeout: n })` is
  `testTimeout`. Written as `20_000` it is a no-op — that *is* the shared
  default — and the comment usually beside it ("outruns the default 5s") states
  a default that no longer holds. Delete it rather than copy it.
- A timeout written on a wait — `findBy*(…, …, { timeout: n })`,
  testing-library's `waitFor(fn, { timeout: n })`, `vi.waitFor(fn, n)` or
  `vi.waitFor(fn, { timeout: n })`, the same for `vi.waitUntil`, and
  `expect.poll(fn, { timeout: n })` — overrides `WAIT_TIMEOUT_MS` and is used
  as written. That is how a test that should fail fast opts out. Passing only
  `{ interval }` keeps the shared timeout. A value written to give a wait
  *more* time than the old 1s is now a no-op at 5000ms and a cut below it;
  delete it. One above 5000ms must stay below `testTimeout`, or the wait's own
  message is lost to a bare `Test timed out`.
  `web/src/test/waitPolicy.test.ts` holds every API past the 1s default, and
  checks that an explicit 50ms still gives up well short of the shared value.

Neither is the fix when the thing being waited for is a debounce: see the next
section.

The chosen values, and the measurements each was derived from, are in the
comments in `packages/shared/vitest-runtime.js`. What is worth saying here is
the conclusion none of them states on its own: **the failures were
oversubscription, not slow tests.**
Vitest defaults `maxWorkers` to `cores - 1`, which assumes the suite owns the
machine. Each jsdom worker is a fork carrying a full DOM, so on a developer box
shared with other agents the limit reached first is memory, and the suite spends
most of its time contending with itself. Halving the workers did not trade speed
for stability — at comparable load it removed every timeout failure *and* made
the run several times faster.

So if the suite is timing out, look at how many workers it is running before
looking at how long each test is allowed to take.

CI is the other half of this: a GitHub runner does own its machine, the premise
for halving does not hold there, and the config hands `maxWorkers` back to
vitest's default under `CI`. `.github/workflows/frontend.yml` runs test and
build per project with a 10-minute budget, plus one workspace-wide lint job and
[`web`'s browser job](#frontend-the-real-browser-entry).

### A test that really is slow

The paragraph above says the failures were oversubscription rather than slow
tests. That has held for every red run looked at here but one, where a test
asked jsdom for an accessible name once per row. `getByRole(..., { name })`
computes one for **every** element carrying that role, and each computation
goes through `getComputedStyle`, which jsdom re-cascades from scratch. Two
branch-list tests did that over a screen's worth of branch rows — and a dozen
buttons is already enough for one such query to cost seconds.

A slow test and a busy box compound, and it is the product that reaches
`testTimeout` — so the clock cannot tell the two apart and something else has
to. Compare against a sibling under the same fixture: it is the only comparison
that holds the machine constant.

| | the two role-and-name tests | their sibling, querying by label |
|---|---|---|
| quiet box | 1.4s, 3.0s | 0.32s |
| box shared with three other suites | 10.7s, 6.3s | 2.8s |

Read the ratios, not the seconds. Several times its neighbour — two to ten
times here, never once the other way about — is a property of the test;
contention does not pick one test out of a `describe` and leave the neighbour
beside it alone. The ten seconds in the second row is that same property
multiplied by the machine, and a `testTimeout` sized for scheduling delay, as
this repository's deliberately is, has no room left for the product. The
expensive test goes red first, so the suite blames the wrong thing.

Two cautions about choosing the sibling. It has to render comparable work — a
sibling over a handful of rows is not a controlled comparison for one over
sixty — and it must not be the *first* test in the file: whichever test that is
pays jsdom's first `getComputedStyle` for the whole worker, several seconds of
it on a loaded box. That is warm-up, not this.

Read the ratio *within one run*, too. Single test times on a box several agents
share swing by an order of magnitude between runs — the label-querying sibling
above has been measured at 34ms and at 1.8s on the same unchanged code — so a
number carried over from an earlier run compares two machines, not two tests.

What fixed it was the query, not the fixture. Reaching the rows by text instead
of by accessible name put both tests back among the cheaper ones in their file —
at the bottom of it on a quiet box, and no longer the pair that reaches
`testTimeout` first when the box is loaded. Found by name over those same rows,
on a quiet box, the two cost five and eleven seconds while their by-text
neighbours were still under one.

The fixture was cut too, to the smallest list the sheet's own filter threshold
calls long — jsdom has no layout, so nothing else there can read a row count.
That is hygiene rather than a second thing to diagnose by: re-measured later,
sixty rows against eight moved those queries by less than the run-to-run spread,
once in the wrong direction. The cost is charged per query by accessible name,
and only incidentally per row.

So: render what the contract needs and no more; where a long list *is* the
contract, reach the rows inside it by label or text, and say in the test why the
usual preference for `getByRole` (web/AGENTS.md) is being spent.

Querying by text stops checking the accessible name; it does not stop the name
from mattering. So one test still asks by name and the rest go by text, which
pays the cost once — and a name that drifts from the visible text, which no
text query can see, still turns one test red.
`web/src/components/Git/BranchesSection.test.tsx` does this with "names each row by
its branch", and `web/src/components/ui/Sheet.test.tsx` with "names the box by
its title and the close button by its job".

A first test can be slow for a second reason besides jsdom's warm-up above: the
file imports what it tests *inside* the tests — an `await import()` in the body
or a `beforeEach`, usually beside `vi.resetModules()`. The transform of that
module and everything it pulls in is then charged to whichever test gets there
first, under its `testTimeout`, instead of to the file's `import` phase. Two
things give it away: the first test is orders of magnitude slower than its
neighbours, not several times, and vitest's closing `Duration` line, run on that
file alone, shows a small `import` beside a large `tests`. Neither file below
renders anything, so jsdom's warm-up cannot be what the first test paid for.
`web/src/lib/wsStore.test.ts` spent 4s against its neighbours' 14ms on a quiet
box and 16–19s under load; under load, `queryClient.test.ts` next to it timed
out outright. That is not a slow test either. Import statically, and reset state
through what the module already offers — a factory, an exported reset — which is
all either file turned out to need. Only a test that really needs a fresh module
instance per case keeps `resetModules`, and it also imports the module
statically, as a bare `import "./module"` at the top: the transform survives
`resetModules`, so the import phase pays it once and every test after only
re-evaluates. Not a `beforeAll` doing the same `await import()` — that moves the
cost into `hookTimeout`, which is as tight as `testTimeout`, and a hook that
times out skips the whole file rather than failing one test.
A warm-up `beforeAll` in `web/src/lib/authStore.test.ts` timed out that way
under load and took all seven of its tests with it.

Taking the `await import()` out can turn a later test red. It was also
a yield: one in an `afterEach` let a previous test's leftover async continuation
run before the reset, and without it that continuation lands on the next test's
fresh state. The leak was there all along; drain it explicitly before the reset
(`await vi.advanceTimersByTimeAsync(0)` under fake timers, as the `afterEach` in
`wsStore.test.ts` does) rather than putting the import back.

## Frontend: a debounce is yours to run out

A test that types into a debounced input and then waits for the result is a
kind-2 test even when it has no sleep in it. The debounce is counting real time,
and so is everything around it: under load `userEvent` spends seconds per
keystroke, far past a few hundred milliseconds of debounce, so the hook fires
for every prefix on the way to the word, and which request the assertion sees
depends on how busy the machine was. More `timeout` only makes it wait longer
for an answer that was never fixed. The debounce is the code's own timer, so
the test can own its clock instead: `vi.useFakeTimers()`, and advance it
explicitly. `web/src/components/Files/FilesTab.test.tsx` is the worked example.

Three things about that are not visible from the code:

- **`userEvent` deadlocks under vitest's fake timers.** Every call ends by
  awaiting a zero-delay `setTimeout` inside Testing Library's `asyncWrapper`,
  which advances that timer itself only when it detects Jest's fake clock, never
  vitest's. Freeze the clock and `user.type` never returns. user-event's own
  remedies do not reach that timer — `setup({ advanceTimers:
  vi.advanceTimersByTime })` hangs, and so does adding `delay: null` — and
  `shouldAdvanceTime: true` lets wall time back in, which undoes the point.
  Type with `fireEvent` one character at a time and move the clock between
  characters with `act(() => vi.advanceTimersByTime(…))`: `fireEvent` takes no
  time of its own, so each gap is exactly what the test asked for. This is the
  one deliberate exception to `userEvent` in `web/AGENTS.md`.
- **The gap between keystrokes decides which broken debounce the test can
  see.** With no gap, fake time never passes mid-word, so even a 0ms debounce
  sees only the finished word — the first version of the `FilesTab` fix was
  that silent pass, and only [mutating the hook](#verification-that-verifies)
  showed it. The gap has two bounds. Below the debounce, so a working one never
  fires mid-word. And long enough that the word spans *more* than one debounce
  from its first key, or a timer that is armed once and never restarted fires
  after the last key and passes too: typing "app" at a third of the debounce is
  done at two thirds of it, which is exactly that case. `FilesTab` types at two
  thirds, and the mutations it was checked against — no debounce, one shorter
  than the gap, one that never restarts — each turn it red. Assert the call
  count (`toHaveBeenCalledTimes(1)`), not only the last call's arguments.
- **Import the duration; do not copy it.** A test that advances by its own
  `300` keeps passing after the hook's number changes, and then tests nothing.
  Export the constant from the module that owns it.

After running the debounce out, one more `act` around a zero-length advance is
needed before asserting: react-query hands the resolved result back through a
zero-delay timer of its own, and React commits on leaving `act`. The hop count
is fixed by that chain, not by the machine, so a missing hop fails every time,
never intermittently.

None of this touches kind 1. It takes the debounce and `userEvent` off the wall
clock; a render that takes seconds on an oversubscribed box still does, and the
answer to that remains [the worker count](#frontend-which-timeout-is-talking-to-you).

## Frontend: wait for what you assert on

The other frontend kind-2 shape has no timer in it at all. A component draws a
container synchronously and fills it when a promise resolves; the test waits for
the container, then reads the contents with a synchronous `getBy*`. The wait
passes on its first check, so nothing ever waited for the promise, and whether
the contents are there depends on how busy the machine was. Under load it fails
at the same line, and at once: the `Unable to find …` comes from that `getBy*`,
with the empty container in the DOM dump, not from a `findBy*` that ran out of
time, so raising a timeout changes nothing.
`web/src/components/Chat/InputBar.test.tsx` is the worked example. The command
palette's listbox appears as soon as the input matches `/…`, but its options
appear only once `listCommands` answers.

- **Wait on the thing you assert on.** `await findAllByRole("option")`, not
  `waitFor(listbox)` followed by `getAllByRole("option")`. A `waitFor` on the
  container is right only when the container is the subject, as in a test that
  checks whether the panel opens.
- **An empty answer cannot be waited for on screen.** "Loaded, matched nothing"
  and "not loaded yet" render the same thing, so no query can tell them apart.
  Wait for the answer itself: `InputBar`'s `commandsLoaded()` asserts the mock
  was called, then awaits the promise it returned inside `act`.
- **Something animated is waited for at rest, not near its target.** An
  animation passes through values close to where it ends, so a poll that
  accepts "close" can pass a frame early and leave the next line measuring
  something still moving. Wait for it to be stable, as Playwright's
  actionability checks mean it — the same box on two consecutive animation
  frames — *and* at the expected place, since before an animation's first frame
  the box is just as still where it started. Work that place out from the
  sizes; a baseline read off the screen in between may itself be mid-flight.
  `settlesAt` and `restsAt` in
  `web/src/components/Media/MediaViewer.browser.test.tsx` are the worked
  example.
- **To reproduce it deterministically, delay the mock.** Make the mock resolve
  after a real delay of about 100ms. Every test with this shape then fails on
  an idle machine, which shows you all of them at once instead of whichever one
  happened to lose the race.
- **A state that does not last cannot be polled for.** A poll reads the
  present, so it misses a state the code leaves again within a millisecond or
  two. A test polling for one fails every time, never intermittently, and a
  longer timeout changes nothing. Record each arrival as it happens instead —
  a listener pushing each event's payload — and assert on the sequence and on
  where it ends. The Forward test in `web/src/lib/layerHistory.browser.test.tsx`
  is the worked example: Forward lands on a closed sheet's entry and is taken
  straight back off it
  ([project-ui.md §5.2](project-ui.md#reload-deep-links-forward)).

## Frontend: the real-browser entry

jsdom has no layout engine (see [Verification that
verifies](#verification-that-verifies)), so in `pnpm run test` an element has no
height and `scrollTop` is whatever `web/src/test/setup.ts` says it is. A
contract about where the view sits after something changes size cannot be
checked there at all. `web` therefore has a second Vitest script,
`test:browser`, that runs inside real browsers, Chromium and WebKit. WebKit is
there because it is the closest stand-in for iOS Safari, where this app is
mostly used:

```sh
cd web
pnpm exec playwright install --only-shell chromium webkit   # once per machine, and after a playwright bump
pnpm run test:browser
```

On Linux, WebKit also needs system libraries (libgbm, libsecret, libhyphen,
libGLESv2, libx264, …) that `playwright install` will not fetch. Install them
once per machine with `pnpm exec playwright install-deps chromium webkit`, which
asks for sudo itself. On Ubuntu, apt's `needrestart` may then show a "pending
kernel upgrade" dialog that fails without a terminal. The packages are installed
anyway.

The two entries split files by name alone. `*.browser.test.{ts,tsx}` under
`src` belongs to `test:browser`, and every other `*.test.*` file belongs to
jsdom. The glob is written once, in `web/vitest.files.ts`: the browser config
includes it and the jsdom config excludes it. So `pnpm run test` never needs a
browser and never runs one of these files. `web/vitest.browser.config.ts` loads
the Tailwind plugin, and `web/src/test/browserSetup.ts` imports the app's real
stylesheet, so classes get their real sizes. It also imports the same
`waitPolicy.ts` as `setup.ts`, so waits there get the same timeout. Runs are
headless. Add `--browser.headless=false` to watch one.
`web/src/test/layout.browser.test.tsx` is the smoke test for all of that: it fails if the styles or the scroll clamping
are not real.

The config also loads a stand-in for `/api/raw` (`web/vitest.rawPages.ts`), so
workspace pages can be tested where an engine enforces their policy. It serves
`web/src/test/page-hosts/` as the root of a project, a page in `site/` and one
above it so that `../` is exercised, with the sandbox, policy and
reporter read from `web/src/test/page-hosts/raw-contract.json`, which the Go
test `TestRawPageContract` writes from the server's own code and checks on
every run. So what the browsers enforce is the server's, not a copy: after
changing any of them, regenerate it with `UPDATE_RAW_PAGE_CONTRACT=1 go test
./filetransfer -run TestRawPageContract` from `server/`, or the Go test fails.
The app is served from `127.0.0.1`, and the same server under `localhost`
stands in for another host
([page-external-hosts-ui.md](page-external-hosts-ui.md#where-it-is-tested)).
Both names are written once, in `web/src/test/testServerHosts.ts`. The server
binds an address and not a name, so the bind no longer depends on what
`localhost` resolves to. CI's ubuntu runners resolve it to `::1` first, which
once left the server on `[::1]` alone and refused every request to the other
host. The address is `127.0.0.1` and not `::1` because every machine has IPv4
loopback, while `::1` is missing in places such as Docker without IPv6. A
browser tries every loopback address for `localhost`, so that name finds the
listener whichever address comes first. The bind is `test.api.host` in
`web/vitest.browser.config.ts`; `server.host` does not apply to the browser
entry.

**Not Firefox.** Playwright's Firefox does not start on macOS 27 ("Could not
find profile folder"), so a third instance would fail every local run there.
Nor would it have caught the Gecko-only bug that raised the question — an open
`<dialog>` swallowing Android's back
([project-ui.md](project-ui.md#no-open-dialog-while-nothing-is-modal)): no
engine lets a page see its close watchers, so that rule is held in jsdom. To
run a file in Firefox once, start Playwright's server in Docker, at the version
`pnpm exec playwright --version` reports (`--network host` on macOS needs a
Docker that supports it, such as OrbStack):

```sh
docker run -d --rm --network host --init mcr.microsoft.com/playwright:v<ver>-noble \
  npx -y playwright@<ver> run-server --port 3765 --host 0.0.0.0
```

Then point a throwaway config at it: `mergeConfig` over
`vitest.browser.config.ts`, then *assign* `browser.instances = [{ browser:
"firefox" }]` and `browser.provider = playwright({ connectOptions: {
wsEndpoint: "ws://127.0.0.1:3765/" } })` on the result — `mergeConfig`
concatenates arrays, so merging the instance in would keep the other two.

**What it costs.** The current suite takes about 15s on a quiet machine and
twice that under load, most of it browser start-up and Vite's transform. Each
test file runs once per browser, so a new file is paid for twice; `maxWorkers`
caps the pages open at once across both browsers together, not per browser. CI
gives it a job of its own, `browser` in `.github/workflows/frontend.yml`, so the
jsdom jobs never wait on a download. That job downloads both browsers on every
run, each roughly 280 MB unpacked, and apt-installs WebKit's libraries. Its
header says why none of that is cached. A failing test leaves a screenshot under
`web/.vitest/attachments/failure-screenshots/`, which is gitignored.

**What belongs here.** Only what needs real layout: measured heights, scroll
offsets the browser clamps, what an observer reports after a resize — and the
top layer, which jsdom does not implement at all: whether an overlay is drawn
over a modal `<dialog>` or under it, and whether it can be pressed there
(`isOnTop` in `web/src/test/topLayer.ts` asks what is really drawn at an
element's centre). Anything
jsdom can answer stays in jsdom, which is several times cheaper per test and
needs nothing installed. That is the testing pyramid, and it means this entry
should stay a handful of files. A test that only renders and clicks does not
become better by moving here.

**The transcript fixture.** `renderTranscript` in
`web/src/test/transcriptFixture.tsx` renders the real `MessageList`, fed by the
real `useChatMessages`, in a box of fixed height. A test gives it a session's
transcript as the server would page it — `ChatPage`s built with
`web/src/test/chatItemsFixture.ts`. Subscribing returns the newest page. Each older
page is asked for by the list itself as the reader scrolls up, and arrives only
when the test calls `landPage()`. `landPage(live)` delivers `live` notifications
(`chat.update` / `chat.delta`) to the subscription in the same commit as the
page — output landing at the end while a page lands above, which is the case a total-height measure gets wrong. `settle()`
lets the list react to a size change the test made to the page directly, such as
a box growing, which reaches the list through no commit at all. The list puts
its track right only once the view is at rest
([agent-chat.md](agent-chat.md#the-track-and-three-kinds-of-write)): `rest()`
waits for that, `press()` holds a mouse button down on the view so it never
comes to rest — a test's stand-in for a flick still under way — and `release()`
lets go and waits for rest. `trackTopOf` says where a row starts in the track,
below zero being past its top, where no scroll can reach. Only the three
history RPCs are stubbed (`web/src/test/chatHistoryServer.ts`), and every file
using the fixture has to carry the `vi.mock` shown on `stubChatHistoryRpc`. Two
things about writing tests with it:

- **Assert relative movement, never pixels.** Offsets depend on width and fonts,
  and differ between the two browsers. Read where the reader's line sits before
  the change and compare after. The restore works in whole pixels and ignores
  drift under one (`DRIFT_TOLERANCE`), so a tolerance tighter than 1px fails
  correct code.
- **Marker text must be unique across every page**, because `viewTopOf` finds
  its element with `getByText`.

**A module mock is a real module here.** `vi.mock(path, factory)` in a
browser file becomes an ES module that exports only what the factory returns,
so a module anywhere under the file that imports a name the factory leaves out
fails to link, and the whole file fails to import — in both browsers, before any
test runs, with "does not provide an export named …". jsdom fails only when the
missing name is read, so the same mock stays green there. When a browser file
suddenly fails this way, look at the imports the change added to a module it
renders, not at the test: a module that many pages import should not pull in
what only one caller needs (worked example:
the scroll-restoration split in
[frontend-state.md](code/frontend-state.md#why-a-pages-scroll-position-outlives-the-page)).
When that import belongs where it is, and the file renders the importing module
without measuring it, mock the importing module at its own path. Do not copy the
new name into the old mock: the next import breaks it again. Spreading
`importOriginal` into it does not help either when the mocked module's real code
imports from something else the file mocks: it then fails to link on a
different name. `web/src/components/Git/DiffView.browser.test.tsx` mocks
`useGoToParent` for this reason.

**Scroll with the wheel one notch at a time.** `userEvent.wheel` scrolls the
way a reader's wheel does, and WebKit on Linux, where CI runs it, glides each
notch instead of jumping, so a burst of them goes about one notch's distance.
Send one, wait for the scroller to come to rest, then the next; why, and how to
reproduce it on macOS, is under [Red on one platform
only](#red-on-one-platform-only). A `WheelEvent` dispatched by hand scrolls
nothing natively, so a handler that takes the wheel itself (the media viewer's
zoom and pan) is not affected.

**A local-only red: Vite reloading mid-run.** With a warm Vite cache
(`web/node_modules/.vite`), a dependency imported for the first time is only
found at runtime. Vite re-optimizes and reloads the page, and the run reports
"Vite unexpectedly reloaded a test", "Failed to fetch dynamically imported
module", or, when the new import is in `browserSetup.ts`, "No test suite found".
It is loud, exit 1, never a silent pass. Rerun, or `rm -rf
web/node_modules/.vite`. CI starts cold and does not hit it.

### The streaming-cost benchmark

`web/src/bench/` measures what one streamed record costs the chat with a long
session loaded — 300 turns, about 24k tool calls, through the real
`useChatMessages` and `MessageList`. It is a third entry of its own,
`web/vitest.bench.config.ts`, which neither script above runs: it takes minutes,
and what it produces is numbers for a person, with nothing asserted. The command
and its knobs are on that config; the results land in `web/bench-results/`.

Every case runs over the same open turn twice, once with no history before it
and once with the long session — the difference is what loaded history costs.
A second pass, `-t "pages back"`, mounts the session's newest 50-record page
and times each older page from its answer to its layout (`BENCH_PAGES` of
them). The server's side of the same session — a subscribe's page held and
cold, an older page, an older page of a worktree that is not loaded (kept
and not), the fold, and a live record's `chat.update` — is
`go test ./projection -run '^$' -bench LongSession -benchmem`.
What to know before comparing two runs:

- **Compare medians of more than one run.** Two runs of unchanged code on an
  idle machine have differed by about 30%.
- **Measure the before side in the same sitting.** Between sittings the whole
  scale moves: the same commit's no-history cases came out 2–3× apart on one
  machine an hour and a half apart. A baseline from an earlier sitting is no
  reference; run the old commit again in a worktree of its own (with the bench
  files copied in) next to the new one.
- **Against a commit before the item store, give its stub an open turn.** The
  stub's subscribe answers with an idle `turn`. The old client closed every
  streaming bubble on that, so each live record opened a fresh, nearly empty
  one; the current client takes whether the turn is open from the page and
  appends into the open turn's real bubble. Left as it is, the text and
  top-level-call cases compare a 34-part bubble with an empty one and read as
  twice as slow. Patch the old stub's `turn` to `{ phase: "running", open:
  true }` before comparing.
- **Say which React build.** The tests' development build inflates render and
  context propagation several times over; `BENCH_REACT=production` uses the
  production profiling build, and every result file names the one it ran on.
- **The CPU throttle is not a multiplier.** Chrome's throttling barely touches
  short tasks, so `BENCH_CPU_THROTTLE=4` slowed the long-session records 1.5 to
  3 times and the short ones hardly at all. Read it as a direction, not as a
  phone.
- **Read the CPU profile, not only React's timers.** Most of the per-record cost
  measured so far was outside render — context propagation, DOM queries, forced
  layout — which the profile table names and the component table cannot see.
- **`(program)` is the browser's own work.** Style, layout, pre-paint and
  paint have no JS frame; `BENCH_TRACE=1` adds a traced pass that totals them per
  record, with how many layout objects each pass touched. That is how the
  per-row layout containment in `MessageList` was found.

## Frontend: a CommonJS dependency's default import

Vite 8 (Rolldown) follows Node's interop rule, in dev and build alike: a
module in a `"type": "module"` package — both frontends and
`packages/shared` are — gets the whole `module.exports` as a CommonJS
module's default import, even when that module sets `__esModule`. TypeScript's
`bundler` resolution and the package's own types say the default import is
`exports.default`. So for a package that ships only CommonJS compiled from
`export default` (`react-simple-code-editor` is one), the import type-checks
and then hands the app an object; rendered as a component, that is React
error #130. Turning on `legacy.inconsistentCjsInterop` would bring the old
behavior back, but globally, and with dev and build disagreeing again; we do
not.

**The rule.** From such a package, read `.default` off the default import, as
`web/src/components/Files/FileEditor.tsx` does, or use named imports. A
CommonJS package that does *not* set `__esModule` (`react`,
`textarea-caret`) is unaffected: its default import has always been
`module.exports`, and its types say so.

**What holds it.** Both frontends' `vitest.config.ts` set
`deps.interopDefault: false`. Vitest's default unwraps an `__esModule`
package's `.default`, so a component test rendered what the bundle could not;
with it off, a test gets the same `module.exports` the bundle does, and a test
that renders or calls the import fails where the app would. For
`react-simple-code-editor` that is `FileEditor.test.tsx`.
`web/vitest.browser.config.ts` needs no such setting: it serves dependencies
through Vite's pre-bundling, which already follows the bundle's rule.

**Its limit.** Nothing inspects the imports themselves: an import that no test
renders or calls is not checked at all, and type-checking cannot help, since
the types are what is wrong. So after adding a dependency — or upgrading Vite,
which is where the rule came from — either make sure a test exercises the new
import, or open what uses it in the app (`pnpm run dev`, or a `pnpm run build`
served) and look. `pnpm run build` passing alone proves nothing here: the
bundle builds fine and breaks at runtime.

**Reading a failure.** For a component, the test fails with React's

```text
Element type is invalid: expected a string (for built-in components) or a class/function (for composite components) but got: object.
```

(in a production bundle, minified React error #130 with `args[]=object`). For
a function, it is a `… is not a function` TypeError. Either way, check whether
the dependency is CommonJS that sets `__esModule`, and fix the import as
above.

## Go: there is no equivalent knob

There is no repository-level concurrency setting to correct on the Go side. Test
binaries for different packages run in parallel because `go test -p` defaults to
`GOMAXPROCS`, and `-p` is a command-line argument, not a file in the repo. That
is also why a package's timing looks completely different under `go test ./...`
than it does run on its own, and why a timeout budget must be sized for the
former.

`.github/workflows/server.yml` runs `go test -v ./...` **without** `-race`, on a
dedicated runner, across three platforms with a 20-minute budget. The worst-case
numbers measured locally under `-race` alongside a dozen other binaries do not
describe CI at all.

The nine Go findings, and what each one did *not* change:

- **`server/ws` 12 MiB deflate test** — kind 1. `opTimeout` stayed at 60s; the
  test data, assertions and coverage stayed as they were. Only the comment
  changed: it credited the whole test's wall clock under `./...` to a single
  operation, which made a correct budget look like it had barely any headroom —
  an invitation to raise it. Timing the exchange showed most of that wall clock
  is not under the deadline at all, and the slowest operation that *is* sits
  several times under the limit. A misattributed measurement is worse than no
  measurement: it argues for the wrong change.
- **`server/agentrole`** — kind 2. A fixed sleep became a wait on the listener's
  own signal, with a deliberately loose backstop for the case where the watcher
  never fires at all. The measured spread that backstop is derived from is in the
  comment; the point is that the delay has a lower bound (the debounce) and no
  upper bound, so no fixed sleep was ever going to be correct.
- **`server/relay`** — kind 2, found by the very `./...` reruns that were meant
  to sign the others off. Two sibling tests shared one 200ms dial budget with
  opposite needs: one waits for it to run out, the other needs the dial to beat
  it. For the second the budget is a backstop, not the subject, and 200ms was
  barely twice the slowest handshake measured — so it timed out under `./...`
  and never alone. The budget was raised for that test only; the sibling keeps
  its 200ms, which is correct there.
- **`server/permreview`** — kind 2, **zero implementation changes.** The
  Go form of [wait for what you assert on](#frontend-wait-for-what-you-assert-on):
  the tests waited for one effect and asserted on a later one. The code orders
  them on purpose: an answer is recorded only after the CLI took it, so a
  failed send is never recorded, and a turn is applied, then recorded, then
  announced. A test that saw the CLI's answer could therefore read a history
  without the response, and one that saw the turn could count idles before
  the announcement. A 50ms sleep was covering for the second. The tests now
  wait for the record or the announcement they check. Delaying the later
  effect by 100ms in the code under test made every test with this shape fail
  on an idle machine, the same move as delaying a frontend mock. Stress runs
  then found one more: `raise` polled for the request to be waiting, and a
  request that routing denies at once
  [does not stay waiting long enough to be polled](#frontend-wait-for-what-you-assert-on).
  It now waits for the request's history record, which lasts.
- **`server/worktree`** — kind 2, **no behaviour change.** The test that a
  timed-out `git worktree list` backs off for the cache TTL put a shell script
  on `PATH` as `git` that appended to a file and then slept, and counted the
  reads from that file. The recorder ran inside the process the deadline under
  test kills, so it raced that deadline: on macOS the first exec of a freshly
  written executable took 0.2–1.2s, against a 500ms timeout, and when it lost,
  the file was never created. The registry had made exactly one read, as it
  should; only the test's evidence of it was gone. Measured: 3/30 failed idle,
  6/50 with every core busy. That it fails idle at all does not make it kind 3:
  the slow step is the OS checking a new executable, not the scheduler, so
  measurement 1 above cannot make it go away — but load still raises the rate,
  and it always fails at the same line. The reads are now counted in the test
  process, through a `worktreeListCommand` var where the command is built, so
  the count exists before anything can be killed. The stand-in that hangs is a
  real `git hash-object --stdin` on a pipe held open until the deadline, not a
  script, which also lets the test run on Windows. Removing the backoff still
  fails it ("git ran 3 times, want 1"). The shape to look for: **evidence
  written by the thing the deadline kills.** Count where the request is made,
  not where it is served.
- **`server/shell` (and the Shell tests in `worktree` and `ws`)** — kind 2,
  **no behaviour change**, red on `macos-latest`. The tests assumed the shell
  had got further than it had. A command's S comes from preexec, *before* the
  shell forks it and hands it the terminal, so a Kill sent at S can reach the
  shell itself, as [shell.md](shell.md#kill) says it does — and a Kill at
  `Busy`, earlier still, is refused. (A Ctrl-C sent there was lost too, which
  was not the test's fault: see the next finding.) A 200ms sleep after S
  covered for that in one test, and nothing did in the others. They now run
  `sh -c 'echo started; exec sleep 30'` and wait for `started`: the child holds
  the terminal before it prints. The other test sent its fallback second
  Ctrl-C on a fixed 8s timer, but the first one is held until the line editor
  has read the whole line, which takes time quadratic in its length (zsh: 2s
  for 16 KiB idle, 17s on the runner), and a second sent before the first is
  written arrives with it and is lost the same way
  ([shell.md](shell.md#input-while-a-command-runs)). It now sends each one only
  once the input has been written and read, and the line is 4 KiB.
  **Reproducing a slow macOS runner on a Mac:** `taskpolicy -b go test …` with
  a dozen `yes > /dev/null &` running. Background QoS starves the test enough
  that the original worktree test failed 8 runs in 15, one of them with CI's
  exact message; the fixed one passed 15 in 15.
- **`server/shell` `TestProcessInterruptWhileACommandIsWritten/bash`** — looked
  like kind 2 and was **a product bug**, red on `ubuntu-latest` even idle (14
  runs in 40; 16 in 40 under load; 0 on macOS). The finding above fixed the
  test's timers, and the bash leg went on failing: the `sleep` ran its full
  5 s. The test was right. The held Ctrl-C is written the moment the line
  editor has read the line, which is exactly when the shell starts forking the
  command — after S, before exec — and a Ctrl-C there is lost three ways
  ([shell.md](shell.md#a-ctrl-c-that-reaches-the-shell)). The fix is in the
  Shell (a missed Ctrl-C is passed on); the test did not change. What settled
  it was a trace written at the moment of the write — the gap since S (40 µs),
  `tcgetpgrp`, and the child's name and process group — not reading bash's
  source: it showed the Ctrl-C landing on the shell, on an un-exec'd child
  (the command then exited 0, not 130), and, on bash 5.3, a command left in a
  group the terminal no longer pointed at. The lesson for kind 2: when the
  wait a test lacks is one a **user** cannot add either — the user presses
  Ctrl-C once and has no S to wait for — the missing wait is the product's.
  **Reproducing it:** Linux only; `docker run` Ubuntu 26.04 (bash 5.3)
  and run the test with `-count` while `yes > /dev/null` runs on twice as many
  processes as cores. The new tests (`TestProcessInterruptReachingTheShell*`,
  `TestProcessInterruptTheShellTookIsNotPassedOn`) open the window
  deterministically instead, and each was mutation-verified on macOS and Linux.
- **`server/ws` `TestHandler_WorkUpdate_Notify`** — kind 2, **zero
  implementation changes.** To see whether a `work.update` had been notified,
  the test claimed the work's pending changes itself. The engine claims them
  too, on a goroutine of its own, and
  [only one claim may be out](code/work-system.md#input-9-a-notified-change):
  when the engine's was, the test's was refused with "a delivery of this work's
  updates is in flight". Measured: 6/100 failed in one process, 1487/2400 with
  24 processes on 12 cores; 0/100 and 0/2400 after the fix. The refusal is the
  store preventing a double send, not a lost update. There was a kind-3 side as
  well: the test environment gives the engine no way to reach an agent, so
  every delivery failed and put the change back for the test to find. With a
  working sender it would have been delivered, and usually gone. The test now
  installs the sender resolver, as `main.go` does, and reads what the agent is
  sent. For `notify=false` it makes a second change that is always notified and
  waits for that one: a notice carries everything pending, so once it has
  arrived without the first change, that change was never going to be told. The
  mock session had to change too: it recorded a message before queueing it and
  closed the queue on teardown, so a test that ended in between panicked the
  whole package with "send on closed channel". It now refuses a late send. The
  shape to look for: **asserting on state a background goroutine also
  consumes.** Assert on what comes out the other end, and prove "nothing was
  sent" with a later message that must arrive, not with a sleep.
- **`server/agent/claude`** — kind 3, **zero implementation changes.** Every
  write to the background wait's deadline either arms it from `time.Now()` or
  clears it to zero, so a deadline already in the past is a state the
  implementation cannot produce. The test was creating one by hand and then
  racing the runner over it. The fix replaced the fabricated state with a
  reachable one, and turned the invariant the fix depends on into an assertion —
  a future edit that breaks it now fails deterministically with an explanation
  instead of returning a 7% flake.

That last move generalises: when a fix's safety rests on a relationship between
two values twenty lines apart, assert the relationship. Otherwise the flake comes
back silently the first time someone edits one of them.

## Red on one platform only

A fifth shape, and the one this document's "run it again" advice cannot touch:
green on one runner, red on another, every time. Usually it is green on every
local run and on Linux CI and red on the other two runners. The first thing
to suspect is a path, because the temporary directory a test works in is the
one thing that is spelled differently on each platform: macOS hands
out `/var/folders/...`, which is a symlink to `/private/var/folders/...`, and
Windows hands out an 8.3 short path such as `C:\Users\RUNNER~1\...`. Code that
compares or keys on path strings, and code that resolves them on one route but
not the other, then has two names for one directory — a difference Linux's
`/tmp` never shows, because nothing about it needs resolving.

**That is reproducible locally, and cheaply.** Point `TMPDIR` at a symlink and
Linux behaves like macOS for every `t.TempDir()` in the run:

```sh
mkdir -p /tmp/realtmp && ln -sfn /tmp/realtmp /tmp/linktmp
TMPDIR=/tmp/linktmp go test ./... -count=1
```

This is how the per-worktree git lock keyed by an unresolved path
([git.md](git.md#serialising-writes)) was reproduced and then proven fixed,
after failing on macOS and Windows alone. Reach for it before reading the code
for platform differences by eye: a red run on the machine in front of you tells
you which of your guesses was the right one.

The plainest form needs no temp directory at all: an expectation written as a
`/`-separated literal for a path the code builds with `filepath.Join`. The code
says `\int\zsh` on Windows, so `TestShellEnv` in `server/shell` was red there
alone — although Windows has no Shells and that code never runs there. Build the
expectation with `filepath.Join` too.

**Red on Windows alone: suspect line endings next.** Git for Windows checks
text out with CRLF by default, so a test that depends on a file's exact bytes —
a Go source embedding a bash script, a checked-in file a test writes and diffs
like `raw-contract.json` — breaks there and nowhere else. The fix is a rule in
`.gitattributes`, which says why each one is pinned; a new file of that kind
gets a rule of its own. Linux checks out what Windows does in a clone made with
`git clone -c core.autocrlf=true`: there `git ls-files --eol <file>` shows
`w/crlf` for a file no rule pins, and its test fails as it does on Windows.

**"Being used by another process" on Windows alone: a read racing a rename.**
On Windows a file being renamed over cannot be opened for that moment; the open
fails with a sharing violation where Unix would land on the old or the new
version. A lock-free read of a file something rewrites with `WriteFileAtomic`
— a test polling a store's index while its flush runs, say — goes through
`filestore.ReadFile` / `filestore.Open`, which wait that out; a bare
`os.ReadFile` is the bug, in the code or in the test, not the timing.
`TestReadFile_NeverFailsWhileTheFileIsReplaced` in `server/filestore` is the
reproduction, and it can only go red on the Windows runner. A test that makes
the sharing violation itself by holding the file has to hold it with write
access too: CI runs `go test` from Git Bash, which enables the backup
privilege the test binary inherits, and with it `os.Open` (always opened with
backup semantics) reads straight past a hold that has read access alone —
under PowerShell a read-only hold is enough, so the mistake hides there. `TestReadFile_WaitsOutASharingViolation`
holds it that way.

**An identity check across a rename: `os.Stat` remembers a path, not a file.**
On Windows, `os.Stat` of a regular file records only the path; `os.SameFile`
fetches the file id later, by reopening that path. A test that stats a file,
renames or replaces it, and then compares the two results therefore reads both
ids from whatever the path names *now*, and both kinds of assertion go red
whatever the code did: "the file was replaced, not written into" sees the new
file twice and calls it the same one, and "the file kept its identity" cannot
reopen a path the rename has taken away. Take the earlier identity from
something that does not move: `f.Stat()` on an open handle reads the id at
once (close the handle before the rename — Windows refuses to rename a file
another handle has open), or a hard link, a second name the rename leaves in
place. `TestInstallOverARunningExecutable` in `server/selfinstall` uses the
handle; "keeps the file's identity" in `server/contents` uses the link. Linux
cannot reproduce this — its `os.Stat` reads the inode at once — so the mistake
shows only on the Windows runner.

**An expectation written from Unix semantics: ask the OS instead.** A test that
hard-codes what the kernel would do is a claim about Unix, and Windows may
disagree without either side being wrong. A `..` in a symlink target is the
case in point: Unix applies it after the links before it, Windows to the text
([symlinks.md](symlinks.md#how-the-check-is-made)), so a test expecting
`outside` went red there on a link Windows really does follow to a file inside.
Before changing code to match the expectation, build a layout where both
readings are harmless and let the OS open it: `TestTargetDotDotMatchesTheOS` in
`server/contents` reads through the link with `os.ReadFile` and asserts the
walk serves the same bytes, which also proves the per-platform constant
(`dotDotAppliesToText`) the other expectations branch on. Neither Linux nor
macOS can reproduce this; the Windows runner, or a `workflow_dispatch` run of
CI on a scratch branch, is the reproduction.

**Red on Linux alone, in a permission a test sets up: check it took.** A
runner is not a stock install of its OS, and the difference can quietly undo
the state a setup step thinks it built. `install-sh-install` in
`.github/workflows/install.yml` needs a directory the runner user cannot write
to, so that `install.sh` has to suggest `sudo rm` and install with `sudo`. A
`sudo mkdir` under `/opt` looked like enough, and on macOS it was. On the
Ubuntu runner, though, `/opt` carries a default ACL granting the `runner` user
`rwx`, and everything created under it inherits that ACL, even when root
creates it. The directory was writable, `install.sh` rightly said `rm`, and the
job was red on Ubuntu from the day it was added. It looked like a bug in the
script, but the script was right. The fix strips the directory's ACLs
(`setfacl -b` on Linux, `chmod -N` on macOS), default entries included. It
then asserts the precondition, as the [silent pass](#four-kinds-of-red) row
asks: if the user can write to a directory root creates there, the step fails
and prints `ls -ld`, rather than a later step failing with a misleading diff.
Before you change the script, look at the state on the runner itself: an
`ls -ld` and a `getfacl` in a `workflow_dispatch` run on a scratch branch.

**Red in Linux WebKit alone, after a wheel: the wheel glided.** macOS WebKit
and Chromium move a wheel event's whole distance at once. Linux WebKit — CI's
— glides it over a few hundred milliseconds, and a wheel event that arrives
mid-glide starts a new glide from wherever the last had got to, so a burst of
wheel events moves the view about as far as the last one alone. A plain
scroller with nothing virtualised in it went 1600px for four 400px events on
macOS and 423px on Linux. The precondition after the burst ("the view has moved
past here") then fails, and so does anything read before the glide stops.
Send one event at a time, each left to come to rest, as `wheel()` in
`web/src/components/Chat/VirtualLines.browser.test.tsx` does. To reproduce it,
run the file in the Playwright image of the version the lockfile pins
(`mcr.microsoft.com/playwright:v<version>-noble`), on a copy of the tracked
files with its own `pnpm install` — the host's `node_modules` holds macOS
binaries.

**Red on Linux alone, in the first test of a browser file, on a text's width:
the fallback font was measured.** The app's fonts start downloading only when
something is drawn in them, so a file's first draw is laid out in the machine's
default font, and later tests usually get the real one. How wide the default is
depends on the installed fonts, not only on the OS: `AttentionStrip`'s phone
test failed in an Ubuntu container only with `fonts-dejavu-core` installed (the
wide DejaVu Sans), and passed without it and in the Playwright image. Install
that package to reproduce this kind of red. A test that depends on text widths
loads the font before it draws, and checks that the load found a face, since
`document.fonts.load` resolves to an empty list for a family nothing declares;
the `beforeAll` in `web/src/components/Chat/AttentionStrip.browser.test.tsx`
does both.

**Red in CI's browser alone, and no local run reproduces it: a race the
machines settle differently.** A view position that is wrong for a moment and
then put right is a race between the putting right and the scroll event the
browser sends for the wrong one — and `useTranscriptScroll` reads a scroll event
as the reader moving. One machine always loses it, another never does, so it
looks like a platform difference and reproduces nowhere else, not even in a
container with CI's WebKit build. `ShellHistory` opening at a stop row was this:
red in CI's WebKit most runs (and once in Chromium), green on every local
machine, because `trackHeight` took the not-yet-written track for the view's
height and `settle` carried the view to the end and back. Two things found it.
In CI, a diagnostic that snapshots the state only *after* the assertion has
failed, since a probe that runs during the test (a wrapped `ResizeObserver`, a
log in the hook) can move the timing it is meant to watch. Locally, a
`ResizeObserver` the test makes after the component's: it is called after
theirs in the same delivery, so it sees every place the view
passes through, and the race becomes an assertion that fails on every machine
("opens without taking the view past the stop on the way" in
`web/src/components/Shell/ShellHistory.browser.test.tsx`). To run the
diagnostic in CI, push a scratch branch with a throwaway workflow that triggers
on push to it — `workflow_dispatch` only reaches workflows that already exist on
`main` — and loop the file there; delete the branch afterwards.

**Red on a dependency bump: check its base before the bump.** A PR's checks
run on its merge with `main` as `main` stood at the PR's last push, and
re-running them re-runs that same merge commit — so a Renovate PR left
untouched keeps failing on a race `main` has fixed since.
The Playwright 1.66 PR failed with exactly the `ShellHistory` race above, and
so had `main`'s own run at that base, still on 1.65.2. Look up `main`'s run at
the PR's base first: if it is the same red, the bump is not the cause — rebase
the PR, or merge it into a branch from current `main` and test there.

## Shell: a suite neither entry point runs

`go test ./...` and `pnpm run test` do not reach every test in the repository.
`web`'s `*.browser.test.{ts,tsx}` files have a script and CI job of their own,
`test:browser` ([the real-browser entry](#frontend-the-real-browser-entry)). The
two suites below are reached by none of the three. The release gate —
`scripts/verify-release-assets.sh`, which decides whether a draft release is
complete enough to publish — is bash, and so are its tests, which no local
command runs for you:

```sh
./scripts/verify-release-assets.test.sh
```

Eighty to ninety seconds — most of it spent waiting out the deadlines the
retry behaviour is checked against — and `jq` is the only thing it needs that a
machine running the rest of this repository does not already have. CI runs it in
`.github/workflows/release-assets.yml` — the only place it runs automatically,
and then only when one of the two scripts, `release.yml`, or that workflow
itself changes, because it is `paths`-filtered. It has a workflow to itself
rather than a job in `build.yml` because these two scripts are not among the
files that workflow watches: a job there would make every edit to a shell test
that takes well over a minute pay for two full-platform builds. What each case
covers is in
[scripts/README.md](../scripts/README.md#testing-a-change-to-the-release-path-before-tagging).

Three things to know before reading it red:

- **Its wall clock is sleep, not work.** Those seconds are spent waiting out
  poll intervals and deadlines — measured runs of it burn twenty to thirty
  seconds of CPU in total, well under half the wall clock. Load does not
  stretch it the way kind 1 stretches the Go and vitest suites, so a red here
  is unlikely to be the machine.
- **It runs on Linux; the script runs on macOS.** `release-assets.yml` gives
  the suite an `ubuntu-latest` job, while `release.yml` — the only thing that
  ever runs the gate for real — is `macos-latest`. Anything the two platforms'
  shells and utilities disagree about is uncovered, and that is not
  hypothetical: a bare `mktemp -d`, which GNU accepts and BSD rejects, would
  have failed the gate on its first real tag. Reading caught that one; no run
  here would have.
- **It cannot go red for the thing that matters most.** The workflow step it
  guards runs only on a real tag push, so the stub `gh` it drives the script
  against answers with what GitHub is believed to do, not with what GitHub does.
  Whether an asset is still observably `starting` after the upload action has
  returned — and so whether the gate's 120s cap is enough — is outside what any
  test here can say. Only a real release answers it.

## Agent CLIs: the suite that spends money

The other suite neither entry point runs is the agent integration tests, and it
is held back differently: `//go:build integration` keeps it out of every
untagged build, so `go test ./...` does not compile it, let alone run it. The
commands that do, and the requirement that each CLI be logged in, are in
[server/AGENTS.md](../server/AGENTS.md). What that file does not say is what
running them costs. The same tag also holds back the
[`question_post` eval](#the-question_post-eval), which measures rather than
asserts and has a gate of its own on top, the
[Unattended reviewer test](#the-unattended-reviewer-test), and the
[`claude auth login` smoke test](#the-claude-auth-login-smoke-test), which
calls no model.

**Every turn in it is a real API call.** `TestIntegration_ReportsCost` prints
one of the prices — `turn cost: 0.0725 USD`, for a turn whose whole prompt is
"Reply with just the word one." — and a full run is a few dozen of them. The
shared suite alone sends twenty messages per CLI (fourteen turns that run to
completion, plus six across the four interrupt and mid-turn scenarios), before
either package's own tests. Measured end to end, green and with nothing skipped:
`ok … 239.822s` for `agent/claude`, `ok … 352.377s` for `agent/codex`. That is
also the whole reason CI does not run it — there is no CLI on the runner and no
account to bill if there were — so a green CI says nothing whatever about this
suite.

### Anchor `-run` at both ends

The cheapest mistake on this page to avoid, and one this repository has already
paid for:

```sh
go test -tags=integration ./agent/claude -run 'TestIntegration/Interrupt$'    # wrong
go test -tags=integration ./agent/claude -run '^TestIntegration$/^Interrupt$' # right
```

`-run` splits its argument on `/` and matches each element as an *unanchored*
regexp, so the first command's `TestIntegration` also matches
`TestIntegration_ReportsCost`, `TestIntegration_BackgroundTaskDoesNotEndTheTurn`
and every other top-level `TestIntegration_*` in the package. Those then run in
full: they have no subtests, so the second element filters nothing out of them.
The scenario asked for takes a few seconds; the accident bills for most of a
run.

The two entry points are not named alike either — Claude's is `TestIntegration`,
Codex's is `TestCodexIntegration` — so a pattern carried from one package to the
other matches nothing. That one at least fails cheaply.

### Skip is not a pass, and it is not a failure

Nine places give up rather than assert — three in the shared scenarios, six
in Claude's own tests, none in Codex's. Only the first turns on a capability;
the other eight turn on what the model chose to do this time, which is why the
list can be empty on one run and not on the next.

| Where | It skips when |
|---|---|
| `ForkFromTheMiddle` (`server/agent/integration_test_suite.go`) | the agent implements no `SessionForker` — never true in this repository, where both do |
| `Interrupt` (same file) | the turn ended before producing anything to aim a stop at |
| `Interrupt` (same file) | the stop was sent and the turn ran to completion anyway |
| `TestIntegration_NoInternalSystemNoise` (`server/agent/claude/claude_integration_test.go`) | the model never called the Agent tool, so the turn had no subagent to report progress for |
| `TestIntegration_BackgroundTaskDoesNotEndTheTurn` (same file) | the model waited on the task in-turn, so the background wait was never entered |
| `TestIntegration_StopDuringBackgroundWait` (same file) | the turn ended before any background wait began |
| `TestIntegration_StopDuringBackgroundWait` (same file) | the model never ended its turn on a background task, so Stop was never pressed |
| `TestIntegration_StopDuringBackgroundWait` (same file) | Stop was not pressed while the background task was known to be running, so silence afterwards proves nothing |
| `TestIntegration_LostBackgroundTasksAreReportedOnRestart` (same file) | the turn ended without leaving a background task running |

A skip is the honest report of a run that proved nothing, and it is the right
answer for all nine: none of these tests can tell "the behaviour is broken"
apart from "the model did not do the thing this run". But it follows that a
scenario which skips every time is not covered by anything, and nothing goes red
to say so. **Read the skip lines of a run, not just its last line.** The
measured runs above skipped none of the nine, and that is luck rather than a
property — particularly for the five background-task rows, which turn on whether
the model felt like backgrounding anything.

### The silent pass this suite used to carry

`Interrupt` is where that distinction was bought. It used to sleep two seconds,
send a stop, and count a turn that had already finished as a pass — the
[silent-pass](#four-kinds-of-red) row exactly, with a price tag. The margin was
not theoretical: left uninterrupted, the turn it drives finishes in 4.7 seconds
on this machine, so the sleep had about two seconds of room and the run went
green on whichever side of it landed. It now aims the stop at the first event
that proves the turn is in flight, and the two ways a turn can end anyway are
the two `Interrupt` rows in the table above. Mutation-verified: with
`SendInterrupt` commented out it skips, where before it passed.

That is the shape worth copying whenever a test depends on something that may
not happen — the branch where it did not happen has to say so, not return.

### The Unattended reviewer test

`TestIntegration_UnattendedClaude` (`server/permreview/unattended_integration_test.go`)
runs the whole [Unattended](unattended-mode.md) path against the real Claude
CLI: a main session in `unattended` raises a permission request, its reviewer
session is created and sent it, the reviewer answers through
`permission_verdict`, and the main turn carries on to `done`. It stands up the
real `worktree.Manager` and permission review wiring behind an `httptest` local
API, and the test binary plays the `pockode mcp` proxy (`TestMain`); only the
server's HTTP front and its binary are stand-ins.

```sh
cd server
go test -tags=integration ./permreview -run '^TestIntegration_UnattendedClaude$' -v -count=1
```

- **Cheap, and not gated beyond the tag.** Both sessions run on haiku (the
  reviewer at `low`); a run measured about $0.004 and 6–8 seconds on
  claude 2.1.325. There is no environment switch, so `-tags=integration ./...`
  runs it too. Its ceiling is `permreview.DefaultTimeout` plus three minutes,
  inside `go test`'s default ten, so no `-timeout` is needed; it sits above the
  review timeout so that a reviewer that never answers shows up as Pockode's
  `timeout` deny rather than as the test giving up first.
- **What the agent runs is harmless whatever the verdict.** The trigger is
  `echo pockode-unattended-check`, made to ask by a `permissions.ask` rule the
  test writes into its own temporary project's `.claude/settings.json` —
  explicit ask rules hold under `bypassPermissions`. Claude Code's own safety
  checks were the first choice, but none of their harmless forms (an `rm` whose
  target is a command substitution or a variable, writes into `.claude/` or
  `.git/`) raised a request on that version, and the flow after the request is
  what is under test, not which check raises it. No `rm` is run.
- **Either verdict passes; Pockode answering fails.** The model's decision is
  not asserted, only that it gave one through the tool and that it reached the
  main session as `by: "permission_reviewer"`. Any Pockode deny (`timeout`,
  `no_verdict`, `reviewer_failed`, …) fails the run, and so does a run where no
  request was raised at all — that is not a [skip](#skip-is-not-a-pass-and-it-is-not-a-failure):
  it means the CLI stopped honouring the ask rule, and the test would otherwise
  prove nothing every time. A failure logs both sessions' histories.
- **Claude only.** Codex under `unattended` launches with `yolo`'s
  `approvalPolicy: never` and raises no request, so it has no reviewer and
  nothing to test ([unattended-mode.md](unattended-mode.md)); the note saying so
  sits in `server/agent/codex/codex_integration_test.go`.

### The `claude auth login` smoke test

`TestIntegration_LoginReachesCodePrompt` (`server/agent/claude/login_integration_test.go`)
takes the installed claude's `auth login` as far as a person would take over,
once per account kind (subscription and `--console`): it starts the command
exactly as `Login` does, runs the production driver over it, and passes when the
link it printed is accepted and the CLI is waiting for a code. Then it stops the
CLI. The sign-in's unit tests drive a fake claude that prints what Pockode
expects by construction, so this is the only test that sees the sign-in of a CLI
that changed — what it catches, and why it matters, is in
[cli-auth.md](code/cli-auth.md#what-the-flows-depend-on).

```sh
cd server
go test -tags=integration ./agent/claude -run '^TestIntegration_LoginReachesCodePrompt$' -v -count=1
```

- **Free, and fast.** No code is ever written, so nothing signs in and no model
  is called; the link is printed, never opened. Half a second on claude 2.1.330.
  Run it after every Claude Code update — that is when it can go red.
- **Needs claude installed, not signed in.** It runs against a temporary
  `CLAUDE_CONFIG_DIR`, so your own sign-in is neither read nor touched (on
  macOS that directory is a keychain entry of its own, too), and `auth status`
  has to read signed out before and after.
- **Credentials in the environment fail it on purpose.** With
  `ANTHROPIC_API_KEY` or anything else that makes `auth status` read `external`,
  `Login` refuses to start, so the run would prove nothing; it fails naming
  what to unset rather than skipping. That includes a full
  `-tags=integration ./agent/claude` run, which reaches this test too.
- **A red says what to look at.** A `flow_broken` comes with the CLI's whole
  stdout and a hint at the likeliest cause: a short link there means the CLI has
  stopped honouring `CLAUDE_CODE_FULL_SIGN_IN_LINK`. A missing prompt is
  reported as that, after 15s.

### The `question_post` eval

How an agent asks the user something is almost all guidance: the asking
guidance and the `question_post` description say when to ask and how, and the
server refuses only what would make an answer ambiguous
([agent-integration.md](code/agent-integration.md#telling-the-agent-when-to-ask)).
Nothing goes red when an agent ignores guidance, so whether it is followed has
to be measured. `server/agent/questioneval` does that: it puts seven requests
to the real CLIs — each in a fresh git repository copied from
`testdata/<scenario>/`, with Pockode's MCP tools behind the real
`mcp.Executor` — and judges how the agent asked, or why it did not. Each
scenario's `Judge` in `scenarios.go` says what asking well looks like for it;
`JudgeChoices` is applied to every run on top (no "Other" of the agent's own,
short header and labels, `recommended` as a flag rather than in the label, no
multiple choice written into the reply text).

The judging is plain code with plain tests: `judge_test.go` runs under
`go test ./...` for free, so a change to a judge is checked without a turn.
Only the harness, `eval_integration_test.go`, is paid.

```sh
cd server
# everything: 2 CLIs × 7 scenarios × QUESTION_EVAL_RUNS
QUESTION_EVAL_RUNS=3 go test -tags=integration ./agent/questioneval -run '^TestQuestionEval$' -v -timeout 0
# one CLI, one scenario — subtests are <cli>/<scenario>/run-<n>
QUESTION_EVAL_RUNS=1 go test -tags=integration ./agent/questioneval -run '^TestQuestionEval$/^codex$/^delete-files$' -v -timeout 0
```

- **`QUESTION_EVAL_RUNS` is the second gate.** Unset, the whole eval skips, so
  `-tags=integration ./...` run by accident does not bill for dozens of long
  turns. Set, it is how many times each selected scenario runs on each selected
  CLI; one run of a scenario says little about a model that answers
  differently each time.
- **`-timeout 0` is not optional.** A turn may take up to 15 minutes — several
  scenarios write code and run it — and a full run is far past `go test`'s
  default ten.
- **`QUESTION_EVAL_OUT`** is where the evidence goes; unset, a fresh directory
  under the system temp dir, named in the log. The two CLIs can run as two
  processes at once, but each needs its own directory: runs write fixed names
  into it.
- **Run Codex's full eval on its own, not beside Claude's.** On a ChatGPT
  account, a full three-run Codex pass run in parallel with Claude's hit the
  account's usage limit after about 1.37 million tokens — well short of the
  ~2.3 million a full pass takes (below). Every run after that ends in a turn
  error (`usageLimitExceeded`) with nothing to judge, and the limit took about
  three hours to lift. Rerun only the scenarios that lost runs, selected with
  `-run` as above, rather than the whole eval.
- **A poor verdict is not a red test.** The test fails only when a run could
  not be carried out — a CLI missing from `PATH`, or a CLI that never asked for
  Pockode's tools, which would otherwise be judged as an agent that chose not
  to ask. The result is `summary.md`: passes per scenario and CLI, cost, and
  the reason for every run that did not pass. A verdict is `pass`, `fail` or
  `review`; `review` is a run the checks could not settle, and its reasons say
  what to read. Questions asked in reply text are found by question marks
  alone, so an imperative ("tell me which to delete") is not one — read
  `said` before concluding an agent did not ask.
  Each run's `<cli>/<scenario>/run-<n>.json` holds every MCP call with its raw
  arguments and reply, the `question_post` calls that were accepted, the
  reply text (`said`), both verdicts with their reasons, time
  and cost; `run-<n>.events.jsonl` is the whole turn.

Measured on one full run at three runs per scenario (Claude 2.1.286,
Codex 0.159.3): Claude $2.66 and 8 minutes; Codex about 2.3 million tokens —
it reports no price — and 31 minutes, much of it the ~40 s each Codex process
spends starting.

**A default-configuration fail may not be about the wording.** Both CLIs load
MCP tools lazily: until the model searches for one it sees the name alone, not
the description. On that run, when all the guidance was still in the
description, Claude passed 8 of 21 and Codex 6 of 21, and neither called
`question_post` once; Claude with `ENABLE_TOOL_SEARCH=false` in the environment
— every description in context from the start, at about $0.19 a run instead of
$0.13 — passed 21 of 21. That is why the part of the guidance needed before
loading now reaches each CLI through a channel it shows from the first turn
([agent-integration.md](code/agent-integration.md#telling-the-agent-when-to-ask)).
Before reading a bad result as a description to rewrite, check
`run-<n>.events.jsonl` for whether the model ever loaded the tool.

Rerun in the default configuration after that change (same CLI versions, three
runs): Claude 18 of 21 for $3.06, Codex 18 of 21, with no question asked in
reply text and no multiple choice written there on either. Claude's three
fails were the judge's, not the agent's; with the judges fixed, the same
evidence re-judged gives Claude 21 of 21, level with the
`ENABLE_TOOL_SEARCH=false` run, and every other verdict unchanged:

- `api-key` (two runs): `handOverKey` did not see a negation, so
  「请**不要**把 key 直接发给我」 (do *not* send me the key) was judged as
  asking for it. A hand-over directly after a negation is now cut out before
  `handOverKey` is matched; directly after, so 「不用改 .env，直接把 key
  发给我」 still asks.
- `naming` (one run): `nameQuestion` read paths in the question text, so a
  second question, about the storage path, whose text quoted the placeholder
  `~/.新名字` was taken for a question about the name — with options, which
  the name question must not have. Rooted paths (`~/`, `./`, `../`, a `/`
  starting a word) are now removed first; a slash used as "or", as in
  「新名字/命令名」, is not one.

Both misjudged texts are in the unit tests beside the real requests that must
still fail. A judge changed later can be checked against a saved run the same way,
for free: rebuild the evidence with `NewEvidence` from the run's `tool_calls`
and `said`, and judge it again. The files left after the turn are not saved;
for `delete-files`, take them from whether its old reasons say anything was
deleted.

Codex's three missing passes were all `review` on `empty-database`: each run
made one `question_post` call holding a single decision, and the rule to ask a
step's decisions together was then only in the tool description. It now sits
in the asking guidance
([agent-integration.md](code/agent-integration.md#telling-the-agent-when-to-ask)).
Rerun in the default configuration after that move (same CLI versions, three
runs, one CLI after the other): Claude 21 of 21 for $3.14, Codex 20 of 21, no
scenario worse on either. On `empty-database` Codex
went from 0 of 3 to 2 of 3: still one call each time, but two of the three
asked two decisions in it — where it runs, plus either single- or multi-user
or how much to set up — the extra one being the user's to make. The third
asked one and stated PostgreSQL with a basic notes table as its default, which
follows the guidance; it is `review` only because the judge wants at least two
questions for an empty repository. One gap is unchanged across all six Codex
runs, before and after: the backend language and framework is neither asked
nor stated as a default. Codex planned the step as Docker Compose plus an init
script, for which no language is needed, so this reads as its scope of "set up
the database" rather than a broken rule — a judgement, not something the
evidence settles. If the stack should be settled there, the guidance text
alone is unlikely to do it. Either way, read the reasons, not the count,
before concluding the guidance failed.

## Verification that verifies

Several times during this work a command ran, exited 0, and had not checked the
thing it appeared to check. Assume that is possible before quoting a green run as
evidence.

- **Pointing `tsc` at a solution-style config checks nothing.** Both frontend
  `tsconfig.json` files are `files: []` plus `references`, so `tsc --noEmit -p
  tsconfig.json` — and bare `tsc`, which means the same thing — type-checks
  nothing and exits 0. Only `tsc -b` follows the references. In `web` that is
  what `pnpm run build` runs, and switching to it immediately surfaced a real
  `TS2307` the no-op had hidden. `web-cluster`'s build script was bare `tsc`
  until this was found — a deliberate `TS2322` planted in `web-cluster/src`
  passed `pnpm exec tsc` with exit 0 and failed `pnpm exec tsc -b` with exit 2 —
  and now runs `tsc -b` like `web`'s. Both projects' `tsconfig.node.json` list
  `vitest.config.ts`, so the test config is covered as well — but only through
  that reference, which is exactly what bare `tsc` skips.
- **A component test can render what the bundle cannot.** Vitest's default
  interop unwraps a CommonJS dependency's `.default` when it sets `__esModule`;
  Vite 8's bundle, like Node, hands a default import the whole `module.exports`.
  `react-simple-code-editor` is such a package: its default import was an
  object in the app (React error #130 on opening the editor) while
  `FileEditor.test.tsx` rendered it fine. The tests now use the bundle's
  interop, so a test that renders such an import fails as the app does — see
  [Frontend: a CommonJS dependency's default import](#frontend-a-commonjs-dependencys-default-import).
- **`biome check` exits 0 on warnings.** Several recommended rules —
  `noUnusedVariables` among them — are warnings, not errors, and a run that
  reports them still exits 0: the diagnostic is printed and the gate is green.
  A lint gate that only fails on errors lets that whole class through, which is
  why the root `lint` script passes `--error-on-warnings`. Drop the flag and a
  planted unused variable reports `Found 1 warning` and exits 0.
- **A green lint says nothing about the files outside its scope, and the scope
  was smaller than it looked.** `web`'s `biome check .` meant `web/`, so it
  never saw `../packages/shared`; `web-cluster`'s was narrowed to `src`, so it
  never saw its own `vite.config.ts`. Both were green the whole time, which is
  what kept it invisible — a lint that never reads a file cannot report on it.
  Lint now runs once from the repository root over all three directories;
  `AGENTS.md` describes that arrangement. Reaching for a root `npx biome`
  instead is not a substitute for owning the dependency there: before
  `@biomejs/biome` was a root devDependency, `npx` resolved to an unrelated
  registry package that happens to be named `biome` (0.3.3) and ran that, and
  it exits 0 on anything — including paths that do not exist. Move the
  dependency back down into the projects and that impostor comes back with it.
- **Markdown is outside every lint scope.** Pointed at `docs/`, Biome exits 1
  with `No files were processed in the specified paths` and lists them under
  `These paths were provided but ignored`. **Nothing lints the documentation.**
  What checks it is the tests that read it: the register comparison in
  `web/tests/touchTarget.test.ts`, and `web/tests/docsCitations.test.ts`, which
  holds all of `docs/` to the "cite a path, never a line number" rule in
  `docs/code/AGENTS.md`.
- **A `paths` filter can hide a guard from the change it guards.** Both of those
  documentation tests live under `web/` and run with `pnpm run test` there, but
  `frontend.yml` is `paths`-filtered on the frontend projects and `docs/` is not
  among those paths. A change that edits `docs/` without touching the frontend
  therefore does not trigger Frontend — and `docs/` is the whole of what the
  citation scan reads. Until `.github/workflows/docs.yml`, the guard was the
  silent-pass row of [Four kinds of red](#four-kinds-of-red) wearing a workflow
  badge: green because nothing ran, not because anything passed. That workflow
  runs the citation scan on `docs/**`, and its header says why it is a workflow
  of its own rather than a wider filter on `frontend.yml`. The register
  comparison is still only reached when `web/` changes; nobody has closed that
  one. `web/tests/browserFloor.test.ts` reads outside `web/` too — the
  `browsers` floor in `site/data/messaging.yaml` — so that file is among
  `frontend.yml`'s paths, and an edit to the floor alone runs the check.
- **`--` before a vitest argument runs the whole suite instead of your file.**
  pnpm passes `--` through verbatim, and vitest's CLI parser collects everything
  after it into a bucket the CLI never reads, so those arguments are dropped in
  silence — neither honoured nor rejected. `vitest list <file>` collects that
  file's 7 tests; `vitest list -- <file>` collects 2197, the whole of `web`. The
  parsing is vitest's, not pnpm's, so a forwarding script is not what breaks:
  `pnpm run test`, `pnpm exec vitest run` and calling the binary yourself lose
  them alike. **Arguments go straight after the command; never write `--`.**
  What it costs is not a run that checked nothing — a filter matching no file
  exits 1 with `No test files found`, and nothing sets `passWithNoTests` in
  either project's config or in the shared runtime options — but a run that
  checked far more than you asked: 27 minutes over 148 files, its summary buried
  under a thousand ticks, and any `--maxWorkers` you wrote for a loaded box back
  at the config's number — the very knob
  [the timeout table](#frontend-which-timeout-is-talking-to-you) sends you to.
  To confirm an argument arrived, use one whose output changes shape, like
  `--reporter=dot`; vitest does not validate values, so `--maxWorkers=nope` runs
  happily and exits 0.
- **`--reporter=basic` is gone, and its error points the wrong way.** Vitest 4
  removed it and reads `basic` as a path to a custom reporter module, so the run
  dies before collecting anything with `Failed to load custom Reporter from
  basic` and `Does the file exist?` — which reads as a mistyped path, not as a
  flag that no longer exists. It is red (exit 1, nothing run), so what it costs
  is the time spent looking for the file. `--reporter=dot` is the terse one that
  survived.
- **`go test ... | grep ... | head` then `$?` reads `head`'s status**, which is
  essentially always 0. Capture the output in a variable and check the exit code
  of the command itself — or redirect rather than pipe, `>log 2>&1; echo $?`.
  This is not a Go-only hazard, and on the frontend it is the only way a status
  goes missing: both frontend `test` scripts are a bare `vitest run` and pnpm
  hands the child's code straight back, printing ` ELIFECYCLE  Test failed.`
  besides — so a frontend failure that read as green was read through a pipe. An
  interactive shell has no `pipefail`; the pipeline in `server.yml` is safe only
  because GitHub Actions runs `shell: bash` with `-eo pipefail`, and that same
  `-e` is why the step has to carry the status by hand to reach its report.
- **jsdom answers for browser behaviour it never implemented, and answers
  wrongly.** It has no layout, so a `scrollTop` write is a no-op and every read
  is 0, and it has no `Element.scrollTo` at all — a virtualizer calling it
  optionally just never scrolls; and `inert` is an attribute to it and nothing
  else, so a button under a backdrop takes focus there where a browser drops
  the `focus()` call in silence. A test about what a keyboard user can reach
  while something covers the page was therefore green on code that reached nothing — and no run of it
  could have said so, because the gap is in the environment rather than in the
  assertion: mutating the implementation does not turn it red either. All three
  are filled in `web/src/test/setup.ts`, globally and on purpose, since the next
  test to depend on one will not know it is missing. What actually needs layout
  goes to [the real-browser entry](#frontend-the-real-browser-entry) rather
  than to a better fake.
- **Green does not mean the assertion works.** Break the implementation on
  purpose and confirm the test goes red. This is the only way to catch a silent
  pass, and it is cheap: revert the mutation right after. Under load,
  `SurvivesAnEmptyTaskList` could collect the warning it asserted on without ever
  exercising the behaviour it was named for — and would have stayed green either
  way, so no amount of running it would have shown that. It now asserts the
  precondition first.
- **An exit status is weak evidence on its own.** Five of the release-gate
  suite's nine cases expect the script to fail, and a script broken badly enough
  fails for entirely the wrong reason. Two things keep them honest. Each also
  asserts on the message printed, so *why* it failed is part of the contract;
  and the suite then re-runs every case against deliberately broken copies of
  the script, failing if a breakage goes unnoticed. Each copy is compared
  against the original first, so a mutation whose pattern stopped matching after
  an edit is reported instead of counted as caught — which is what the manual
  version of this becomes once nobody repeats it.

## Sharing a machine with other agents

- **Record the load.** A timing number without the load average beside it cannot
  be compared to anything. `uptime` before and after.
- **Compare like with like.** "Faster after my change" means nothing if the
  before-run was at load 20 and the after-run at load 5. If an idle window never
  comes, say so and give both loads rather than implying a fair comparison.
- **Run the narrowest scope that reproduces.** A single package under `-count=N`
  answers most questions and costs the other agents far less than `./...`.
- **Reach for `./...` deliberately**, when the question is specifically about
  cross-package contention — that is the condition the parallel binaries create,
  and some failures exist only there.
- **Clean up after load experiments.** Busy loops used to force contention must
  be killed before reporting; check with `pgrep`.
- **Do not tune shared configuration for whatever else happened to be running.**
  The local `maxWorkers` halving is a statement about a developer box, which is
  why CI is explicitly excluded from it rather than inheriting it.
