import { DatabaseSync } from 'node:sqlite';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';

// Run only with the maintenance lease held. Read the fixed upstream schema
// without constructing Store (which migrates), Sessions or an Agent Loop.
const config = JSON.parse(await readFile(process.argv[2], 'utf8'));
const recovery = process.argv[3] === '--recovery';
const registry = new DatabaseSync(join(config.stateDir, 'registry.sqlite'), { readOnly: true });
const references = [];
const projects = [];
const deletions = [];
try {
  if (recovery) {
    for (const row of registry.prepare("SELECT key, value FROM kv WHERE key LIKE 'relay:project-deletion:%' ORDER BY key").all()) {
      const value = JSON.parse(row.value);
      deletions.push({ projectId: row.key.slice('relay:project-deletion:'.length), actorId: value.actorId, at: value.at, closed: value.closed });
    }
  }
  for (const row of registry.prepare("SELECT value FROM kv WHERE key LIKE 'relay:project:%'").all()) {
    const project = JSON.parse(row.value);
    if (!/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/.test(project.id) || ['.', '..'].includes(project.id)) throw new Error('Invalid project ID in registry');
    references.push({ kind: 'project', id: project.id, nodeId: project.nodeId, path: project.directory });
    if (project.sourceDirectory) references.push({ kind: 'source', id: project.id, nodeId: project.nodeId, path: project.sourceDirectory });
    const db = new DatabaseSync(join(config.stateDir, 'projects', project.id, 'orchestrator.sqlite'), { readOnly: true });
    try {
      const tickets = [];
      for (const ticketRow of db.prepare('SELECT value FROM ticket').all()) {
        const ticket = JSON.parse(ticketRow.value);
        if (ticket.execution?.directory) references.push({ kind: 'task', id: ticket.id, nodeId: project.nodeId, path: ticket.execution.directory });
        if (recovery) {
          const read = key => { const row = db.prepare('SELECT value FROM kv WHERE key=?').get(key); return row ? JSON.parse(row.value) : undefined; };
          const plan = read(`relay:plan:${ticket.id}`);
          const stop = read(`relay:execution-stop:${ticket.id}`);
          tickets.push({ id: ticket.id, directory: ticket.execution?.directory, ended: ticket.ended ? { outcome: ticket.ended.outcome, at: ticket.ended.at } : null,
            planVersion: plan?.version, approval: plan?.approval ? { actorId: plan.approval.actorId, at: plan.approval.at } : null,
            executionStop: stop ? { state: stop.state, at: stop.at } : null });
        }
      }
      if (recovery) {
        const githubOperations = db.prepare("SELECT key, value FROM kv WHERE key LIKE 'relay:github-create:%' OR key LIKE 'relay:github-push:%' ORDER BY key").all().map(row => {
          const value = JSON.parse(row.value);
          return { key: row.key, state: value.state, planVersion: value.planVersion, repository: value.repository,
            branch: value.head ?? value.branch, commit: value.commit, number: value.number };
        });
        projects.push({ id: project.id, nodeId: project.nodeId, tickets, github: project.github ? { repository: project.github.repository, cli: project.github.cli } : null,
          githubOperations, effects: db.prepare('SELECT kind, key, seq FROM effect ORDER BY seq').all() });
      }
    } finally { db.close(); }
  }
} finally { registry.close(); }
process.stdout.write(JSON.stringify(recovery ? { references, projects, deletions } : references));
