export type MentionRange = { start: number; end: number; id: string };

// Text shown as code, links and email addresses is not a notification target.
function mentionText(text: string) {
  return text.replace(/```[\s\S]*?(?:```|$)|`[^`\n]*(?:`|$)|(?:https?:\/\/|mailto:)[^\s<>]+/g, value => " ".repeat(value.length));
}
function startsMention(text: string, index: number) {
  return index === 0 || !/[A-Za-z0-9_.%+/@\\-]/.test(text[index - 1]);
}
function endsMention(text: string, index: number) {
  return index === text.length || /[\s,，。.!！?？:：;；、)）\]】}]/.test(text[index]);
}
export function mentionRanges(text: string, members: string[]): MentionRange[] {
  const masked = mentionText(text), names = [...new Set(members)].sort((a, b) => b.length - a.length);
  const ranges: MentionRange[] = [];
  for (let start = masked.indexOf("@"); start >= 0; start = masked.indexOf("@", start + 1)) {
    if (!startsMention(masked, start)) continue;
    const id = names.find(name => masked.startsWith(name, start + 1) && endsMention(masked, start + name.length + 1));
    if (id) ranges.push({ start, end: start + id.length + 1, id });
  }
  return ranges;
}
export function readMentions(text: string, members: string[]) {
  const found = mentionRanges(text, [...members, "全体成员", "all"]);
  return { ids: [...new Set(found.filter(value => members.includes(value.id)).map(value => value.id))],
    all: found.some(value => value.id === "全体成员" || value.id === "all" && !members.includes("all")) };
}
export function activeMention(text: string, caret: number) {
  const prefix = mentionText(text.slice(0, caret));
  const start = prefix.lastIndexOf("@");
  if (start < 0 || !startsMention(prefix, start)) return undefined;
  const query = text.slice(start + 1, caret);
  if (query.length > 80 || /[\n\r@,，。!！?？:：;；、]/.test(query) || /\s$/.test(query)) return undefined;
  return { start, query };
}
