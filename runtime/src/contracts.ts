import { z } from 'zod'

export const Id = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/)
// Platform identity namespaces (for example dingtalk:<staffId>) are not task IDs.
// Keep path separators/traversal excluded while retaining the authenticated ID.
export const ActorId = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$/)
export const ActorSchema = z.object({ id: ActorId, role: z.enum(['owner', 'member']) }).strict()
export type Actor = z.infer<typeof ActorSchema>
export const RouteSchema = z.object({ provider: z.string().min(1), model: z.string().min(1), reasoningEffort: z.string().optional() }).strict()
export const GithubSchema = z.object({
  repository: z.string().trim().regex(/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/),
  cli: z.string().trim().startsWith('/').min(2),
}).strict()
export const ProjectSchema = z.object({
  id: Id, name: z.string().min(1).refine(value => [...value].length <= 160), directory: z.string().startsWith('/'),
  sourceDirectory: z.string().startsWith('/').optional(),
  nodeId: Id, ownerId: ActorId, members: z.array(ActorId),
  routerModel: RouteSchema.nullable().default(null), workerModel: RouteSchema.nullable().default(null),
  maxWorkers: z.number().int().min(1).max(64).default(4),
  github: GithubSchema.nullable().optional(),
}).strict()
export type ProjectConfig = z.infer<typeof ProjectSchema>
export const InputSchema = z.object({
  id: Id, threadId: Id, text: z.string().trim().min(1).max(200_000),
  source: z.enum(['web', 'im', 'wss']).default('web'),
  explicit: z.literal(true), ticketId: Id.optional(),
  targetInputId: Id.optional(),
  originSessionId: z.string().max(300).optional(),
  attachments:z.array(Id).max(10).optional(),
}).strict()
export type Input = z.infer<typeof InputSchema>

export function mayAccess(project: ProjectConfig, actor: Actor): boolean {
  return actor.id === project.ownerId || project.members.includes(actor.id)
}

export class RelayError extends Error {
  constructor(readonly status: number, readonly code: string, message: string) { super(message) }
}
