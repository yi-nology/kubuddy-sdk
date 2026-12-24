#!/usr/bin/env python3
"""Validate spec/ artifacts for internal consistency (stdlib only)."""

from __future__ import annotations

import json
import pathlib
import re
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
    "change_plan_error_unauthorized.json",
    "change_plan_error_forbidden.json",
    "login_mfa_required_error.json",
    "login_bad_credentials_error.json",
    "cluster_not_found_envelope.json",
    "audit_events_page.json",
    "healthz.json",
    "deployment-observation.json",
    "readyz_not_ready.json",
    "mcp_sse_tools_list.sse",
]

VALID_PARAM_IN = {"path", "query", "body", "header"}

# 与 tools/sync-spec.py 保持一致：容器 / 框架注入的伪参数不是 HTTP 参数。
CONTAINER_PARAM_TYPES = {
    "Authentication",
    "HttpMethod",
    "HttpServletRequest",
    "HttpServletResponse",
    "ModelMap",
    "Principal",
}

# 与 tools/sync-spec.py 保持一致：路径占位符名 -> api-map wire 名的别名。
PATH_PLACEHOLDER_ALIASES = {"ns": "namespace"}


def fail(msg: str) -> None:
    print("spec check FAILED: " + msg, file=sys.stderr)
    raise SystemExit(1)


def load_json(path: pathlib.Path):
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:  # noqa: BLE001 - report and fail
        fail(f"{path.relative_to(REPO_ROOT)}: invalid JSON: {exc}")


def path_placeholders(path: str) -> list[tuple[str, str]]:
    """Return (raw, normalized) for each {...} placeholder in a route path."""
    out = []
    for raw in re.findall(r"\{([^}]*)\}", path):
        normalized = raw.split(":", 1)[0].lstrip("*")
        out.append((raw, normalized))
    return out


def check_routes_params(routes: list[dict]) -> None:
    for r in routes:
        method, path = r.get("method"), r.get("path")
        label = f"{method} {path}"
        registered = r.get("registeredPath")
        if not isinstance(registered, str) or not registered.startswith("/"):
            fail(f"route {label} missing registeredPath")
        if "{" in registered or "}" in registered:
            fail(f"route {label} registeredPath must use Hertz :param/*path syntax")
        params = r.get("params")
        if not isinstance(params, list):
            fail(f"route {label} params must be a list")
        seen: set[tuple[str, str]] = set()
        path_names: set[str] = set()
        for p in params:
            if not isinstance(p, dict):
                fail(f"route {label} has a non-object param")
            name, in_kind, typ = p.get("name"), p.get("in"), p.get("type")
            if in_kind not in VALID_PARAM_IN:
                fail(f"route {label} param {name!r} has invalid in={in_kind!r}")
            if not isinstance(name, str) or not name:
                fail(f"route {label} has a param without a name")
            if typ in CONTAINER_PARAM_TYPES:
                fail(f"route {label} leaks container param {name!r} ({typ})")
            if in_kind == "path":
                if not p.get("required"):
                    fail(f"route {label} path param {name!r} must be required")
                path_names.add(name)
            if in_kind == "query" and name in {"body", "request", "response", "loginRequest"}:
                fail(f"route {label} exposes request-body param {name!r} as query")
            key = (in_kind, name)
            if key in seen:
                fail(f"route {label} has duplicate param {in_kind}:{name}")
            seen.add(key)
        for raw, normalized in path_placeholders(path):
            wildcard = ":" in raw or raw.startswith("*")
            if wildcard:
                # {*path} / {path:[^.]*} 可以携带同名 path 参数（如 k8s-proxy），但不是必需的。
                if normalized in path_names:
                    continue
                continue
            if normalized not in path_names:
                fail(f"route {label} placeholder {{{normalized}}} has no in=path param")
        for placeholder, wire in PATH_PLACEHOLDER_ALIASES.items():
            if placeholder in path_names and wire in path_names:
                fail(f"route {label} maps both placeholder {placeholder} and wire {wire}")


def route_index(routes: list[dict]) -> dict[tuple[str, str], dict]:
    return {(r["method"], r["path"]): r for r in routes}


def route_param(routes_by_key: dict[tuple[str, str], dict], method: str, path: str, in_kind: str, name: str):
    route = routes_by_key.get((method, path))
    if route is None:
        fail(f"representative route {method} {path} is missing")
    for p in route["params"]:
        if p["in"] == in_kind and p["name"] == name:
            return p
    return None


