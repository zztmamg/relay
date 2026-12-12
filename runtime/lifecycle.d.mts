export function lockRuntime(config: { stateDir: string; dshHome: string }, maintenance?: boolean): Promise<() => Promise<void>>;
