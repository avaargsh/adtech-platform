"use strict";
const byId = id => document.getElementById(id);
function node(tag, value) {
  const e = document.createElement(tag);
  if (value !== undefined) e.textContent = String(value);
  return e;
}
function status(id, value, kind = "") {
  const e = byId(id); e.textContent = value; e.className = kind;
}
async function read(path) {
  const res = await fetch(path, {cache:"no-store", credentials:"same-origin", headers:{Accept:"application/json"}});
  if (!res.ok) throw new Error("Evidence unavailable");
  return res.json();
}
function exact(value) {
  if (typeof value !== "string" || !/^(0|[1-9][0-9]{0,18})$/.test(value) || BigInt(value) > 9223372036854775807n) throw new Error("Invalid exact amount");
  return value;
}
const overviewFields = {limit:"limit_nano",available:"available_nano",reserved:"reserved_nano",consumed:"consumed_nano"};
function clearOverview(message, kind = "") {
  for (const key of Object.keys(overviewFields)) byId("overview-"+key).textContent = "—";
  byId("overview-context").textContent = "";
  status("overview-status",message,kind);
}
function showOverview(p) {
  if (p.truncated || p.accounts.length !== 1) {
    clearOverview(p.accounts.length === 0 && !p.truncated ? "尚无账户证据。" : "非单一完整账户；请查看下方账户明细。",p.has_reconciliation_violations?"error":"");
    return;
  }
  const a = p.accounts[0];
  if(typeof a.campaign_id!=="string"||!a.campaign_id||typeof a.currency!=="string"||!/^[A-Z]{3}$/.test(a.currency)||!Number.isFinite(Date.parse(p.observed_at))) throw new Error("Invalid account identity");
  for (const [key,field] of Object.entries(overviewFields)) byId("overview-"+key).textContent = exact(a[field]);
  byId("overview-context").textContent = "账户 "+a.campaign_id+" · nano "+a.currency+" · 观察时间 "+p.observed_at;
  status("overview-status",p.has_reconciliation_violations?"检测到内部对账异常。":"未观察到内部对账异常。",p.has_reconciliation_violations?"error":"ok");
}
async function budget() {
  const button = byId("refresh"); button.disabled = true;
  byId("budget-table").replaceChildren(); byId("budget-time").textContent = "";
  status("budget-status", "Reading PostgreSQL…");
  clearOverview("正在读取账户证据。");
  try {
    const p = await read("/api/v1/budget");
    if (p.scope !== "synthetic-preview" || p.tenant_id !== "preview" || !Array.isArray(p.accounts) || typeof p.has_reconciliation_violations !== "boolean" || typeof p.truncated !== "boolean" || typeof p.observed_at !== "string") throw new Error("Invalid observation");
    const table = node("table"), head = node("thead"), hr = node("tr"), body = node("tbody");
    for (const label of ["Campaign","Currency","Limit","Reserved","Consumed","Available"]) hr.append(node("th",label));
    head.append(hr); table.append(head,body);
    for (const a of p.accounts) {
      if (BigInt(exact(a.reserved_nano)) + BigInt(exact(a.consumed_nano)) + BigInt(exact(a.available_nano)) !== BigInt(exact(a.limit_nano))) throw new Error("Invalid budget conservation");
      const row = node("tr");
      for (const value of [a.campaign_id,a.currency,exact(a.limit_nano),exact(a.reserved_nano),exact(a.consumed_nano),exact(a.available_nano)]) row.append(node("td",value));
      body.append(row);
    }
    showOverview(p);
    if (p.accounts.length) byId("budget-table").append(table);
    byId("budget-time").textContent = "Observed: " + p.observed_at;
    const coverage = p.truncated ? " · Limited to 100 accounts." : "";
    status("budget-status",(p.accounts.length ? "" : "No accounts. ") + (p.has_reconciliation_violations ? "Internal reconciliation violations detected." : "No internal reconciliation violations observed.") + coverage,p.has_reconciliation_violations?"error":"ok");
  } catch (_) {clearOverview("账户证据不可用，不能报告余额。","error"); status("budget-status","Evidence unavailable. No balance can be reported.","error");}
  finally {button.disabled=false;}
}
const evidenceFields = {
  claim:["generation","worker_id","claimed_at"],
  resolution:["reason","closed_generation","resolved_at"],
  decision:["currency","floor_micro_cpm","config_version","bidder_id","bid_id","campaign_id","contract_version","price_micro_cpm"],
  reservation:["state","amount_nano","currency","campaign_id","contract_version"],
  authorization:["config_version","issued_at","expires_at"],
  impression:["event_id","publisher_id","occurred_at","accepted_at"],
  journal:["event_id","campaign_id","publisher_id","currency","amount_nano","fee_nano","publisher_nano"]
};
function clearTrade() {
  byId("trade-lifecycle").replaceChildren(); byId("trade-summary").replaceChildren(); byId("trade-evidence").replaceChildren(); byId("trade-time").textContent="";
}
function tradeLifecycle(p) {
  const result=document.createDocumentFragment();
  result.append(node("h3","交易生命周期 · 证据观察"));
  const list=node("ol");list.className="trade-stages";
  const stages=[
    ["claim","交易认领","claimed_at","认领时间"],
    ["resolution","认领处理","resolved_at","处理时间"],
    ["decision","竞价决策",null,null],
    ["reservation","资金预留",null,null],
    ["authorization","交付授权","issued_at","签发时间"],
    ["impression","展示证据","accepted_at","接收时间"],
    ["journal","资金入账",null,null]
  ];
  for(const [key,label,timeField,timeLabel] of stages){
    const item=node("li");item.dataset.stage=key;
    const evidence=p[key],observed=evidence!==null;
    const heading=node("strong",label);
    const state=node("span",observed?"已观察":"未观察");state.className="stage-state"+(observed?" ok":"");
    item.append(heading,state);
    if(observed&&key==="reservation")item.append(node("p","记录状态："+String(evidence.state)));
    if(observed&&timeField&&typeof evidence[timeField]==="string"&&Number.isFinite(Date.parse(evidence[timeField]))){
      const time=node("time",evidence[timeField]);time.dateTime=evidence[timeField];
      const detail=node("p",timeLabel+"：");detail.append(time);item.append(detail);
    }
    list.append(item);
  }
  const note=node("p","按业务环节排列，并非事件实际发生顺序；未观察不等于失败，未提供的时间不推算。");note.className="note";
  result.append(list,note);return result;
}
function tradeSummary(journal) {
  const result=document.createDocumentFragment();
  result.append(node("h3","单笔资金流转"));
  if(journal===null){result.append(node("p","未观察到账本，不报告扣费或分成金额。"));return result;}
  if(typeof journal.currency!=="string"||!/^[A-Z]{3}$/.test(journal.currency))throw new Error("Invalid journal currency");
  const grid=node("dl");grid.className="trade-split";
  for(const [label,field] of [["账本扣费","amount_nano"],["平台费用","fee_nano"],["媒体分成","publisher_nano"]]){
    const card=node("div");card.append(node("dt",label),node("dd",exact(journal[field])+" nano "+journal.currency));grid.append(card);
  }
  const note=node("p","仅展示该笔合成交易的已观察账本金额，不代表真实收入或外部结算。");note.className="note";
  result.append(grid,note);return result;
}
async function trade(event) {
  event.preventDefault();
  const form=byId("trade-form"),button=form.querySelector("button");
  if(button.disabled)return;
  const auctionInput=byId("auction"), impressionInput=byId("impression");
  button.disabled=true; auctionInput.disabled=true; impressionInput.disabled=true; clearTrade();
  status("trade-status","Reading exact trade evidence…");
  try {
    const auction=auctionInput.value, impression=impressionInput.value;
    const query=new URLSearchParams({auction_id:auction, impression_id:impression});
    const p=await read("/api/v1/trade?"+query.toString());
    if(p.scope!=="synthetic-preview" || p.tenant_id!=="preview" || p.auction_id!==auction || p.impression_id!==impression || typeof p.found!=="boolean" || typeof p.observed_at!=="string") throw new Error("Invalid observation");
    byId("trade-time").textContent="Observed: "+p.observed_at;
    if (!p.found) {status("trade-status","No evidence observed for this exact key."); return;}
    const fragment=document.createDocumentFragment();
    for(const [key,fields] of Object.entries(evidenceFields)){
      const item=node("article");item.className="evidence";item.append(node("h3",key));
      if(p[key]===null){item.append(node("p","Not observed"));}
      else {
        if(!p[key] || typeof p[key]!=="object") throw new Error("Invalid evidence");
        if (key === "decision") {
          exact(p[key].floor_micro_cpm);
          if (p[key].price_micro_cpm !== null) exact(p[key].price_micro_cpm);
        }
        if (key === "reservation") exact(p[key].amount_nano);
        if (key === "journal" && BigInt(exact(p[key].fee_nano)) + BigInt(exact(p[key].publisher_nano)) !== BigInt(exact(p[key].amount_nano))) throw new Error("Invalid journal conservation");
        const dl=node("dl");
        for(const field of fields){const v=p[key][field];dl.append(node("dt",field.replaceAll("_"," ")),node("dd",v===null||v===undefined?"Not observed":v));}
        item.append(dl);
      }
      fragment.append(item);
    }
    const summary=tradeSummary(p.journal), lifecycle=tradeLifecycle(p);
    if(auctionInput.value!==auction||impressionInput.value!==impression)throw new Error("Query changed");
    byId("trade-lifecycle").append(lifecycle); byId("trade-summary").append(summary); byId("trade-evidence").append(fragment); status("trade-status","Persisted evidence observed.","ok");
  } catch (_) {clearTrade(); status("trade-status","Evidence unavailable. No trade state can be reported.","error");}
  finally {button.disabled=false; auctionInput.disabled=false; impressionInput.disabled=false;}
}
byId("refresh").addEventListener("click",budget);
byId("trade-form").addEventListener("submit",trade);
for(const id of ["auction","impression"])byId(id).addEventListener("input",()=>{
  clearTrade();status("trade-status","Enter an exact auction and impression ID.");
});
budget();

