# Contributing to ownbook

Thanks for taking an interest in **ownbook**! Bug reports, MCP tool ideas, Grok
integrations, UI polish, and pull requests are all welcome.

## Development setup

Prerequisites (minimal native toolchain):

- Go 1.25+
- Node.js 22+ and npm

```bash
git clone https://github.com/uzqw/ownbook.git
cd ownbook
make setup
make dev
```

Or run the native Go CLI directly without `make`:

```bash
cd backend
go run ./cmd/ownbook-ctl setup
go run ./cmd/ownbook-ctl dev
```

## Verification before opening a PR

Run the full check suite (formatting, ESLint, `vue-tsc`, Vitest, `go vet`, `go test`,
builds, and Compose/manifest validation):

```bash
make check
# or:
cd backend && go run ./cmd/ownbook-ctl check
```

## Pull request guidelines

- Keep PRs focused on a single bug fix or feature.
- Add or update unit tests (Vitest for frontend, `go test` for backend) for new behavior.
- Never commit secrets, `.env` files, or copyrighted ebook files.
- Follow the existing Conventional Commit style (`feat:`, `fix:`, `docs:`, `chore:`).
