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
- **Public links with a password:** 5 wrong ones per client and link, 30 per
  client, and 100 per link from everywhere. So many clients together can keep
  others from entering a link's password until the window ends; whoever
  entered it already isn't affected. The same goes for upload requests.
- **Upload requests:** one client can start 600 files in 15 minutes, and have 10
  unfinished ones for a request.
- The window starts at a key's first failure, so up to about twice the limit
  can happen around a window boundary.
- Counters live in memory (up to 100,000 keys; beyond that new clients are
  not counted until old entries expire, and a warning is logged) and reset
  when UniDisk restarts.

## What can be reached without an account

- Signing in, the health check, and the app's own files.
- `/s/{token}`: [public links](README.md#public-links). The token is 128 random
  bits, and whoever has the address can use it unless the link has a password, so
  send that another way. The pages run no scripts, can't be framed, and tell
  browsers not to pass the address on.
- `/u/{token}`: [upload requests](README.md#upload-requests), with a token like that.
  Whoever has the address can send files, within the request's limits, and can't
  see or change what's there. The page runs one script of ours, which its Content
  Security Policy names by its hash. Files wait for review unless that was turned
  off. UniDisk doesn't look for malware: treat what strangers send with care.
- `/api/stream/{token}` and `/api/zip/{token}`: addresses that a signed-in user
  asked for, for one item and a limited time.

Names and email addresses given with a file are what the sender typed; nobody
checked them. Uses of a link are kept for 90 days with a keyed hash of the visitor's address,
different for each link, not the address itself. Your reverse proxy may log more.

## What UniDisk stores

UniDisk stores only **metadata and orchestration state** (users, roles, file
listings, and encrypted-at-rest provider credentials). Your file contents
remain in your connected storage providers.
