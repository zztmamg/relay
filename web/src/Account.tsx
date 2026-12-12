import { useCallback, useEffect, useState, type FormEvent, type ReactNode } from "react";
import { KeyRound, Sparkles, UserRound } from "lucide-react";
import { Button } from "./ui/Button";
import { request } from "./api";
import { CopyText } from "./Conversation";
import { hostChoices, HostSelector, useConnections } from "./Connections";
import { AppLink } from "./ui/AppLink";
import type { IdentityLink } from "./IdentityLinks";
import "./account.css";

type Actor = { id: string; name: string; role: "owner" | "member" };
type Person = { id: string; username?: string; name: string; role: "owner" | "member"; disabled?: boolean };
type Invite = { id: string; accountId?: string; expiresAt: string };

const message = (e: unknown, fallback: string) => (e instanceof Error ? e.message : fallback);

// Fixed room under a form. It is always present, so a message
// appearing or clearing never moves the fields or the submit button.
function Status({ error, note }: { error?: string; note?: string }) {
  return <p className={`account-status${error ? " is-error" : ""}`} role={error ? "alert" : "status"}>{error || note || " "}</p>;
}

function Shell({ title, lead, children }: { title: ReactNode; lead: string; children: ReactNode }) {
  return (
    <main className="login-shell">
      <section className="login-card">
        <div className="brand-mark large"><Sparkles size={21} /></div>
        <div className="eyebrow">RELAY</div>
        <h1>{title}</h1>
        <p className="login-copy">{lead}</p>
        {children}
      </section>
    </main>
  );
}

function Field({ id, label, icon, ...input }: { id: string; label: string; icon?: ReactNode } & React.InputHTMLAttributes<HTMLInputElement>) {
  return (
    <>
      <label htmlFor={id}>{label}</label>
      <div className="token-input">{icon}<input id={id} {...input} /></div>
    </>
  );
}

export function LoginScreen({ onSignedIn }: { onSignedIn: () => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [token, setToken] = useState("");
  const [recovery, setRecovery] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const ready = recovery ? token.trim() !== "" : username.trim() !== "" && password !== "";
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!ready || busy) return;
    setBusy(true);
    setError("");
    try {
      await request("/api/login", { method: "POST", body: JSON.stringify(recovery ? { token: token.trim() } : { username: username.trim(), password }) });
      onSignedIn();
    } catch (e) {
      setError(message(e, "登录失败"));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Shell title={<>个人助手与<br /><span>项目团队</span></>} lead="登录后查看你的会话、项目任务和需要你处理的事项。">
      <form className="login-form" onSubmit={submit}>
        {recovery ? (
          <Field id="login-token" label="所有者恢复令牌" icon={<KeyRound size={17} />} type="password" autoFocus value={token} onChange={e => setToken(e.target.value)} placeholder="部署时设置的 RELAY_OWNER_TOKEN" />
        ) : (
          <>
            <Field id="login-username" label="用户名" icon={<UserRound size={17} />} autoFocus autoComplete="username" value={username} onChange={e => setUsername(e.target.value)} />
            <Field id="login-password" label="密码" icon={<KeyRound size={17} />} type="password" autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} />
          </>
        )}
        <Button className="button primary wide" type="submit" disabled={busy || !ready}>{busy ? "正在登录…" : "登录"}</Button>
        <Status error={error} />
      </form>
      <p className="account-hint">
        {recovery ? "恢复令牌只用于首次设置和找回所有者账号。" : "没有账号？请向所有者要一个邀请链接。"}{" "}
        <Button type="button" variant="plain" className="text-button" onClick={() => { setRecovery(!recovery); setError(""); }}>{recovery ? "用用户名和密码登录" : "我是所有者，使用恢复令牌"}</Button>
      </p>
    </Shell>
  );
}

