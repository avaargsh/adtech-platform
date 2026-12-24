"""Chromium contract checks with synthetic fetch test doubles; not DB E2E."""
import argparse
import copy
import json
import os
from pathlib import Path
from playwright.sync_api import sync_playwright, expect

BASE = {"scope":"synthetic-preview","tenant_id":"preview","observed_at":"2026-12-16T12:00:00Z"}
ACCOUNT = {"campaign_id":"c","currency":"USD","limit_nano":"9223372036854775807","reserved_nano":"101","consumed_nano":"202","available_nano":"9223372036854775504"}
BUDGET = {**BASE,"accounts":[ACCOUNT],"truncated":False,"has_reconciliation_violations":False}
TRADE = {**BASE,"auction_id":"a","impression_id":"i","found":True,"claim":None,"resolution":None,"decision":None,"reservation":None,"authorization":None,"impression":None,"journal":{"event_id":"e","campaign_id":"c","publisher_id":"pub","currency":"USD","amount_nano":"9223372036854775807","fee_nano":"1","publisher_nano":"9223372036854775806"}}

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--assets", type=Path, default=Path(__file__).resolve().parents[2]/"internal/demoweb/assets")
    parser.add_argument("--chromium", default=os.environ.get("CHROMIUM_EXECUTABLE"))
    args=parser.parse_args()
    html=(args.assets/"index.html").read_text(); js=(args.assets/"console.js").read_text(); css=(args.assets/"console.css").read_text()
    cases=[]
    with sync_playwright() as p:
        browser=p.chromium.launch(executable_path=args.chromium, args=["--no-sandbox"] if os.geteuid()==0 else [])
        page=browser.new_page()
        errors=[]
        page.on("pageerror",lambda error: errors.append(str(error)))
        state={"budget":BUDGET,"trade":TRADE,"status":200}
        # In-memory DOM and synthetic fetch responses only. No navigation or network.
        page.set_content(html.replace('<link rel="stylesheet" href="/assets/console.css">','').replace('<script defer src="/assets/console.js"></script>',''))
        page.add_style_tag(content=css)
        page.expose_function("fixtureRead", lambda path: {"status":200,"body":json.dumps(state["budget"])} if path=="/api/v1/budget" else {"status":state["status"],"body":json.dumps(state["trade"])})
        page.evaluate("""() => {window.fetch=async path=>{const r=await window.fixtureRead(path);return {ok:r.status>=200&&r.status<300,json:async()=>JSON.parse(r.body)}}}""")
        page.add_script_tag(content=js)
        expect(page.locator("#refresh")).to_be_enabled()
        def check(label,fn):
            try: fn(); cases.append((label,True)); print("PASS",label)
            except AssertionError: cases.append((label,False)); print("FAIL",label)
        def navigation_semantics():
            expect(page.get_by_role("navigation", name="演示版导航")).to_have_attribute("lang", "zh-CN")
            expect(page.get_by_role("heading", level=1)).to_have_count(1)
            expect(page.locator("h1#overview-title")).to_be_visible()
            expect(page.get_by_role("heading", name="Budget & Billing", level=2)).to_be_visible()
        check("Chinese navigation and unique page heading", navigation_semantics)
        def readable_font_stack():
            heading=page.locator("#overview-title")
            family=heading.evaluate("(e) => getComputedStyle(e).fontFamily")
            assert "Noto Sans CJK SC" in family and "DejaVu Sans" in family
            assert heading.evaluate("(e) => e.getBoundingClientRect().height") > 20
            assert "让广告交易可理解" in heading.inner_text()
        check("Chinese heading uses explicit readable fallback and actual layout",readable_font_stack)
        def engineering_index():
            expect(page.get_by_role("navigation", name="演示版导航").get_by_role("link", name="工程证据")).to_have_attribute("href", "#engineering")
            expect(page.locator("#engineering-scope")).to_contain_text("历史验收记录")
            expect(page.locator("#engineering-scope")).to_contain_text("当前运行二进制的提交身份未验证")
            expect(page.locator("#engineering-historical-head")).to_have_text("65111354ba17ba528070e020da28324eeb95e9c0")
            expect(page.locator("#engineering").get_by_role("link", name="查看历史 CI 运行")).to_have_attribute("href", "https://github.com/avaargsh/adtech-platform/actions/runs/49829739091")
            expect(page.locator("#engineering button")).to_have_count(0)
        check("historical evidence index is explicit and read-only", engineering_index)
        def budget(response, good):
            state["budget"]=response; page.locator("#refresh").click()
            expect(page.locator("#budget-status")).to_contain_text("No internal reconciliation" if good else "Evidence unavailable",timeout=1500)
            if good:
                expect(page.locator("#budget-table")).to_contain_text("9223372036854775807")
                expect(page.locator("#overview-limit")).to_have_text("9223372036854775807")
            else:
                expect(page.locator("#budget-table")).to_be_empty()
                expect(page.locator(".metric strong")).to_have_text(["—"]*4)
                expect(page.locator("#overview-context")).to_be_empty()
        def trade(response, good, code=200):
            state.update(trade=response,status=code)
            page.locator("#auction").fill("a"); page.locator("#impression").fill("i"); page.get_by_role("button",name="Find trade").click()
            expect(page.locator("#trade-status")).to_contain_text("Persisted evidence" if good else "Evidence unavailable",timeout=1500)
            if good: expect(page.locator("#trade-evidence")).to_contain_text("9223372036854775807")
            else:
                expect(page.locator("#trade-evidence")).to_be_empty()
                expect(page.locator("#trade-summary")).to_be_empty()
                expect(page.locator("#trade-lifecycle")).to_be_empty()
        check("exact int64 budget",lambda:budget(BUDGET,True))
        def no_overview(response):
            state["budget"]=response; page.locator("#refresh").click()
            expect(page.locator("#refresh")).to_be_enabled()
            expect(page.locator(".metric strong")).to_have_text(["—"]*4)
            expect(page.locator("#overview-context")).to_be_empty()
        check("multiple currencies never aggregated",lambda:no_overview({**BUDGET,"accounts":[ACCOUNT,{**ACCOUNT,"currency":"EUR","campaign_id":"d"}]}))
        check("truncated account observation withheld",lambda:no_overview({**BUDGET,"truncated":True}))
        check("empty account observation withheld",lambda:no_overview({**BUDGET,"accounts":[]}))
        check("restore exact account evidence",lambda:budget(BUDGET,True))
        check("exact int64 journal",lambda:trade(TRADE,True))
        def lifecycle():
            trade(TRADE,True)
            expect(page.locator("#trade-lifecycle li")).to_have_count(7)
            expect(page.locator("#trade-lifecycle li[data-stage=journal] .stage-state")).to_have_text("已观察")
            expect(page.locator("#trade-lifecycle li[data-stage=claim] .stage-state")).to_have_text("未观察")
            expect(page.locator("#trade-lifecycle li[data-stage=journal] time")).to_have_count(0)
            page.locator("#impression").fill("another")
            expect(page.locator("#trade-lifecycle")).to_be_empty()
        check("lifecycle reports only observed stages and clears on edit",lifecycle)
        def observed_claim():
            trade({**TRADE,"claim":{"generation":"1","worker_id":"w","claimed_at":"2026-12-16T12:00:00Z"}},True)
            expect(page.locator("#trade-lifecycle li[data-stage=claim] time")).to_have_attribute("datetime","2026-12-16T12:00:00Z")
        check("lifecycle preserves exact source timestamp",observed_claim)
        def journal_summary():
            trade(TRADE,True)
            expect(page.locator("#trade-summary .trade-split dd")).to_have_text(["9223372036854775807 nano USD","1 nano USD","9223372036854775806 nano USD"])
            page.locator("#auction").fill("another")
            expect(page.locator("#trade-summary")).to_be_empty()
            expect(page.locator("#trade-evidence")).to_be_empty()
            expect(page.locator("#trade-time")).to_be_empty()
        check("exact journal summary and query change invalidation",journal_summary)
        def absent_journal():
            state.update(trade={**TRADE,"journal":None,"claim":{"generation":"1","worker_id":"w","claimed_at":None}},status=200)
            page.locator("#auction").fill("a")
            page.locator("#impression").fill("i")
            page.get_by_role("button",name="Find trade").click()
            expect(page.locator("#trade-status")).to_contain_text("Persisted evidence")
            expect(page.locator("#trade-summary")).to_contain_text("未观察到账本")
            expect(page.locator("#trade-summary .trade-split")).to_have_count(0)
        check("absent journal never displays zero or inferred money",absent_journal)
        bad=copy.deepcopy(TRADE); bad["journal"]["amount_nano"]=9223372036854775807
        check("reject JSON numeric journal",lambda:trade(bad,False))
        bad2=copy.deepcopy(TRADE); bad2["journal"]["fee_nano"]="2"
        check("reject nonconserving journal",lambda:trade(bad2,False))
        bad_currency=copy.deepcopy(TRADE); bad_currency["journal"]["currency"]=""
        check("reject invalid journal currency",lambda:trade(bad_currency,False))
        bad3=copy.deepcopy(BUDGET); bad3["accounts"][0]["available_nano"]="1"
        check("reject nonconserving budget",lambda:budget(bad3,False))
        bad4=copy.deepcopy(TRADE); bad4["journal"]["publisher_nano"]="9223372036854775808"
        check("reject out-of-range int64",lambda:trade(bad4,False))
        check("503 clears stale trade",lambda:trade({"error":"evidence_unavailable"},False,503))
        check("no uncaught page errors",lambda: (_ for _ in ()).throw(AssertionError(errors)) if errors else None)
        browser.close()
    print(f"{sum(ok for _,ok in cases)}/{len(cases)} PASS")
    if not all(ok for _,ok in cases): raise SystemExit(1)
if __name__=="__main__": main()
