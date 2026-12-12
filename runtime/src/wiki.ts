import { z } from 'zod'
import type { Platform } from './platform.ts'
import { tool, type Tool } from '../vendor/superagent/src/app/tools/tool.ts'

// The project Wiki is a git directory of Markdown on one node. An agent
// working on that node reads and edits the files with its ordinary tools;
// these three are for finding out where it is and for reading it from
// anywhere else. The project is fixed by the host, never by model arguments.
export function wikiTools(platform: Platform | undefined, projectId: string): Tool[] {
  if (!platform) return []
  const base = `/v1/wiki/${encodeURIComponent(projectId)}`
  return [
    tool({ name: 'relay_wiki_info', description: 'Whether this project has a Wiki, the node and directory it lives in, and the rules for reading and maintaining it. Call once before using the Wiki.',
      schema: z.object({}).strict(),
      execute: (_args, signal) => platform.request(`${base}/info`, signal) }),
    tool({ name: 'relay_wiki_search', description: 'Find Wiki pages that contain the words of the query (case-insensitive substring match; works for Chinese). Returns page paths with the best matching line.',
      schema: z.object({ query: z.string().min(1).max(500), limit: z.number().int().min(1).max(50).default(20) }).strict(),
      execute: (args, signal) => platform.request(`${base}/search?${new URLSearchParams({ query: args.query, limit: String(args.limit) })}`, signal) }),
    tool({ name: 'relay_wiki_read', description: 'Read one Wiki page by its path, for example index.md.',
      schema: z.object({ path: z.string().min(1).max(500) }).strict(),
      execute: (args, signal) => platform.request(`${base}/read?${new URLSearchParams({ path: args.path })}`, signal) }),
  ]
}
