import type { SessionEvent } from '@deepseek-ai/dsh-session'

export type IMSource = { requestId: string; channel: 'im' | 'web'; purpose: string; text?: string; projectId?: string; ticketId?: string; summary?: string; threadId?:string; success?:boolean }
export type IMReply = { seq: number; requestId: string; purpose: string; text: string; projectId?: string; ticketId?: string; threadId?:string; success?: boolean }
export type IMProjection = { cursor: number; human?: IMSource; answer?: string }

// Only actual consumed inputs select the answer destination. A project result
// retains its own source and never inherits the last unrelated Web/IM input.
// Ordinary assistant paragraphs are held until the turn completes.
export function projectIMEvent(state: IMProjection, event: SessionEvent, source: (id: string) => IMSource | undefined): IMReply[] {
  state.cursor = event.seq
  if (event.type === 'turn/start') { state.human = undefined; state.answer = undefined }
  if (event.type === 'user/message') {
    const input = source(event.data.id)
    if (!input) return []
    if (input.purpose === 'answer' && !input.projectId) { state.human = input; state.answer = undefined; return [] }
    if(input.projectId&&state.human?.requestId===input.requestId){state.human=undefined;state.answer=undefined}
    if (input.channel === 'im' && input.text && input.purpose !== 'acknowledgement' && input.purpose !== 'plan') {
      return [{ seq: event.seq, requestId: input.requestId, purpose: input.purpose, text: input.summary || input.text, projectId: input.projectId, ticketId: input.ticketId, threadId:input.threadId, success:input.success }]
    }
  }
  if (event.type === 'assistant/message') {
    state.answer = event.data.interrupted || event.data.message.content.some(b => b.type === 'tool-call') ? undefined : event.data.message.content.flatMap(b => b.type === 'text' ? [b.text] : []).join('\n')
  }
  if (event.type === 'turn/end') {
    const input = state.human, text = state.answer
    state.human = undefined; state.answer = undefined
    if (input?.channel === 'im' && event.data.reason.kind === 'completed' && text?.trim()) return [{seq:event.seq,requestId:input.requestId,purpose:'answer',text,success:true}]
    if (input?.channel === 'im' && event.data.reason.kind === 'error') return [{seq:event.seq,requestId:input.requestId,purpose:'failure',text:'本次回答未完成，输入和已有过程已保留。请查看详情后继续。'}]
  }
  return []
}
