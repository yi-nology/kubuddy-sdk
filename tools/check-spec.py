#!/usr/bin/env python3
"""Validate spec/ artifacts for internal consistency (stdlib only)."""

from __future__ import annotations

import json
import pathlib
import sys

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent
SPEC = REPO_ROOT / "spec"
FIXTURES = SPEC / "fixtures"

REQUIRED_FIXTURES = [
    "cluster_list_page.json",
    "envelope_success.json",
    "envelope_error_forbidden.json",
    "problem_detail_not_found.json",
    "change_plan_list.json",
    "change_plan_detail.json",
    "change_plan_operation_error.json",
    "audit_events_page.json",
    "healthz.json",
    "deployment-observation.json",
    "readyz_not_ready.json",
    "mcp_sse_tools_list.sse",
]


def fail(msg: str) -> None:
    print("spec check FAILED: " + msg, file=sys.stderr)
    raise SystemExit(1)


def load_json(path: pathlib.Path):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:  # noqa: BLE001 - report and fail
        fail(f"{path.relative_to(REPO_ROOT)}: invalid JSON: {exc}")


def main() -> int:
    routes_doc = load_json(SPEC / "rest" / "routes.json")
    routes = routes_doc.get("routes", [])
    if routes_doc.get("routeCount") != len(routes):
        fail("routes.json routeCount mismatch")
    keys = {(r["method"], r["path"]) for r in routes}
    if len(keys) != len(routes) or len(routes) < 184:
        fail("routes.json has duplicate entries or an incomplete inventory")
    if ("POST", "/api/auth.kuboard.cn/v4/oidc/logout") not in keys:
        fail("authenticated OIDC logout is missing")
    if ("POST", "/api/anonymous.kuboard.cn/v4/oidc/logout") in keys:
        fail("retired anonymous OIDC logout must not be advertised")
    if any(method == "ANY" for method, _ in keys):
        fail("use the methods registered by the server")

    tools_doc = load_json(SPEC / "mcp" / "tools.json")
    tools = tools_doc.get("tools", [])
    if not tools:
        fail("mcp/tools.json has no tools")
    if tools_doc.get("toolCount") not in (None, len(tools)):
        fail("mcp/tools.json toolCount mismatch")
    if routes_doc.get("mcpToolCount") != len(tools):
        fail("routes.json mcpToolCount != mcp/tools.json tools length")

    names = {t["name"] for t in tools}
    projected = routes_doc.get("mcpTools", [])
    if len(names) != len(tools) or len(projected) != len(tools) or names != {t["name"] for t in projected}:
        fail("MCP tool names disagree across catalogs")

    for fx in REQUIRED_FIXTURES:
        path = FIXTURES / fx
        if not path.is_file():
            fail(f"missing fixture: {fx}")
        if fx.endswith(".json"):
            load_json(path)

    observer = "deployment-observation.json"
    if (FIXTURES / observer).read_bytes() != (REPO_ROOT / "go/rpc/testdata" / observer).read_bytes():
        fail("observation fixture differs from Go wire test")

    openapi = SPEC / "openapi" / "kubuddy-sdk.openapi.yaml"
    if not openapi.is_file():
        fail("missing spec/openapi/kubuddy-sdk.openapi.yaml")
    head = openapi.read_text(encoding="utf-8")
    if "openapi: 3.0" not in head or "/api/cluster.kuboard.cn/v4/cluster" not in head:
        fail("openapi file looks incomplete")

    print(f"spec OK: {len(routes)} routes, {len(tools)} mcp tools, {len(REQUIRED_FIXTURES)} fixtures")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
