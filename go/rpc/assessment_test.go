package rpc

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
)

const fixtureTime = 1800000007

func exampleScope() DeploymentScope {
	return DeploymentScope{ClusterID: "cluster-1", ClusterName: "example", Namespace: "web", Targets: map[string]string{"api": "app"}}
}

func examplePage() *ListK8sObjectsResp {
	pinned := "registry.example/app:1@sha256:" + strings.Repeat("a", 64)
	item := &K8sCacheItem{Id: "sample-cache-id", ClusterId: "cluster-1", ClusterName: "example", PayloadJson: strings.ReplaceAll(fixture, "registry.example/app:1", pinned)}
	return &ListK8sObjectsResp{PageNum: 1, PageSize: 32, Total: 1, List: []*K8sCacheItem{item}}
}

func exampleInputs(t *testing.T) (*DeploymentSnapshot, DeploymentState) {
	t.Helper()
	snapshot, err := ObserveDeploymentSnapshot(t.Context(), sampleReader{t: t, page: examplePage()}, exampleScope())
	if err != nil {
		t.Fatal(err)
	}
	d, err := DecodeDeployment(snapshot.Items["api"].Data, "app")
	if err != nil {
		t.Fatal(err)
	}
	return snapshot, d
}

func TestAssessment(t *testing.T) {
	for _, tc := range []struct {
		label  string
		change func(*DeploymentState, *DeploymentObservation)
		state  DeploymentStatus
		reason string
	}{
		{"healthy", func(*DeploymentState, *DeploymentObservation) {}, Matched, "consistent"},
		{"expiry boundary", func(_ *DeploymentState, v *DeploymentObservation) {
			v.Rollout.SyncedAt = fixtureTime - 90
			v.Rollout.ObservedAt = fixtureTime - 15
		}, Matched, "consistent"},
		{"expired sync", func(_ *DeploymentState, v *DeploymentObservation) { v.Rollout.SyncedAt = fixtureTime - 91 }, Stale, "sample_time"},
		{"expired sample", func(_ *DeploymentState, v *DeploymentObservation) {
			v.Rollout.SyncedAt = fixtureTime - 21
			v.Rollout.ObservedAt = fixtureTime - 16
		}, Stale, "sample_time"},
		{"future", func(_ *DeploymentState, v *DeploymentObservation) { v.Rollout.ObservedAt += 4 }, Stale, "sample_time"},
		{"sync after pods", func(_ *DeploymentState, v *DeploymentObservation) { v.Rollout.ObservedAt -= 12 }, Stale, "sample_time"},
		{"absent uid", func(d *DeploymentState, _ *DeploymentObservation) { d.UID = "" }, Unknown, "live_identity_missing"},
		{"recreated", func(d *DeploymentState, _ *DeploymentObservation) { d.UID = "other" }, Drift, "uid_changed"},
		{"missing container", func(d *DeploymentState, _ *DeploymentObservation) { d.Image = "" }, Unknown, "container_missing_or_ambiguous"},
		{"floating tag", func(d *DeploymentState, _ *DeploymentObservation) { d.Image = "app:latest" }, Drift, "unpinned_image"},
		{"changed generation", func(d *DeploymentState, _ *DeploymentObservation) { d.Generation++ }, Drift, "template_changed"},
		{"changed template", func(d *DeploymentState, _ *DeploymentObservation) { d.Image = "other/" + d.Image }, Drift, "template_changed"},
		{"new object version", func(d *DeploymentState, _ *DeploymentObservation) { d.ResourceVersion = "151" }, Pending, "resource_version"},
		{"paused", func(d *DeploymentState, _ *DeploymentObservation) { d.Paused = true }, Pending, "deployment_not_ready"},
		{"deleting", func(d *DeploymentState, _ *DeploymentObservation) { d.Deleting = true }, Pending, "deployment_not_ready"},
		{"unknown replicas", func(d *DeploymentState, _ *DeploymentObservation) { d.Desired = nil }, Pending, "deployment_not_ready"},
		{"scaled to zero", func(d *DeploymentState, _ *DeploymentObservation) { *d.Desired = 0 }, Pending, "deployment_not_ready"},
		{"lagging controller", func(d *DeploymentState, _ *DeploymentObservation) { d.ObservedGeneration-- }, Pending, "deployment_not_ready"},
		{"rolling", func(d *DeploymentState, _ *DeploymentObservation) { d.Updated-- }, Pending, "deployment_not_ready"},
		{"unavailable", func(d *DeploymentState, _ *DeploymentObservation) { d.Unavailable++ }, Pending, "deployment_not_ready"},
		{"terminating replicas", func(d *DeploymentState, _ *DeploymentObservation) { d.Terminating++ }, Pending, "deployment_not_ready"},
		{"cached paused", func(_ *DeploymentState, v *DeploymentObservation) {
			v.Data = bytes.ReplaceAll(v.Data, []byte("false"), []byte("true"))
		}, Pending, "deployment_not_ready"},
		{"unhealthy cache", func(_ *DeploymentState, v *DeploymentObservation) { v.HealthValue = 1 }, Pending, "deployment_not_ready"},
		{"pods missing", func(_ *DeploymentState, v *DeploymentObservation) { v.Rollout.Pods = []ObservedPod{} }, Pending, "pods_not_ready"},
		{"not ready", func(_ *DeploymentState, v *DeploymentObservation) { v.Rollout.Pods[0].Ready = false }, Pending, "pods_not_ready"},
		{"deleting pod", func(_ *DeploymentState, v *DeploymentObservation) { v.Rollout.Pods[0].Terminating = true }, Pending, "pods_not_ready"},
		{"different pod template", func(_ *DeploymentState, v *DeploymentObservation) { v.Rollout.Pods[0].Image = "another:tag" }, Drift, "runtime_image"},
		{"different manifest", func(_ *DeploymentState, v *DeploymentObservation) {
			v.Rollout.Pods[0].ImageID = "sha256:" + strings.Repeat("b", 64)
		}, Drift, "runtime_image"},
		{"missing runtime id", func(_ *DeploymentState, v *DeploymentObservation) { v.Rollout.Pods[0].ImageID = "" }, Drift, "runtime_image"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			snapshot, d := exampleInputs(t)
			v := snapshot.Items["api"]
			tc.change(&d, &v)
			snapshot.Items["api"] = v
			report, err := AssessDeployments(exampleScope(), snapshot, []DeploymentState{d}, time.Unix(fixtureTime, 0), AssessmentPolicy{})
			if err != nil || len(report.Workloads) != 1 {
				t.Fatal(err)
			}
			row := report.Workloads[0]
			if row.State != tc.state || row.Reason != tc.reason {
				t.Fatalf("got %s/%s, want %s/%s", row.State, row.Reason, tc.state, tc.reason)
			}
			if row.State == Matched && (row.Digest == "" || row.CachedDigest != row.Digest || row.Pods[0].Digest != row.Digest || row.Pods[0].Restarts != 2) {
				t.Fatal("incomplete matched evidence")
			}
		})
	}
}