const runtimeDigest = /^runtime-sha256:[0-9a-f]{64}$/;
async function readCampaignObservation(view, version="") {
  const query=new URLSearchParams({view});
  if(view==="historical")query.set("runtime_version",version);
  const res=await fetch("/api/v1/campaign/status?"+query.toString(),{cache:"no-store",credentials:"same-origin",headers:{Accept:"application/json"}});
  if(res.status===404)return null;
  if(!res.ok)throw new Error("Unavailable");
  const p=await res.json();
  if(p.tenant_id!=="preview"||p.view!==view||typeof p.found!=="boolean"||p.serving_verified!==false||
     (view==="historical"?p.requested_runtime_version!==version:p.requested_runtime_version!==undefined))throw new Error("Invalid observation");
  if(!p.found){
    if(["generation","snapshot_version","runtime_version","worker_ids","routes"].some(k=>p[k]!==undefined))throw new Error("Invalid absence");
    return p;
  }
  if(typeof p.snapshot_version!=="string"||!p.snapshot_version)throw new Error("Missing snapshot");
  if(view==="historical"){
    if(p.runtime_version!==version||p.generation!==undefined||p.worker_ids!==undefined||!Array.isArray(p.routes)||p.routes.length>32)throw new Error("Invalid historical observation");
  }else{
    if(!Number.isSafeInteger(p.generation)||p.generation<1||p.routes!==undefined)throw new Error("Unsafe generation");
    if(view==="effective"){
      if(!runtimeDigest.test(p.runtime_version)||!Array.isArray(p.worker_ids)||!p.worker_ids.length||p.worker_ids.some(x=>typeof x!=="string"||!x))throw new Error("Invalid activation");
    }else if(p.runtime_version!==undefined||p.worker_ids!==undefined)throw new Error("Invalid desired evidence");
  }
  return p;
}
async function compareCampaign() {
  const button=byId("campaign-compare"), output=byId("campaign-comparison");
  if(button.disabled)return;
  button.disabled=true; output.replaceChildren();
  status("campaign-compare-status","正在独立读取两个配置视图…");
  try {
    const views=["desired","effective"];
    const observations=await Promise.all(views.map(async view=>{
      try{
        const data=await readCampaignObservation(view);
        return {data,at:new Date().toISOString(),state:data===null?"disabled":data.found?"found":"absent"};
      }catch(_){return {state:"unavailable",at:new Date().toISOString()};}
    }));
    const labels=["期望配置 / Desired","有效激活记录 / Effective"];
    for(let i=0;i<views.length;i++){
      const entry=observations[i], card=node("article");
      card.append(node("h4",labels[i]));
      const dl=node("dl"), field=(k,v)=>dl.append(node("dt",k),node("dd",v));
      field("读取结果",({found:"已观察",absent:"未观察到记录",disabled:"未启用只读查询",unavailable:"证据不可用"})[entry.state]);
      field("浏览器读取完成时间",entry.at);
      if(entry.state==="found"){
        field("Generation",entry.data.generation);field("Snapshot version",entry.data.snapshot_version);
        if(i===1){field("Runtime version",entry.data.runtime_version);field("记录的 Worker IDs",entry.data.worker_ids.join(", "));}
        field("实时服务验证","未验证");
      }
      card.append(dl);output.append(card);
    }
    const [d,e]=observations;
    if(d.state!=="found"||e.state!=="found"){
      status("campaign-compare-status","不能比较：至少一个视图没有可用记录。独立观察，非原子快照。","error");
    }else{
      const generationEqual=d.data.generation===e.data.generation;
      const snapshotEqual=d.data.snapshot_version===e.data.snapshot_version;
      status("campaign-compare-status",
        (generationEqual&&snapshotEqual?"版本标识一致":"版本标识存在差异")+
        " · Generation "+(generationEqual?"相同":"不同")+" · Snapshot "+(snapshotEqual?"相同":"不同")+"。独立观察，非原子快照；未验证实时服务。");
    }
  }finally{button.disabled=false;}
}
byId("campaign-compare").addEventListener("click",compareCampaign);
function resetCampaign() {
  byId("campaign-evidence").replaceChildren();
  const historical = byId("campaign-view").value === "historical";
  byId("campaign-version").disabled = !historical;
  byId("campaign-version").required = historical;
  if (!historical) byId("campaign-version").value = "";
  status("campaign-status","Select one configuration view. Optional local reader capability required.");
}
async function campaign(event) {
  event.preventDefault();
  const button=byId("campaign-read"), select=byId("campaign-view"), input=byId("campaign-version");
  const view=select.value, version=view==="historical"?input.value:"";
  byId("campaign-evidence").replaceChildren();
  if (view==="historical"&&!runtimeDigest.test(version)) {
    status("campaign-status","Enter the exact immutable runtime digest.","error"); return;
  }
  button.disabled=true; select.disabled=true; input.disabled=true;
  status("campaign-status","Reading canonical configuration…");
  try {
    const p=await readCampaignObservation(view,version);
    if(p===null){status("campaign-status","Configuration observation is not enabled.");return;}
    if(!p.found){status("campaign-status","No configuration observed for this exact view.");return;}
    const dl=node("dl");
    const field=(key,value)=>dl.append(node("dt",key),node("dd",value));
    field("View",view); field("Snapshot version",p.snapshot_version);
    if(view==="historical"){
      field("Runtime version",p.runtime_version);
    } else {
      field("Generation",p.generation);
      if(view==="effective"){
        field("Runtime version",p.runtime_version);field("Recorded worker IDs",p.worker_ids.join(", "));
      }
    }
    field("Serving verified","No — observation only");
    const fragment=document.createDocumentFragment();fragment.append(dl);
    if(view==="historical"){
      const wrap=node("div");wrap.className="route-table";
      const table=node("table"),head=node("thead"),hr=node("tr"),body=node("tbody");
      const keys=["bidder_id","campaign_id","publisher_id","creative_id","contract_version","currency","fee_bps","ttl_seconds"];
      for(const key of keys)hr.append(node("th",key.replaceAll("_"," ")));
      head.append(hr);table.append(head,body);
      for(const route of p.routes){
        if(!route||keys.slice(0,6).some(k=>typeof route[k]!=="string"||!route[k])||keys.slice(6).some(k=>!Number.isSafeInteger(route[k])||route[k]<0))throw new Error("Invalid route");
        const row=node("tr");for(const key of keys)row.append(node("td",route[key]));body.append(row);
      }
      wrap.append(table);fragment.append(wrap);
    }
    byId("campaign-evidence").append(fragment);status("campaign-status","Persisted configuration observed.","ok");
  }catch(_){byId("campaign-evidence").replaceChildren();status("campaign-status","Configuration evidence unavailable. No configuration state can be reported.","error");}
  finally{button.disabled=false;select.disabled=false;input.disabled=view!=="historical";}
}
byId("campaign-view").addEventListener("change",resetCampaign);
byId("campaign-version").addEventListener("input",()=>{byId("campaign-evidence").replaceChildren();status("campaign-status","Read the exact requested version.");});
byId("campaign-form").addEventListener("submit",campaign);

