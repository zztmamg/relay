import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { Context } from '@deepseek-ai/cordis'
import { LocalFileSystem } from '@deepseek-ai/dsh-fs-local'
import { LocalSubprocessRuntime } from '@deepseek-ai/dsh-subprocess-local'
import { codeSnapshot } from '../src/code.ts'

test('actual node Git lineage distinguishes descendants, dirty files and an unrelated contained repository', async () => {
  const root=await mkdtemp(join(tmpdir(),'relay-code-lineage-')), run=promisify(execFile)
  const ctx=new Context(), filesystem=ctx.plugin(LocalFileSystem,{cwd:root}), subprocess=ctx.plugin(LocalSubprocessRuntime)
  await Promise.all([filesystem.await(),subprocess.await()])
  const git=async(cwd:string,...args:string[])=>(await run('git',['-c','user.name=RelayTest','-c','user.email=test@example.invalid',...args],{cwd})).stdout.trim()
  const signal=AbortSignal.timeout(30_000)
  try {
    const source=join(root,'source'),worktree=join(root,'task','worktree'),foreign=join(root,'task','foreign')
    await mkdir(source);await mkdir(join(root,'task'));await mkdir(foreign)
    await git(source,'init','-q');await writeFile(join(source,'code.txt'),'base\n');await git(source,'add','.');await git(source,'commit','-qm','base')
    const base=await git(source,'rev-parse','HEAD')
    await git(source,'worktree','add','--detach',worktree,'HEAD')
    await writeFile(join(worktree,'code.txt'),'changed\n')
    assert.deepEqual(await codeSnapshot(ctx.fs,ctx.subprocess,worktree,base,signal),{candidateCommit:base,dirty:true})
    await git(worktree,'add','.');await git(worktree,'commit','-qm','candidate')
    const candidate=await git(worktree,'rev-parse','HEAD')
    assert.notEqual(candidate,base)
    assert.deepEqual(await codeSnapshot(ctx.fs,ctx.subprocess,worktree,base,signal),{candidateCommit:candidate,dirty:false})
    await git(foreign,'init','-q');await writeFile(join(foreign,'unrelated.txt'),'foreign\n');await git(foreign,'add','.');await git(foreign,'commit','-qm','unrelated')
    await assert.rejects(codeSnapshot(ctx.fs,ctx.subprocess,foreign,base,signal),'a real HEAD in a child repo is not evidence for the plan baseline')
  } finally {await subprocess.dispose();await filesystem.dispose();await rm(root,{recursive:true,force:true})}
})
