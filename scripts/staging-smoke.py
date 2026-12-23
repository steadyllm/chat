#!/usr/bin/env python3
"""Read-only HTTP acceptance checks for the isolated SteadyLLM image."""
import argparse
import json
import time
import urllib.error
import urllib.request
from urllib.parse import urlsplit


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", default="http://127.0.0.1:18080")
    parser.add_argument("--commit", required=True, help="Expected full source commit SHA")
    parser.add_argument("--timeout", type=int, default=120)
    args = parser.parse_args()
    base = args.base_url.rstrip("/")
    target = urlsplit(base)
    if (
        target.scheme != "http"
        or target.hostname != "127.0.0.1"
        or target.username
        or target.password
        or target.path
        or target.query
        or target.fragment
    ):
        raise SystemExit("Smoke test is restricted to the isolated loopback deployment")
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())

    def request(path):
        try:
            response = opener.open(base + path, timeout=5)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            return response.status, response.headers, response.read()

    deadline = time.monotonic() + args.timeout
    while True:
        try:
            status, _, body = request("/readyz")
            if status == 200 and json.loads(body).get("checks", {}).get("db") == "ok":
                break
        except (OSError, ValueError):
            pass
        if time.monotonic() >= deadline:
            raise SystemExit("Staging database/service did not become ready")
        time.sleep(2)

    status, _, body = request("/healthz")
    assert status == 200 and json.loads(body)["status"] == "ok", "health check failed"
    status, _, body = request("/api/v1/version")
    assert status == 200 and json.loads(body)["commit"] == args.commit, "image commit mismatch"
    status, _, body = request("/api/v1/branding")
    branding = json.loads(body)["data"]
    assert status == 200, "branding API failed"
    assert branding["userCenterURL"] == "https://my.steadyllm.com/", "wrong user center"
    assert branding["subscriptionURL"] == "https://my.steadyllm.com/#/plan?category=chat", "wrong subscription link"
    assert branding["contactURL"] == "https://www.steadyllm.com/contact/", "wrong contact link"

    for path in ("/settings/about", "/settings/about/", "/settings/about.html", "/settings/about/index.html"):
        status, headers, _ = request(path)
        assert status == 307 and headers.get("Location") == "/settings/general", "retired about page: " + path
        assert headers.get("Cache-Control") == "no-store", "retired route is cacheable"

    for path in ("/chat", "/settings/general", "/admin/about"):
        status, headers, body = request(path)
        assert status == 200, "missing exported page: " + path
        assert "text/html" in headers.get("Content-Type", ""), "not HTML: " + path
        assert body.lstrip().lower().startswith(b"<!doctype html>"), "invalid HTML export: " + path

    print("PASS: readiness, PostgreSQL connection, health, commit, branding links, retired About redirects and static pages")


if __name__ == "__main__":
    main()
