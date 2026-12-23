package rpc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/kitex/client/callopt"
	nnsclient "github.com/oekit/nns/client"
	pkgerrors "github.com/oekit/pkg/errors"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
	"github.com/yi-nology/kubuddy-sdk/go/internal/observerconfig"
)

func testToken(c string) string { return "obs-" + strings.Repeat(c, 16) + "." + strings.Repeat(c, 64) }

func testCredential(c string) string {
	return `{"clusterId":"cluster-1","clusterName":"example","token":"` + testToken(c) + `"}`
}

func replaceFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path+".tmp", []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
}

func TestCredentialFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "client.json")
	scope := exampleScope()
	denied := func(file string, pins DeploymentScope) {
		t.Helper()
		_, secret, err := readObserverCredential(file, pins)
		if !errors.Is(err, ErrInvalidCredential) || secret != "" || strings.Contains(err.Error(), file) {
			t.Fatal("expected safe credential rejection")
		}
	}
	denied(file, scope)
	denied(filepath.Dir(file), scope)
	valid := testCredential("a")
	for _, bad := range []string{
		"", "[]", "null", "{", valid + "{}", strings.Repeat(" ", observerconfig.MaxCredentialBytes) + valid,
		strings.Replace(valid, "token", "Token", 1), strings.Replace(valid, "token", "extra", 1),
		strings.Replace(valid, "{", `{"token":"other",`, 1), strings.Replace(valid, "{", `{"other":"x",`, 1),
		strings.Replace(valid, "{", `{"clust\u0065rId":"cluster-1",`, 1),
		strings.Replace(valid, "example", "name\\n", 1), strings.Replace(valid, "example", "\xff", 1),
		strings.Replace(valid, "example", "", 1), strings.Replace(valid, "cluster-1", "not valid", 1),
		strings.Replace(valid, testToken("a"), "machine.secret", 1), testCredential("A"),
	} {
		replaceFile(t, file, bad)
		denied(file, DeploymentScope{})
	}
	replaceFile(t, file, valid+"\n")
	denied(file, DeploymentScope{ClusterID: "foreign"})
	denied(file, DeploymentScope{ClusterName: "other"})
	got, secret, err := readObserverCredential(file, DeploymentScope{Namespace: scope.Namespace, Targets: scope.Targets})
	if err != nil || got.ClusterID != scope.ClusterID || got.ClusterName != scope.ClusterName || string(secret) != testToken("a") {
		t.Fatal("valid credential rejected")
	}
	if strings.Contains(fmt.Sprintf("%v %#v", secret, secret), testToken("a")) {
		t.Fatal("logged secret")
	}
}

