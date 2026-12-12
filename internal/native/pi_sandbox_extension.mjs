import { spawn } from "node:child_process";
import {
  createReadToolDefinition, createWriteToolDefinition, createEditToolDefinition,
  createBashToolDefinition, createLsToolDefinition, createGrepToolDefinition, createFindToolDefinition,
} from "@earendil-works/pi-coding-agent";

// Preserve Pi's schemas, prompt snippets, image handling, truncation, streaming,
// edit matching and diffs. Only the operation backend crosses the OS sandbox.
// Project/global executable extensions are not loaded in the trusted Pi host.
export default function (pi) {
  const policy = JSON.parse(process.env.RELAY_SANDBOX_CONFIG || "null");
  if (!policy?.binary || !Array.isArray(policy.args) || !policy.cwd || !policy.env) {
    throw new Error("Relay sandbox policy is missing");
  }
  const quote = value => "'" + String(value).replaceAll("'", "'\\''") + "'";
  const fileScript = `import json,sys,pathlib,base64,os
p=json.load(sys.stdin); path=pathlib.Path(p['path']); op=p['op']; result=None
if op=='read': result=base64.b64encode(path.read_bytes()).decode('ascii')
elif op=='access':
 with path.open('rb'): pass
elif op=='write': path.write_bytes(p['content'].encode('utf-8'))
elif op=='mkdir': path.mkdir(parents=True,exist_ok=True)
elif op=='exists': result=path.exists()
elif op=='isDirectory': result=path.is_dir()
elif op=='readdir': result=os.listdir(path)
elif op=='mime':
 with path.open('rb') as f: data=f.read(16)
 if data.startswith(b'\\x89PNG\\r\\n\\x1a\\n'): result='image/png'
 elif data.startswith(b'\\xff\\xd8\\xff'): result='image/jpeg'
 elif data[:6] in (b'GIF87a',b'GIF89a'): result='image/gif'
 elif data.startswith(b'RIFF') and data[8:12]==b'WEBP': result='image/webp'
 elif data.startswith(b'BM'): result='image/bmp'
else: raise ValueError('unsupported operation')
print(json.dumps(result))
`;
  const execute = (command, {signal, timeout, onData, input, capture = false} = {}) => new Promise((resolve, reject) => {
    if (signal?.aborted) return reject(new Error("aborted"));
    // Stay in Pi's process group so managed process cleanup also reaps
    // ordinary shell descendants, including background jobs.
    const child = spawn(policy.binary, [...policy.args, command], {
      cwd: policy.cwd, env: policy.env, stdio: ["pipe", "pipe", "pipe"], detached: false,
    });
    const chunks = []; let size = 0, failure;
    const stop = reason => { failure = new Error(reason); child.kill("SIGKILL"); };
    const append = chunk => {
      if (capture) {
        size += chunk.length;
        if (size > 64 * 1024 * 1024) { stop("File operation exceeds 64 MiB transport limit"); return; }
        chunks.push(chunk);
      } else onData?.(chunk);
    };
    child.stdout.on("data", append);
    child.stderr.on("data", chunk => { if (!capture) onData?.(chunk); });
    const abort = () => stop("aborted");
    const timer = setTimeout(() => stop(`timeout:${timeout || 120}`), (timeout || 120) * 1000);
    signal?.addEventListener("abort", abort, {once:true});
    const cleanup = () => { clearTimeout(timer); signal?.removeEventListener("abort", abort); };
    child.once("error", () => { cleanup(); reject(new Error("Sandbox operation could not start")); });
    child.once("close", code => {
      cleanup();
      if (failure) return reject(failure);
      if (capture && code !== 0) return reject(new Error("Sandbox file operation denied or failed"));
      resolve({exitCode:code, output:capture ? Buffer.concat(chunks).toString("utf8") : undefined});
    });
    child.stdin.on("error", () => {});
    child.stdin.end(input);
  });
  const file = async (op, path, content) => {
    const result = await execute("python3 -I -c " + quote(fileScript), {
      input:JSON.stringify({op,path,content}), timeout:30, capture:true,
    });
    return JSON.parse(result.output);
  };
  const readFile = async path => Buffer.from(await file("read", path), "base64");
  const access = async path => { await file("access", path); };
  const writeFile = async (path, content) => { await file("write", path, content); };
  pi.registerTool(createReadToolDefinition(policy.cwd, {operations:{readFile, access,
    detectImageMimeType: path => file("mime", path)}}));
  pi.registerTool(createWriteToolDefinition(policy.cwd, {operations:{writeFile,
    mkdir: async path => { await file("mkdir", path); }}}));
  pi.registerTool(createEditToolDefinition(policy.cwd, {operations:{readFile, writeFile, access}}));
  pi.registerTool(createLsToolDefinition(policy.cwd, {operations:{
    exists: path => file("exists", path),
    stat: async path => { const isDir = await file("isDirectory", path); return {isDirectory:()=>isDir}; },
    readdir: path => file("readdir", path),
  }}));
  // The grep/fd factories launch their own child processes, so their entire
  // execute implementation must run inside the sandbox, not in Pi's host.
  const searchScript = String.raw`
import { pathToFileURL } from "node:url";
import childProcess from "node:child_process";
import { syncBuiltinESMExports } from "node:module";
import path from "node:path";
import { realpath, access } from "node:fs/promises";
const chunks=[];for await(const chunk of process.stdin) chunks.push(chunk);
const request=JSON.parse(Buffer.concat(chunks).toString("utf8"));
try {
  const searchPath=await realpath(path.resolve(process.cwd(),request.args.path || "."));
  const protectedRoots=request.protectedRoots || [];
  if(protectedRoots.some(root=>searchPath===root || searchPath.startsWith(root+path.sep))) throw new Error("Search path is protected");
  await access(searchPath);
  // Keep native matching/formatting while excluding explicitly denied subtrees
  // from recursive traversal. OS rules still enforce every file operation.
  const spawn=childProcess.spawn;
  childProcess.spawn=(command,args,options)=>{
    const extra=[];
    const escapeGlob=value=>Array.from(value,c=>"*?[]{}\\".includes(c)?"\\"+c:c).join("");
    for(const root of protectedRoots){
      const relative=path.relative(searchPath,root);
      if(!relative || relative.startsWith("..") || path.isAbsolute(relative)) continue;
      const pattern=escapeGlob(relative.split(path.sep).join("/"));
      if(request.name==="grep") extra.push("--glob","!"+pattern,"--glob","!"+pattern+"/**");
      else extra.push("--exclude",pattern);
    }
    return spawn(command,[...extra,...args],options);
  };
  syncBuiltinESMExports();
  const tools=await import(pathToFileURL(request.module).href);
  const factory=request.name==="grep"?tools.createGrepToolDefinition:tools.createFindToolDefinition;
  const result=await factory(process.cwd()).execute(request.id,request.args);
  process.stdout.write(JSON.stringify({result}));
} catch(error) { process.stdout.write(JSON.stringify({error:error instanceof Error?error.message:String(error)})); }
`;
  if (!policy.search?.node || !policy.search?.module) throw new Error("Native search runtime is missing");
  for (const factory of [createGrepToolDefinition, createFindToolDefinition]) {
    const definition = factory(policy.cwd);
    pi.registerTool({...definition, async execute(id,args,signal) {
      const command = "PI_OFFLINE=1 PI_CODING_AGENT_DIR=\"$TMPDIR/pi-search\" PATH="+quote(policy.search.path)+" "+quote(policy.search.node)+" --openssl-config=/dev/null --input-type=module -e "+quote(searchScript);
      const captured = await execute(command,{signal,timeout:120,capture:true,input:JSON.stringify({module:policy.search.module,name:definition.name,id,args,protectedRoots:policy.protected_roots})});
      const response=JSON.parse(captured.output);
      if(response.error)throw new Error(response.error);
      return response.result;
    }});
  }
  const bashDefinition = createBashToolDefinition(policy.cwd, {exposeSessionEnvironment:false});
  pi.registerTool({...bashDefinition, async execute(...args) {
    let exitCode;
    const isolated = createBashToolDefinition(policy.cwd, {exposeSessionEnvironment:false,
      operations:{exec:async (command, _cwd, options) => {
        const result = await execute(command, options); exitCode=result.exitCode; return result;
      }},
    });
    const result = await isolated.execute(...args);
    return {...result,details:{...result.details,exitCode,status:"completed"}};
  }});
  for (const tool of JSON.parse(process.env.RELAY_PLATFORM_TOOLS || "null") || []) {
    pi.registerTool({name:tool.name,label:tool.name,description:tool.description,parameters:tool.inputSchema,
      async execute(id, args, signal, _onUpdate, ctx) {
        const response = await ctx.ui.input("relay.platform_tool", JSON.stringify({id,name:tool.name,arguments:args}), {signal});
        if (response === undefined) throw new Error("Platform tool cancelled");
        const reply = JSON.parse(response);
        if (reply.error) throw new Error(reply.error);
        return {content:[{type:"text",text:JSON.stringify(reply.result)}],details:{platform:true}};
      },
    });
  }
}
