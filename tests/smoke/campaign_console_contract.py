"""Campaign DOM contract with fixture fetches; not PostgreSQL acceptance."""
import json
from pathlib import Path
from playwright.sync_api import sync_playwright, expect

ASSETS=Path(__file__).resolve().parents[2]/"internal/demoweb/assets"
VERSION="runtime-sha256:"+"a"*64
SNAPSHOT="snapshot-sha256:"+"b"*64

def main():
    with sync_playwright() as p:
        browser=p.chromium.launch()
        page=browser.new_page()
        errors=[]
        page.on("pageerror",lambda error:errors.append(str(error)))
        state={"status":200,"body":{"tenant_id":"preview","view":"desired","found":True,"generation":5,"snapshot_version":SNAPSHOT,"serving_verified":False}}
        def fixture(path):
            if path=="/api/v1/budget":
                return {"status":200,"body":json.dumps({"scope":"synthetic-preview","tenant_id":"preview","observed_at":"2026-12-16T12:00:00Z","accounts":[],"truncated":False,"has_reconciliation_violations":False})}
            assert path.startswith("/api/v1/campaign/status?")
            return {"status":state["status"],"body":json.dumps(state["body"])}
        page.set_content((ASSETS/"index.html").read_text().replace('<link rel="stylesheet" href="/assets/console.css">','').replace('<script defer src="/assets/console.js"></script>',''))
        page.expose_function("fixtureRead",fixture)
        page.evaluate("""() => {window.fetch=async path=>{const r=await window.fixtureRead(path);return {ok:r.status>=200&&r.status<300,status:r.status,json:async()=>JSON.parse(r.body)}}}""")
        page.add_script_tag(content=(ASSETS/"console.js").read_text())
        expect(page.get_by_role("heading",name="Campaign Management")).to_be_visible()
        page.locator("#campaign-view").select_option("desired")
        page.locator("#campaign-read").click()
        expect(page.locator("#campaign-status")).to_have_text("Persisted configuration observed.")
        expect(page.locator("#campaign-evidence")).to_contain_text("5")
        state.update(status=503,body={"error":"evidence_unavailable"})
        page.locator("#campaign-read").click()
        expect(page.locator("#campaign-status")).to_contain_text("Configuration evidence unavailable")
        expect(page.locator("#campaign-evidence")).to_be_empty()
        state.update(status=200,body={"tenant_id":"preview","view":"effective","found":False,"serving_verified":False})
        page.locator("#campaign-view").select_option("effective")
        page.locator("#campaign-read").click()
        expect(page.locator("#campaign-status")).to_have_text("No configuration observed for this exact view.")
        expect(page.locator("#campaign-evidence")).to_be_empty()
        state.update(body={"tenant_id":"preview","view":"historical","found":True,"requested_runtime_version":VERSION,"runtime_version":VERSION,"snapshot_version":SNAPSHOT,"serving_verified":False,"routes":[{"bidder_id":"dsp","campaign_id":"c","publisher_id":"pub","creative_id":"creative","contract_version":"v1","currency":"USD","fee_bps":1500,"ttl_seconds":60}]})
        page.locator("#campaign-view").select_option("historical")
        page.locator("#campaign-version").fill(VERSION)
        page.locator("#campaign-read").click()
        expect(page.locator("#campaign-status")).to_have_text("Persisted configuration observed.")
        expect(page.locator("#campaign-evidence")).to_contain_text("creative")
        state["body"]["serving_verified"]=True
        page.locator("#campaign-read").click()
        expect(page.locator("#campaign-status")).to_contain_text("Configuration evidence unavailable")
        expect(page.locator("#campaign-evidence")).to_be_empty()
        assert not errors,errors
        browser.close()
    print("PASS: Campaign fixture DOM observation, absence, stale clearing, historical route and serving rejection")

if __name__=="__main__":
    main()