func TestAssessmentScopeAndPolicy(t *testing.T) {
	snapshot, d := exampleInputs(t)
	now := time.Unix(fixtureTime, 0)
	scope := exampleScope()
	scope.Targets["alpha"] = "other"
	snapshot.Missing = []string{"alpha"}
	got, err := AssessDeployments(scope, snapshot, []DeploymentState{d}, now, AssessmentPolicy{AllowImage: func(name, image string) bool {
		if name != "api" || image != d.Image {
			t.Fatal("wrong policy inputs")
		}
		return false
	}})
	if err != nil || len(got.Workloads) != 2 || got.Workloads[0].Name != "alpha" || got.Workloads[0].Reason != "cache_missing" || got.Workloads[1].Reason != "image_policy" {
		t.Fatal("expected ordered, policy-aware result", err)
	}
	got, err = AssessDeployments(scope, snapshot, nil, now, AssessmentPolicy{})
	if err != nil || got.Workloads[1].Reason != "live_missing" {
		t.Fatal(err)
	}
	for _, policy := range []AssessmentPolicy{{ClockSkew: -time.Second}, {MaxSampleAge: time.Millisecond}, {MaxSyncAge: -time.Second}} {
		if _, err = AssessDeployments(scope, snapshot, nil, now, policy); !errors.Is(err, kubuddy.ErrBadRequest) {
			t.Fatal("invalid time policy accepted")
		}
	}
	wrong := d
	wrong.Namespace = "foreign"
	duplicate := d
	duplicate.Name, duplicate.Container = "alpha", "other"
	for _, live := range [][]DeploymentState{{d, d}, {wrong}, {d, duplicate}} {
		if r, err := AssessDeployments(scope, snapshot, live, now, AssessmentPolicy{}); r != nil || !errors.Is(err, ErrInvalidObservation) {
			t.Fatal("invalid live set accepted")
		}
	}
	snapshot.Missing = []string{"api"}
	if _, err = AssessDeployments(scope, snapshot, nil, now, AssessmentPolicy{}); !errors.Is(err, ErrInvalidObservation) {
		t.Fatal("overlapping missing set")
	}
	snapshot.Missing = []string{"alpha"}
	v := snapshot.Items["api"]
	v.Rollout.Container = "foreign"
	snapshot.Items["api"] = v
	if _, err = AssessDeployments(scope, snapshot, nil, now, AssessmentPolicy{}); !errors.Is(err, ErrInvalidObservation) {
		t.Fatal("modified cached object accepted")
	}
}