// Opened from an invite link (?invite=…). A new person chooses a username and
// password; an existing person with a reset link only chooses a new password.
export function InviteScreen({ code, onSignedIn }: { code: string; onSignedIn: () => void }) {
  const [info, setInfo] = useState<{ reset: boolean; username: string } | null>(null);
  const [invalid, setInvalid] = useState("");
  const [username, setUsername] = useState("");
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [repeat, setRepeat] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    request<{ reset: boolean; username: string }>(`/api/invite?code=${encodeURIComponent(code)}`).then(setInfo).catch(e => setInvalid(message(e, "链接无效")));
  }, [code]);
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (password !== repeat) return setError("两次输入的密码不一致");
    setBusy(true);
    setError("");
    try {
      await request("/api/invite/accept", { method: "POST", body: JSON.stringify({ code, username, name, password }) });
      onSignedIn();
    } catch (e) {
      setError(message(e, "未能完成"));
    } finally {
      setBusy(false);
    }
  }
  if (invalid) return <Shell title="链接不可用" lead={invalid}><p className="account-hint"><a href="/">返回登录</a></p></Shell>;
  if (!info) return <Shell title="正在核对链接…" lead="请稍候。"><Status /></Shell>;
  return (
    <Shell title={info.reset ? "设置新密码" : "加入 Relay"} lead={info.reset ? `为账号 ${info.username} 设置新密码。设置后其他设备上的登录会失效。` : "选一个用户名和密码。之后用它们登录，也可以在设置里关联钉钉。"}>
      <form className="login-form" onSubmit={submit}>
        {!info.reset && (
          <>
            <Field id="invite-username" label="用户名（小写字母、数字、下划线或连字符，3–32 位）" autoFocus autoComplete="username" value={username} onChange={e => setUsername(e.target.value.toLowerCase())} />
            <Field id="invite-name" label="显示名称（同事看到的名字）" autoComplete="name" maxLength={40} value={name} onChange={e => setName(e.target.value)} />
          </>
        )}
        <Field id="invite-password" label="密码（至少 10 个字符）" type="password" autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} />
        <Field id="invite-repeat" label="再输入一次密码" type="password" autoComplete="new-password" value={repeat} onChange={e => setRepeat(e.target.value)} />
        <Button className="button primary wide" type="submit" disabled={busy || password.length < 10 || (!info.reset && (!username || !name.trim()))}>{busy ? "正在保存…" : info.reset ? "保存新密码并登录" : "创建账号并登录"}</Button>
        <Status error={error} />
      </form>
    </Shell>
  );
}

