import os
from mitmproxy import ctx, http

UPSTREAM_HOST = os.getenv("SOAPBOX_UPSTREAM_HOST", "soapbox-server")
UPSTREAM_PORT = int(os.getenv("SOAPBOX_UPSTREAM_PORT", "8080"))
TARGET_SUFFIXES = tuple(
    s.strip().lower().lstrip(".")
    for s in os.getenv("TARGET_DOMAIN_SUFFIXES", "rovio.com,hatch.kids,exient.com").split(",")
    if s.strip()
)


def _matches_target(host: str) -> bool:
    h = host.lower().strip(".")
    for suffix in TARGET_SUFFIXES:
        if h == suffix or h.endswith("." + suffix):
            return True
    return False


def request(flow: http.HTTPFlow) -> None:
    orig_host = flow.request.pretty_host
    if _matches_target(orig_host):
        flow.request.headers["X-Original-Host"] = orig_host
        flow.request.scheme = "http"
        flow.request.host = UPSTREAM_HOST
        flow.request.port = UPSTREAM_PORT
        flow.request.headers["Host"] = orig_host
        ctx.log.info(f"[forward] {flow.request.method} {orig_host}{flow.request.path}")
    else:
        ctx.log.info(f"[passthrough] {flow.request.method} {orig_host}{flow.request.path}")
