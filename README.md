# ownbook

[![CI](https://github.com/uzqw/ownbook/actions/workflows/ci.yml/badge.svg)](https://github.com/uzqw/ownbook/actions/workflows/ci.yml)
[![Live Demo](https://img.shields.io/badge/demo-ownbook.app-0f7643?logo=vercel&logoColor=white)](https://ownbook.app)
[![Docker Multi-Arch](https://img.shields.io/badge/docker-amd64%20%7C%20arm64-2496ED?logo=docker&logoColor=white)](https://hub.docker.com/r/uzqw/ownbook)
[![MCP](https://img.shields.io/badge/MCP-Streamable%20HTTP-0f7643)](https://modelcontextprotocol.io)
[![xAI Grok Ready](https://img.shields.io/badge/xAI-Grok%20Remote%20MCP%20%2B%20Ask%20Grok-111111)](https://docs.x.ai)
[![License: AGPL v3](https://img.shields.io/badge/License-AGPL%20v3-blue.svg)](LICENSE)

**A self-hosted ebook reader built for AI — native xAI Grok integration + embedded MCP server.**

> **Live Demo:** <https://ownbook.app> — click **Continue as Guest (Try Demo)** to jump straight into preloaded public-domain classics, or register your own account. Remote MCP endpoint: `https://ownbook.app/mcp`.

Upload PDF, EPUB, and MOBI books, read them in the browser across any device with synced
progress and notes, ask **Grok** questions grounded in the page you are reading, and let
**Grok Remote MCP**, Cursor, Claude, or any MCP client browse your library, quote chapters,
and save study notes directly through the built-in stateless Streamable HTTP MCP server.

![Library](docs/screenshots/v2-library.png)

<img src="docs/screenshots/good-reader.png" width="700" />

<p>
  <img src="docs/screenshots/v2-m-library.png" width="280" />
  <img src="docs/screenshots/m-dark-reader.png" width="280" />
</p>

## Quick Start (One Command)

Multi-arch Docker image (`linux/amd64` and `linux/arm64`):

```bash
docker run -d \
  --name ownbook \
  --restart unless-stopped \
  -p 18094:18093 \
  -v ownbook-data:/app/pb_data \
  -e XAI_API_KEY="${XAI_API_KEY:-}" \
  uzqw/ownbook:latest
```

Open <http://127.0.0.1:18094> — first-run bootstrap creates the PocketBase schema and a
demo account automatically (`demo@e.co` / `demo1234`). Change default credentials before
exposing the service publicly.

## Why ownbook?

- **Single container, zero external DB**: One Go binary + embedded PocketBase SQLite +
  Vue 3 frontend. No sidecars, no separate PostgreSQL/Redis.
- **Built-in "Ask Grok" reading companion**: Summarize the current page, unpack tricky
  concepts with page citations (`[p.N]`), generate study questions, and save answers
  straight to your reading notes — with **per-account xAI API keys** (isolated per user)
  and optional server fallback.
- **Native Remote MCP Server (`/mcp`)**: Stateless Streamable HTTP MCP embedded inside
  the same binary, secured with revocable long-lived personal tokens (`obk_...`) — ready
  out of the box for **xAI Grok Remote MCP**, Cursor, Claude Desktop, and custom agents.
- **Zero extra dev tooling**: Native Go CLI (`ownbook-ctl`) and native Go container
  entrypoint (`ownbook-entrypoint`) — no `task`, no shell scripts, minimal dependencies.
- **English-first with instant language switch**: Defaults to English (`EN / 中文` toggle
  in the UI) plus optional one-click Guest login (`GUEST_LOGIN_ENABLED=true`).

⭐ If this is useful, a star helps others find it.

## Architecture

```mermaid
flowchart LR
  Browser["Browser (Vue 3 Reader + Ask Grok UI)"] -->|HTTP / REST| Server["ownbook (Single Go + PocketBase Binary)"]
  Grok["xAI Grok API / Remote MCP"] <-->|"POST /mcp (Stateless Streamable HTTP)"| Server
  MCPClients["Cursor / Claude / Any MCP Client"] <-->|"POST /mcp (Bearer obk_...)"| Server
  Server -->|Ask Grok Chat| XAI["api.x.ai/v1/chat/completions"]
  Server --> DB["Embedded SQLite + Book Files (/app/pb_data)"]
```

## Ask Grok (In-Reader Companion)

Open any book and click **Ask Grok** in the reader toolbar:

- Grounded automatically in the pages around your current reading position plus the active
  chapter title and any highlighted text.
- One-click prompts (**Summarize page**, **Explain key concepts**, **Study questions**) or
  free-form multi-turn Q&A with `[p.N]` page citations.
- One-click **Save to notes** to turn any Grok explanation into a permanent page note.

Configure per-account in **AI & MCP** (recommended — each user saves their own private xAI
API key, model, and base URL), or optionally set a server-level fallback via environment
variables:

```bash
XAI_API_KEY=xai-...
XAI_API_BASE=https://api.x.ai/v1
XAI_MODEL=grok-4.7
```

## Embedded MCP Server (Grok Remote MCP Ready)

`ownbook` exposes a **stateless Streamable HTTP** [Model Context Protocol](https://modelcontextprotocol.io)
server at `<base-url>/mcp` inside the same PocketBase process.

### 1. Create a personal MCP token

Sign in to `ownbook`, open **AI & MCP** in the sidebar, and click **Generate token**.
You will receive a revocable long-lived bearer token (`obk_...`) scoped strictly to your
account. (Standard 5-day PocketBase auth tokens remain supported as well.)

### 2. Connect with xAI Grok Remote MCP

Full runnable scripts live in [examples/grok-mcp/](examples/grok-mcp/README.md).

**Python (xAI OpenAI-compatible Responses API):**

```python
import os
from openai import OpenAI

client = OpenAI(
    api_key=os.environ["XAI_API_KEY"],
    base_url="https://api.x.ai/v1",
)

response = client.responses.create(
    model="grok-4.7",
    input="List my books in ownbook and summarize chapter 1 of the most recent one.",
    tools=[
        {
            "type": "mcp",
            "server_label": "ownbook",
            "server_url": "https://books.example.com/mcp",
            "authorization": f"Bearer {os.environ['OWNBOOK_MCP_TOKEN']}",
        }
    ],
)
print(response.output_text)
```

**TypeScript (Vercel AI SDK + `@ai-sdk/xai`):**

```typescript
import { xai } from '@ai-sdk/xai'
import { generateText } from 'ai'

const result = await generateText({
  model: xai('grok-4.7'),
  prompt: 'Check my reading progress and synthesize my latest notes.',
  tools: {
    ownbook: xai.tools.mcpServer({
      serverUrl: 'https://books.example.com/mcp',
      serverLabel: 'ownbook',
      authorization: `Bearer ${process.env.OWNBOOK_MCP_TOKEN}`,
    }),
  },
})
```

### 3. Connect with Cursor / Claude Desktop / Any MCP Client

```json
{
  "mcpServers": {
    "ownbook": {
      "url": "https://books.example.com/mcp",
      "headers": {
        "Authorization": "Bearer obk_your_personal_token"
      }
    }
  }
}
```

### Available MCP Tools

Every tool enforces per-user ownership isolation so one account can never access another
account's library or notes.

| Tool                   | Arguments                                           | Returns                                                          |
| ---------------------- | --------------------------------------------------- | ---------------------------------------------------------------- |
| `list_books`           | —                                                   | Books with `id`, `title`, `author`, `page_count`, `parse_status` |
| `get_toc`              | `book_id`                                           | TOC tree: `title`, `page`, `level`, `children`                   |
| `get_section_text`     | `book_id`, `section_title`, `start_page` (optional) | Section text (~10 pages/call) plus `next_page` cursor            |
| `get_pages`            | `book_id`, `from_page`, `to_page`                   | Text for an explicit page range (`--- p.N ---` separators)       |
| `search_in_book`       | `book_id`, `query`                                  | Case-insensitive matching `page_number` and line snippets        |
| `list_notes`           | `book_id` (optional)                                | Your saved reading notes across the library or for one book      |
| `create_note`          | `book_id`, `page_number`, `content`                 | Saves a new note directly onto a page in your library            |
| `list_bookmarks`       | `book_id` (optional)                                | Your bookmarks with `page_number`, `title`, and `note`           |
| `get_reading_progress` | `book_id` (optional)                                | Current page, completion ratio, and reading duration             |

Quick smoke test with `curl` (no session state required):

```bash
curl -s -X POST http://127.0.0.1:18094/mcp \
  -H "Authorization: Bearer $OWNBOOK_MCP_TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

## Deployment

### Upgrade Docker container without losing data

```bash
docker pull uzqw/ownbook:latest
docker rm -f ownbook
docker run -d --name ownbook --restart unless-stopped \
  -p 18094:18093 -v ownbook-data:/app/pb_data \
  -e XAI_API_KEY="${XAI_API_KEY:-}" \
  uzqw/ownbook:latest
```

### Build from source (Docker Compose)

```bash
git clone https://github.com/uzqw/ownbook.git
cd ownbook
make deploy
```

This creates `.env` from `.env.example` if missing, builds the image locally, and serves
the app at <http://127.0.0.1:18094> (override with `DOCKER_HOST_PORT`). Review generated
credentials in `.env` before exposing publicly.

For reverse-proxy HTTPS / internal Caddy / observability overlays or custom build mirrors,
see [docs/platform-deployment.md](docs/platform-deployment.md).

## Roadmap

Planned milestones powered by the Grok & MCP ecosystem:

- [x] Single-container Go + PocketBase + Vue 3 reader (PDF / EPUB / MOBI)
- [x] Multi-arch Docker builds (`linux/amd64` + `linux/arm64`)
- [x] Stateless Streamable HTTP MCP server + revocable personal API tokens (`obk_...`)
- [x] Built-in **Ask Grok** reading companion + read/write notes via MCP
- [ ] Streaming SSE responses & cross-book semantic search / RAG via Grok embeddings
- [ ] Multimodal PDF figure & diagram explanation using Grok Vision on extracted illustrations
- [ ] Spaced-repetition flashcards exported from highlights & notes
- [ ] OPDS feed support for e-ink & mobile native readers

## Development

Requirements: **Go 1.25+** and **Node.js 22+** only (no `task` runner or extra script tooling).
All developer and ops commands are implemented natively in Go under `backend/cmd/ownbook-ctl`
and exposed via `Makefile`:

```bash
make setup       # install locked frontend and Go dependencies
make dev         # run the Vite frontend and Go PocketBase backend
make check       # format, lint, typecheck, unit tests, build, and config validation
```

Or invoke the native Go CLI directly without `make`:

```bash
cd backend && go run ./cmd/ownbook-ctl check
```

Default accounts created on first startup (and optional one-click Guest login controlled by
`GUEST_LOGIN_ENABLED=true`):

```text
User:  demo@e.co  / demo1234
Admin: admin@e.co / admin123
```

## Repository layout

```text
src/                              Vue 3 + TypeScript + Tailwind frontend (English default)
backend/cmd/ebook-pocketbase      Go PocketBase server, parsers, Ask Grok API, and MCP server
backend/cmd/ownbook-ctl           Native Go developer, test, config-validation, and deploy CLI
backend/cmd/ownbook-entrypoint    Native static Go container entrypoint (no shell scripts)
examples/grok-mcp/                Runnable Python & Node.js xAI Grok Remote MCP examples
fonts/                            Bundled CJK fallback font for consistent EPUB rendering
docs/                             Screenshots and platform deployment notes
```

## Contributing & Security

See [CONTRIBUTING.md](CONTRIBUTING.md) and [SECURITY.md](SECURITY.md). Licensed under
[AGPL-3.0](LICENSE).
