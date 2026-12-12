// Extracted from OpenClaw df38f10b9cf0c903f80bd5b285fc631561084ae6.
// MIT: LICENSE in this directory. Only pure parsing and its two record helpers.
import YAML from "yaml";

export type ParsedWikiMarkdown = {
  hasFrontmatter: boolean;
  frontmatter: Record<string, unknown>;
  body: string;
};
export const FRONTMATTER_PATTERN = /^---\r?\n([\s\S]*?)\r?\n---\r?\n?/;

export function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}
export function asNullableRecord(value: unknown): Record<string, unknown> | null {
  return isRecord(value) ? value : null;
}
export function parseWikiMarkdown(content: string): ParsedWikiMarkdown {
  const match = content.match(FRONTMATTER_PATTERN);
  if (!match) {
    return { hasFrontmatter: false, frontmatter: {}, body: content };
  }
  const frontmatter = match[1]!;
  const parsed = asNullableRecord(YAML.parse(frontmatter) as unknown);
  if (!parsed) {
    // Every writer spreads this value back into YAML. Reject non-mapping roots
    // so an edit cannot silently replace scalar or sequence frontmatter.
    throw new TypeError("Wiki frontmatter must be a YAML mapping");
  }
  return {
    hasFrontmatter: true,
    frontmatter: parsed,
    body: content.slice(match[0].length),
  };
}
