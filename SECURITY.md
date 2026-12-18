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
- Behind a reverse proxy, set `UNIDISK_TRUSTED_PROXIES` to the proxy's
  address or network so failed sign-ins are throttled per real client.

Repeated failed password checks are throttled: after 5 failures for one
account from one client, or 30 from one client across accounts, within 15
minutes, further attempts (sign-in or change password) get `429 Too Many
Requests` with `Retry-After` until the window ends — even with the right
password. The counters live in memory and reset when UniDisk restarts.

## What UniDisk stores

UniDisk stores only **metadata and orchestration state** (users, roles, file
listings, and encrypted-at-rest provider credentials). Your file contents
remain in your connected storage providers.
