# Changelog

All notable changes to UniDisk are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/), and this project adheres to
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Security
- OAuth `state` tokens are no longer accepted as session tokens.
- pCloud network errors no longer include the access token in their message.
- Upload/download errors no longer return raw provider responses to the
  client; details are logged server-side.
- File and folder names are validated (no `/`, `\`, `.`/`..`, control
  characters, max 255 bytes), so a name can't escape its S3 key prefix.
- Go dependencies updated (x/net, grpc, otel) and the toolchain moved to the
  supported Go 1.26 line; frontend dependencies patched via `npm audit fix`.
- Frontend: react-router-dom 6 → 7 (open-redirect and ReDoS advisories) and
  Vite 5 → 6 (dev-server advisories, including esbuild's). `npm audit`
  reports no known vulnerabilities.

### Added
- **Reconnect** for an existing provider account whose authorization expired.
  It re-authorizes the same account, so files stored on it stay linked; the
  sign-in must be the same provider login.

### Fixed
- Box and OneDrive accounts no longer stop working after their refresh token
  rotates: refreshed tokens are now saved (encrypted) and access tokens are
  reused until they expire. Refreshes are serialized per account, so
  concurrent operations can't spend Box's single-use refresh token twice. An
  account whose authorization is revoked is marked "needs reconnection" and
  skipped for new uploads.
- OneDrive and pCloud uploads no longer overwrite an existing file with the
  same name in the account; they rename instead.
- Creating a folder or uploading into a parent that doesn't exist or isn't a
  folder now returns 400 (and nothing is sent to a provider).
- GitHub Release notes list the image tags that actually exist (`:1.2.3`,
  not `:v1.2.3`), and mention Docker Hub only when it is configured.
- Multi-arch release images build by cross-compiling instead of under QEMU
  emulation, which had made the arm64 publish exceed the 6-hour CI limit.

### Changed
- `main` is the only long-lived branch; the `dev` branch and `:dev` image are
  retired. See CONTRIBUTING.md for branch naming.
- The `:latest` image tag now moves only when a stable version is released;
  merges to `main` publish `:main` only, and pre-release tags (e.g.
  `v1.2.0-rc.1`) never move `:latest` or become the latest GitHub Release.
- CI now also runs gofmt, golangci-lint, the race detector, store-backed API
  tests, ESLint, and an arm64 image build on every pull request.

## [1.0.0] — 2026-06-06

First stable release. 🎉

### Storage providers
- Unified storage pool across **6 provider types**: Google Drive, Dropbox,
  OneDrive, Box, pCloud, and any **S3-compatible** store (Amazon S3, Backblaze
  B2, Wasabi, Cloudflare R2, MinIO, DigitalOcean Spaces).
- Connect **unlimited accounts** per provider — capacity grows as you add more.
- One-click OAuth **"Connect"** flow for the cloud providers, plus a manual
  credential form for S3. Credentials are verified live before saving.
- **Round-robin routing** with a configurable fill threshold; falls back to the
  account with the most free space when all are near full.

### File management
- Folders, **drag-and-drop upload**, search, grid/list views, rename, delete.
- **Stream-through** transfers (no server-side disk buffering) with live upload
  speed and download progress.
- In-app **preview** for images, PDF, video, audio, and text/code.
- File-type icons.

### Access control & sharing
- **RBAC** with built-in Admin and Viewer roles plus custom roles and granular
  privileges. Admin-managed users with forced first-login password change. No
  open sign-up; the first admin is seeded from the environment.
- **Scoped API keys** (file permissions only, never exceeding the owner) for
  programmatic upload/download.
- **Presigned share links** — public, expiring, direct-download URLs.

### Security
- Provider credentials are **AES-256-GCM encrypted at rest**.
- Auto-detects its public URL, so links and OAuth redirects work by IP, by DNS,
  or behind a reverse proxy with no configuration.
- CI: build/test, `govulncheck`, CodeQL, and Trivy container scanning.

### Deployment
- Single container (Go API + React SPA + SQLite). Multi-arch images
  (`linux/amd64`, `linux/arm64`) on GHCR and Docker Hub.

[1.0.0]: https://github.com/Kayamii/UniDisk/releases/tag/v1.0.0
