#!/usr/bin/env python3
"""Projection unit tests for tools/sync-spec.py (stdlib only)."""

from __future__ import annotations

import importlib.util
import pathlib
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location("sync_spec", ROOT / "tools" / "sync-spec.py")
sync_spec = importlib.util.module_from_spec(_spec)
assert _spec.loader is not None
_spec.loader.exec_module(sync_spec)


def param(name, wire, ann, typ="String", required=True):
    return {"name": name, "wire": wire, "type": typ, "ann": ann, "required": required}


API_MAP = {
    "routes": [
        {
            "method": "POST",
            "path": "/api/login.kuboard.cn/v4/login",
            "java_method": "login",
            "params": [param("loginRequest", "loginRequest", "RequestBody", "KuboardLoginRequest")],
        },
        {
            "method": "GET",
            "path": "/api/helm.kuboard.cn/v4/{clusterId}/namespaces/{ns}/releases",
            "java_method": "listReleases",
            "params": [
                param("clusterId", "clusterId", "PathVariable"),
                param("namespace", "namespace", "PathVariable"),
            ],
        },
        {
            "method": "GET",
            "path": "/api/anonymous.kuboard.cn/v4/oidc/login-start",
            "java_method": "loginStart",
            "params": [
                param("originParam", "origin", "RequestParam", required=False),
                param("requireMfa", "requireMfa", "RequestParam", "boolean", required=False),
                param("request", "request", "", "HttpServletRequest"),
                param("response", "response", "", "HttpServletResponse"),
            ],
        },
        {
            "method": "POST",
            "path": "/api/anonymous.kuboard.cn/v4/oidc/backchannel-logout",
            "java_method": "backchannelLogout",
            "params": [param("logoutToken", "logout_token", "RequestParam")],
        },
        {
            "method": "GET",
            "path": "/api/helm.kuboard.cn/v4/chart-repos",
            "java_method": "listChartRepos",
            "params": [param("userRole", "X-User-Role", "RequestHeader", required=False)],
        },
        {
            "method": "POST",
            "path": "/api/auth.kuboard.cn/v4/users/{uid}/reset-mfa",
            "java_method": "resetMfa",
            "params": [
                param("uid", "uid", "PathVariable"),
                param("body", "body", "RequestBody", "AdminResetMfaRequest"),
            ],
        },
        {
            "method": "POST",
            "path": "/k8s-api/{clusterId}/**",
            "java_method": "k8sAPI",
            "params": [
                param("clusterId", "clusterId", "PathVariable"),
                param("body", "body", "RequestBody", "byte[]", required=False),
                param("contentType", "Content-Type", "RequestHeader", required=False),
            ],
        },
        {
            "method": "GET",
            "path": "/k8s-proxy/{clusterIdOrName}/api/v1/namespaces/{namespace}/{resource}/{protocol}:{name}:{port}/proxy/{*path}",
            "java_method": "k8sProxy",
            "params": [
                param("clusterIdOrName", "clusterIdOrName", "PathVariable"),
                param("namespace", "namespace", "PathVariable"),
                param("resource", "resource", "PathVariable"),
                param("name", "name", "PathVariable"),
                param("protocol", "protocol", "PathVariable"),
                param("port", "port", "PathVariable"),
                param("path", "path", "PathVariable"),
            ],
        },
    ],
    "mcp_tools": [],
}

REGISTERED = {
    "POST /api/login.kuboard.cn/v4/login",
    "GET /api/helm.kuboard.cn/v4/:clusterId/namespaces/:ns/releases",
    "GET /api/anonymous.kuboard.cn/v4/oidc/login-start",
    "POST /api/anonymous.kuboard.cn/v4/oidc/backchannel-logout",
    "GET /api/helm.kuboard.cn/v4/chart-repos",
    "POST /api/auth.kuboard.cn/v4/users/:uid/reset-mfa",
    "POST /k8s-api/:clusterId/*path",
    "GET /k8s-proxy/:clusterIdOrName/api/v1/namespaces/:namespace/:resource/:protocol_name_port/proxy/*path",
}


class ProjectRoutesTest(unittest.TestCase):
    def setUp(self):
        self.doc = sync_spec.project_routes(API_MAP, REGISTERED)
        self.by_id = {r["operationId"]: r for r in self.doc["routes"]}

    def params(self, op_id):
        return [(p["name"], p["in"]) for p in self.by_id[op_id]["params"]]

    def test_login_body(self):
        self.assertEqual(self.params("login"), [("loginRequest", "body")])

    def test_helm_path_namespace_alias(self):
        route = self.by_id["listReleases"]
        self.assertEqual(route["registeredPath"], "/api/helm.kuboard.cn/v4/:clusterId/namespaces/:ns/releases")
        self.assertEqual(self.params("listReleases"), [("clusterId", "path"), ("ns", "path")])

    def test_oidc_wire_names_and_pseudo_params(self):
        self.assertEqual(self.params("loginStart"), [("origin", "query"), ("requireMfa", "query")])
        self.assertEqual(self.params("backchannelLogout"), [("logout_token", "query")])

    def test_headers(self):
        self.assertEqual(self.params("listChartRepos"), [("X-User-Role", "header")])
        self.assertEqual(
            self.params("k8sAPI"),
            [("clusterId", "path"), ("body", "body"), ("Content-Type", "header")],
        )
        self.assertEqual(self.by_id["k8sAPI"]["registeredPath"], "/k8s-api/:clusterId/*path")

    def test_reset_mfa_body(self):
        self.assertEqual(self.params("resetMfa"), [("uid", "path"), ("body", "body")])

    def test_k8s_proxy_wildcard_path(self):
        self.assertEqual(
            self.params("k8sProxy"),
            [
                ("clusterIdOrName", "path"),
                ("namespace", "path"),
                ("resource", "path"),
                ("name", "path"),
                ("protocol", "path"),
                ("port", "path"),
                ("path", "path"),
            ],
        )
        self.assertEqual(
            self.by_id["k8sProxy"]["registeredPath"],
            "/k8s-proxy/:clusterIdOrName/api/v1/namespaces/:namespace/:resource/:protocol_name_port/proxy/*path",
        )

    def test_unknown_path_variable_is_rejected(self):
        bad = {
            "routes": [{
                "method": "GET",
                "path": "/api/x/{other}",
                "java_method": "x",
                "params": [param("missing", "missing", "PathVariable")],
            }],
            "mcp_tools": [],
        }
        with self.assertRaises(ValueError):
            sync_spec.project_routes(bad, {"GET /api/x/:other"})

    def test_unsupported_annotation_is_rejected(self):
        bad = {
            "routes": [{
                "method": "GET",
                "path": "/api/x",
                "java_method": "x",
                "params": [param("x", "x", "CookieValue")],
            }],
            "mcp_tools": [],
        }
        with self.assertRaises(ValueError):
            sync_spec.project_routes(bad, {"GET /api/x"})


if __name__ == "__main__":
    unittest.main(verbosity=2)
