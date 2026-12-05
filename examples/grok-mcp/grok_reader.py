#!/usr/bin/env python3
"""Query your ownbook library with xAI Grok Remote MCP."""

import os
import sys
from openai import OpenAI


def main() -> None:
    prompt = (
        " ".join(sys.argv[1:]).strip()
        or "List my books in ownbook, inspect the table of contents of the first book, and summarize its opening chapter with page citations."
    )

    api_key = os.environ["XAI_API_KEY"]
    mcp_url = os.environ["OWNBOOK_MCP_URL"]
    mcp_token = os.environ["OWNBOOK_MCP_TOKEN"]
    model = os.environ.get("XAI_MODEL", "grok-4.7")

    client = OpenAI(
        api_key=api_key,
        base_url=os.environ.get("XAI_API_BASE", "https://api.x.ai/v1"),
    )

    response = client.responses.create(
        model=model,
        input=prompt,
        tools=[
            {
                "type": "mcp",
                "server_label": "ownbook",
                "server_description": "Personal ebook library, TOC, page text, search, bookmarks, and notes.",
                "server_url": mcp_url,
                "authorization": f"Bearer {mcp_token}",
            }
        ],
    )
    print(response.output_text)


if __name__ == "__main__":
    main()
