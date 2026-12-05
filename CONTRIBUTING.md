# Contributing to ownbook

Thanks for taking an interest in **ownbook**! Bug reports, MCP tool ideas, Grok
integrations, UI polish, and pull requests are all welcome.

## Development setup

Prerequisites:

- Go 1.25+
- Node.js 22+ and npm
- [Task](https://taskfile.dev/) (optional, wraps the standard `npm` and `go` commands)

```bash
git clone https://github.com/uzqw/ownbook.git
cd ownbook
task setup
task dev
```

Or run the frontend and backend manually:

```bash
npm ci
npm run dev
# in another terminal:
cd backend && go run ./cmd/ebook-pocketbase serve --http=127.0.0.1:8090 --dir=../.local/pb_data
```

## Verification before opening a PR

Please make sure all local checks pass before submitting a pull request:

```bash
npm run format:check
npm run lint
npm run typecheck
npm test
npm run build
cd backend && go vet ./... && go test ./...
```

Or run `task check` if you have Task installed.

## Pull request guidelines

- Keep PRs focused on a single bug fix or feature.
- Add or update unit tests (Vitest for frontend, `go test` for backend) for new behavior.
- Never commit secrets, `.env` files, or copyrighted ebook files.
- Follow the existing Conventional Commit style (`feat:`, `fix:`, `docs:`, `chore:`).
