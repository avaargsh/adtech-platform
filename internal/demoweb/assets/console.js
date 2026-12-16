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
async function trade(event) {
  event.preventDefault();
  const form=byId("trade-form"),button=form.querySelector("button");
  button.disabled=true; byId("trade-evidence").replaceChildren(); byId("trade-time").textContent="";
  status("trade-status","Reading exact trade evidence…");
  try {
    const auction=byId("auction").value, impression=byId("impression").value;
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
    byId("trade-evidence").append(fragment); status("trade-status","Persisted evidence observed.","ok");
  } catch (_) {byId("trade-time").textContent=""; status("trade-status","Evidence unavailable. No trade state can be reported.","error");}
  finally {button.disabled=false;}
}
byId("refresh").addEventListener("click",budget);
byId("trade-form").addEventListener("submit",trade);
budget();

const runtimeDigest = /^runtime-sha256:[0-9a-f]{64}$/;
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
    const query=new URLSearchParams({view});
    if(view==="historical")query.set("runtime_version",version);
    const res=await fetch("/api/v1/campaign/status?"+query.toString(),{cache:"no-store",credentials:"same-origin",headers:{Accept:"application/json"}});
    if(res.status===404){status("campaign-status","Configuration observation is not enabled.");return;}
    if(!res.ok)throw new Error("Unavailable");
    const p=await res.json();
    if(p.tenant_id!=="preview"||p.view!==view||typeof p.found!=="boolean"||p.serving_verified!==false||
       (view==="historical"?p.requested_runtime_version!==version:p.requested_runtime_version!==undefined))throw new Error("Invalid observation");
    if(!p.found){
      if(["generation","snapshot_version","runtime_version","worker_ids","routes"].some(k=>p[k]!==undefined))throw new Error("Invalid absence");
      status("campaign-status","No configuration observed for this exact view.");return;
    }
    if(typeof p.snapshot_version!=="string"||!p.snapshot_version)throw new Error("Missing snapshot");
    const dl=node("dl");
    const field=(key,value)=>dl.append(node("dt",key),node("dd",value));
    field("View",view); field("Snapshot version",p.snapshot_version);
    if(view==="historical"){
      if(p.runtime_version!==version||p.generation!==undefined||p.worker_ids!==undefined||!Array.isArray(p.routes)||p.routes.length>32)throw new Error("Invalid historical observation");
      field("Runtime version",p.runtime_version);
    } else {
      if(!Number.isSafeInteger(p.generation)||p.generation<1||p.routes!==undefined)throw new Error("Unsafe generation");
      field("Generation",p.generation);
      if(view==="effective"){
        if(!runtimeDigest.test(p.runtime_version)||!Array.isArray(p.worker_ids)||!p.worker_ids.length||p.worker_ids.some(x=>typeof x!=="string"||!x))throw new Error("Invalid activation");
        field("Runtime version",p.runtime_version);field("Recorded worker IDs",p.worker_ids.join(", "));
      }else if(p.runtime_version!==undefined||p.worker_ids!==undefined)throw new Error("Invalid desired evidence");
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
