package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cfg "github.com/yi-nology/kubuddy-sdk/go/internal/observerconfig"
)

const sampleScope = `{"clusterId":"cluster-1","clusterName":"example","apiServer":"https://example.org:6443","namespace":"web","targets":{"api":"app"}}`

func inputFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOfflineRotationPreservesOtherCallers(t *testing.T) {
	root := t.TempDir()
	path := func(parts ...string) string { return filepath.Join(root, filepath.Join(parts...)) }
	scopeA := inputFile(t, path("a.json"), sampleScope)
	scopeB := inputFile(t, path("b.json"), strings.Replace(sampleScope, `"web"`, `"worker"`, 1))
	now := time.Unix(1800000000, 0)
	var logs bytes.Buffer
	exec := func(ok bool, args ...string) {
		t.Helper()
		err := run(args, &logs, now)
		if (err == nil) != ok {
			t.Fatalf("%s: unexpected result %v", args[0], err)
		}
	}
	exec(true, "issue", "-init", "-scope", scopeA, "-ttl", "1h", "-out", path("first"))
	first, err := readPolicy(path("first", "policy.json"))
	if err != nil || len(first) != 1 {
		t.Fatal("missing grant")
	}
	// Supply the legacy single-grant shape as input for the second service.
	one, err := json.Marshal(first[0])
	if err != nil {
		t.Fatal(err)
	}
	original := inputFile(t, path("legacy.json"), string(one))
	exec(true, "issue", "-policy", original, "-scope", scopeB, "-ttl", "2h", "-out", path("both"))
	exec(true, "issue", "-policy", path("both", "policy.json"), "-scope", scopeA, "-ttl", "3h", "-out", path("overlap"))
	exec(false, "issue", "-policy", path("both", "policy.json"), "-scope", scopeA, "-ttl", "3h", "-out", path("overlap"))
	saved, err := os.ReadFile(original)
	if err != nil || !bytes.Equal(one, saved) {
		t.Fatal("input policy changed")
	}
	both, err := os.ReadFile(path("overlap", "policy.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct{ step, scope string }{{"first", scopeA}, {"both", scopeB}, {"overlap", scopeA}} {
		clientPath := path(entry.step, "client.json")
		c, err := cfg.ReadCredential(clientPath)
		if err != nil {
			t.Fatal(err)
		}
		exec(true, "verify", "-client", clientPath, "-policy", path("overlap", "policy.json"), "-scope", entry.scope)
		if strings.Contains(logs.String(), c.Token) || bytes.Contains(both, []byte(c.Token)) {
			t.Fatal("credential leaked")
		}
		for _, f := range []string{clientPath, path(entry.step, "policy.json"), path(entry.step)} {
			info, err := os.Stat(f)
			if err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatal("not private")
			}
		}
	}
	exec(false, "verify", "-client", path("first", "client.json"), "-scope", scopeB, "-policy", path("overlap", "policy.json"))
	exec(false, "revoke", "-client", path("first", "client.json"), "-policy", original, "-out", path("empty"))
	exec(true, "revoke", "-client", path("first", "client.json"), "-policy", path("overlap", "policy.json"), "-out", path("retired"))
	if _, err := os.Stat(path("retired", "client.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("revoking should emit no credential")
	}
	check := func(ok bool, step, scope string) {
		t.Helper()
		exec(ok, "verify", "-client", path(step, "client.json"), "-scope", scope, "-policy", path("retired", "policy.json"))
	}
	check(false, "first", scopeA)
	check(true, "both", scopeB)
	check(true, "overlap", scopeA)
	now = now.Add(2 * time.Hour)
	check(false, "both", scopeB)
	check(true, "overlap", scopeA)
}

func TestScopeResourcesRoundTrip(t *testing.T) {
	root := t.TempDir()
	path := func(parts ...string) string { return filepath.Join(root, filepath.Join(parts...)) }
	withResources := strings.Replace(sampleScope, `"targets":{"api":"app"}`,
		`"targets":{"api":"app"},"resources":["replicasets","pods","events","services"]`, 1)
	scopePath := inputFile(t, path("scope.json"), withResources)
	now := time.Unix(1800000000, 0)
	var logs bytes.Buffer
	if err := run([]string{"issue", "-init", "-scope", scopePath, "-ttl", "1h", "-out", path("out")}, &logs, now); err != nil {
		t.Fatal(err)
	}
	grants, err := readPolicy(path("out", "policy.json"))
	if err != nil || len(grants) != 1 {
		t.Fatal("missing grant", err)
	}
	if !slices.Equal(grants[0].Scope.Resources, []string{"replicasets", "pods", "events", "services"}) {
		t.Fatalf("resources lost: %+v", grants[0].Scope.Resources)
	}
	clientPath := path("out", "client.json")
	if err = run([]string{"verify", "-client", clientPath, "-policy", path("out", "policy.json"), "-scope", scopePath}, &logs, now); err != nil {
		t.Fatal(err)
	}
	legacy := inputFile(t, path("legacy.json"), sampleScope)
	if err = run([]string{"verify", "-client", clientPath, "-policy", path("out", "policy.json"), "-scope", legacy}, &logs, now); err == nil {
		t.Fatal("scope without resources verified against a resource grant")
	}

	for name, raw := range map[string]string{
		"unknown":   strings.Replace(withResources, `"events"`, `"secrets"`, 1),
		"duplicate": strings.Replace(withResources, `"events"`, `"pods"`, 1),
		"wrongtype": strings.Replace(withResources, `["replicasets","pods","events","services"]`, `"pods"`, 1),
		"extra":     strings.Replace(withResources, `"resources"`, `"resource":["pods"],"resources"`, 1),
	} {
		bad := inputFile(t, path(name+".json"), raw)
		if err = run([]string{"issue", "-init", "-scope", bad, "-ttl", "1h", "-out", path(name)}, &logs, now); err == nil {
			t.Fatalf("%s scope accepted", name)
		}
	}

	// 旧版策略（无 resources）仍可读取，并拒绝带上 resources 的字段。
	if err = run([]string{"issue", "-init", "-scope", legacy, "-ttl", "1h", "-out", path("plain")}, &logs, now); err != nil {
		t.Fatal(err)
	}
	plain, err := readPolicy(path("plain", "policy.json"))
	if err != nil || len(plain[0].Scope.Resources) != 0 {
		t.Fatal("legacy scope gained resources", err)
	}
}

func TestPolicyRejectsAmbiguousInput(t *testing.T) {
	scopeFile := filepath.Join(t.TempDir(), "scope.json")
	for _, invalid := range []string{
		`{}`, `null`, sampleScope + "{}", strings.Replace(sampleScope, "https://", "http://", 1),
		strings.Replace(sampleScope, "example.org", "account@example.org", 1),
		strings.Replace(sampleScope, "6443", "6443/path", 1), strings.Replace(sampleScope, "targets", "Targets", 1),
		strings.Replace(sampleScope, `"api":"app"`, `"api":"bad","api":"app"`, 1),
		strings.Replace(sampleScope, `"api":"app"`, `"*":"app"`, 1),
	} {
		if _, err := readRequest(inputFile(t, scopeFile, invalid)); !errors.Is(err, errScope) {
			t.Fatal("invalid scope accepted")
		}
	}
	req, err := readRequest(inputFile(t, scopeFile, sampleScope))
	if err != nil {
		t.Fatal(err)
	}
	_, g := issue(req, 1800000100)
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	valid := string(raw)
	for _, bad := range []string{
		"[]", "[null]", "[{}]", "null", valid + "{}", strings.Repeat(" ", maxSingleBytes) + valid,
		"[" + valid + "," + valid + "]", strings.Replace(valid, g.Fingerprint, "bad", 1),
		strings.Replace(valid, "expires", "Expires", 1),
		strings.Replace(valid, `"scope":{`, `"scope":{"extra":"value",`, 1),
		strings.Replace(valid, `"api":"app"`, `"api":"app","api":"other"`, 1),
		strings.Replace(valid, `"expires":`, `"expires":123,"expires":`, 1),
	} {
		if _, err := parsePolicy([]byte(bad)); !errors.Is(err, errPolicy) {
			t.Fatal("bad policy accepted")
		}
	}
	grants := make([]grant, maxGrants+1)
	for i := range grants {
		grants[i] = g
		grants[i].Fingerprint = fmt.Sprintf("%064x", i+1)
	}
	tooMany, err := json.Marshal(grants)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = parsePolicy(tooMany); !errors.Is(err, errPolicy) {
		t.Fatal("accepted 33 grants")
	}
	for _, args := range [][]string{
		{}, {"unknown"}, {"issue", "-scope", scopeFile, "-ttl", "1h", "-out", "example"},
		{"issue", "-init", "-policy", "existing", "-scope", scopeFile, "-ttl", "1h", "-out", "example"},
		{"issue", "-init", "-scope", scopeFile, "-ttl", "-1h", "-out", "example"},
		{"verify", "-client", "missing"}, {"revoke", "-init"},
	} {
		var logs bytes.Buffer
		if err := run(args, &logs, time.Now()); !errors.Is(err, errUsage) || logs.Len() != 0 {
			t.Fatal("unsafe command accepted")
		}
	}
}
