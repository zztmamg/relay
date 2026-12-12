import { Button } from "./ui/Button";
import { DisclosureSummary } from "./ui/DisclosureSummary";
import { ExternalLink } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { request } from "./api";

type AuthJob={id:string;state:string;flow?:string;url?:string;expires_at?:string;corp_id?:string;user_id?:string;user_name?:string;error?:string};
const labels:Record<string,string>={idle:"尚未连接",waiting:"等待网页授权",processing:"正在处理",success:"已连接",failed:"授权失败",expired:"授权已过期",cancelled:"已取消"};
export function DWSAuthorization({owner,onAuthorized}:{owner:boolean;onAuthorized:(profile:string)=>void}) {
 const applied=useRef("");const callback=useRef(onAuthorized);callback.current=onAuthorized;
 const [job,setJob]=useState<AuthJob|null>(null);const [busy,setBusy]=useState(false);const [error,setError]=useState("");const [now,setNow]=useState(Date.now());
 const local=["localhost","127.0.0.1","[::1]"].includes(window.location.hostname);
 useEffect(()=>{
  if(!owner)return;
  let live=true;let timer:ReturnType<typeof setTimeout>;
  const poll=async()=>{try{const next=await request<AuthJob>("/api/connections/dingtalk/dws-auth");if(!live)return;setJob(next);setNow(Date.now());setError("");if(next.state==="success"&&next.corp_id&&next.user_id&&applied.current!==next.id){applied.current=next.id;callback.current(`${next.corp_id}:${next.user_id}`);}}catch(e){if(live)setError(e instanceof Error?e.message:"授权状态读取失败");}finally{if(live)timer=setTimeout(()=>void poll(),2000);}};
  void poll();return()=>{live=false;clearTimeout(timer);};
 },[owner]);
 const active=job?.state==="waiting"||job?.state==="processing";
 const expired=active&&!!job?.expires_at&&Date.parse(job.expires_at)<=now;
 const legacy=active&&job?.flow!=="browser";
 const act=async(cancel=false)=>{setBusy(true);setError("");try{setJob(await request<AuthJob>(`/api/connections/dingtalk/dws-auth${cancel?"/cancel":""}`,{method:"POST",body:JSON.stringify(cancel?{id:job?.id}:{})}));setNow(Date.now());}catch(e){setError(e instanceof Error?e.message:"授权操作失败");}finally{setBusy(false);}};
 return <section className="im-feedback" id="dingtalk-authorization"><h3>钉钉 CLI（DWS）授权</h3>
 <p>DWS 是钉钉官方提供的命令行工具。</p>
 <p role="status">{legacy?"旧设备码授权，请取消后重新连接":expired?labels.expired:labels[job?.state||"idle"]}{job?.state==="success"&&` · ${job.user_name||job.user_id}（${job.corp_id}）`}</p>
 {!local&&<p>请在运行 Relay 的电脑上打开工作台完成网页授权。</p>}
 <div className="im-config-links">{owner&&<Button className="button primary" disabled={busy||active||!local} onClick={()=>void act()}>{job?.state==="success"?"重新授权":"连接 DWS"}</Button>}
 {owner&&active&&<Button className="button secondary" disabled={busy} onClick={()=>void act(true)}>取消</Button>}
 {local&&active&&!expired&&!legacy&&job?.url&&<a className="button secondary" href={job.url} target="_blank" rel="noreferrer">打开授权网页</a>}</div>
 {active&&!expired&&!legacy&&job?.expires_at&&<p>有效期至 {new Date(job.expires_at).toLocaleTimeString()}</p>}
 {(error||job?.error)&&<p role="alert">{error||job?.error}</p>}
 <details><DisclosureSummary>官方授权说明</DisclosureSummary><p>若官方页面提示组织未开放 CLI 访问，请按页面申请开通。</p><a className="action-link" href="https://open.dingtalk.com/document/development/dingtalk-dws-cli-install-guide" target="_blank" rel="noreferrer">钉钉 DWS 官方文档 <ExternalLink size={14} aria-hidden="true"/></a></details>
 </section>;
}