def check_representative_routes(routes: list[dict]) -> None:
    idx = route_index(routes)

    # #2: API mapping (ann/wire) representative routes.
    if route_param(idx, "POST", "/api/login.kuboard.cn/v4/login", "body", "loginRequest") is None:
        fail("login route must project loginRequest as in=body")
    if route_param(idx, "POST", "/api/login.kuboard.cn/v4/login", "query", "loginRequest") is not None:
        fail("login route must not project loginRequest as query")
    if route_param(idx, "POST", "/api/auth.kuboard.cn/v4/users/{uid}/reset-mfa", "body", "body") is None:
        fail("reset-mfa route must project body as in=body")
    helm = ("GET", "/api/helm.kuboard.cn/v4/{clusterId}/namespaces/{ns}/releases")
    if route_param(idx, *helm, "path", "ns") is None:
        fail("helm release route must expose path param ns")
    if route_param(idx, *helm, "query", "namespace") is not None:
        fail("helm release route must not expose namespace as query")
    oidc = ("GET", "/api/anonymous.kuboard.cn/v4/oidc/login-start")
    if route_param(idx, *oidc, "query", "origin") is None:
        fail("oidc login-start must use wire name origin")
    if route_param(idx, *oidc, "query", "originParam") is not None:
        fail("oidc login-start must not use Java formal name originParam")
    if route_param(idx, *oidc, "query", "request") is not None or route_param(idx, *oidc, "query", "response") is not None:
        fail("oidc login-start must not expose servlet request/response params")
    if route_param(idx, "POST", "/api/anonymous.kuboard.cn/v4/oidc/backchannel-logout", "query", "logout_token") is None:
        fail("backchannel-logout must use wire name logout_token")
    if route_param(idx, "GET", "/api/helm.kuboard.cn/v4/chart-repos", "header", "X-User-Role") is None:
        fail("chart-repos must expose X-User-Role as header")
    if route_param(idx, "POST", "/k8s-api/{clusterId}/**", "header", "Content-Type") is None:
        fail("k8s-api must expose Content-Type as header")
    proxy_path = "/k8s-proxy/{clusterIdOrName}/api/v1/namespaces/{namespace}/{resource}/{protocol}:{name}:{port}/proxy/{*path}"
    for name in ("clusterIdOrName", "namespace", "resource", "protocol", "name", "port", "path"):
        if route_param(idx, "GET", proxy_path, "path", name) is None:
            fail(f"k8s-proxy route must expose path param {name}")
    spa = next((r for r in routes if r["method"] == "GET" and r["path"].startswith("/{path:")), None)
    if spa is None or spa.get("registeredPath") != "/*path":
        fail("SPA fallback route must carry registeredPath /*path")

    # #5: filter contract must stay advertised in routes.json until the server honors it.
    filter_contract = {
        ("GET", "/api/mcp.kuboard.cn/v4/change-plans"): [
            "taskId", "clusterId", "namespace", "dangerLevel", "keyword",
            "expiresWithinMinutes", "sortBy", "sortOrder",
        ],
        ("GET", "/api/cluster.kuboard.cn/v4/cluster-cache"): [
            "labelSelector", "taintSelector", "nodeStatus",
        ],
        ("GET", "/api/cluster.kuboard.cn/v4/cluster"): ["startTime", "endTime"],
    }
    for key, names in filter_contract.items():
        route = idx.get(key)
        if route is None:
            fail(f"filter-contract route {key[0]} {key[1]} is missing")
        query_names = {p["name"] for p in route["params"] if p["in"] == "query"}
        for name in names:
            if name not in query_names:
                fail(f"{key[0]} {key[1]} lost filter query param {name}")


