import { AsyncLocalStorage } from 'node:async_hooks'
import type { Context } from '@deepseek-ai/cordis'
import type { SessionId } from '@deepseek-ai/dsh-session'
import type { SessionSelectModelRequest } from '@deepseek-ai/dsh-api-session-controller'
import '@deepseek-ai/dsh-agent-default-model'
import { RelayError } from './contracts.ts'

export class SessionModels {
  private readonly scoped = new AsyncLocalStorage<boolean>()
  private readonly restore: () => void
  constructor(private readonly ctx: Context) {
    const defaults = ctx.agentDefaultModel
    const save = defaults.saveSelection
    defaults.saveSelection = selection => this.scoped.getStore() ? Promise.resolve() : save.call(defaults, selection)
    this.restore = () => { defaults.saveSelection = save }
  }
  async select(request: SessionSelectModelRequest) {
    try {
      const value = await this.scoped.run(true, () => this.ctx.sessionController.selectModel(request))
      await this.ctx.sessionPersistence.flush()
      return value
    } catch (error) { throw new RelayError(400, 'model_unavailable', `会话模型不可用：${String(error)}`) }
  }
  stop() { this.restore() }
}

export async function sessionModel(ctx: Context, id: string) {
  const projection = await ctx.sessionController.projections({ sessionId: id as SessionId }, AbortSignal.timeout(10_000))
  return projection?.values.modelSelection ?? { lastUsed: null, next: null }
}
