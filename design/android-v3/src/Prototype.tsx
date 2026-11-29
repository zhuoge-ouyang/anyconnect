import { useEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { Link2Icon, FileTextIcon, GearIcon, ChevronRightIcon, ChevronLeftIcon, CheckIcon, Cross2Icon, PlusIcon, MagnifyingGlassIcon, LockClosedIcon, TrashIcon, ReloadIcon, InfoCircledIcon, CheckCircledIcon, DotFilledIcon, EyeOpenIcon, EyeClosedIcon } from "@radix-ui/react-icons";
import { BottomSheet, KeyboardInput, MobileScroll, useKeyboard, useKeyboardInsets, useMobileDevice } from "./mobile";

type Page = "home" | "rules" | "settings" | "login" | "smart" | "diagnostics" | "logs" | "contact" | "recharge" | "background";
type Mode = "domestic" | "vpn";
type Sheet = "site" | "switch" | "mode" | "delete" | "permission" | "update" | "stop" | null;
type Rule = { value: string; builtin: boolean };
const titles: Record<Page, string> = { home: "分流守卫", rules: "分流规则", settings: "设置", login: "登录并连接", smart: "智能选线", diagnostics: "连接诊断", logs: "运行日志", contact: "联系作者", recharge: "充值说明", background: "后台运行" };
const modeName = (mode: Mode) => mode === "domestic" ? "国内直连" : "VPN 优先";
const modeHint = (mode: Mode) => mode === "domestic" ? "默认直连，仅白名单走 VPN。" : "默认走 VPN，仅国内白名单直连。";
const initialRules: Record<Mode, Rule[]> = {
  domestic: ["openai.com", "chatgpt.com", "google.com", "youtube.com", "github.com"].map(value => ({ value, builtin: true })),
  vpn: ["qq.com", "baidu.com", "bilibili.com"].map(value => ({ value, builtin: true })),
};
const sites = ["深圳", "香港", "日本", "新加坡"];
const demoDownloads = Array.from({ length: 60 }, (_, i) => 0.58 + 0.26 * Math.sin(i * 0.33) + 0.06 * Math.sin(i * 0.91));
const demoUploads = Array.from({ length: 60 }, (_, i) => 0.52 + 0.20 * Math.sin(i * 0.33 + 0.5) + 0.035 * Math.sin(i * 0.75));

function TrafficChart({ upload = false, connected }: { upload?: boolean; connected: boolean }) {
  const canvasRef = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const draw = () => {
      const width = canvas.clientWidth, height = canvas.clientHeight, density = window.devicePixelRatio || 1;
      canvas.width = width * density; canvas.height = height * density;
      const context = canvas.getContext("2d");
      if (!context) return;
      context.scale(density, density);
      const samples = connected ? (upload ? demoUploads : demoDownloads) : Array(60).fill(0);
      const points = samples.map((value, i) => [i * width / 59, height - 3 - value * (height - 8)]);
      context.beginPath(); context.moveTo(0, height);
      points.forEach(([x, y]) => context.lineTo(x, y));
      context.lineTo(width, height); context.closePath();
      context.fillStyle = upload ? "#D3ECEE" : "#D1ECE5"; context.fill(); context.beginPath();
      points.forEach(([x, y], i) => i === 0 ? context.moveTo(x, y) : context.lineTo(x, y));
      context.strokeStyle = upload ? "#079ED0" : "#0CA8A6";
      context.lineWidth = 1.7; context.lineJoin = "round"; context.stroke();
    };
    draw();
    const observer = new ResizeObserver(draw); observer.observe(canvas);
    return () => observer.disconnect();
  }, [upload, connected]);
  return <canvas ref={canvasRef} className="traffic-chart" role="img" aria-label={`${upload ? "上传" : "下载"}速度曲线，${connected ? "示例数据，最近 60 秒" : "未连接"}`} />;
}