def parse_components(lines: list[str]) -> dict[str, dict[str, str]]:
    comps: dict[str, dict[str, str]] = {}
    in_components = False
    sub = None
    cur_name = None
    buf: list[str] = []

    def flush() -> None:
        if sub and cur_name:
            comps[sub][cur_name] = "\n".join(buf)

    for line in lines:
        if line and not line.startswith(" "):
            flush()
            in_components = line.strip() == "components:"
            sub = None
            cur_name = None
            buf = []
            continue
        if not in_components:
            continue
        m = re.match(r"^  ([A-Za-z0-9_.-]+):\s*$", line)
        if m:
            flush()
            sub = m.group(1)
            comps.setdefault(sub, {})
            cur_name = None
            buf = []
            continue
        m = re.match(r"^    ([A-Za-z0-9_.-]+):\s*(.*)$", line)
        if m and sub:
            flush()
            cur_name = m.group(1)
            buf = [line]
            continue
        if cur_name:
            buf.append(line)
    flush()
    return comps


def parse_operations(lines: list[str]) -> dict[tuple[str, str], dict]:
    ops: dict[tuple[str, str], dict] = {}
    in_paths = False
    cur_path = None
    cur_op: tuple[str, str] | None = None
    cur_status: str | None = None
    resp_chunks: dict[str, list[str]] = {}

    def flush_status() -> None:
        nonlocal cur_status
        if cur_op and cur_status:
            ops[cur_op]["responses"][cur_status] = "\n".join(resp_chunks.get(cur_status, []))
        cur_status = None
        resp_chunks.clear()

    def flush_op() -> None:
        nonlocal cur_op
        flush_status()
        cur_op = None

    for line in lines:
        if line and not line.startswith(" "):
            flush_op()
            in_paths = line.strip() == "paths:"
            cur_path = None
            continue
        if not in_paths:
            continue
        m = re.match(r"^  (/\S*):\s*$", line)
        if m:
            flush_op()
            cur_path = m.group(1)
            continue
        m = re.match(r"^    (get|post|put|patch|delete|head|options):\s*$", line)
        if m and cur_path:
            flush_op()
            cur_op = (m.group(1), cur_path)
            ops[cur_op] = {"responses": {}, "operationId": ""}
            continue
        if cur_op is None:
            continue
        m = re.match(r"^      operationId:\s*(\S+)\s*$", line)
        if m:
            ops[cur_op]["operationId"] = m.group(1)
            continue
        m = re.match(r"^        '?(\d{3})'?:", line)
        if m:
            flush_status()
            cur_status = m.group(1)
            resp_chunks[cur_status] = [line]
            continue
        if re.match(r"^      [A-Za-z_][A-Za-z0-9_-]*:", line):
            flush_status()
            continue
        if cur_status:
            resp_chunks.setdefault(cur_status, []).append(line)
    flush_op()
    return ops


