// Package observerconfig shares the observer file format between the SDK
// and the offline provisioning command. It depends only on the Go standard library.
package observerconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxTargets         = 32
	MaxResources       = 4
	MaxCredentialBytes = 1024
)

var (
	labelPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	tokenPattern = regexp.MustCompile(`^obs-[0-9a-f]{16}\.[0-9a-f]{64}$`)
	ErrInvalid   = errors.New("invalid or unavailable observer configuration")
)

func Label(s string) bool      { return len(s) <= 63 && labelPattern.MatchString(s) }
func ClusterID(id string) bool { return len(id) <= 36 && Label(id) }
func ClusterName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && !strings.ContainsFunc(name, unicode.IsControl)
}
func Name(name string) bool {
	if len(name) > 253 {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if !labelPattern.MatchString(label) {
			return false
		}
	}
	return true
}
func Targets(namespace string, targets map[string]string) bool {
	if !Label(namespace) || len(targets) == 0 || len(targets) > MaxTargets {
		return false
	}
	for name, container := range targets {
		if !Name(name) || !Label(container) {
			return false
		}
	}
	return true
}

// Resources accepts the optional read scope extension. 空列表 = 只允许
// deployments；不允许重复值和未知资源。
func Resources(resources []string) bool {
	if len(resources) > MaxResources+1 {
		return false
	}
	seen := make(map[string]bool, len(resources))
	for _, resource := range resources {
		if seen[resource] {
			return false
		}
		seen[resource] = true
		switch resource {
		case "deployments", "replicasets", "pods", "events", "services":
		default:
			return false
		}
	}
	return true
}

// Read accepts symlinks to regular files (as used by projected Secrets).
// Recheck the opened file and bound the read even if the mount is rotated.
func Read(file string, limit int64) ([]byte, error) {
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return nil, ErrInvalid
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, ErrInvalid
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		_ = f.Close()
		return nil, ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if closeErr := f.Close(); err != nil || closeErr != nil || len(raw) > int(limit) || !utf8.Valid(raw) {
		return nil, ErrInvalid
	}
	return raw, nil
}

// Object rejects duplicate (also escaped) keys, trailing data, nulls,
// case-folded and unexpected field names. Omit fields for a dynamic map.
func Object(raw []byte, fields ...string) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	result := make(map[string]json.RawMessage, len(fields))
	for dec.More() {
		key, err := dec.Token()
		k, ok := key.(string)
		if err != nil || !ok || result[k] != nil {
			return nil
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return nil
		}
		result[k] = value
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil
	}
	if len(fields) > 0 && len(fields) != len(result) {
		return nil
	}
	for _, field := range fields {
		if result[field] == nil {
			return nil
		}
	}
	return result
}

type Credential struct {
	ClusterID   string `json:"clusterId"`
	ClusterName string `json:"clusterName"`
	Token       string `json:"token"`
}

func (Credential) String() string   { return "[redacted]" }
func (Credential) GoString() string { return "[redacted]" }

func ReadCredential(file string) (Credential, error) {
	raw, err := Read(file, MaxCredentialBytes)
	var c Credential
	if err != nil || Object(raw, "clusterId", "clusterName", "token") == nil ||
		json.Unmarshal(raw, &c) != nil || !ClusterID(c.ClusterID) || !ClusterName(c.ClusterName) || !tokenPattern.MatchString(c.Token) {
		return Credential{}, ErrInvalid
	}
	return c, nil
}