function Row({ title, detail, children, onClick, disabled = false }: { title: string; detail?: string; children?: ReactNode; onClick?: () => void; disabled?: boolean }) {
  return <button className="setting-row" type="button" onClick={onClick} disabled={disabled}><span><strong>{title}</strong>{detail && <small>{detail}</small>}</span><span className="row-tail">{children}<ChevronRightIcon aria-hidden="true" /></span></button>;
}

function normalizeRule(input: string): string {
  const value = input.trim().toLowerCase();
  if (!value || /\s/.test(value)) throw new Error("请输入一个网址、域名或 IP/CIDR。");
  if (/^(\d{1,3}\.){3}\d{1,3}(\/\d{1,2})?$/.test(value)) {
    const [ip, prefix] = value.split("/");
    if (ip.split(".").some(part => Number(part) > 255) || (prefix && Number(prefix) > 32)) throw new Error("IP 或 CIDR 格式不正确，请检查后重试。");
    return value;
  }
  let hostname: string;
  try { hostname = new URL(value.includes("://") ? value : `https://${value}`).hostname; }
  catch { throw new Error("无法识别这个地址，请检查格式。"); }
  if (!/^(?!-)(?:[a-z0-9-]+\.)+[a-z]{2,}$/i.test(hostname)) throw new Error("请填写完整域名，例如 example.com。");
  return hostname;
}

