# Security Policy

## Supported versions

Security fixes are applied to the latest `main` branch and the most recent tagged
Docker image (`uzqw/ownbook:latest`).

## Reporting a vulnerability

If you discover a security issue — especially involving authentication, MCP token
scoping, cross-user book access, or file upload handling — please **do not** open a
public GitHub issue.

Instead, report it privately via GitHub Security Advisories on this repository, or
contact the maintainer directly with:

- A clear description of the vulnerability and impact
- Minimal steps to reproduce
- Any suggested mitigation if known

We will acknowledge receipt promptly and work on a fix before public disclosure.

## Hardening checklist for self-hosters

- Always replace the default demo and superuser credentials (`APP_USER_PASSWORD`,
  `PB_SUPERUSER_PASSWORD`) before exposing `ownbook` beyond `127.0.0.1`.
- Serve `ownbook` behind TLS (Caddy, Nginx, Traefik, or Cloudflare Tunnel) when
  connecting remote MCP clients such as xAI Grok Remote MCP.
- Prefer revocable personal MCP tokens (`obk_...`) created in **AI & MCP** over
  reusing your account login password in scripts.
