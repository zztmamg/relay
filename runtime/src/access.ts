import { z } from 'zod'
import { ActorSchema, Id, RelayError, type Actor } from './contracts.ts'
import type { Platform } from './platform.ts'

const Snapshot = z.object({ actors: z.array(ActorSchema), projects: z.array(Id), projectsByActor: z.record(z.string(), z.array(Id)).optional(),
  nodeOwners: z.array(z.object({ id: Id, ownerId: z.string().min(1) })).optional() })

// Go owns account activation, canonical identity and workspace sharing. Never
// cache a failed lookup as permission, or promote a linked member to owner.
export class Access {
  constructor(private readonly platform: Platform) {}
  private async snapshot(actor: Actor) {
    const snapshot = Snapshot.parse(await this.platform.request('/v1/access'))
    if (!snapshot.actors.some(value => value.id === actor.id && value.role === actor.role)) {
      throw new RelayError(403, 'identity_revoked', '此入口的身份绑定已变化，请重新登录或关联。')
    }
    return snapshot
  }
  async projects(actor: Actor): Promise<Set<string>> {
    const snapshot = await this.snapshot(actor)
    return new Set(snapshot.projectsByActor ? snapshot.projectsByActor[actor.id] ?? [] : snapshot.projects)
  }
  async manageNode(actor: Actor, id?: string): Promise<void> {
    const snapshot = await this.snapshot(actor)
    if (id && actor.role !== 'owner' && !snapshot.nodeOwners?.some(node => node.id === id && node.ownerId === actor.id)) {
      throw new RelayError(403, 'node_forbidden', '无权管理此节点。')
    }
  }
}