export default function Prototype() {
  const keyboard = useKeyboard();
  const { bottomInset, isKeyboardVisible } = useKeyboardInsets();
  const { device, setDeviceId } = useMobileDevice();
  const [page, setPage] = useState<Page>("home");
  const [sheet, setSheet] = useState<Sheet>(null);
  const [connected, setConnected] = useState(true);
  const [busy, setBusy] = useState(false);
  const [site, setSite] = useState("深圳");
  const [pendingSite, setPendingSite] = useState("深圳");
  const [normalSite, setNormalSite] = useState("深圳");
  const [smartActive, setSmartActive] = useState(false);
  const [mode, setMode] = useState<Mode>("domestic");
  const [pendingMode, setPendingMode] = useState<Mode>("domestic");
  const [rules, setRules] = useState<Record<Mode, Rule[]>>(initialRules);
  const [ruleMode, setRuleMode] = useState<Mode>("domestic");
  const [query, setQuery] = useState("");
  const [newRule, setNewRule] = useState("");
  const [ruleError, setRuleError] = useState("");
  const [deleteValue, setDeleteValue] = useState("");
  const [toast, setToast] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [passwordVisible, setPasswordVisible] = useState(false);
  const [loginError, setLoginError] = useState("");
  const [remember, setRemember] = useState(false);
  const [smartStep, setSmartStep] = useState<"intro" | "running" | "result">("intro");
  const [smartProgress, setSmartProgress] = useState(0);
  const [countdown, setCountdown] = useState(20);
  const [logFilter, setLogFilter] = useState("全部");
  const [logs, setLogs] = useState(["09:30:04  INFO  分流规则已加载（示例）", "09:30:03  INFO  VPN 连接成功 · 深圳（示例）", "09:30:01  INFO  正在连接（示例）"]);
  const [dbUpdated, setDbUpdated] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const pageHistory = useRef<Page[]>([]);
  useEffect(() => { setDeviceId("pixel-10"); }, [setDeviceId]);
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current); }, []);
  useEffect(() => { if (!toast) return; const timeout = setTimeout(() => setToast(""), 3200); return () => clearTimeout(timeout); }, [toast]);
  useEffect(() => {
    if (smartStep !== "running") return;
    const interval = setInterval(() => setSmartProgress(value => Math.min(100, value + 25)), 700);
    return () => clearInterval(interval);
  }, [smartStep]);
  useEffect(() => { if (smartStep === "running" && smartProgress >= 100) { setSmartStep("result"); setCountdown(20); } }, [smartProgress, smartStep]);
  useEffect(() => {
    if (smartStep !== "result") return;
    if (countdown <= 0) { adoptSmart(); return; }
    const timeout = setTimeout(() => setCountdown(value => value - 1), 1000);
    return () => clearTimeout(timeout);
  }, [smartStep, countdown]);

  const notify = (message: string) => setToast(message);
  const navigate = (next: Page) => { keyboard.hide(); setSheet(null); if (["home", "rules", "settings"].includes(next)) pageHistory.current = []; else if (next !== page) pageHistory.current.push(page); setPage(next); setToast(""); };
  const appendLog = (message: string) => setLogs(value => [`演示操作  INFO  ${message}`, ...value]);
  const closeSheet = () => { keyboard.hide(); setSheet(null); };
  const simulate = (action: () => void) => {
    if (busy) return;
    keyboard.hide(); setSheet(null); setBusy(true);
    timer.current = setTimeout(() => { action(); setBusy(false); timer.current = null; }, 1000);
  };
  const goBack = () => { if (page === "smart") { setSmartStep("intro"); setSmartProgress(0); } keyboard.hide(); setSheet(null); setToast(""); setPage(pageHistory.current.pop() ?? "home"); };
  const openSite = () => { setPendingSite(site); setSheet("site"); };
  const chooseMode = (next: Mode) => { if (next === mode || busy) return; keyboard.hide(); setPendingMode(next); setSheet("mode"); };
  function adoptSmart() {
    setNormalSite(site); setSite("香港"); setSmartActive(true); setSmartStep("intro"); setPage("home");
    appendLog("已采用智能推荐线路 · 香港"); notify("已切换至推荐线路 · 香港（演示）");
  }
  function addRule() {
    keyboard.hide();
    try {
      const value = normalizeRule(newRule);
      if (rules[ruleMode].some(rule => rule.value === value)) throw new Error("该目标已在白名单中，无需重复添加。");
      setRules(current => ({ ...current, [ruleMode]: [...current[ruleMode], { value, builtin: false }] }));
      keyboard.hide(); setNewRule(""); setQuery(""); setRuleError(""); notify("规则已保存，重新连接后生效（演示）"); appendLog(`保存自定义规则 · ${value}`);
    } catch (error) { setRuleError(error instanceof Error ? error.message : "无法保存，请检查输入。"); }
  }
  async function copy(text: string) {
    try { await navigator.clipboard.writeText(text); notify("已复制"); }
    catch { notify("复制失败，请长按文字手动复制"); }
  }
  const isMain = ["home", "rules", "settings"].includes(page);
  const visibleRules = rules[ruleMode].filter(rule => rule.value.includes(query.trim().toLowerCase()));
  const shellStyle = { "--safe-top": `${device.geometry.safeArea.top}px`, "--app-bottom": `${bottomInset}px` } as CSSProperties;
  const sheetTitles: Record<Exclude<Sheet, null>, string> = { site: "选择线路", switch: "切换线路", mode: "切换连接模式", delete: "删除自定义规则", permission: "允许 VPN 连接", update: "更新 IP 数据库", stop: "停止连接" };

  return <div className="guardian-app" data-compact={device.geometry.screen.width < 410} style={shellStyle}>
    <header className={`guardian-header ${page === "home" ? "brand-header" : ""}`}>
      {!isMain && <button className="icon-button back-button" aria-label="返回" onClick={goBack}><ChevronLeftIcon /></button>}
      {page === "home" && <img className="brand-icon" src="/assets/guardian/app-brand.png" alt="" />}
      <h1>{titles[page]}</h1>{page === "settings" && <span className="demo-badge">设计原型</span>}
    </header>
    <div className="guardian-body" data-page={page}><MobileScroll key={page} className="guardian-scroll">
      {page === "home" && <main className="home-content">
        <section className="connection-hero" aria-live="polite"><div className="hero-copy"><h2><DotFilledIcon className={connected ? "status-dot connected" : "status-dot"} />{busy ? "连接中" : connected ? "已连接" : "未连接"}</h2><p>{busy ? "正在建立连接…" : connected ? "分流已启用" : "准备好，再出发"}</p></div><img className="bridge-art" src="/assets/guardian/bridge-vignette.png" alt="阳光下的森林石桥" /></section>
        <section className="connection-controls"><button className="site-row" onClick={openSite} disabled={busy}><span><small>当前线路</small><strong>{site}</strong></span><ChevronRightIcon /></button><button className="primary-button" disabled={busy} onClick={() => { if (connected) { setConnected(false); appendLog("连接已断开"); notify("已断开连接（演示）"); } else navigate("login"); }}>{busy ? "正在连接…" : connected ? "断开连接" : "登录 / 重新连接"}</button></section>
        <section className="speed-band"><h2>实时网速</h2><p>VPN 流量 · 示例数据</p><div className="speed-grid"><div><span>下载</span><div className="speed-number">{connected ? "1.53" : "0"}<small>{connected ? "MB/s" : "B/s"}</small></div><TrafficChart connected={connected} /></div><div><span>上传</span><div className="speed-number">{connected ? "283" : "0"}<small>{connected ? "KB/s" : "B/s"}</small></div><TrafficChart upload connected={connected} /></div></div></section>
        <section className="mode-section"><h2>连接模式</h2><div className="mode-options" role="radiogroup" aria-label="连接模式">{(["domestic", "vpn"] as Mode[]).map(value => <button role="radio" aria-checked={value === mode} disabled={busy} key={value} onClick={() => chooseMode(value)}><span className={`radio-circle ${value === mode ? "selected" : ""}`}>{value === mode && <DotFilledIcon />}</span>{modeName(value)}</button>)}</div><p>{modeHint(mode)}</p></section>
      </main>}

      {page === "rules" && <main className="page-content rules-content">
        <div className="segment-control" role="tablist" aria-label="白名单类型">{(["domestic", "vpn"] as Mode[]).map(value => <button role="tab" aria-selected={ruleMode === value} key={value} onClick={() => { keyboard.hide(); setRuleMode(value); setQuery(""); setRuleError(""); }}>{value === "domestic" ? "走 VPN" : "国内直连"}</button>)}</div><p className="page-description">{ruleMode === "domestic" ? "国内直连模式下，这些目标通过 VPN。" : "VPN 优先模式下，这些目标直接连接。"}</p>
        <div className="search-field"><MagnifyingGlassIcon /><KeyboardInput aria-label="搜索规则" placeholder="搜索域名或 IP" value={query} onChange={event => setQuery(event.target.value)} /></div>
        <form className="add-rule-form" onSubmit={event => { event.preventDefault(); addRule(); }}><label htmlFor="rule-input">添加自定义规则</label><div><KeyboardInput id="rule-input" value={newRule} autoCapitalize="none" autoComplete="off" placeholder="网址、域名或 IP/CIDR" onChange={event => { setNewRule(event.target.value); setRuleError(""); }} /><button className="small-primary" aria-label="添加规则"><PlusIcon /></button></div>{ruleError && <p className="error-message" role="alert">{ruleError}</p>}</form>
        {visibleRules.length === 0 ? <div className="empty-state"><MagnifyingGlassIcon /><h2>没有匹配的规则</h2><p>试试其他关键词，或添加一条新规则。</p><button className="text-button" onClick={() => { keyboard.hide(); setQuery(""); }}>清除搜索</button></div> : <>{([false, true] as const).map(builtin => { const group = visibleRules.filter(rule => rule.builtin === builtin); return <section key={String(builtin)} className="rule-group"><div className="section-heading"><h2>{builtin ? "内置白名单" : "自定义规则"}</h2><span>{group.length}{builtin ? " · 只读" : " 条"}</span></div>{group.length ? group.map(rule => <div className="rule-row" key={rule.value}><span><strong>{rule.value}</strong><small>{rule.value.includes("/") || /^\d/.test(rule.value) ? "IP / CIDR" : "域名及其子域名"}</small></span>{builtin ? <LockClosedIcon aria-label="内置规则不可删除" /> : <button className="icon-button" aria-label={`删除 ${rule.value}`} onClick={() => { keyboard.hide(); setDeleteValue(rule.value); setSheet("delete"); }}><TrashIcon /></button>}</div>) : <p className="quiet-note">尚未添加自定义规则。</p>}</section>; })}</>}
        <p className="footnote"><InfoCircledIcon />内置规则为展示节选；自定义修改仅保留在本次预览。</p>
      </main>}

      {page === "settings" && <main className="page-content settings-content">
        <section className="account-summary"><img src="/assets/guardian/app-brand.png" alt="" /><div><h2>连接，从容一点</h2><p>{connected ? `当前连接 · ${site}` : "当前未连接"}</p></div></section>
        <section className="settings-group"><h2>连接与网络</h2><Row title="账号与登录" detail="登录 / 重新连接" onClick={() => navigate("login")} /><Row title="ChatGPT / Codex 智能选线" detail="检测线路，找到更合适的连接" onClick={() => { setSmartStep("intro"); navigate("smart"); }} />{smartActive && <Row title="恢复常用线路" detail={normalSite} onClick={() => simulate(() => { setSite(normalSite); setSmartActive(false); notify("已恢复常用线路（演示）"); })} />}<Row title="后台运行" detail="VPN 通知与系统电池设置" onClick={() => navigate("background")} /></section>
        <section className="settings-group"><h2>维护与诊断</h2><Row title="连接诊断" onClick={() => navigate("diagnostics")} /><Row title="运行日志" onClick={() => navigate("logs")} /><Row title="IP 数据库" detail={dbUpdated ? "已更新 · 本次演示" : "更新国内 IP 数据"} onClick={() => setSheet("update")} /></section>
        <section className="settings-group"><h2>帮助</h2><Row title="充值说明" onClick={() => navigate("recharge")} /><Row title="联系作者" onClick={() => navigate("contact")} /><Row title="停止连接并退出" onClick={() => setSheet("stop")} /></section><p className="prototype-disclaimer">界面演示 · 不建立真实 VPN 连接<br />设置、账号和规则不会持久保存。</p>
      </main>}

      {page === "login" && <main className="page-content login-content"><img className="login-logo" src="/assets/guardian/app-brand.png" alt="" /><h2>连接你的日常</h2><p>选择线路，登录后开始分流。</p><form onSubmit={event => { event.preventDefault(); keyboard.hide(); if (!username.trim() || !password) { setLoginError("请填写用户名和密码。"); return; } setLoginError(""); setSheet("permission"); }}><Row title="线路" onClick={openSite}>{site}</Row><label className="form-field">用户名<KeyboardInput value={username} autoComplete="off" placeholder="演示账号，例如 demo" onChange={event => setUsername(event.target.value)} /></label><label className="form-field">密码<div className="password-field"><KeyboardInput value={password} type={passwordVisible ? "text" : "password"} autoComplete="off" placeholder="输入任意演示密码" onChange={event => setPassword(event.target.value)} /><button type="button" className="icon-button" aria-label={passwordVisible ? "隐藏密码" : "显示密码"} onClick={() => setPasswordVisible(value => !value)}>{passwordVisible ? <EyeClosedIcon /> : <EyeOpenIcon />}</button></div></label><button type="button" className="check-row" role="checkbox" aria-checked={remember} onClick={() => setRemember(value => !value)}><span className={remember ? "check-box checked" : "check-box"}>{remember && <CheckIcon />}</span>记住账号</button>{loginError && <p className="error-message" role="alert">{loginError}</p>}<button className="primary-button" disabled={busy}>{busy ? "正在连接…" : "登录并连接"}</button></form><p className="quiet-note">仅为交互演示，请勿填写真实账号密码。</p><button className="text-button" onClick={() => navigate("contact")}>需要帮助？联系作者</button></main>}

      {page === "smart" && <main className="page-content smart-content"><div className="feature-symbol"><ReloadIcon /></div><h2>{smartStep === "result" ? "找到更合适的线路" : smartStep === "running" ? "正在检测线路" : "让连接更顺畅"}</h2><p className="page-description">面向 ChatGPT / Codex 的线路检测</p>
        {smartStep === "intro" && <><div className="info-block"><strong>当前线路 · {site}</strong><p>先检查当前线路，再比较候选线路。检测期间，VPN 连接可能短暂中断。</p></div><ul className="plain-list"><li>检测可用性与响应时间</li><li>支持随时取消并恢复原线路</li><li>有推荐结果时，可采用或恢复</li></ul><button className="primary-button" disabled={!connected} onClick={() => { setSmartProgress(0); setSmartStep("running"); }}>开始检测</button>{!connected && <p className="error-message">请先连接 VPN，再开始检测。</p>}</>}
        {smartStep === "running" && <><p className="progress-caption">{smartProgress < 50 ? "检查当前线路" : "比较候选线路"} · {smartProgress}%</p><progress value={smartProgress} max={100} aria-label="检测进度" /><p className="quiet-note">正在模拟检测流程，未发起网络探测。</p><button className="secondary-button" onClick={() => { setSmartStep("intro"); setSmartProgress(0); notify("已取消，保留原线路"); }}>取消并恢复原线路</button></>}
        {smartStep === "result" && <><div className="recommendation"><span>推荐线路</span><h3>香港</h3><span className="positive-text"><CheckCircledIcon />可用性检测通过</span></div><dl className="data-list"><div><dt>请求成功</dt><dd>3 / 3</dd></div><div><dt>中位耗时</dt><dd>420 ms</dd></div><div><dt>最慢耗时</dt><dd>580 ms</dd></div></dl><p className="countdown" aria-live="polite">{countdown} 秒后自动采用推荐线路</p><button className="primary-button" onClick={adoptSmart}>立即采用</button><button className="secondary-button" onClick={() => { setSmartStep("intro"); navigate("home"); notify("已恢复原线路（演示）"); }}>恢复原线路</button></>}
        <p className="prototype-disclaimer">示例结果，不代表真实线路质量。</p></main>}

      {page === "diagnostics" && <main className="page-content"><div className="diagnostic-status"><CheckCircledIcon /><h2>{connected ? "连接正常" : "当前未连接"}</h2><p>诊断信息为演示数据</p></div><dl className="data-list">{[["当前线路", site], ["连接状态", connected ? "已连接" : "未连接"], ["分流模式", modeName(mode)], ["连接后端", "OpenConnect"], ["已加载路由", "128 条（示例）"], ["IPv4 网关", "系统提供"], ["IPv6 分流", "待实机验证"], ["IP 库更新", dbUpdated ? "本次演示" : "2026-09-30（示例）"], ["最近错误", "暂无"]].map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl><button className="secondary-button" onClick={() => navigate("logs")}>查看运行日志</button><button className="text-button" onClick={() => copy(`分流守卫诊断（演示）\n线路：${site}\n模式：${modeName(mode)}\n状态：${connected ? "已连接" : "未连接"}`)}>复制诊断摘要</button></main>}

      {page === "logs" && <main className="page-content"><div className="segment-control" role="tablist" aria-label="日志筛选">{["全部", "错误"].map(value => <button key={value} role="tab" aria-selected={logFilter === value} onClick={() => setLogFilter(value)}>{value}</button>)}</div><p className="page-description">仅展示本次预览的操作记录。</p>{logFilter === "错误" ? <div className="empty-state"><CheckCircledIcon /><h2>暂无错误记录</h2><p>本次演示未记录错误。</p></div> : <div className="log-lines">{logs.map((line, index) => <p key={index}>{line}</p>)}</div>}<button className="secondary-button" onClick={() => copy(logFilter === "错误" ? "暂无错误记录（演示）" : logs.join("\n"))}>复制日志</button></main>}

      {page === "contact" && <main className="page-content contact-content"><img className="contact-brand" src="/assets/guardian/app-brand.png" alt="分流守卫" /><h2>你好，我是卓哥</h2><p>有问题、建议或需要定制，欢迎联系。</p><img className="contact-qr" src="/assets/guardian/wechat-contact-qr.png" alt="作者微信二维码" /><p>微信扫码添加作者</p><strong className="selectable">ai_creater99</strong><button className="primary-button" onClick={() => copy("ai_creater99")}>复制微信号</button></main>}

      {page === "recharge" && <main className="page-content recharge-content"><p className="page-description">沿用电脑端账号与充值说明。</p><h2>套餐价格</h2><dl className="data-list">{[["1 个月", "40 元"], ["半年", "180 元"], ["1 年", "240 元"], ["2 年", "400 元"], ["3 年", "520 元"]].map(([period, price]) => <div key={period}><dt>{period}</dt><dd>{price}</dd></div>)}</dl><p className="quiet-note">以上摘自电脑端说明，实际价格以购买页面为准。</p><h2>注册与购买</h2><ol className="steps-list"><li><strong>注册账号</strong><p>在系统浏览器打开注册链接，填写邮箱并获取验证码。</p></li><li><strong>填写推荐码</strong><p className="selectable">Sm3xWXkUif</p><p>如有其他推荐人，请填写对方的推荐码。</p></li><li><strong>充值并选择套餐</strong><p>登录后充值相应金额，再选择账号和套餐时长；核对后提交。</p></li></ol><div className="button-pair"><button className="secondary-button" onClick={() => copy("https://vip90123.com/signup")}>复制注册链接</button><button className="secondary-button" onClick={() => copy("Sm3xWXkUif")}>复制推荐码</button></div><h2>购买须知</h2><p className="body-copy">支持苹果、安卓、Mac 和 Windows。不限制安装绑定设备数量，同时使用不超过 2 台；合理使用不限流量。不提供试用，不支持退款，购买前请向推荐人了解产品。</p><details><summary>完整电脑端说明</summary><RechargeText /></details></main>}

      {page === "background" && <main className="page-content"><div className="feature-symbol"><InfoCircledIcon /></div><h2 className="detail-title">让连接在后台继续</h2><p className="page-description">安卓的后台管理由系统控制。</p><section className="info-block"><strong>允许显示 VPN 通知</strong><p>正式客户端会在连接前请求通知权限，方便随时查看和断开连接。</p></section><section className="info-block"><strong>检查电池限制</strong><p>如切到后台后经常断线，可在系统应用设置中检查电池限制。不同手机的入口可能不同。</p></section><section className="info-block"><strong>设备启动后的连接</strong><p>桌面端“登录 Windows 时启动”将按安卓权限与后台限制单独适配，不直接照搬开关。</p></section><p className="quiet-note">此原型不修改手机系统设置。</p></main>}
    </MobileScroll></div>

    {isMain && !isKeyboardVisible && <nav className="bottom-navigation" aria-label="主导航" style={{ bottom: bottomInset }}>{([{ id: "home", label: "连接", Icon: Link2Icon }, { id: "rules", label: "分流规则", Icon: FileTextIcon }, { id: "settings", label: "设置", Icon: GearIcon }] as const).map(({ id, label, Icon }) => <button key={id} aria-current={page === id ? "page" : undefined} onClick={() => { if (id === "rules") setRuleMode(mode); navigate(id); }}><Icon /><span>{label}</span></button>)}</nav>}
    {toast && <div className="toast" role="status" style={{ bottom: bottomInset + (isMain && !isKeyboardVisible ? 88 : 20) }}>{toast}</div>}
    <BottomSheet open={sheet !== null} onOpenChange={open => { if (!open) closeSheet(); }} title={sheet ? sheetTitles[sheet] : ""} description={sheet === "site" ? "切换前会再次确认，当前连接保持不变。" : "设计原型 · 仅演示操作流程"} snap={sheet === "site" ? 0.7 : 0.48}>
      <div className="guardian-sheet"><button className="sheet-close icon-button" aria-label="关闭弹层" onClick={closeSheet}><Cross2Icon /></button>
        {sheet === "site" && <><div className="site-list">{sites.map(value => <button key={value} className="site-option" onClick={() => { if (value === site) { closeSheet(); return; } setPendingSite(value); setSheet("switch"); }}><span><strong>{value}</strong>{value === site && <small>当前线路</small>}</span>{value === site ? <CheckIcon /> : <ChevronRightIcon />}</button>)}</div><button className="secondary-button" onClick={() => { setSmartStep("intro"); navigate("smart"); }}><ReloadIcon />ChatGPT / Codex 智能选线</button>{smartActive && <button className="text-button" onClick={() => simulate(() => { setSite(normalSite); setSmartActive(false); notify("已恢复常用线路（演示）"); })}>恢复常用线路 · {normalSite}</button>}</>}
        {sheet === "switch" && <><p className="sheet-question">切换到「{pendingSite}」？</p><p>{connected ? "确认后 VPN 将短暂断开并重新连接。" : "这将更新待连接的线路。"}取消会保持当前线路。</p><button className="primary-button" onClick={() => simulate(() => { setSite(pendingSite); setNormalSite(pendingSite); setSmartActive(false); appendLog(`线路切换至 ${pendingSite}`); notify(`已切换至 ${pendingSite}（演示）`); })}>确认切换</button><button className="secondary-button" onClick={closeSheet}>保持当前线路</button></>}
        {sheet === "mode" && <><p className="sheet-question">改为{modeName(pendingMode)}？</p><p>{modeHint(pendingMode)}{connected && "连接将短暂中断后重新建立。"}</p><button className="primary-button" onClick={() => simulate(() => { setMode(pendingMode); appendLog(`分流模式切换为 ${modeName(pendingMode)}`); notify(`已切换为${modeName(pendingMode)}（演示）`); })}>确认切换</button><button className="secondary-button" onClick={closeSheet}>取消</button></>}
        {sheet === "delete" && <><p className="sheet-question">移除 {deleteValue}？</p><p>只移除这条自定义规则，内置白名单不受影响。</p><button className="primary-button" onClick={() => { setRules(current => ({ ...current, [ruleMode]: current[ruleMode].filter(rule => rule.value !== deleteValue) })); setRuleError(""); closeSheet(); notify("已移除自定义规则（演示）"); }}>确认删除</button><button className="secondary-button" onClick={closeSheet}>保留规则</button></>}
        {sheet === "permission" && <><p className="sheet-question">准备建立 VPN 连接</p><p>正式安卓客户端将显示系统 VPN 授权。本页只演示允许与取消后的界面。</p><button className="primary-button" onClick={() => simulate(() => { setConnected(true); setPage("home"); setPassword(""); appendLog(`连接成功 · ${site}`); notify("连接成功（演示）"); })}>允许并连接（演示）</button><button className="secondary-button" onClick={() => { closeSheet(); setLoginError("VPN 授权已取消，尚未建立连接。"); }}>取消授权</button></>}
        {sheet === "update" && <><p className="sheet-question">更新国内 IP 数据库</p><p>更新后用于国内与国外流量的分流判断。本次预览不下载或替换实际数据库。</p><button className="primary-button" disabled={busy} onClick={() => simulate(() => { setDbUpdated(true); appendLog("IP 数据库更新完成（演示）"); notify("IP 数据库已更新（演示）"); })}>更新（演示）</button><button className="secondary-button" onClick={closeSheet}>取消</button></>}
        {sheet === "stop" && <><p className="sheet-question">停止当前连接？</p><p>正式客户端会停止 VPN 服务和通知。此处返回未连接首页。</p><button className="primary-button" onClick={() => { setConnected(false); closeSheet(); navigate("home"); appendLog("VPN 服务已停止（演示）"); }}>停止连接</button><button className="secondary-button" onClick={closeSheet}>取消</button></>}
      </div>
    </BottomSheet>
  </div>;
}

function RechargeText() {
  const [text, setText] = useState("正在读取说明…");
  useEffect(() => { let active = true; fetch("/assets/guardian/recharge.txt").then(response => { if (!response.ok) throw new Error("无法读取说明"); return response.text(); }).then(value => { if (active) setText(value); }).catch(() => { if (active) setText("说明读取失败，请联系作者。"); }); return () => { active = false; }; }, []);
  return <pre className="recharge-source">{text}</pre>;
}