func TestObserverConstructor(t *testing.T) {
	if _, err := NewDeploymentObserver(nil, ObserverConfig{}); !errors.Is(err, ErrMissingNNS) {
		t.Fatal("missing NNS must not select loopback")
	}
	if _, err := NewServiceClient(nil, WithAccessKey("ak", "sk")); !errors.Is(err, ErrMissingNNS) {
		t.Fatal("expected service discovery error")
	}
	svc := nnsclient.New(nnsclient.WithMockMode(true))
	defer func() { _ = svc.Close(context.Background()) }()
	for _, cfg := range []ObserverConfig{{}, {Scope: exampleScope(), MaxInFlight: -1}, {Scope: exampleScope(), RPCTimeout: -time.Second},
		{Scope: DeploymentScope{Namespace: "web", Targets: map[string]string{"bad..name": "app"}}},
		{Scope: DeploymentScope{Namespace: "bad.ns", Targets: map[string]string{"api": "app"}}},
		{Scope: DeploymentScope{Namespace: "web", Targets: map[string]string{"api": "app.bad"}}}} {
		if _, err := NewDeploymentObserver(svc, cfg); !errors.Is(err, kubuddy.ErrBadRequest) {
			t.Fatal("invalid observer config accepted")
		}
	}
	scope := exampleScope()
	o, err := NewDeploymentObserver(svc, ObserverConfig{Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	delete(scope.Targets, "api")
	if cap(o.slots) != 2 || o.file != DefaultObserverCredentialFile || o.scope.Targets["api"] != "app" {
		t.Fatal("unexpected defaults or shared scope")
	}
}

type readerFunc func(context.Context, *ListK8sObjectsReq) (*ListK8sObjectsResp, error)

func (f readerFunc) ListK8sObjects(ctx context.Context, q *ListK8sObjectsReq, _ ...callopt.Option) (*ListK8sObjectsResp, error) {
	return f(ctx, q)
}

func TestObserverRotationAndLimit(t *testing.T) {
	file := filepath.Join(t.TempDir(), "client.json")
	replaceFile(t, file, testCredential("a"))
	var calls int
	o := &DeploymentObserver{file: file, scope: exampleScope(), slots: make(chan struct{}, 1)}
	o.reader = readerFunc(func(ctx context.Context, q *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		calls++
		if calls == 1 {
			replaceFile(t, file, testCredential("b"))
		}
		key, err := observerCredential(ctx)
		if err != nil || q.GetClusterId() != "cluster-1" || calls == 1 && key != testToken("a") || calls == 2 && key != testToken("b") {
			t.Fatal("request did not use a single credential snapshot")
		}
		return examplePage(), nil
	})
	if _, err := o.Snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	liveErr := errors.New("independent read failed")
	_, err := o.Check(t.Context(), func(ctx context.Context, s DeploymentScope) ([]DeploymentState, error) {
		if _, err := observerCredential(ctx); !errors.Is(err, ErrInvalidCredential) || CallerCredentialFromContext(ctx) != "" {
			t.Fatal("observer secret leaked into callback")
		}
		if _, err := o.Snapshot(ctx); !errors.Is(err, kubuddy.ErrRateLimited) {
			t.Fatal("limit did not cover independent read")
		}
		delete(s.Targets, "api")
		return nil, liveErr
	}, AssessmentPolicy{})
	if !errors.Is(err, liveErr) || calls != 2 || o.scope.Targets["api"] != "app" {
		t.Fatal("incorrect live read isolation", err)
	}
	replaceFile(t, file, "{}")
	if _, err := o.Snapshot(t.Context()); !errors.Is(err, ErrInvalidCredential) || calls != 2 {
		t.Fatal("revoked credential reused")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := o.Snapshot(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("context should cancel before I/O")
	}
	if _, err := o.Check(t.Context(), nil, AssessmentPolicy{}); !errors.Is(err, kubuddy.ErrBadRequest) {
		t.Fatal("nil live reader accepted")
	}
}

func TestObserverCheckReadOrderAndCancellation(t *testing.T) {
	_, state := exampleInputs(t)
	file := filepath.Join(t.TempDir(), "client.json")
	replaceFile(t, file, testCredential("a"))
	o := &DeploymentObserver{file: file, scope: exampleScope(), slots: make(chan struct{}, 1)}
	sampled := false
	o.reader = readerFunc(func(context.Context, *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		sampled = true
		page := examplePage()
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		page.List[0].PayloadJson = strings.NewReplacer("1800000000", stamp, "1800000007", stamp).Replace(page.List[0].PayloadJson)
		return page, nil
	})
	report, err := o.Check(t.Context(), func(_ context.Context, scope DeploymentScope) ([]DeploymentState, error) {
		if !sampled || scope.ClusterName != "example" {
			t.Fatal("live read must follow sample")
		}
		return []DeploymentState{state}, nil
	}, AssessmentPolicy{})
	if err != nil || report.Workloads[0].State != Matched {
		t.Fatal("expected match", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if got, err := o.Check(ctx, func(context.Context, DeploymentScope) ([]DeploymentState, error) {
		cancel()
		return []DeploymentState{state}, nil
	}, AssessmentPolicy{}); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation after live read ignored")
	}
	o.reader = sampleReader{t: t, err: pkgerrors.NewBizError(CodeForbidden, "untrusted")}
	if got, err := o.Check(t.Context(), func(context.Context, DeploymentScope) ([]DeploymentState, error) {
		t.Fatal("must not read after denial")
		return nil, nil
	}, AssessmentPolicy{}); got != nil || !errors.Is(err, kubuddy.ErrForbidden) {
		t.Fatal("expected forbidden", err)
	}
}

func TestClassify(t *testing.T) {
	for code, want := range map[int]error{CodeInvalidArgument: kubuddy.ErrBadRequest, CodeUnauthorized: kubuddy.ErrUnauthorized, CodeForbidden: kubuddy.ErrForbidden, CodeNotFound: kubuddy.ErrNotFound, CodeInternal: kubuddy.ErrServer} {
		cause := pkgerrors.NewBizError(code, "sensitive")
		err := Classify(fmt.Errorf("wrapped: %w", cause))
		original, ok := errors.AsType[*pkgerrors.BizError](err)
		if !errors.Is(err, want) || Code(err) != code || !ok || original != cause || strings.Contains(err.Error(), "sensitive") || !errors.Is(Classify(err), err) {
			t.Fatal("lost or exposed business error")
		}
	}
	for _, err := range []error{nil, context.Canceled, context.DeadlineExceeded, pkgerrors.NewBizError(99001, "custom")} {
		if !errors.Is(Classify(err), err) {
			t.Fatal("unknown error changed")
		}
	}
}

func TestObserverLocalClusterPolicy(t *testing.T) {
	file := filepath.Join(t.TempDir(), "client.json")
	replaceFile(t, file, testCredential("a"))
	svc := nnsclient.New(nnsclient.WithMockMode(true))
	defer func() { _ = svc.Close(context.Background()) }()
	called := false
	o, err := NewDeploymentObserver(svc, ObserverConfig{CredentialFile: file, Scope: exampleScope(), AllowCluster: func(id, name string) bool { called = id == "cluster-1" && name == "example"; return false }})
	if err != nil {
		t.Fatal(err)
	}
	o.reader = readerFunc(func(context.Context, *ListK8sObjectsReq) (*ListK8sObjectsResp, error) {
		t.Fatal("disallowed cluster reached RPC")
		return nil, nil
	})
	if _, err := o.Snapshot(t.Context()); !called || !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("cluster policy ignored")
	}
}
