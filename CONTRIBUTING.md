# Contributing to Pockode

Thanks for helping make Pockode better.

## Ways to contribute

- **Bug reports and feature ideas** — [open an issue](https://github.com/sijiaoh/pockode/issues).
- **Questions and open-ended ideas** — start a thread in [Discussions](https://github.com/sijiaoh/pockode/discussions).
- **Documentation fixes** — send a pull request directly.
- **Small code fixes** — send a pull request directly.
- **Larger code changes** — open an issue first so we can agree on the approach before you invest the time.

Security problems go through [SECURITY.md](SECURITY.md), not public issues.

## Contributor License Agreement

Every pull request needs a signed [CLA](CLA.md). The CLA bot comments on your first pull request; reply with the sentence it gives you and you are done.

## Development

The project layout and conventions are in [AGENTS.md](AGENTS.md). Commands live with the code they run:

| Area | Where |
| ---- | ----- |
| Go server (run, test, `gofmt`, `go vet`) | [server/AGENTS.md](server/AGENTS.md) |
| Web frontend (dev, test, type check) | [web/AGENTS.md](web/AGENTS.md) |
| README, website and marketing copy | [site/README.md](site/README.md#where-the-words-come-from) |
| Lint and format (all frontends) | `pnpm run lint` / `pnpm run format` from the repository root |
| Why a test is red | [docs/testing.md](docs/testing.md) |
| Third-party notices (a dependency's license failing CI) | [scripts/README.md](scripts/README.md#notices--third-party-notices) |

The toolchain versions are pinned in the repository rather than written here: Node in `.node-version` (which CI reads, and which Renovate moves together with the Docker image's Node), pnpm in `package.json`'s `packageManager`, which a pnpm 10 or later of your own switches to by itself. Corepack is not needed, and Node 25 and later no longer ship it. pnpm refuses a package published less than a day ago — on install, and for every version the lockfile names — so an install right after a dependency release can fail with `ERR_PNPM_MINIMUM_RELEASE_AGE_VIOLATION`. Never override it. The error clears once the day has passed. To fix the lockfile sooner, run `pnpm update -r --no-save` with every package the error lists. That moves each one to the newest version old enough and leaves the ranges in `package.json` alone. Leave one out and pnpm refuses the whole update. If no older version fits a range, wait the day out. Renovate holds its npm updates back for the same day and gives pnpm that age when it writes the lockfile, so its PRs do not bring in young transitive versions (`renovate.json` says how).

Run `pnpm install` once, then `POCKODE_PASSWORD=<any-password> pnpm run dev` starts the server and the web frontend together (the server refuses to start without a password). On Windows, develop under WSL — see [docs/platforms.md](docs/platforms.md#developing-pockode-on-windows).

Before opening a pull request, make sure lint, format and the tests for the code you touched pass. CI runs the same checks.

## Pull requests

- Keep one pull request to one change.
- Write commit messages that say what was done.
- Update the docs in `docs/` when you change the behavior they describe.

By participating you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.md).