// After signing in from a DingTalk link (?bind=…): attach that DingTalk
// identity to the signed-in account. The person confirms, so opening a link
// someone else forwarded cannot silently link their identity.
export function BindDialog({ token, actor, onDone }: { token: string; actor: Actor; onDone: (linked: boolean) => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function confirm() {
    setBusy(true);
    setError("");
    try {
      await request("/api/account/bindings", { method: "POST", body: JSON.stringify({ token }) });
      onDone(true);
    } catch (e) {
      setError(message(e, "关联失败"));
      setBusy(false);
    }
  }
  return (
    <div className="account-overlay" role="dialog" aria-modal="true" aria-labelledby="bind-title">
      <div className="account-overlay-card">
        <h2 id="bind-title">关联钉钉账号</h2>
        <p>把刚才给机器人发消息的钉钉账号关联到当前登录的 Relay 账号 <strong>{actor.name}</strong>。关联后，你在钉钉里发的消息会以这个账号的身份处理。</p>
        <p className="account-hint">如果这个链接不是你自己在钉钉里收到的，请点“取消”。</p>
        <Status error={error} />
        <div className="account-actions">
          <Button type="button" variant="secondary" disabled={busy} onClick={() => onDone(false)}>取消</Button>
          <Button type="button" variant="primary" disabled={busy} onClick={() => void confirm()}>{busy ? "正在关联…" : "确认关联"}</Button>
        </div>
      </div>
    </div>
  );
}

// Where this person's assistant writes files and runs commands.
function WorkNodeForm({ owner, actorId, current, onSaved }: { owner: boolean; actorId: string; current: string; onSaved: () => void }) {
  const config = useConnections();
  const available = hostChoices(config.data, owner, actorId).filter(node => node.ready);
  const [node, setNode] = useState(current || (owner ? "local" : ""));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const canSave = available.some(item => item.id === node) && !config.error && !busy && node !== current;
  useEffect(() => { setNode(current || (owner ? "local" : "")); }, [current, owner]);
  async function save() {
    if (!canSave) return;
    setBusy(true); setError(""); setNote("");
    try {
      await request("/api/account/work-node", { method: "PUT", body: JSON.stringify({ nodeId: node }) });
      setNote("已保存。新的个人助手会话会在这台机器上工作。");
      config.refresh();
      onSaved();
    } catch (e) { setError(message(e, "保存失败")); } finally { setBusy(false); }
  }
  return (
    <div className="account-form">
      <label>个人助手在哪台机器上工作<HostSelector value={node} onChange={setNode} includeLocal={owner} ownedBy={actorId} /></label>
      <div className="account-hint account-work-hint" role="status">
        {config.error ? <>节点暂不可读取。<Button variant="plain" className="text-button" type="button" onClick={config.refresh}>重试</Button></> :
          !config.data ? "正在读取节点…" :
          !available.length ? <>个人助手暂时无法回复。请到<AppLink href="?view=nodes">节点与主机</AppLink>接入或检查自己的节点。</> :
          !available.some(item => item.id === current) ? "请先选择并保存自己的工作节点，个人助手才能回复。" :
          "切换工作节点后，各工作空间的个人助手都会开启新会话。"}
      </div>
      <div className="account-actions"><Button type="button" variant="primary" disabled={!canSave} onClick={() => void save()}>{busy ? "正在保存…" : "保存"}</Button></div>
      <Status error={error} note={note} />
    </div>
  );
}

function PasswordForm({ onChanged }: { onChanged: () => void }) {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [repeat, setRepeat] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  async function submit(e: FormEvent) {
    e.preventDefault();
    setNote("");
    if (next !== repeat) return setError("两次输入的新密码不一致");
    setBusy(true);
    setError("");
    try {
      await request("/api/account/password", { method: "POST", body: JSON.stringify({ current, next }) });
      setCurrent(""); setNext(""); setRepeat("");
      setNote("密码已修改，其他设备上的登录已失效。");
      onChanged();
    } catch (e) {
      setError(message(e, "修改失败"));
    } finally {
      setBusy(false);
    }
  }
  return (
    <form className="account-form" onSubmit={submit}>
      <label>当前密码<input type="password" autoComplete="current-password" value={current} onChange={e => setCurrent(e.target.value)} /></label>
      <label>新密码（至少 10 个字符）<input type="password" autoComplete="new-password" value={next} onChange={e => setNext(e.target.value)} /></label>
      <label>再输入一次新密码<input type="password" autoComplete="new-password" value={repeat} onChange={e => setRepeat(e.target.value)} /></label>
      <div className="account-actions"><Button type="submit" variant="primary" disabled={busy || !current || next.length < 10}>{busy ? "正在保存…" : "修改密码"}</Button></div>
      <Status error={error} note={note} />
    </form>
  );
}

function OwnerCredentialsForm({ actor, onSaved }: { actor: Actor; onSaved: () => void }) {
  const [username, setUsername] = useState("");
  const [name, setName] = useState(actor.name === "Owner" ? "" : actor.name);
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await request("/api/account/owner-credentials", { method: "POST", body: JSON.stringify({ username, name, password }) });
      onSaved();
    } catch (e) {
      setError(message(e, "保存失败"));
    } finally {
      setBusy(false);
    }
  }
  return (
    <form className="account-form" onSubmit={submit}>
      <p className="account-hint">你现在用恢复令牌登录。设置用户名和密码后，日常就用它们登录；恢复令牌留作找回账号用。</p>
      <label>用户名<input autoComplete="username" value={username} onChange={e => setUsername(e.target.value.toLowerCase())} /></label>
      <label>显示名称<input autoComplete="name" maxLength={40} value={name} onChange={e => setName(e.target.value)} /></label>
      <label>密码（至少 10 个字符）<input type="password" autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} /></label>
      <div className="account-actions"><Button type="submit" variant="primary" disabled={busy || !username || !name.trim() || password.length < 10}>{busy ? "正在保存…" : "保存"}</Button></div>
      <Status error={error} />
    </form>
  );
}

