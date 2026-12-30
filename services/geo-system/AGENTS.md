# Repository Guidelines

## Project Structure & Module Organization

The supplier-managed product lives in `geo_system/`: `server/` is the Go 1.22+ Gin/GORM service, while `admin-web/`, `agent-web/`, and `portal-web/` are independent Vue 3/Vite applications. Go tests sit beside their packages as `*_test.go`; frontend assets and tests live under each app's `src/` and `public/`. `account-console/` is a separate FastAPI/Vue account platform. Shared service contracts are in `contracts/`, deployment definitions in `deploy/`, and design notes or standalone prototypes in `geo_system/docs/`. `metric-runner/` and `selfmedia-service/` are ignored local companion services, not supplier-managed source.

## Build, Test, and Development Commands

- `cd geo_system/server && go run ./cmd/geo-server` starts the API on port 8200.
- `cd geo_system/portal-web && npm ci && npm run dev` starts the customer portal on port 5174; use the equivalent command in `admin-web` or `agent-web`.
- `npm run build` in any frontend runs `vue-tsc --noEmit` and produces its Vite bundle.
- `cd geo_system/server && go test ./...` runs the Go suite.
- `cd account-console/backend && pytest` runs account-platform tests.
- `python3 contracts/audit_boundaries.py` verifies cross-service persistence and security boundaries.
- `cd account-console && docker compose up -d --build` starts the standalone account stack.

## Coding Style & Naming Conventions

Run `gofmt` on Go changes. Use tabs as produced by `gofmt`; use two spaces in Vue/TypeScript and four in Python. Follow existing naming: exported Go identifiers use `PascalCase`, local Go/TypeScript values use `camelCase`, Vue components use `PascalCase.vue`, and Python uses `snake_case`. Reuse the Vue design tokens and Ant Design components before adding one-off CSS. No repository-wide linter is configured, so treat type-checking and existing style as authoritative.

## Testing Guidelines

Name Go tests `TestBehavior`, Python files `test_*.py`, and TypeScript tests `*.test.ts`. Add focused tests beside changed behavior, especially for migrations, publishing idempotency, tenant gates, and security boundaries. UI changes must build all affected SPAs; include screenshots for visual changes.

## Concurrent Codex Sessions

See `docs/codex-concurrency.md` for installation, runtime commands, and lock recovery.

- Give each independent write task its own Git worktree. The primary `master` checkout is for inspection, integration, fast-forward merges, final validation, and shared runtime maintenance. Never edit source in it from a feature session.
- At the start of a write task in the primary checkout, use a Codex-managed worktree when available. Otherwise use `scripts/new-task-worktree.sh <task-slug>`. A managed detached-HEAD worktree is acceptable; a CLI-created worktree uses a `codex/` branch. After creation, run all edits and commands with that worktree as the working directory.
- Only one Codex session may write a given worktree. If a guard reports another owner, use a different worktree; do not remove its lock. An abandoned lock may be inspected and explicitly released with `scripts/codex-guards.sh release-stale`.
- Feature sessions must use `scripts/dev-runtime.sh` for state-changing Compose operations, heavy Docker builds, background containers, and Docker-backed release scripts. Read-only Docker inspection and short `docker run --rm` checks are allowed. One runtime owner at a time is shared across all worktrees.
- Coordinate changes to migrations, `contracts/`, dependency lockfiles, deployment definitions, embedded SPA bundles, and publishing workflows in a single ordered integration sequence. Only the designated runtime owner may perform real development publishing; retain the live-publishing safety rules below.
- Finish by reporting the worktree, branch or detached commit, checks run, running processes, and whether the worktree is safe to archive. Never automatically delete worktrees, volumes, or database data.

## Development Live-Publishing Safety

Treat every real self-media submission from a development environment as an irreversible external action. Before submitting, check existing publish records and acceptance attempts for the tenant, article, platform, and account. Never publish the same article to the same platform account more than once; when one acceptance article is reused across platforms, submit it at most once per platform account. A `running`, `success`, `unknown`, acceptance record, platform post ID, or final-submit checkpoint must block another submission unless the platform is conclusively proven not to have received the request.

Do not automatically retry, loop, or repeatedly click a platform's final publish control in development. A real retry requires fresh, explicit user confirmation for that exact record and is allowed only when durable evidence shows that final submission never started; reuse the existing record instead of creating a duplicate. Dry runs must stop before the final submit action. Implement publishers with a single-submit latch and a durable pre-submit checkpoint so timeouts, lost responses, and worker recovery cannot cause duplicate posts or account bans.

## Commit & Pull Request Guidelines

Recent commits favor Conventional Commits such as `feat(articles): add short video scripts`, `fix(portal): ...`, and `chore(portal): refresh embedded assets`. Keep commits focused. PRs should explain user impact, list validation performed, link issues, and call out migrations or configuration changes. Never commit secrets, browser profiles, cookies, local configs, or debug captures. Frontend bundles copied into Go embed directories should change only during an intentional asset refresh. Supplier updates must use `scripts/vendor-update.sh`; do not merge them directly into `master`.
