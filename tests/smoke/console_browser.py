"""Real Chromium assertions against the Compose console, no mocked network."""
import argparse
import re
from browser_evidence import capture, STATES
from playwright.sync_api import sync_playwright, expect

BASE = "http://127.0.0.1:8787"

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("state", choices=STATES)
    args = parser.parse_args()
    state = "consumed" if args.state in ("recovered", "config-unavailable", "config-recovered") else args.state
    config_state = "连接不可用" if args.state == "config-unavailable" else "连接可达"
    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        page = browser.new_page(viewport={"width": 1280, "height": 900})
        errors = []
        bad_responses = []
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.on("response", lambda r: bad_responses.append((r.status, r.url)) if r.status >= 400 and not r.url.endswith("/favicon.ico") else None)
        page.goto(BASE + "/", wait_until="domcontentloaded", timeout=15000)
        expect(page.get_by_role("heading", name="Budget & Billing")).to_be_visible()
        expect(page.locator("#overview-title")).to_be_visible()
        expect(page.locator("nav a[href='#trade-title']")).to_be_visible()
        expect(page.get_by_role("heading", name="Auction Explorer")).to_be_visible()
        if state == "unavailable":
            expect(page.locator("#budget-status")).to_have_text("Evidence unavailable. No balance can be reported.", timeout=10000)
            expect(page.locator("#budget-table tbody tr")).to_have_count(0)
            expect(page.locator("#budget-time")).to_be_empty()
            expect(page.locator(".metric strong")).to_have_text(["—"]*4)
            expect(page.locator("#overview-context")).to_be_empty()
        else:
            expect(page.locator("#budget-status")).to_have_text("No internal reconciliation violations observed.", timeout=10000)
            values = {
                "initial": ["c","USD","100000","0","0","100000"],
                "reserved": ["c","USD","100000","101","0","99899"],
                "consumed": ["c","USD","100000","0","101","99899"],
                "released": ["c","USD","100000","0","101","99899"],
            }[state]
            expect(page.locator("#budget-table tbody tr")).to_have_count(1)
            expect(page.locator("#budget-table tbody td")).to_have_text(values)
            expect(page.locator("#budget-time")).to_contain_text("Observed:")
            expect(page.locator(".metric strong")).to_have_text([values[2],values[5],values[3],values[4]])
            expect(page.locator("#overview-context")).to_contain_text("nano USD")
        expect(page.locator("#operations-title")).to_be_visible()
        page.locator("#ops-refresh").click()
        expect(page.locator("#ops-source")).to_have_text("连接不可用" if state == "unavailable" else "连接可达", timeout=10000)
        expect(page.locator("#ops-config")).to_have_text(config_state)
        expect(page.locator("#ops-runtime")).to_have_text(config_state)
        expect(page.locator("#ops-time")).to_contain_text("UTC")
        page.get_by_label("Auction ID").fill("expires" if state=="released" else "evidence-paid")
        page.get_by_label("Impression ID").fill("i")
        page.get_by_role("button", name="Find trade").click()
        if state == "unavailable":
            expect(page.locator("#trade-status")).to_have_text("Evidence unavailable. No trade state can be reported.", timeout=10000)
            expect(page.locator("#trade-evidence article")).to_have_count(0)
            expect(page.locator("#trade-time")).to_be_empty()
            assert len(bad_responses) == 2 and all(code == 503 and "/api/v1/" in url for code,url in bad_responses), bad_responses
        elif state == "initial":
            expect(page.locator("#trade-status")).to_have_text("No evidence observed for this exact key.")
            expect(page.locator("#trade-evidence article")).to_have_count(0)
        else:
            expect(page.locator("#trade-status")).to_have_text("Persisted evidence observed.")
            expect(page.locator("#trade-evidence article")).to_have_count(7)
            reservation = page.locator("article").filter(has=page.get_by_role("heading", name="reservation", exact=True))
            expect(reservation.locator("dd").first).to_have_text(state)
            journal = page.locator("article").filter(has=page.get_by_role("heading", name="journal", exact=True))
            if state == "consumed":
                expect(journal.locator("dd")).to_have_text(["event-evidence-paid","c","pub","USD","101","15","86"])
            else:
                expect(journal).to_contain_text("Not observed")
            expect(page.locator("#trade-time")).to_contain_text("Observed:")
        if state != "unavailable":
            assert not bad_responses, bad_responses
        assert not errors, errors
        assert not re.search(r"authorization_id|token_digest|payload_sha256|postgres://", page.locator("body").inner_text())
        capture(page, args.state)
        browser.close()
    print("PASS: real Chromium preview observation", args.state)

if __name__ == "__main__":
    main()
