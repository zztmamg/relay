import { Button } from "./ui/Button";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { CheckCircle2, Circle, ExternalLink, Loader2, XCircle } from "lucide-react";
import { useEffect, useState } from "react";
import { request } from "./api";

type Report={ready:boolean;checked_at?:string;checks:{id:string;status:string;detail:string;optional?:boolean;historical?:boolean;evidence_at?:string}[]};
type Operation={id:string;name?:string;step:string;user_id?:string;conversation_id?:string;error?:string};
const phases:Record<string,string>={pending:"等待建群",create_unknown:"建群结果待核对",created:"群已创建",add_bot_unknown:"机器人入群结果待核对",bot_added:"核对成员",verified:"等待发送交接",notify_unknown:"消息投递待核对",completed:"已完成",retry_requested:"待继续发送",rejected:"发送被拒绝"};
function StatusIcon({status}:{status:string}) {
 const Icon=status==="checking"?Loader2:status==="passed"?CheckCircle2:status==="failed"?XCircle:Circle;
 return <Icon size={13} className={status==="checking"?"spin":undefined} aria-hidden="true"/>;
}
export function DingTalkDoctor({owner,health}:{owner:boolean;health?:{connected?:boolean}}){
 const [report,setReport]=useState<Report|null>(null);const [operations,setOperations]=useState<Operation[]>([]);
 const [busy,setBusy]=useState(true);const [error,setError]=useState("");
 const [notCompleted,setNotCompleted]=useState<Record<string,boolean>>({});
 const [groups,setGroups]=useState<Record<string,string>>({});const [received,setReceived]=useState<Record<string,boolean>>({});
 const load=async()=>{const r=await request<Report>("/api/connections/dingtalk/doctor");setReport(r);if(owner){const j=await request<{operations?:Operation[]}>("/api/connections/dingtalk/operations");setOperations(j.operations||[]);}};
 useEffect(()=>{void load().catch(e=>setError(e instanceof Error?e.message:"自检读取失败")).finally(()=>setBusy(false));},[owner]);
 const run=async(path?:string,body:unknown={})=>{setBusy(true);setError("");try{if(path)await request(`/api/connections/dingtalk/${path}`,{method:"POST",body:JSON.stringify(body)});await load();}catch(e){setError(e instanceof Error?e.message:"操作失败");try{await load();}catch{}}finally{setBusy(false);}};
 const checks=report?.checks||[];
 const titles:Record<string,string>={application:"应用配置",application_token:"应用凭据",stream:"Stream 连接",robot_send:"主动消息权限",dws:"钉钉 CLI 版本",authorization:"授权账号"};
 const checkGroups=[
  {title:"机器人连接",ids:["application","application_token","stream"]},
  {title:"机器人发送",ids:["robot_send"]},
  {title:"钉钉 CLI（DWS）授权",ids:["dws","authorization"],optional:true,description:"用于建群、成员和权限查询；普通聊天不依赖此授权"},
 ].map(group=>{
  const items=checks.filter(c=>group.ids.includes(c.id));
  const failed=items.filter(c=>c.status==="failed");
  const status=failed.length?"failed":items.length!==group.ids.length||items.some(c=>c.status!=="passed"&&c.status!=="not_used")?"unverified":"passed";
  const label=status==="passed"?"通过":status==="unverified"?"无法确认":failed.every(c=>c.detail.startsWith("缺少权限："))?"缺少权限":"需处理";
  return {...group,items,status,label};
 });
 const counts={passed:checkGroups.filter(g=>!g.optional&&g.status==="passed").length,failed:checkGroups.filter(g=>!g.optional&&g.status==="failed").length,unverified:checkGroups.filter(g=>!g.optional&&g.status==="unverified").length};
 return <section className="im-feedback doctor-panel"><div className="settings-pane-heading"><h3>doctor</h3><Button type="button" className="button secondary" disabled={busy} onClick={()=>void run()}>{busy?"正在检查…":"重新检查"}</Button></div>
 <div className="doctor-summary" role="status">{busy?<strong>检查中</strong>:report?<><strong>{counts.failed?"机器人连接或发送需处理":counts.unverified?"机器人部分能力尚未确认":"机器人检查通过"}</strong><span className="doctor-status passed"><StatusIcon status="passed"/>通过 {counts.passed}</span><span className="doctor-status failed"><StatusIcon status="failed"/>需处理 {counts.failed}</span><span className="doctor-status unverified"><StatusIcon status="unverified"/>无法确认 {counts.unverified}</span></>:<strong>尚无检查结果</strong>}</div>
 <p className="doctor-time doctor-checked-at">{report?.checked_at?<>上次检查：{new Date(report.checked_at).toLocaleString()}{health?.connected===false?" · 当前 Stream 未连接":""}</>:"尚未检查"}</p>
 <div className="doctor-error" role="status" style={{height:48,overflow:"auto"}}>{error}{error&&<Button className="button secondary" onClick={()=>setError("")} aria-label="关闭错误提示">关闭</Button>}</div>
 {checkGroups.map(group=><details className="doctor-capability" key={group.title}>
  <DisclosureSummary><strong>{group.title}</strong><span className={`doctor-status ${busy?"checking":group.status}`}><StatusIcon status={busy?"checking":group.status}/>{busy?"检查中":!report?"尚未检查":group.label}</span></DisclosureSummary>
  {group.description&&<p className="doctor-time">{group.description}</p>}
  {group.items.length===0?<p>尚无检查结果</p>:group.items.map(c=><div className="doctor-check" key={c.id}><span className={`doctor-status ${busy?"checking":c.status}`}><StatusIcon status={busy?"checking":c.status}/>{busy?"检查中":c.status==="not_used"?"未启用":c.status==="passed"?"通过":c.status==="failed"?c.detail.startsWith("缺少权限：")?"缺少权限":"需处理":"无法确认"}</span><div><strong>{titles[c.id]||c.id}</strong><p>{c.detail}</p>{c.status!=="passed"&&c.status!=="not_used"&&<div className="im-config-links">{c.id==="authorization"?<a className="action-link" href="#dingtalk-authorization">重新授权</a>:c.id==="dws"?<a className="action-link" href="https://open.dingtalk.com/document/development/dingtalk-dws-cli-install-guide" target="_blank" rel="noreferrer">官方安装说明 <ExternalLink size={14} aria-hidden="true"/></a>:<a className="action-link" href="#dingtalk-application">修改应用配置</a>}<a className="action-link" href="https://open.dingtalk.com/document/development/permission-pointp-mapping-document" target="_blank" rel="noreferrer">官方权限说明 <ExternalLink size={14} aria-hidden="true"/></a></div>}</div></div>)}
 </details>)}
 {operations.filter(j=>j.step!=="completed").map(j=><details key={j.id}><DisclosureSummary>{j.name||"项目通知"} · {phases[j.step]||j.step}</DisclosureSummary>{j.error&&<p>{j.error}</p>}{j.conversation_id&&<p>群：{j.conversation_id}</p>}
 {j.step==="create_unknown"&&<label>实际已创建的群 ID<input value={groups[j.id]||""} onChange={e=>setGroups({...groups,[j.id]:e.target.value})}/></label>}
 {j.step.endsWith("_unknown")&&<label><input type="checkbox" checked={notCompleted[j.id]||false} onChange={e=>{setNotCompleted({...notCompleted,[j.id]:e.target.checked});setReceived({...received,[j.id]:false});}}/>我已在钉钉核对，此步骤没有完成，允许重新执行</label>}
 {j.step==="notify_unknown"&&<label><input type="checkbox" checked={received[j.id]||false} onChange={e=>{setReceived({...received,[j.id]:e.target.checked});setNotCompleted({...notCompleted,[j.id]:false});}}/>我已在钉钉确认当前待核对的消息片段实际送达</label>}
 {j.step==="rejected"&&<Button className="button secondary" disabled={busy} onClick={()=>void run("reconcile",{id:j.id,not_completed:true})}>修复权限后重试发送</Button>}
 {j.step.endsWith("_unknown")?<Button className="button secondary" disabled={busy||(j.step==="create_unknown"&&!groups[j.id]&&!notCompleted[j.id])||(j.step==="notify_unknown"&&!received[j.id]&&!notCompleted[j.id])} onClick={()=>void run("reconcile",{id:j.id,conversation_id:groups[j.id],received:received[j.id],not_completed:notCompleted[j.id]})}>核对并记录结果</Button>:(j.user_id||j.step==="retry_requested")&&<Button className="button secondary" disabled={busy} onClick={()=>void run("resume",{id:j.id})}>继续未完成步骤</Button>}
 </details>)}
 </section>
}
