# Pinned OpenClaw query and Markdown helpers

Source: https://github.com/openclaw/openclaw/tree/df38f10b9cf0c903f80bd5b285fc631561084ae6
Read: 2026-11-06. MIT license retained in LICENSE.

`query-expansion.ts` comes from `packages/memory-host-sdk/src/host/query-expansion.ts`;
`string-coerce.ts` comes from `packages/normalization-core/src/string-coerce.ts`.
Only the import path was changed. Relay uses the original Unicode/CJK keyword
extraction with SQLite FTS5. This does not install the OpenClaw host or claim
that its Wiki or our retrieval quality has been verified for every corpus.

`markdown.ts` extracts `ParsedWikiMarkdown`, `FRONTMATTER_PATTERN` and
`parseWikiMarkdown` from `extensions/memory-wiki/src/markdown.ts`, plus its
`isRecord`/`asNullableRecord` dependencies from
`packages/normalization-core/src/record-coerce.ts`. `markdown-links.ts` is the
original complete `extensions/memory-wiki/src/markdown-links.ts` module. YAML
and `mdast-util-from-markdown@2.0.2` are used directly. Applicable mapping-root
and code/link cases are retained in `test/wiki-markdown.test.ts` using Node's
test runner. Relay's localized citation edits are outside the vendored code;
no OpenClaw page rewriter or host is included.
