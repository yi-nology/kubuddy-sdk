package rpc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bytedance/gopkg/cloud/metainfo"
)

func TestNewClientRequiresAccessKey(t *testing.T) {
	_, err := NewClient(WithFallbackAddr("127.0.0.1:19091"))
	if !errors.Is(err, ErrMissingAccessKey) {
		t.Fatalf("err = %v, want ErrMissingAccessKey", err)
	}
}

func TestNewClientFallback(t *testing.T) {
	cli, err := NewClient(
		WithAccessKey("ak", "sk"),
		WithFallbackAddr("127.0.0.1:19091"),
		WithRPCTimeout(2*time.Second),
		WithConnectTimeout(500*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if cli == nil {
		t.Fatal("client is nil")
	}
}

func TestNewClientAccessKeyTokenAndNilNNS(t *testing.T) {
	cli, err := NewClient(WithAccessKeyToken("ak.sk"), WithFallbackAddr("127.0.0.1:19091"), WithNNS(nil))
	if err != nil {
		t.Fatalf("NewClient with token: %v", err)
	}
	if cli == nil {
		t.Fatal("client is nil")
	}
}

func TestOptionValidation(t *testing.T) {
	base := []Option{WithAccessKey("ak", "sk")}
	cases := []struct {
		name string
		opt  Option
	}{
		{"empty fallback", WithFallbackAddr("   ")},
		{"zero rpc timeout", WithRPCTimeout(0)},
		{"negative connect timeout", WithConnectTimeout(-time.Second)},
		{"dot in access key", WithAccessKey("a.b", "sk")},
		{"empty secret", WithAccessKey("ak", "")},
		{"empty token", WithAccessKeyToken("  ")},
		{"token with space", WithAccessKeyToken("ak. sk")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := append(append([]Option{}, base...), tc.opt)
			if _, err := NewClient(opts...); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestConstantsAndTypeAliases(t *testing.T) {
	if DiscoveryName != "kubuddy-rpc" {
		t.Errorf("DiscoveryName = %q, want kubuddy-rpc", DiscoveryName)
	}
	if DefaultFallbackAddr != "127.0.0.1:9091" {
		t.Errorf("DefaultFallbackAddr = %q, want 127.0.0.1:9091", DefaultFallbackAddr)
	}
	pageNum, pageSize, name := int64(1), int64(20), "prod"
	req := &ListClustersReq{PageNum: &pageNum, PageSize: &pageSize, Name: &name}
	if *req.Name != "prod" || *req.PageNum != 1 {
		t.Errorf("req = %+v", req)
	}
	cl := &KubuddyCluster{Uid: "c1", Name: "prod", PayloadJson: "{}"}
	if cl.Uid != "c1" || cl.Name != "prod" {
		t.Errorf("cluster = %+v", cl)
	}
	planReq := GetChangePlanReq{PlanId: "p1"}
	if planReq.PlanId != "p1" {
		t.Errorf("planReq = %+v", planReq)
	}
	var resp ListChangePlansResp
	if resp.Total != 0 {
		t.Errorf("resp = %+v", resp)
	}
}

func TestCallerCredentialFromContext(t *testing.T) {
	if AccessKeyMetaKey != "x-kubuddy-access-key" {
		t.Errorf("AccessKeyMetaKey = %q", AccessKeyMetaKey)
	}
	ctx := metainfo.WithPersistentValue(context.Background(), AccessKeyMetaKey, "ak.sk")
	if got := CallerCredentialFromContext(ctx); got != "ak.sk" {
		t.Errorf("CallerCredentialFromContext = %q, want ak.sk", got)
	}
}
