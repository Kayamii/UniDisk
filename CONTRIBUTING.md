# Contributing to UniDisk

Thanks for your interest in improving UniDisk! Contributions of all kinds are
welcome — bug reports, features, docs, and new storage providers.

## Development setup

Requirements:

- **Go 1.26+**
- **A C compiler** — the SQLite driver (`go-sqlite3`) uses cgo. `gcc` or
  `clang` on Linux/macOS; on Windows, MinGW-w64 (e.g. `scoop install mingw`).
  Without one the backend compiles but exits at startup, and the store-backed
  API tests are skipped.
- **Node 22+** (CI uses Node 24)
- **Docker** (optional) for the production image

```bash
# Backend — serves the API on :8080
cd backend
UNIDISK_DATA_DIR=./data UNIDISK_ADMIN_EMAIL=admin@local UNIDISK_ADMIN_PASSWORD=changeme123 \
  go run ./cmd/unidisk

# Frontend — Vite dev server on :5173, proxies /api to :8080
cd web
npm ci
npm run dev
```

Open <http://localhost:5173>. All configuration is through `UNIDISK_*`
environment variables; see [`.env.example`](.env.example) for the full list.

The database schema is embedded in the binary
([`backend/internal/store/schema.sql`](backend/internal/store/schema.sql)) and
applied on every boot with `CREATE TABLE IF NOT EXISTS`, so a fresh data
directory needs no setup step.

### Demo mode

