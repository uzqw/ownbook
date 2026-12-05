# Grok + ownbook Remote MCP Examples

These examples connect **xAI Grok** directly to your self-hosted **ownbook** instance via
xAI's native **Remote MCP Tools** (Streamable HTTP).

## Prerequisites

1. A running `ownbook` instance reachable over HTTPS (e.g. `https://books.example.com/mcp`).
2. A personal MCP access token (`obk_...`) generated from **ownbook -> AI & MCP**.
3. An xAI API key (`XAI_API_KEY`) from <https://console.x.ai/>.

## Python (xAI OpenAI-compatible Responses API)

```bash
pip install openai
export XAI_API_KEY="xai-..."
export OWNBOOK_MCP_URL="https://books.example.com/mcp"
export OWNBOOK_MCP_TOKEN="obk_..."

python grok_reader.py "List my books and summarize chapter 1 of the most recent one."
```

## Node.js / TypeScript (Vercel AI SDK + `@ai-sdk/xai`)

```bash
npm install ai @ai-sdk/xai
export XAI_API_KEY="xai-..."
export OWNBOOK_MCP_URL="https://books.example.com/mcp"
export OWNBOOK_MCP_TOKEN="obk_..."

node grok_reader.mjs "Review my recent reading progress and suggest what to read next."
```
