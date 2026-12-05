import { xai } from '@ai-sdk/xai'
import { generateText } from 'ai'

const prompt =
  process.argv.slice(2).join(' ').trim() ||
  'List my books in ownbook, check my reading progress, and summarize my latest notes.'

const mcpUrl = process.env.OWNBOOK_MCP_URL
const mcpToken = process.env.OWNBOOK_MCP_TOKEN
const modelName = process.env.XAI_MODEL || 'grok-4.7'

if (!process.env.XAI_API_KEY || !mcpUrl || !mcpToken) {
  console.error('Set XAI_API_KEY, OWNBOOK_MCP_URL, and OWNBOOK_MCP_TOKEN before running.')
  process.exit(1)
}

const result = await generateText({
  model: xai(modelName),
  prompt,
  tools: {
    ownbook: xai.tools.mcpServer({
      serverUrl: mcpUrl,
      serverLabel: 'ownbook',
      serverDescription: 'Self-hosted ebook library with TOC, search, bookmarks, and notes.',
      authorization: `Bearer ${mcpToken}`,
    }),
  },
})

console.log(result.text)