func TestDecodeDeploymentAndRuntimeDigest(t *testing.T) {
	base := `{"metadata":{"namespace":"web","name":"api"},"spec":{"template":{"spec":{"containers":[{"name":"api","image":"first"},{"name":"api","image":"second"}]}}}}`
	d, err := DecodeDeployment([]byte(base), "api")
	if err != nil || d.Image != "" {
		t.Fatal("ambiguous container was selected", err)
	}
	for _, bad := range []string{"null", "{", `{"kind":"Service",` + base[1:], `{"apiVersion":"apps/v1beta1",` + base[1:]} {
		if _, err := DecodeDeployment([]byte(bad), "api"); !errors.Is(err, ErrInvalidObservation) {
			t.Fatal("invalid object accepted")
		}
	}
	digest := "sha256:" + strings.Repeat("e", 64)
	for _, id := range []string{digest, "docker-pullable://example/web@" + digest, "registry.example:443/web@" + digest} {
		if RuntimeDigest(id) != digest {
			t.Fatal("valid image ID rejected")
		}
	}
	for _, id := range []string{"docker://" + digest, "https://foo@" + digest, digest + " ", "repo@" + digest + "x", strings.ToUpper(digest), ""} {
		if RuntimeDigest(id) != "" {
			t.Fatal("invalid image ID accepted")
		}
	}
}

func TestDecodeDeploymentList(t *testing.T) {
	snapshot, _ := exampleInputs(t)
	scope := exampleScope()
	scope.Targets["worker"] = "app"
	obj := string(snapshot.Items["api"].Data)
	wrap := func(items string) []byte {
		return []byte(`{"apiVersion":"apps/v1","kind":"DeploymentList","items":[` + items + `]}`)
	}
	items, err := DecodeDeploymentList(wrap(obj), scope)
	if err != nil || len(items) != 1 || items[0].Container != "app" || !items[0].ready() {
		t.Fatal("expected projected subset", err)
	}
	if items, err := DecodeDeploymentList(wrap(""), scope); err != nil || len(items) != 0 {
		t.Fatal("empty list is a complete read", err)
	}
	other := strings.ReplaceAll(obj, `"name":"api"`, `"name":"worker"`)
	for _, bad := range [][]byte{nil, []byte("null"), []byte(`{"items":null}`), []byte(`{"metadata":{"continue":"next"},"items":[]}`),
		[]byte(`{"kind":"PodList","items":[]}`), wrap(obj + "," + obj), wrap(obj + "," + other),
		wrap(strings.Replace(obj, `"namespace":"web"`, `"namespace":"other"`, 1)),
		wrap(strings.Replace(obj, `"name":"api"`, `"name":"alien"`, 1))} {
		if rows, err := DecodeDeploymentList(bad, scope); rows != nil || !errors.Is(err, ErrInvalidObservation) {
			t.Fatal("bad list accepted")
		}
	}
}

func TestApprovedPlatformDigests(t *testing.T) {
	snapshot, d := exampleInputs(t)
	index := "sha256:" + strings.Repeat("a", 64)
	child := "sha256:" + strings.Repeat("b", 64)
	other := "sha256:" + strings.Repeat("c", 64)
	snapshot.Items["api"].Rollout.Pods[0].ImageID = "docker-pullable://mirror.example/app@" + child
	for _, tc := range []struct {
		mapping map[string][]string
		want    DeploymentStatus
	}{
		{nil, Drift},
		{map[string][]string{other: {child}}, Drift},
		{map[string][]string{index: {other}}, Drift},
		{map[string][]string{index: {other, child}}, Matched},
	} {
		report, err := AssessDeployments(exampleScope(), snapshot, []DeploymentState{d}, time.Unix(fixtureTime, 0), AssessmentPolicy{PlatformDigests: tc.mapping})
		if err != nil || report.Workloads[0].State != tc.want || report.Workloads[0].Digest != index || report.Workloads[0].Pods[0].Digest != child {
			t.Fatal("incorrect platform comparison", err)
		}
	}
	for _, bad := range []map[string][]string{{"latest": {child}}, {index: {"sha256:abc"}}, {index: {}}} {
		if _, err := AssessDeployments(exampleScope(), snapshot, []DeploymentState{d}, time.Unix(fixtureTime, 0), AssessmentPolicy{PlatformDigests: bad}); !errors.Is(err, kubuddy.ErrBadRequest) {
			t.Fatal("malformed digest policy accepted")
		}
	}
}
