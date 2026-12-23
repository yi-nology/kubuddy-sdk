package rpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/gopkg/cloud/metainfo"
	"github.com/cloudwego/kitex/server"
	ekitkitex "github.com/oekit/kitex"
	kitexotel "github.com/oekit/kitex/observability/tracing/instrumentation/kitexotel"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
	gen "github.com/yi-nology/kubuddy-sdk/go/rpc/internal/kubuddyrpc"
	"github.com/yi-nology/kubuddy-sdk/go/rpc/internal/kubuddyrpc/kubuddyrpcservice"
)

type wireService struct {
	gen.KubuddyRPCService
	requests atomic.Int32
}

func (s *wireService) ListK8sObjects(ctx context.Context, q *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
	s.requests.Add(1)
	if CallerCredentialFromContext(ctx) != q.GetClusterId()+".secret" {
		return nil, kubuddy.ErrUnauthorized
	}
	return &ListK8sObjectsResp{List: []*K8sCacheItem{}, PageNum: 1, PageSize: 10}, nil
}

func TestKitexCredentialIsolation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	svc := new(wireService)
	opts := []server.Option{server.WithListener(listener), ekitkitex.WithBizErrorBridgeServer(ekitkitex.WithBizErrorMapper(func(err error) (int32, string, bool) {
		return CodeUnauthorized, "invalid key", errors.Is(err, kubuddy.ErrUnauthorized)
	}))}
	opts = append(opts, kitexotel.NewTracingServerOptions()...)
	srv := kubuddyrpcservice.NewServer(svc, opts...)
	done := make(chan error, 1)
	go func() { done <- srv.Run() }()
	defer func() {
		if err := srv.Stop(); err != nil {
			t.Error(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	}()
	cli, err := NewClient(WithFallbackAddr(listener.Addr().String()), WithAccessKeyProvider(observerCredential), WithRPCTimeout(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	base := metainfo.WithPersistentValue(t.Context(), AccessKeyMetaKey, "inbound.user")
	invoke := func(id, token string) error {
		ctx := context.WithValue(base, credentialKey{}, boundToken(token))
		_, err := cli.ListK8sObjects(ctx, &ListK8sObjectsReq{ClusterId: &id})
		return Classify(err)
	}
	if err := invoke("caller", "wrong.secret"); !errors.Is(err, kubuddy.ErrUnauthorized) || Code(err) != CodeUnauthorized {
		t.Fatalf("business error lost on wire: %v", err)
	}
	const count = 16
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() {
			id := fmt.Sprintf("caller-%d", i)
			if err := invoke(id, id+".secret"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if CallerCredentialFromContext(base) != "inbound.user" || svc.requests.Load() != count+1 {
		t.Error("unexpected request count or context mutation")
	}
}

func TestRotatingKeyProviderErrors(t *testing.T) {
	provider := func(context.Context) (string, error) { return "", errors.New("sensitive text") }
	for _, opts := range [][]Option{
		{WithAccessKeyProvider(nil)}, {WithAccessKeyToken("missing-separator")}, {WithAccessKeyToken("a.b.c")},
		{WithAccessKey("ak", "sk"), WithAccessKeyProvider(provider)}, {WithAccessKeyProvider(provider), WithAccessKeyProvider(provider)},
	} {
		if _, err := NewClient(opts...); !errors.Is(err, ErrInvalidCredential) {
			t.Fatal("expected credential error")
		}
	}
	for _, p := range []AccessKeyProvider{provider, func(context.Context) (string, error) { return "bad. secret", nil }} {
		endpoint := accessKeyMiddlewareBuilder("", p)(t.Context())(func(context.Context, any, any) error {
			t.Fatal("request unexpectedly dispatched")
			return nil
		})
		if err := endpoint(t.Context(), nil, nil); !errors.Is(err, ErrInvalidCredential) || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("provider error leaked")
		}
	}
}
