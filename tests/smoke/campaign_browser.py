"""Real Chromium Campaign observations against the isolated console, no fetch mocks."""
import argparse
import json
from browser_evidence import capture
from playwright.sync_api import sync_playwright, expect

BASE="http://127.0.0.1:8787"
MISSING="runtime-sha256:"+"0"*64

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument("state",choices=["active","diverged","unavailable","recovered"])
    parser.add_argument("--desired",type=json.loads)
    parser.add_argument("--effective",type=json.loads)
    parser.add_argument("--historical",type=json.loads)
    args=parser.parse_args()
    with sync_playwright() as p:
        browser=p.chromium.launch(headless=True)
        page=browser.new_page(viewport={"width":1280,"height":900}, reduced_motion="reduce")
        errors=[]
        page.on("pageerror",lambda e: errors.append(str(e)))
        page.goto(BASE+"/",wait_until="domcontentloaded")
        expect(page.get_by_role("heading",name="Campaign Management")).to_be_visible()
        def read(view,expected=None,version=""):
            page.locator("#campaign-view").select_option(view)
            if view=="historical":
                page.locator("#campaign-version").fill(version)
            with page.expect_response(lambda r:"/api/v1/campaign/status?" in r.url) as pending:
                page.locator("#campaign-read").click()
            response=pending.value
            if expected is None:
                assert response.status==503
                expect(page.locator("#campaign-status")).to_contain_text("Configuration evidence unavailable")
                expect(page.locator("#campaign-evidence")).to_be_empty()
            else:
                assert response.status==200
                actual=response.json()
                assert actual==expected,(actual,expected)
                if not expected["found"]:
                    expect(page.locator("#campaign-status")).to_have_text("No configuration observed for this exact view.")
                    expect(page.locator("#campaign-evidence")).to_be_empty()
                else:
                    expect(page.locator("#campaign-status")).to_have_text("Persisted configuration observed.")
                    expect(page.locator("#campaign-evidence")).to_contain_text(expected["snapshot_version"])
                    expect(page.locator("#campaign-evidence")).to_contain_text("No — observation only")
                    if "generation" in expected:
                        expect(page.locator("#campaign-evidence dd").nth(2)).to_have_text(str(expected["generation"]))
                    if "routes" in expected:
                        expect(page.locator("#campaign-evidence tbody tr")).to_have_count(len(expected["routes"]))
            expect(page.locator("#campaign-read")).to_be_enabled()
        page.locator("#campaign-compare").click()
        expect(page.locator("#campaign-compare")).to_be_enabled()
        comparison=page.locator("#campaign-comparison")
        expect(comparison.locator("article")).to_have_count(2)
        if args.state=="unavailable":
            expect(page.locator("#campaign-compare-status")).to_contain_text("不能比较")
            expect(comparison).not_to_contain_text("snapshot-sha256:")
        else:
            expect(comparison.locator("article").nth(0)).to_contain_text(args.desired["snapshot_version"])
            expect(comparison.locator("article").nth(1)).to_contain_text(args.effective["runtime_version"])
            expect(page.locator("#campaign-compare-status")).to_contain_text("版本标识存在差异" if args.state in ("diverged","recovered") else "版本标识一致")
            expect(page.locator("#campaign-compare-status")).to_contain_text("非原子快照")
        if args.state!="unavailable":
            expect(comparison.locator("article").nth(0).locator("dd").nth(2)).to_have_text(str(args.desired["generation"]))
            expect(comparison.locator("article").nth(1).locator("dd").nth(2)).to_have_text(str(args.effective["generation"]))
        capture(page,"campaign-"+args.state, "section[aria-labelledby=campaign-title]")
        if args.state=="unavailable":
            read("desired")
            read("effective")
        else:
            assert args.desired["generation"]==(2 if args.state in ("diverged","recovered") else 1)
            assert args.effective["generation"]==1
            assert args.historical["routes"]
            read("desired",args.desired)
            read("effective",args.effective)
            version=args.effective["runtime_version"]
            read("historical",args.historical,version)
            if args.state=="active":
                page.set_viewport_size({"width":1180,"height":820})
                assert page.evaluate("document.documentElement.scrollWidth <= window.innerWidth"), "page overflows iPad landscape"
                expect(page.locator("#campaign-evidence")).to_contain_text(version)
                capture(page,"campaign-historical","section[aria-labelledby=campaign-title]")
                page.set_viewport_size({"width":1280,"height":900})
            read("historical",{"tenant_id":"preview","view":"historical","found":False,"serving_verified":False,"requested_runtime_version":MISSING},MISSING)
            for query in ("view=desired&tenant=other","view=desired&view=effective","view=historical&runtime_version=bad"):
                assert page.request.get(BASE+"/api/v1/campaign/status?"+query).status==400
            assert page.request.post(BASE+"/api/v1/campaign/status?view=desired").status==405
        assert not errors,errors
        browser.close()
    print("PASS: real Chromium Campaign observation",args.state)

if __name__=="__main__":
    main()
