# Security Policy

## Reporting a vulnerability

Please **do not** open a public issue for security vulnerabilities.

Instead, report them privately via GitHub's
[private vulnerability reporting](https://docs.github.com/en/code-security/security-advisories/guidance-on-reporting-and-writing-information-about-vulnerabilities/privately-reporting-a-security-vulnerability)
(the **Security** tab → **Report a vulnerability**), or by email to the address
listed on the maintainer's GitHub profile.

You'll receive an acknowledgement as soon as possible, and we'll work with you
on a fix and coordinated disclosure.

## Deployment hardening

UniDisk serves plain HTTP and is designed to run behind a TLS-terminating
reverse proxy. When exposing an instance publicly:

- Put it behind HTTPS (Caddy, Nginx, Traefik, or Cloudflare).
- Set a strong `UNIDISK_JWT_SECRET` and `UNIDISK_ADMIN_PASSWORD`.
- Keep provider OAuth secrets in a `.env` file (never commit them).
- Restrict who can reach the admin/management routes via your network setup.
- Behind a reverse proxy, set `UNIDISK_TRUSTED_PROXIES` to the proxy's own
  address and publish UniDisk's port on `127.0.0.1` only (or not at all).
  Without it, every client behind the proxy shares one sign-in limit, so
  anyone could lock all users out; UniDisk logs a warning when it sees
  `X-Forwarded-For` from a private address while no proxy is trusted. Don't
  trust wide ranges: any host inside one can claim any client address.

Repeated failed password checks are throttled:

- **Sign-in:** after 5 failures for one account from one client, or 30 from
  one client across accounts, within 15 minutes, further attempts get
  `429 Too Many Requests` with `Retry-After` until the window ends — even
  with the right password. A client is an IPv4 address or an IPv6 /64.
- **Change password:** 5 wrong current passwords per user in 15 minutes,
  from any address.
- The window starts at a key's first failure, so up to about twice the limit
  can happen around a window boundary.
- Counters live in memory (up to 100,000 keys; beyond that new clients are
  not counted until old entries expire, and a warning is logged) and reset
  when UniDisk restarts.

## What UniDisk stores

UniDisk stores only **metadata and orchestration state** (users, roles, file
listings, and encrypted-at-rest provider credentials). Your file contents
remain in your connected storage providers.
