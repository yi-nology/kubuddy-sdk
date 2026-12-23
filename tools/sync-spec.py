#!/usr/bin/env python3
"""Sync language-neutral contracts from a kubuddy-service checkout.

Usage:
    python3 tools/sync-spec.py [--service /path/to/kubuddy-service] [--check]

Synced artifacts:
    spec/rpc/kubuddy.thrift          <- idl/rpc/kubuddy.thrift
    spec/mcp/tools.json              <- docs/mcp-tools.json
    spec/rest/routes.json            <- router/routes.golden.txt + analysis/api-map.json
    go/rpc/internal/kubuddyrpc/**    <- kitex_gen/kubuddyrpc/** (import path rewritten)

--check verifies the repository is already in sync without writing anything.
"""

from __future__ import annotations

import argparse
import json
import pathlib
import re
import sys

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent
OLD_RPC_IMPORT = "github.com/yi-nology/kubuddy-service/kitex_gen/kubuddyrpc"
NEW_RPC_IMPORT = "github.com/yi-nology/kubuddy-sdk/go/rpc/internal/kubuddyrpc"


def default_service_dir() -> pathlib.Path:
    return REPO_ROOT.parent / "kubuddy-service"


def route_key(method: str, path: str) -> str:
    """Translate the reference controller's paths to the registered Hertz keys."""
    # These SPA handlers only serve GET on the Go server.
    if method == "ANY":
        method = "GET"
    if path.startswith("/{path:[^") and path.endswith("]*}"):
        path = "/*path"
    path = path.replace("{protocol}:{name}:{port}", ":protocol_name_port")
    path = path.replace("**", "*path").replace("{*path}", "*path")
    return method + " " + re.sub(r"\{(\w+)\}", r":\1", path)


def project_routes(api_map: dict, registered: set[str]) -> dict:
    seen = set()
    routes = []
    for r in api_map.get("routes", []):
        key = route_key(r["method"], r["path"])
        if key not in registered:
            # The historical controller map also contains retired endpoints.
            continue
        if key in seen:
            raise ValueError(f"duplicate route metadata for {key}")
        seen.add(key)
        params = []
        for p in r.get("params", []):
            name = p.get("name")
            in_kind = p.get("in") or ("path" if "{" + str(name) + "}" in r["path"] else "query")
            params.append({
                "name": name,
                "in": in_kind,
                "type": p.get("type"),
                "required": bool(p.get("required")),
            })
        routes.append({
            "method": key.split(" ", 1)[0],
            "path": r["path"],
            "operationId": r.get("java_method", ""),
            "controller": r.get("handler", ""),
            "tag": r.get("tag_name", ""),
            "summary": r.get("summary", ""),
            "description": r.get("description", ""),
            "returnType": r.get("return_type", ""),
            "params": params,
        })
    if registered != seen:
        raise ValueError(f"missing route metadata: {sorted(registered - seen)}")
    mcp_tools = [
        {"name": t.get("name"), "description": t.get("description", "")}
        for t in api_map.get("mcp_tools", [])
    ]
    return {
        "source": "kubuddy-service/router/routes.golden.txt",
        "metadataSource": "kubuddy-service/analysis/api-map.json",
        "generatedBy": "tools/sync-spec.py",
        "routeCount": len(routes),
        "mcpToolCount": len(mcp_tools),
        "routes": routes,
        "mcpTools": mcp_tools,
    }


def collect_plan(service_dir: pathlib.Path) -> dict[pathlib.Path, bytes]:
    plan: dict[pathlib.Path, bytes] = {}
    plan[REPO_ROOT / "spec/rpc/kubuddy.thrift"] = (service_dir / "idl/rpc/kubuddy.thrift").read_bytes()
    plan[REPO_ROOT / "spec/mcp/tools.json"] = (service_dir / "docs/mcp-tools.json").read_bytes()

    api_map = json.loads((service_dir / "analysis/api-map.json").read_text(encoding="utf-8"))
    golden = (service_dir / "router/routes.golden.txt").read_text(encoding="utf-8").splitlines()
    registered = set(golden)
    if not registered or len(registered) != len(golden):
        raise ValueError("empty or duplicate registered routes")
    projected = project_routes(api_map, registered)
    plan[REPO_ROOT / "spec/rest/routes.json"] = (
        json.dumps(projected, ensure_ascii=False, indent=2) + "\n"
    ).encode("utf-8")

    gen_root = service_dir / "kitex_gen/kubuddyrpc"
    for src in sorted(gen_root.rglob("*")):
        if not src.is_file():
            continue
        rel = src.relative_to(gen_root)
        dst = REPO_ROOT / "go/rpc/internal/kubuddyrpc" / rel
        data = src.read_bytes()
        if rel.suffix == ".go":
            text = data.decode("utf-8").replace(OLD_RPC_IMPORT, NEW_RPC_IMPORT)
            data = text.encode("utf-8")
        plan[dst] = data
    return plan


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--service", type=pathlib.Path, default=default_service_dir())
    ap.add_argument("--check", action="store_true", help="verify sync without writing")
    args = ap.parse_args()

    service_dir = args.service.resolve()
    required = [
        service_dir / "idl/rpc/kubuddy.thrift",
        service_dir / "docs/mcp-tools.json",
        service_dir / "analysis/api-map.json",
        service_dir / "router/routes.golden.txt",
        service_dir / "kitex_gen/kubuddyrpc",
    ]
    missing = [str(p) for p in required if not p.exists()]
    if missing:
        print("missing upstream artifacts:\n  " + "\n  ".join(missing), file=sys.stderr)
        return 2

    try:
        plan = collect_plan(service_dir)
    except ValueError as exc:
        print(f"invalid upstream contracts: {exc}", file=sys.stderr)
        return 1
    changed = []
    for dst, data in sorted(plan.items()):
        current = dst.read_bytes() if dst.exists() else None
        if current == data:
            continue
        changed.append(str(dst.relative_to(REPO_ROOT)))
        if not args.check:
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes(data)

    if args.check:
        if changed:
            print("spec drift detected; run tools/sync-spec.py:\n  " + "\n  ".join(changed), file=sys.stderr)
            return 1
        print("spec in sync (%d files)" % len(plan))
        return 0

    print("synced %d files (%d changed)" % (len(plan), len(changed)))
    for name in changed:
        print("  updated " + name)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
