package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"

	cfg "github.com/yi-nology/kubuddy-sdk/go/internal/observerconfig"
)

const (
	maxGrants      = 32
	maxPolicyBytes = 128 << 10
	maxSingleBytes = 8 << 10
)

var (
	errPolicy   = errors.New("invalid policy or duplicate credential fingerprint")
	errScope    = errors.New("invalid scope, expected clusterId, clusterName, apiServer, namespace and targets")
	errMismatch = errors.New("credential does not match the policy and scope")
)

type scope struct {
	ClusterID string            `json:"clusterId"`
	APIServer string            `json:"apiServer"`
	Namespace string            `json:"namespace"`
	Targets   map[string]string `json:"targets"`
	Resources []string          `json:"resources,omitempty"`
}

type grant struct {
	Fingerprint string `json:"tokenSHA256"`
	Expires     int64  `json:"expires"`
	Scope       scope  `json:"scope"`
}

type request struct {
	scope
	ClusterName string `json:"clusterName"`
}

func (s scope) valid() bool {
	u, err := url.Parse(s.APIServer)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Path == "" && u.RawQuery == "" &&
		u.Fragment == "" && !u.ForceQuery && cfg.ClusterID(s.ClusterID) && cfg.Targets(s.Namespace, s.Targets) && cfg.Resources(s.Resources)
}

// allowedKeys 校验严格键集，同时允许可选字段缺席。
func allowedKeys(obj map[string]json.RawMessage, allowed ...string) bool {
	if obj == nil {
		return false
	}
	for key := range obj {
		if !slices.Contains(allowed, key) {
			return false
		}
	}
	return true
}

func readRequest(path string) (request, error) {
	data, err := cfg.Read(path, maxPolicyBytes)
	obj := cfg.Object(data)
	var req request
	if err != nil || !allowedKeys(obj, "clusterId", "clusterName", "apiServer", "namespace", "targets", "resources") ||
		cfg.Object(obj["targets"]) == nil || json.Unmarshal(data, &req) != nil ||
		!req.valid() || !cfg.ClusterName(req.ClusterName) {
		return request{}, errScope
	}
	return req, nil
}

func readPolicy(path string) ([]grant, error) {
	raw, err := cfg.Read(path, maxPolicyBytes)
	if err != nil {
		return nil, errPolicy
	}
	return parsePolicy(raw)
}

func parsePolicy(raw []byte) ([]grant, error) {
	if len(raw) > maxPolicyBytes {
		return nil, errPolicy
	}
	data := bytes.TrimSpace(raw)
	var entries []json.RawMessage
	if len(data) > 0 && data[0] == '[' {
		if json.Unmarshal(data, &entries) != nil || len(entries) == 0 || len(entries) > maxGrants {
			return nil, errPolicy
		}
	} else {
		if len(raw) > maxSingleBytes {
			return nil, errPolicy
		}
		entries = []json.RawMessage{data}
	}
	grants := make([]grant, len(entries))
	seen := make(map[string]bool, len(entries))
	for i, entry := range entries {
		fields := cfg.Object(entry, "tokenSHA256", "expires", "scope")
		target := cfg.Object(fields["scope"])
		if fields == nil || !allowedKeys(target, "clusterId", "apiServer", "namespace", "targets", "resources") ||
			cfg.Object(target["targets"]) == nil || json.Unmarshal(entry, &grants[i]) != nil {
			return nil, errPolicy
		}
		g := &grants[i]
		g.Fingerprint = strings.ToLower(g.Fingerprint)
		decoded, err := hex.DecodeString(g.Fingerprint)
		if err != nil || len(decoded) != sha256.Size || g.Expires <= 0 || !g.Scope.valid() || seen[g.Fingerprint] {
			return nil, errPolicy
		}
		seen[g.Fingerprint] = true
	}
	return grants, nil
}

func fingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func issue(req request, expires int64) (cfg.Credential, grant) {
	var random [40]byte
	rand.Read(random[:])
	token := "obs-" + hex.EncodeToString(random[:8]) + "." + hex.EncodeToString(random[8:])
	return cfg.Credential{ClusterID: req.ClusterID, ClusterName: req.ClusterName, Token: token},
		grant{Fingerprint: fingerprint(token), Expires: expires, Scope: req.scope}
}

func find(grants []grant, client cfg.Credential) (int, error) {
	key := fingerprint(client.Token)
	for i, g := range grants {
		if g.Fingerprint == key && g.Scope.ClusterID == client.ClusterID {
			return i, nil
		}
	}
	return -1, errMismatch
}

func verify(req request, g grant, client cfg.Credential, now int64) error {
	if req.ClusterName != client.ClusterName || req.ClusterID != g.Scope.ClusterID || req.Namespace != g.Scope.Namespace ||
		req.APIServer != g.Scope.APIServer || !maps.Equal(req.Targets, g.Scope.Targets) || !slices.Equal(req.Resources, g.Scope.Resources) {
		return errMismatch
	}
	if g.Expires <= now {
		return errors.New("credential expired")
	}
	return nil
}
