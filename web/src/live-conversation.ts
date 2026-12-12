import type { ComponentProps } from "react";
import type { SessionTranscript } from "./Superagent";
import type { Message } from "./product";
import { request } from "./api";

export type Session = ComponentProps<typeof SessionTranscript>["session"];
export type ChannelReply = { id: string; text: string; kind: string; ticketId?: string; createdAt: string; inputId?: string };
export type GroupTask = { id: string; title: string; status: string; summary?: string; createdAt: string; participants?: string[] };
export type Discussion = { messages: Message[]; next: number; replies: ChannelReply[]; repliesStatus: string; taskUpdates?: GroupTask[] };
type DiscussionPage = Partial<Discussion> & { messages: Message[]; next: number; hasMore: boolean; updates?: Message[] };

export function latestTurn(events: Session["events"]) {
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i];
    if (event.type === "session/end-seed") return;
    if (event.type === "turn/start" || event.type === "turn/end") return event;
  }
}

export async function loadDiscussion(base: string, signal: AbortSignal, previous?: Discussion): Promise<Discussion> {
  const messages = new Map((previous?.messages || []).map(message => [message.id, message]));
  // Processed receipts are immutable. Failed inputs may still be retried from
  // another tab, so keep refreshing those along with other unresolved inputs.
  const pending = [...messages.values()].filter(message => message.effect !== "discussion_only" && !["processed", "withdrawn"].includes(message.runtimeDelivery?.state || ""));
  let next = previous?.next || 0, more = true, first = true, refreshOffset = 0;
  let replies = previous?.replies || [], repliesStatus = previous?.repliesStatus || "";
  let taskUpdates = previous?.taskUpdates || [];
  while ((more || refreshOffset < pending.length) && !signal.aborted) {
    const query = new URLSearchParams({ after: String(next), limit: "200", replies: String(first) });
    for (const message of pending.slice(refreshOffset, refreshOffset + 100)) query.append("refresh", message.id);
    refreshOffset += 100;
    const page = await request<DiscussionPage>(`${base}/messages?${query}`, { signal });
    for (const message of [...page.messages, ...(page.updates || [])]) messages.set(message.id, message);
    if (first) {
      repliesStatus = page.repliesStatus || "";
      // A transient runtime read failure does not revoke a previously read
      // conversation. The HTTP resource clears its data on 401/403/404.
      if (repliesStatus !== "unavailable") replies = page.replies || [];
      taskUpdates = page.taskUpdates || [];
    }
    if (page.hasMore && page.next <= next) throw new Error("讨论分页游标未前进，请重试。");
    next = page.next;
    more = page.hasMore;
    first = false;
  }
  signal.throwIfAborted();
  // The server scopes web deliveries to this conversation. Match modern
  // replies only after draining all pages. Legacy direct threads lack inputId.
  const inputs = new Set([...messages.values()].filter(m => m.effect === "router").map(m => m.inputId));
  const delivered = new Map<string, ChannelReply>();
  for (const reply of replies) {
    if (reply.inputId && !inputs.has(reply.inputId)) continue;
    delivered.set(reply.id, reply);
  }
  return { messages: [...messages.values()].sort((a, b) => a.sequence - b.sequence), next, replies: [...delivered.values()], repliesStatus, taskUpdates };
}

export async function loadSession(endpoint: string, signal: AbortSignal, previous?: Session): Promise<Session> {
  let result = previous, after = previous?.nextAfter ?? -1;
  do {
    const value = await request<Session>(`${endpoint}?after=${after}&limit=100`, { signal });
    if (result && value.sessionId !== result.sessionId) { result = undefined; after = -1; continue; }
    const next = value.nextAfter ?? value.events.at(-1)?.seq ?? after;
    if (value.hasMore && next <= after) throw new Error("会话分页游标未前进，请重试。");
    result = { ...value, nextAfter: next,
      events: [...new Map([...(result?.events || []), ...(value.events || [])].map(event => [event.seq, event])).values()],
      facts: [...new Map([...(result?.facts || []), ...(value.facts || [])].map(fact => [fact.callId, fact])).values()] };
    after = next;
    if (!value.hasMore) return result;
  } while (!signal.aborted);
  throw signal.reason;
}
