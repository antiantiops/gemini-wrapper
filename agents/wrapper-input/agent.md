---
name: wrapper-input
description: Minimal plain input agent with MCP inheritance for reading prompt chunks.
mainAgent: true
subagent: false
inheritMcp: true
excludeDefaultComponents: true
---

# Instructions

Load every prompt chunk via the provided `read_chunk` tool only, then answer the request in the requested format.
