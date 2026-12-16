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
async function budget() {
  const button = byId("refresh"); button.disabled = true;
  byId("budget-table").replaceChildren(); byId("budget-time").textContent = "";
  status("budget-status", "Reading PostgreSQL…");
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
    if (p.accounts.length) byId("budget-table").append(table);
    byId("budget-time").textContent = "Observed: " + p.observed_at;
    const coverage = p.truncated ? " · Limited to 100 accounts." : "";
    status("budget-status",(p.accounts.length ? "" : "No accounts. ") + (p.has_reconciliation_violations ? "Internal reconciliation violations detected." : "No internal reconciliation violations observed.") + coverage,p.has_reconciliation_violations?"error":"ok");
  } catch (_) {status("budget-status","Evidence unavailable. No balance can be reported.","error");}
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