const opsLabels={reachable:"连接可达",unavailable:"连接不可用",not_enabled:"未启用"};
const opsFields={"ops-source":"source_database","ops-config":"config_reader","ops-runtime":"runtime_reader"};
function clearOperations(label){
  for(const id of Object.keys(opsFields)) status(id,label,"ops-state");
  byId("ops-time").textContent="";
}
async function operations(){
  const button=byId("ops-refresh");button.disabled=true;
  clearOperations("探测中");status("ops-status","正在探测受限连接…");
  try{
    const p=await read("/api/v1/operations");
    if(!p||typeof p.observed_at!=="string"||!Number.isFinite(Date.parse(p.observed_at))||
       !Object.values(opsFields).every(key=>Object.hasOwn(opsLabels,p[key]))||
       p.source_database==="not_enabled")throw new Error("Invalid observation");
    for(const [id,key] of Object.entries(opsFields)){
      const s=p[key];status(id,opsLabels[s],"ops-state "+(s==="reachable"?"ok":s==="unavailable"?"error":""));
    }
    byId("ops-time").textContent="观察时间（UTC）："+p.observed_at;
    status("ops-status","本次连接观察完成；不代表整体服务健康。");
  }catch(_){
    clearOperations("未知");status("ops-status","连接观察不可用；未保留旧状态。","error");
  }finally{button.disabled=false;}
}
byId("ops-refresh").addEventListener("click",operations);