The frontend can run with no backend at all, against an in-browser stand-in that
serves seeded data from `localStorage`. This is what the
[public demo](https://kayamii.github.io/UniDisk/) is built from, and it's handy
for working on the UI without a Go server:

```bash
cd web && npm run dev:demo
```

The stand-in lives in [`web/src/lib/demo/`](web/src/lib/demo/) and is reached
only through the API client's `request()` chokepoint, so pages and components
never need to know about it. Adding an endpoint to `lib/api.ts` means adding a
matching route to `lib/demo/backend.ts` — otherwise the demo will 404 on it.
Demo code is excluded from production builds, where `isDemo` is a constant
`false`.

### Regenerating the README screenshots

```bash
cd web
npm run build:demo
npm run screenshots      # writes docs/screenshots/*.png
```

The script drives the demo build with Playwright, so the screenshots always
match the current UI. Re-run it whenever a visual change lands. First run needs
`npx playwright install chromium`.

## Branches and pull requests

`main` is the only permanent branch. All work happens on short-lived branches
cut from the latest `main` and merged back through a reviewed pull request.
Never commit directly to `main`, and don't create long-lived integration
branches (there is no `dev` branch).

| Type          | Branch name                   | Example                              |
| ------------- | ----------------------------- | ------------------------------------ |
| Feature       | `feature/UD-XXX-description`  | `feature/UD-001-storage-discovery`   |
| Bug fix       | `fix/UD-XXX-description`      | `fix/UD-014-upload-timeout`          |
| CI / pipeline | `ci/description`              | `ci/fix-test-pipeline`               |
| Maintenance   | `chore/description`           | `chore/dependency-cleanup`           |
| Documentation | `docs/description`            | `docs/storage-architecture`          |
| Hotfix        | `hotfix/description`          | `hotfix/authentication-failure`      |

- Use lowercase, hyphenated descriptions and the `UD-XXX` issue id when there
  is one.
- Keep each branch to one objective.
- Use [Conventional Commits](https://www.conventionalcommits.org/) messages,
  e.g. `feat(storage): …`, `fix(api): …`, `ci: …`, `docs: …`.
- Delete the branch after its PR merges.

## Changelog and releases

Every pull request with a user-visible change (feature, fix, security,
behaviour or upgrade change) adds an entry under `## [Unreleased]` in
[CHANGELOG.md](CHANGELOG.md), in the matching `### Added` / `### Changed` /
`### Fixed` / `### Security` group. These entries become the release notes.

Versions follow [Semantic Versioning](https://semver.org/): PATCH for
backward-compatible fixes, MINOR for backward-compatible features, MAJOR for
breaking API or data changes.

**To release**, open a pull request (e.g. `chore/release-1.2.0`) that
renames `## [Unreleased]` to the new version, adds a fresh empty
`## [Unreleased]` above it, and updates the links at the bottom. Keep it to
release notes and docs (an intro line, a missing entry, upgrade notes in
`docs/UPGRADING.md`); code changes go in their own pull requests:

```markdown
## [Unreleased]

## [1.2.0] — 2027-01-15
### Added
- …

[Unreleased]: https://github.com/Kayamii/UniDisk/compare/v1.2.0...HEAD
[1.2.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.2.0
```

Merging it releases the version: the Publish workflow sees a CHANGELOG
version with no tag, publishes the `:1.2.0`, `:1.2` and `:latest` images,
creates the `v1.2.0` tag and a GitHub Release whose notes are that section.
A version such as `1.2.0-rc.1` is published as a pre-release and does not
move `:latest`. The **Release notes** check on the pull request shows what
will be released and fails if the section is empty, is not valid semver, or
is not newer than the last release.

This is the only way to release: pushing a tag by hand publishes nothing.
The tag is created before any image is pushed, so if a release run fails,
**re-run it** (Actions → Publish → Re-run) before merging anything else; the
version will not be released again by a later push.

## Checks

Every pull request into `main` runs [CI](.github/workflows/ci.yml). These jobs
must pass:

| Job              | What it runs                                                                              |
| ---------------- | ----------------------------------------------------------------------------------------- |
| **Backend**      | `go mod tidy` diff, `gofmt`, `go build`, `go vet`, golangci-lint, `go test -race` (incl. an S3 integration test against a real S3-compatible server), govulncheck |
| **Frontend**     | `npm ci`, ESLint, `tsc` type-check, production build, demo build, Playwright UI tests      |
| **Docker image** | Multi-arch (amd64 + arm64) image build, no push                                           |

CodeQL runs on PRs too. Pushes to `main` and `v*` tags run
[Publish](.github/workflows/publish.yml), which repeats the tests, then builds,
scans (Trivy) and pushes the image to GHCR.

Run the same checks locally before opening a PR:

```bash
# Backend
cd backend
gofmt -l .                 # must print nothing
go build ./... && go vet ./...
golangci-lint run ./...    # v2.x — https://golangci-lint.run
go test -race ./...        # -race and the SQLite tests need cgo
govulncheck ./...          # go install golang.org/x/vuln/cmd/govulncheck@latest

# Optional: S3 integration test against any S3-compatible server
UNIDISK_TEST_S3_ENDPOINT=http://127.0.0.1:7070 UNIDISK_TEST_S3_ACCESS_KEY=… \
UNIDISK_TEST_S3_SECRET_KEY=… UNIDISK_TEST_S3_BUCKET=inttest go test ./internal/provider/s3/

# Frontend
cd web
npm run lint
npm run build              # type-check + production build
npm run build:demo && npx playwright install chromium && npm run test:e2e
```

### Database changes

`backend/internal/store/schema.sql` is the v1.0.0 baseline and must not be
edited. Add a numbered migration to `backend/internal/store/migrations.go`
instead, with a test that upgrades a populated older database (see
`migrations_test.go`). Existing databases are backed up automatically before
migrating; document user-visible effects in `docs/UPGRADING.md`.

### Version number

The version comes from the release (`CHANGELOG.md`), through the Dockerfile's
`VERSION` build argument; builds without it say
`dev` (`UNIDISK_VERSION` sets it with Docker Compose). The one in
`web/package.json` isn't used and stays `0.0.0`.

Please match the existing code style, and update docs when behavior changes.

## Adding a storage provider

UniDisk providers implement a single interface — see
[`backend/internal/provider/provider.go`](backend/internal/provider/provider.go).

1. Create `backend/internal/provider/<name>/<name>.go`.
2. Implement `provider.Provider` (and `provider.OAuthProvider` if it uses a
   browser "Connect" flow). Existing providers are good templates:
   - OAuth flow: `dropbox`, `googledrive`, `onedrive`, `box`, `pcloud`
   - Manual credentials: `s3`
3. Implement `provider.Lister` so existing content can be indexed. It must be
   read-only, and a file's id must be the same value `Upload` returns.
4. Register it in [`backend/cmd/unidisk/main.go`](backend/cmd/unidisk/main.go).
5. Add any instance config (OAuth app id/secret) to `internal/config/config.go`
   and `docker-compose.yml`.

Uploads must **never overwrite** an existing object at the provider: use the
provider's "add / rename on conflict" mode, or a unique key. Users connect
accounts that already contain their own files.

No frontend changes are needed — the dashboard renders each provider's form
from its declared credential schema.

## Reporting bugs / requesting features

Use the issue templates. Include steps to reproduce, expected vs. actual
behavior, and your deployment method (Docker, bare metal, reverse proxy, …).