def check_openapi() -> None:
    openapi = SPEC / "openapi" / "kubuddy-sdk.openapi.yaml"
    if not openapi.is_file():
        fail("missing spec/openapi/kubuddy-sdk.openapi.yaml")
    text = openapi.read_text(encoding="utf-8")
    if "openapi: 3.0" not in text or "/api/cluster.kuboard.cn/v4/cluster" not in text:
        fail("openapi file looks incomplete")
    lines = text.splitlines()
    comps = parse_components(lines)
    ops = parse_operations(lines)
    if not ops:
        fail("openapi has no operations")

    # Every $ref must resolve to a declared component.
    for section, name in re.findall(r"\$ref:\s*'#/components/([^/']+)/([^']+)'", text):
        if name not in comps.get(section, {}):
            fail(f"openapi dangling $ref #/components/{section}/{name}")

    for key, spec in ops.items():
        method, path = key
        if not spec["responses"]:
            fail(f"openapi {method.upper()} {path} has no responses")
        if "200" not in spec["responses"]:
            fail(f"openapi {method.upper()} {path} must declare 200")

    by_id = {spec["operationId"]: (key, spec) for key, spec in ops.items() if spec["operationId"]}

    def op_for(op_id: str):
        if op_id not in by_id:
            fail(f"openapi operationId {op_id} is missing")
        return by_id[op_id]

    # #7: change-plan endpoints use the non-envelope {error, reason?, planId?} error shape.
    change_plan_ids = {
        "listChangePlans", "getChangePlan", "deleteChangePlan",
        "approveChangePlan", "rejectChangePlan", "rollbackChangePlan",
    }
    for op_id in change_plan_ids:
        (method, path), spec = op_for(op_id)
        resp = spec["responses"]
        if "401" not in resp or "#/components/responses/ChangePlanUnauthorized" not in resp["401"]:
            fail(f"openapi {op_id} 401 must reference ChangePlanUnauthorized")
        if op_id != "listChangePlans":
            if "403" not in resp or "#/components/responses/ChangePlanForbidden" not in resp["403"]:
                fail(f"openapi {op_id} 403 must reference ChangePlanForbidden")
        for code, chunk in resp.items():
            if "#/components/responses/Unauthorized" in chunk or "#/components/responses/Forbidden" in chunk:
                fail(f"openapi {op_id} {code} must not reuse envelope error response")
    for resp_name, schema in (("ChangePlanUnauthorized", "ChangePlanError"), ("ChangePlanForbidden", "ChangePlanError")):
        block = comps.get("responses", {}).get(resp_name)
        if not block or f"#/components/schemas/{schema}" not in block:
            fail(f"openapi response {resp_name} must use {schema}")
    cp_schema = comps.get("schemas", {}).get("ChangePlanError", "")
    for field in ("error:", "reason:", "planId:"):
        if field not in cp_schema:
            fail(f"openapi ChangePlanError schema missing {field.rstrip(':')}")

    # #7: cluster detail 404 is a KuboardResponse envelope (not ProblemDetail).
    _, cluster_get = op_for("getCluster")
    if "#/components/responses/NotFoundEnvelope" not in cluster_get["responses"].get("404", ""):
        fail("openapi getCluster 404 must reference NotFoundEnvelope")
    nf_block = comps.get("responses", {}).get("NotFoundEnvelope", "")
    if "#/components/schemas/Envelope" not in nf_block:
        fail("openapi NotFoundEnvelope must use Envelope schema")

    # #3/#7: login declares 400 (MFA data) and 401 (bad credentials) envelopes.
    _, login = op_for("login")
    lresp = login["responses"]
    for code in ("200", "400", "401"):
        if code not in lresp:
            fail(f"openapi login must declare {code} response")
    if "#/components/schemas/Envelope" not in lresp["400"] or "mfaRequired" not in lresp["400"]:
        fail("openapi login 400 must document envelope data.mfaRequired")
    if "#/components/schemas/Envelope" not in lresp["401"] or "accessState" not in lresp["401"]:
        fail("openapi login 401 must document envelope data.accessState")
    if "500" in lresp and "口令错误" in lresp["500"]:
        fail("openapi login 500 must not claim bad credentials are 500")


def check_fixtures() -> None:
    for fx in REQUIRED_FIXTURES:
        path = FIXTURES / fx
        if not path.is_file():
            fail(f"missing fixture: {fx}")
        if fx.endswith(".json"):
            load_json(path)

    unauth = load_json(FIXTURES / "change_plan_error_unauthorized.json")
    if unauth.get("error") != "unauthorized" or not unauth.get("reason"):
        fail("change_plan_error_unauthorized.json must be {error:unauthorized, reason}")
    forbid = load_json(FIXTURES / "change_plan_error_forbidden.json")
    if forbid.get("error") != "forbidden" or not forbid.get("reason") or not forbid.get("planId"):
        fail("change_plan_error_forbidden.json must be {error:forbidden, reason, planId}")
    mfa = load_json(FIXTURES / "login_mfa_required_error.json")
    if mfa.get("code") != 400 or not isinstance(mfa.get("data"), dict) or mfa["data"].get("mfaRequired") is not True:
        fail("login_mfa_required_error.json must be a 400 envelope with data.mfaRequired=true")
    bad = load_json(FIXTURES / "login_bad_credentials_error.json")
    if bad.get("code") != 401 or not bad.get("message"):
        fail("login_bad_credentials_error.json must be a 401 envelope with message")
    nf = load_json(FIXTURES / "cluster_not_found_envelope.json")
    if nf.get("code") != 404 or not nf.get("message") or "error" in nf:
        fail("cluster_not_found_envelope.json must be a 404 KuboardResponse envelope")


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

    check_routes_params(routes)
    check_representative_routes(routes)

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

    check_fixtures()

    observer = "deployment-observation.json"
    if (FIXTURES / observer).read_bytes() != (REPO_ROOT / "go/rpc/testdata" / observer).read_bytes():
        fail("observation fixture differs from Go wire test")

    check_openapi()

    print(
        f"spec OK: {len(routes)} routes, {len(tools)} mcp tools, "
        f"{len(REQUIRED_FIXTURES)} fixtures, OpenAPI error responses checked"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
