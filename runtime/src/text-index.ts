import { DatabaseSync } from 'node:sqlite'
import { mkdirSync, chmodSync } from 'node:fs'
import { dirname } from 'node:path'
import { extractKeywords, isQueryStopWordToken } from '../vendor/openclaw-query/query-expansion.ts'
import { parseWikiMarkdown } from '../vendor/openclaw-query/markdown.ts'
import { extractWikiLinks } from '../vendor/openclaw-query/markdown-links.ts'

export type IndexedDocument = { id: string; version: string; title: string; body: string; metadata: Record<string, unknown> }
type Hit = { id: string; version: string; title: string; content: string; offset: number; metadata: Record<string, unknown> }
const segmenter = new Intl.Segmenter('zh', { granularity: 'word' })
const words = (text: string) => [...segmenter.segment(text.normalize('NFC').toLowerCase())]
  .filter(part=>part.isWordLike).map(part=>part.segment)

// Disposable derivative. Each scope has its own FTS table: authorization is
// applied before BM25/candidate selection, not after a cross-project top K.
export class TextIndex {
  private readonly db: DatabaseSync
  constructor(path: string) {
    mkdirSync(dirname(path), { recursive: true, mode: 0o700 })
    this.db = new DatabaseSync(path)
    chmodSync(path, 0o600)
    this.db.exec(`PRAGMA journal_mode=WAL; CREATE TABLE IF NOT EXISTS documents(id TEXT PRIMARY KEY, version TEXT NOT NULL, title TEXT NOT NULL, metadata TEXT NOT NULL);`)
    if (Number(this.db.prepare('PRAGMA user_version').get()?.user_version) !== 3) this.db.exec('BEGIN; DROP TABLE IF EXISTS chunks; DROP TABLE IF EXISTS word_chunks; DROP TABLE IF EXISTS chunk_ids; DELETE FROM documents; PRAGMA user_version=3; COMMIT;')
    this.db.exec(`CREATE VIRTUAL TABLE IF NOT EXISTS chunks USING fts5(id UNINDEXED, version UNINDEXED, offset UNINDEXED, title, body, original UNINDEXED, tokenize='trigram');`)
    this.db.exec(`CREATE VIRTUAL TABLE IF NOT EXISTS word_chunks USING fts5(title, body, tokenize='unicode61');
      CREATE TABLE IF NOT EXISTS chunk_ids(rowid INTEGER PRIMARY KEY, id TEXT NOT NULL);
      CREATE INDEX IF NOT EXISTS chunk_document ON chunk_ids(id);`)
  }
  private removeChunks(id: string) {
    for (const row of this.db.prepare('SELECT rowid FROM chunk_ids WHERE id=?').all(id)) {
      this.db.prepare('DELETE FROM chunks WHERE rowid=?').run(row.rowid!)
      this.db.prepare('DELETE FROM word_chunks WHERE rowid=?').run(row.rowid!)
    }
    this.db.prepare('DELETE FROM chunk_ids WHERE id=?').run(id)
  }
  catalog() { return this.db.prepare('SELECT id, version FROM documents ORDER BY id').all() as {id:string;version:string}[] }
  put(document: IndexedDocument) {
    const existing = this.db.prepare('SELECT version FROM documents WHERE id=?').get(document.id)
    let metadata = document.metadata, aliases: string[] = []
    try {
      const parsed = parseWikiMarkdown(document.body)
      aliases = Array.isArray(parsed.frontmatter.aliases) ? parsed.frontmatter.aliases.filter((x): x is string => typeof x === 'string') : []
      metadata = { ...metadata, aliases, linkTargets: extractWikiLinks(parsed.body, String(metadata.path ?? document.id)) }
    } catch (error) { metadata = { ...metadata, parseError: String(error) } }
    if (existing?.version === document.version) {
      this.db.prepare('UPDATE documents SET metadata=? WHERE id=?').run(JSON.stringify(metadata), document.id)
      return
    }
    this.db.exec('BEGIN IMMEDIATE')
    try {
      if(existing)this.removeChunks(document.id)
      this.db.prepare('INSERT OR REPLACE INTO documents VALUES(?,?,?,?)').run(document.id, document.version, document.title, JSON.stringify(metadata))
      const insert = this.db.prepare('INSERT INTO chunks(id,version,offset,title,body,original) VALUES(?,?,?,?,?,?)')
      const insertWords = this.db.prepare('INSERT INTO word_chunks(rowid,title,body) VALUES(?,?,?)')
      const insertId = this.db.prepare('INSERT INTO chunk_ids(rowid,id) VALUES(?,?)')
      const title = [document.title, ...aliases].join('\n').normalize('NFC'), titleWords = words(title).join(' ')
      const chars = Array.from(document.body), chunkSize = 1800, stride = 1500
      let byteOffset = 0
      for (let i = 0; i < Math.max(chars.length, 1); i += stride) {
        const original = chars.slice(i, i + chunkSize).join('')
        const row = insert.run(document.id, document.version, byteOffset, title, original.normalize('NFC'), original)
        insertWords.run(row.lastInsertRowid, titleWords, words(original).join(' '))
        insertId.run(row.lastInsertRowid, document.id)
        byteOffset += Buffer.byteLength(chars.slice(i, i + stride).join(''))
      }
      this.db.exec('COMMIT')
    } catch (error) { this.db.exec('ROLLBACK'); throw error }
  }
  retain(ids: string[]) {
    const allowed = new Set(ids)
    this.db.exec('BEGIN IMMEDIATE')
    try { for (const row of this.catalog()) if (!allowed.has(row.id)) { this.removeChunks(row.id); this.db.prepare('DELETE FROM documents WHERE id=?').run(row.id) }; this.db.exec('COMMIT') }
    catch(error) { this.db.exec('ROLLBACK'); throw error }
  }
  search(query: string, limit = 10): Hit[] {
    limit = Math.min(100, Math.max(1, limit))
    const exact = this.db.prepare('SELECT chunks.* FROM chunk_ids JOIN chunks ON chunks.rowid=chunk_ids.rowid WHERE chunk_ids.id=? ORDER BY chunk_ids.rowid LIMIT 1').all(query.trim())
    const terms = [...new Set([query.trim().normalize('NFC').toLowerCase(), ...extractKeywords(query).filter(term => [...term].length >= 2)])].filter(Boolean).slice(0, 40)
    if (!terms.length) return []
    const queryWords = [...new Set(words(query).filter(term=>!isQueryStopWordToken(term)))].slice(0,40)
    const match = (terms: string[]) => terms.map(term=>'"'+term.replaceAll('"','""')+'"').join(' OR ')
    const ranked = queryWords.length ? this.db.prepare(`WITH ranked AS MATERIALIZED (
        SELECT rowid,bm25(word_chunks,1.5,1) AS rank FROM word_chunks WHERE word_chunks MATCH ?
      ), best AS (SELECT chunk_ids.id,ranked.rowid,min(rank) AS score FROM ranked JOIN chunk_ids ON chunk_ids.rowid=ranked.rowid
        GROUP BY chunk_ids.id ORDER BY score LIMIT ?)
      SELECT chunks.* FROM best JOIN chunks ON chunks.rowid=best.rowid ORDER BY best.score`).all(match(queryWords),limit*3) : []
    const long = terms.filter(term => [...term].length >= 3), short = terms.filter(term => [...term].length < 3)
    // Trigram/substring retain literal and short-word recall when native word
    // segmentation has no match. They no longer outrank all two-character words.
    const fallback = ranked.length < limit && long.length ? this.db.prepare('WITH ranked AS MATERIALIZED (SELECT rowid,*,bm25(chunks,0,0,0,1.5,1,0) AS rank FROM chunks WHERE chunks MATCH ?) SELECT *,min(rank) AS best FROM ranked GROUP BY id ORDER BY best LIMIT ?').all(match(long),limit*3) : []
    const score = short.map(() => '(5*(instr(lower(title),?)>0)+(instr(lower(body),?)>0))').join('+')
    const small = ranked.length + fallback.length < limit && short.length ? this.db.prepare(`WITH matches AS (SELECT rowid,*,${score} AS score FROM chunks) SELECT *,max(score) AS best FROM matches WHERE score>0 GROUP BY id ORDER BY best DESC LIMIT ?`).all(...short.flatMap(term => [term,term]), limit * 3) : []
    const seen = new Set<string>(), result: Hit[] = []
    for (const row of [...exact, ...ranked, ...fallback, ...small]) {
      const id = String(row.id); if (seen.has(id)) continue; seen.add(id)
      const meta = this.db.prepare('SELECT title,metadata FROM documents WHERE id=?').get(id)
      const body = String(row.original), lower = body.toLowerCase(), positions = terms.map(term => lower.indexOf(term)).filter(at => at >= 0)
      let start = Math.max(0, (positions.length ? Math.min(...positions) : 0)-150)
      if (start && /[\uDC00-\uDFFF]/.test(body[start]!)) start--
      result.push({ id, version: String(row.version), title: String(meta!.title), content: body.slice(start,start+900), offset: Number(row.offset) + Buffer.byteLength(body.slice(0,start)), metadata: JSON.parse(String(meta!.metadata)) })
      if (result.length >= limit) break
    }
    return result
  }
  close() { this.db.close() }
}
