"""Spike 0005 browser check: log in to the stand-in dashboard and confirm Syncthing's GUI works inside its iframe."""
import sys
from playwright.sync_api import sync_playwright

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://caddy:8080"
SHOT = sys.argv[2] if len(sys.argv) > 2 else None
failures, console_errors = [], []

with sync_playwright() as p:
    browser = p.chromium.launch()
    page = browser.new_page(viewport={"width": 1280, "height": 900})
    page.on("console", lambda m: m.type == "error" and console_errors.append(m.text))
    page.on("response", lambda r: r.status >= 400 and failures.append(f"{r.status} {r.url}"))
    page.goto(BASE + "/")
    page.fill("input[name=password]", "spike-password")
    page.click("button")
    frame = page.frame_locator("#st")
    frame.get_by_text("This Device").first.wait_for(timeout=20000)
    # A state-changing request from inside the frame, as the GUI makes them (the browser adds Sec-Fetch-Site).
    st = next(f for f in page.frames if "/syncthing/" in f.url)
    status = st.evaluate("fetch('rest/system/pause', {method: 'POST'}).then(r => r.status)")
    page.wait_for_timeout(2000)
    if SHOT:
        page.screenshot(path=SHOT)
    print("Syncthing GUI rendered in the iframe: yes")
    print("POST from inside the frame:", status)
    print("failed requests:", failures or "none")
    print("console errors:", console_errors or "none")
    browser.close()