function People({ actor }: { actor: Actor }) {
  const [people, setPeople] = useState<Person[]>([]);
  const [invites, setInvites] = useState<Invite[]>([]);
  const [link, setLink] = useState<{ url: string; label: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      const [a, i] = await Promise.all([request<{ accounts: Person[] }>("/api/accounts"), request<{ invites: Invite[] }>("/api/accounts/invites")]);
      setPeople(a.accounts);
      setInvites(i.invites);
    } catch (e) {
      setError(message(e, "读取失败"));
    }
  }, []);
  useEffect(() => { void load(); }, [load]);
  async function run(action: () => Promise<void>) {
    setBusy(true);
    setError("");
    try { await action(); await load(); } catch (e) { setError(message(e, "操作失败")); } finally { setBusy(false); }
  }
  const invite = (person?: Person) => run(async () => {
    const result = await request<{ code: string }>("/api/accounts/invites", { method: "POST", body: JSON.stringify(person ? { accountId: person.id } : {}) });
    setLink({ url: `${location.origin}/?invite=${result.code}`, label: person ? `${person.name} 的重设密码链接` : "新成员邀请链接" });
  });
  const pendingReset = new Set(invites.filter(i => i.accountId).map(i => i.accountId));
  const openInvites = invites.filter(i => !i.accountId);
  return (
    <section className="account-section" aria-labelledby="people-title">
      <div className="account-section-head">
        <h3 id="people-title">成员</h3>
        <Button type="button" variant="primary" disabled={busy} onClick={() => void invite()}>生成邀请链接</Button>
      </div>
      {/* Fixed-height slot: the link appears here without moving the list below. */}
      <div className="account-link-slot">
        {link && (
          <div className="account-link">
            <span>{link.label}（7 天内有效，只能用一次；关闭后无法再次查看）</span>
            <code>{link.url}</code>
            <CopyText text={link.url} label="复制链接" />
            <Button type="button" variant="plain" className="text-button" onClick={() => setLink(null)}>关闭</Button>
          </div>
        )}
      </div>
      <Status error={error} note={openInvites.length ? `有 ${openInvites.length} 个邀请链接尚未使用。` : undefined} />
      <ul className="account-people">
        {people.map(p => (
          <li key={p.id} className={p.disabled ? "is-disabled" : ""}>
            <span className="account-person"><strong>{p.name}</strong><small>{p.username}{p.role === "owner" ? " · 所有者" : ""}{p.disabled ? " · 已停用" : ""}{pendingReset.has(p.id) ? " · 有未使用的重设链接" : ""}</small></span>
            {p.id !== actor.id && p.role !== "owner" && (
              <span className="account-row-actions">
                <Button type="button" variant="secondary" disabled={busy} onClick={() => void invite(p)}>重设密码链接</Button>
                <Button type="button" variant={p.disabled ? "secondary" : "danger"} disabled={busy} onClick={() => void run(() => request(`/api/accounts/${encodeURIComponent(p.id)}/disabled`, { method: "PUT", body: JSON.stringify({ disabled: !p.disabled }) }))}>{p.disabled ? "恢复访问" : "停用"}</Button>
              </span>
            )}
          </li>
        ))}
      </ul>
      {openInvites.length > 0 && (
        <ul className="account-people">
          {openInvites.map(i => (
            <li key={i.id}>
              <span className="account-person"><strong>未使用的邀请</strong><small>{new Date(i.expiresAt).toLocaleString()} 过期</small></span>
              <span className="account-row-actions"><Button type="button" variant="secondary" disabled={busy} onClick={() => void run(() => request(`/api/accounts/invites/${encodeURIComponent(i.id)}`, { method: "DELETE" }))}>作废</Button></span>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

export function AccountSettings({ actor, links, onRefresh }: { actor: Actor; links: IdentityLink[]; onRefresh: () => void }) {
  const [passwordSet, setPasswordSet] = useState<boolean | null>(null);
  const [workNode, setWorkNode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const load = useCallback(() => {
    request<{ passwordSet: boolean; workNode?: string }>("/api/me").then(v => { setPasswordSet(v.passwordSet); setWorkNode(v.workNode || ""); }).catch(() => setPasswordSet(null));
  }, []);
  useEffect(load, [load]);
  async function unlink(id: string) {
    setBusy(true);
    setError("");
    try {
      await request("/api/commands", { method: "POST", body: JSON.stringify({ type: "identity.unlink", payload: { id } }) });
      onRefresh();
    } catch (e) {
      setError(message(e, "解除失败"));
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="account-settings">
      <section className="account-section" aria-labelledby="me-title">
        <h3 id="me-title">我的账号</h3>
        <p className="account-hint">{actor.name} · {actor.role === "owner" ? "所有者" : "成员"}</p>
        {passwordSet === false && actor.role === "owner" && <OwnerCredentialsForm actor={actor} onSaved={() => { load(); onRefresh(); }} />}
        {passwordSet === true && <PasswordForm onChanged={load} />}
      </section>
      <section className="account-section" aria-labelledby="work-node-title">
        <h3 id="work-node-title">个人助手</h3>
        <WorkNodeForm owner={actor.role === "owner"} actorId={actor.id} current={workNode} onSaved={load} />
      </section>
      <section className="account-section" aria-labelledby="dingtalk-title">
        <h3 id="dingtalk-title">钉钉账号</h3>
        <p className="account-hint">关联方法：在钉钉里私聊 Relay 机器人发任意一条消息，它会回复一个链接；在已登录的浏览器里打开并确认即可。</p>
        <ul className="account-people">
          {links.map(l => (
            <li key={l.id}>
              <span className="account-person"><strong>{l.origin_id.replace(/^dingtalk:/, "")}</strong><small>企业 {l.corp_id}</small></span>
              <span className="account-row-actions"><Button type="button" variant="secondary" disabled={busy} onClick={() => void unlink(l.id)}>解除关联</Button></span>
            </li>
          ))}
          {links.length === 0 && <li><span className="account-person"><small>尚未关联钉钉账号。</small></span></li>}
        </ul>
        <Status error={error} />
      </section>
      {actor.role === "owner" && <People actor={actor} />}
    </div>
  );
}
