package rpc

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
	"github.com/yi-nology/kubuddy-sdk/go/internal/observerconfig"
)

// DeploymentState is the subset needed from an independently read Kubernetes
// Deployment. Use DecodeDeployment or project an existing client-go object.
// No Kubernetes client, kubeconfig, registry or write permission is required
// by this package.
type DeploymentState struct {
	Name, Namespace, UID, ResourceVersion                         string
	Container, Image                                              string
	Generation, ObservedGeneration                                int64
	Desired                                                       *int32
	Replicas, Updated, Ready, Available, Unavailable, Terminating int32
	Paused, Deleting                                              bool
}

type deploymentJSON struct {
	Kind       string `json:"kind"`
	APIVersion string `json:"apiVersion"`
	Metadata   struct {
		Name              string  `json:"name"`
		Namespace         string  `json:"namespace"`
		UID               string  `json:"uid"`
		ResourceVersion   string  `json:"resourceVersion"`
		Generation        int64   `json:"generation"`
		DeletionTimestamp *string `json:"deletionTimestamp"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int32 `json:"replicas"`
		Paused   bool   `json:"paused"`
		Template struct {
			Spec struct {
				Containers []struct {
					Name  string `json:"name"`
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration int64 `json:"observedGeneration"`
		Replicas           int32 `json:"replicas"`
		Ready              int32 `json:"readyReplicas"`
		Updated            int32 `json:"updatedReplicas"`
		Available          int32 `json:"availableReplicas"`
		Unavailable        int32 `json:"unavailableReplicas"`
		Terminating        int32 `json:"terminatingReplicas"`
	} `json:"status"`
}

// DecodeDeployment extracts a single container's state from apps/v1 JSON.
// Typed client-go lists may omit kind and apiVersion. Missing or ambiguous
// containers yield an empty Image, which can never produce a match.
func DecodeDeployment(raw []byte, container string) (DeploymentState, error) {
	var d deploymentJSON
	if !observerconfig.Label(container) || json.Unmarshal(raw, &d) != nil || !d.valid() {
		return DeploymentState{}, ErrInvalidObservation
	}
	return d.state(container), nil
}

func (d *deploymentJSON) valid() bool {
	return (d.Kind == "" || d.Kind == "Deployment") && (d.APIVersion == "" || d.APIVersion == "apps/v1") &&
		observerconfig.Name(d.Metadata.Name) && observerconfig.Label(d.Metadata.Namespace)
}

// DecodeDeploymentList projects a complete apps/v1 DeploymentList into the
// requested scope. Use a server-side selector. A continuation token, foreign
// object or duplicate invalidates the read. Missing targets remain absent so
// AssessDeployments can report live_missing. The output has no raw Pod spec.
func DecodeDeploymentList(raw []byte, scope DeploymentScope) ([]DeploymentState, error) {
	var list struct {
		Kind       string `json:"kind"`
		APIVersion string `json:"apiVersion"`
		Metadata   struct {
			Continue string `json:"continue"`
		} `json:"metadata"`
		Items []deploymentJSON `json:"items"`
	}
	if !validTargets(scope) || json.Unmarshal(raw, &list) != nil || list.Items == nil ||
		(list.Kind != "" && list.Kind != "DeploymentList") || (list.APIVersion != "" && list.APIVersion != "apps/v1") ||
		list.Metadata.Continue != "" || len(list.Items) > len(scope.Targets) {
		return nil, ErrInvalidObservation
	}
	rows := make([]DeploymentState, 0, len(list.Items))
	seen := make(map[string]bool, len(list.Items))
	uids := make(map[string]bool, len(list.Items))
	for i := range list.Items {
		item := &list.Items[i]
		name, uid := item.Metadata.Name, item.Metadata.UID
		container, ok := scope.Targets[name]
		if !ok || !item.valid() || item.Metadata.Namespace != scope.Namespace || seen[name] || (uid != "" && uids[uid]) {
			return nil, ErrInvalidObservation
		}
		seen[name], uids[uid] = true, true
		rows = append(rows, item.state(container))
	}
	return rows, nil
}

func (d *deploymentJSON) state(container string) DeploymentState {
	m, s := d.Metadata, d.Status
	out := DeploymentState{
		Name: m.Name, Namespace: m.Namespace, UID: m.UID, ResourceVersion: m.ResourceVersion,
		Container: container, Generation: m.Generation, ObservedGeneration: s.ObservedGeneration,
		Desired: d.Spec.Replicas, Replicas: s.Replicas, Updated: s.Updated, Ready: s.Ready,
		Available: s.Available, Unavailable: s.Unavailable, Terminating: s.Terminating,
		Paused: d.Spec.Paused, Deleting: m.DeletionTimestamp != nil,
	}
	found := false
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Name != container {
			continue
		}
		if found {
			out.Image = ""
			break
		}
		out.Image, found = c.Image, true
	}
	return out
}

func (d *DeploymentState) ready() bool {
	if d.Deleting || d.Paused || d.Desired == nil || *d.Desired <= 0 || d.Generation <= 0 {
		return false
	}
	n := *d.Desired
	return d.ObservedGeneration == d.Generation && d.Replicas == n && d.Updated == n &&
		d.Ready == n && d.Available == n && d.Unavailable == 0 && d.Terminating == 0
}

type DeploymentStatus string

const (
	Matched DeploymentStatus = "matched"
	Unknown DeploymentStatus = "unknown"
	Stale   DeploymentStatus = "stale"
	Pending DeploymentStatus = "pending"
	Drift   DeploymentStatus = "drift"
)

// Stable reason codes for WorkloadCheck. Keep display text in the consuming service.
const (
	ReasonConsistent                  = "consistent"
	ReasonCacheMissing                = "cache_missing"
	ReasonLiveMissing                 = "live_missing"
	ReasonSampleTime                  = "sample_time"
	ReasonLiveIdentityMissing         = "live_identity_missing"
	ReasonUIDChanged                  = "uid_changed"
	ReasonContainerMissingOrAmbiguous = "container_missing_or_ambiguous"
	ReasonUnpinnedImage               = "unpinned_image"
	ReasonImagePolicy                 = "image_policy"
	ReasonTemplateChanged             = "template_changed"
	ReasonResourceVersion             = "resource_version"
	ReasonDeploymentNotReady          = "deployment_not_ready"
	ReasonPodsNotReady                = "pods_not_ready"
	ReasonRuntimeImage                = "runtime_image"
)

// AssessmentPolicy uses whole-second timestamps. Zero values select defaults.
// AllowImage optionally enforces the caller's release repository, tag or
// approved manifest. A digest pin is required even without a callback.
type AssessmentPolicy struct {
	MaxSyncAge   time.Duration // 90s
	MaxSampleAge time.Duration // 15s
	ClockSkew    time.Duration // 3s
	AllowImage   func(deployment, image string) bool
	// PlatformDigests maps an approved OCI index digest to its allowed
	// platform manifest digests. Supply verified release metadata only.
	// A nil map requires an exact runtime digest match.
	PlatformDigests map[string][]string
}

func (p *AssessmentPolicy) defaults() bool {
	if p.MaxSyncAge == 0 {
		p.MaxSyncAge = 90 * time.Second
	}
	if p.MaxSampleAge == 0 {
		p.MaxSampleAge = 15 * time.Second
	}
	if p.ClockSkew == 0 {
		p.ClockSkew = 3 * time.Second
	}
	for _, d := range []time.Duration{p.MaxSyncAge, p.MaxSampleAge, p.ClockSkew} {
		if d < 0 || d%time.Second != 0 {
			return false
		}
	}
	for index, children := range p.PlatformDigests {
		if !digestPattern.MatchString(index) || len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !digestPattern.MatchString(child) {
				return false
			}
		}
	}
	return true
}

// An approved child is valid for the pinned parent only. Never use a tag,
// a repository name or a digest from another release as evidence.
func (p AssessmentPolicy) matchesRuntime(pinned, runtime string) bool {
	return pinned != "" && runtime != "" && (runtime == pinned || slices.Contains(p.PlatformDigests[pinned], runtime))
}

// DeploymentReport contains only diagnostic fields. It never authorizes a
// release or rollback. Workloads and their Pods are sorted by name.
type DeploymentReport struct {
	ClusterID   string          `json:"clusterId"`
	ClusterName string          `json:"clusterName"`
	Namespace   string          `json:"namespace"`
	CheckedAt   int64           `json:"checkedAt"`
	SyncedAt    int64           `json:"syncedAt"`
	ObservedAt  int64           `json:"observedAt"`
	Workloads   []WorkloadCheck `json:"workloads"`
}

// WorkloadCheck.Reason is a stable machine-readable reason for State.
type WorkloadCheck struct {
	Name             string           `json:"name"`
	Container        string           `json:"container"`
	State            DeploymentStatus `json:"state"`
	Reason           string           `json:"reason"`
	Generation       int64            `json:"generation"`
	CachedGeneration int64            `json:"cachedGeneration"`
	Replicas         int32            `json:"replicas"`
	ReadyReplicas    int32            `json:"readyReplicas"`
	Digest           string           `json:"digest"`
	CachedDigest     string           `json:"cachedDigest"`
	Pods             []PodCheck       `json:"pods"`
}

type PodCheck struct {
	Name        string `json:"name"`
	Ready       bool   `json:"ready"`
	Terminating bool   `json:"terminating"`
	Digest      string `json:"digest"`
	Restarts    int32  `json:"restarts"`
}

var (
	digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	pinnedImage   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*@(sha256:[0-9a-f]{64})$`)
	imageID       = regexp.MustCompile(`^(?:docker-pullable://)?(?:[A-Za-z0-9][A-Za-z0-9._:/-]*@)?(sha256:[0-9a-f]{64})$`)
)

// RuntimeDigest extracts a manifest digest from a runtime imageID. Container
// IDs and unfamiliar formats deliberately yield an empty result.
func RuntimeDigest(id string) string {
	if m := imageID.FindStringSubmatch(id); m != nil && !strings.Contains(strings.TrimPrefix(id, "docker-pullable://"), "://") {
		return m[1]
	}
	return ""
}

func templateDigest(image string) string {
	if m := pinnedImage.FindStringSubmatch(image); m != nil && !strings.Contains(image, "://") {
		return m[1]
	}
	return ""
}

// LiveReader must return a complete independent read of the requested
// deployments or an error (including when a Kubernetes list is truncated).
// Absent targets are reported as unknown. The map belongs to the callback.
type LiveReader func(context.Context, DeploymentScope) ([]DeploymentState, error)

// Check reads KuBuddy before calling live. Any intervening rollout will
// change the generation or resource version. The live callback receives
// neither the observer token nor any incoming RPC metadata added by the SDK.
func (o *DeploymentObserver) Check(ctx context.Context, live LiveReader, policy AssessmentPolicy) (*DeploymentReport, error) {
	if live == nil || !policy.defaults() {
		return nil, kubuddy.ErrBadRequest
	}
	if err := o.acquire(ctx); err != nil {
		return nil, err
	}
	defer o.release()
	snapshot, scope, err := o.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	copyScope := scope
	copyScope.Targets = maps.Clone(scope.Targets)
	rows, err := live(ctx, copyScope)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return AssessDeployments(scope, snapshot, rows, time.Now(), policy)
}

// AssessDeployments compares a scoped snapshot with a separate read. The
// supplied clock makes expiry deterministic for offline checks and tests.
func AssessDeployments(scope DeploymentScope, snapshot *DeploymentSnapshot, live []DeploymentState, now time.Time, policy AssessmentPolicy) (*DeploymentReport, error) {
	if !policy.defaults() || now.Unix() <= 0 {
		return nil, kubuddy.ErrBadRequest
	}
	if !validTargets(scope) || !observerconfig.ClusterID(scope.ClusterID) || !observerconfig.ClusterName(scope.ClusterName) ||
		snapshot == nil || len(snapshot.Items)+len(snapshot.Missing) != len(scope.Targets) || len(live) > len(scope.Targets) {
		return nil, ErrInvalidObservation
	}
	current := make(map[string]*DeploymentState, len(live))
	liveUIDs := map[string]bool{}
	for i := range live {
		d := &live[i]
		if d.Namespace != scope.Namespace || scope.Targets[d.Name] == "" || scope.Targets[d.Name] != d.Container ||
			current[d.Name] != nil || (d.UID != "" && liveUIDs[d.UID]) {
			return nil, ErrInvalidObservation
		}
		current[d.Name] = d
		liveUIDs[d.UID] = true
	}
	missing := map[string]bool{}
	for _, name := range snapshot.Missing {
		if _, ok := snapshot.Items[name]; ok || missing[name] || scope.Targets[name] == "" {
			return nil, ErrInvalidObservation
		}
		missing[name] = true
	}
	report := &DeploymentReport{ClusterID: scope.ClusterID, ClusterName: scope.ClusterName, Namespace: scope.Namespace, CheckedAt: now.Unix()}
	var batch observationBatch
	for _, name := range slices.Sorted(maps.Keys(scope.Targets)) {
		row := WorkloadCheck{Name: name, Container: scope.Targets[name], Pods: []PodCheck{}}
		v, ok := snapshot.Items[name]
		var cached *DeploymentState
		if ok {
			d, err := batch.add(scope, v)
			if err != nil || d.Name != name {
				return nil, ErrInvalidObservation
			}
			cached = &d
			report.SyncedAt, report.ObservedAt = v.Rollout.SyncedAt, v.Rollout.ObservedAt
		} else if !missing[name] {
			return nil, ErrInvalidObservation
		}
		row.State, row.Reason = assess(&row, current[name], cached, v, now.Unix(), policy)
		report.Workloads = append(report.Workloads, row)
	}
	return report, nil
}

func assess(row *WorkloadCheck, live, cached *DeploymentState, v DeploymentObservation, now int64, p AssessmentPolicy) (DeploymentStatus, string) {
	if live != nil {
		row.Generation, row.ReadyReplicas = live.Generation, live.Ready
		if live.Desired != nil {
			row.Replicas = *live.Desired
		}
		row.Digest = templateDigest(live.Image)
	}
	if cached == nil {
		return Unknown, ReasonCacheMissing
	}
	row.CachedGeneration, row.CachedDigest = cached.Generation, templateDigest(cached.Image)
	r := v.Rollout
	notReady, mismatch := false, false
	for _, pod := range r.Pods {
		digest := RuntimeDigest(pod.ImageID)
		row.Pods = append(row.Pods, PodCheck{Name: pod.Name, Digest: digest, Restarts: pod.Restarts, Ready: pod.Ready, Terminating: pod.Terminating})
		notReady = notReady || !pod.Ready || pod.Terminating
		mismatch = mismatch || !p.matchesRuntime(row.Digest, digest) || live == nil || pod.Image != live.Image
	}
	slices.SortFunc(row.Pods, func(a, b PodCheck) int { return strings.Compare(a.Name, b.Name) })
	skew := int64(p.ClockSkew / time.Second)
	switch {
	case live == nil:
		return Unknown, ReasonLiveMissing
	case r.SyncedAt-r.ObservedAt > skew || r.ObservedAt-now > skew || r.SyncedAt-now > skew ||
		now-r.SyncedAt > int64(p.MaxSyncAge/time.Second) || now-r.ObservedAt > int64(p.MaxSampleAge/time.Second):
		return Stale, ReasonSampleTime
	case live.UID == "" || live.ResourceVersion == "":
		return Unknown, ReasonLiveIdentityMissing
	case live.UID != cached.UID:
		return Drift, ReasonUIDChanged
	case live.Image == "" || cached.Image == "":
		return Unknown, ReasonContainerMissingOrAmbiguous
	case row.Digest == "":
		return Drift, ReasonUnpinnedImage
	case p.AllowImage != nil && !p.AllowImage(row.Name, live.Image):
		return Drift, ReasonImagePolicy
	case live.Image != cached.Image || live.Generation != cached.Generation:
		return Drift, ReasonTemplateChanged
	case live.ResourceVersion != cached.ResourceVersion:
		return Pending, ReasonResourceVersion
	case !live.ready() || !cached.ready() || row.Replicas != *cached.Desired || v.HealthValue != 0:
		return Pending, ReasonDeploymentNotReady
	case len(row.Pods) != int(row.Replicas) || notReady:
		return Pending, ReasonPodsNotReady
	case mismatch:
		return Drift, ReasonRuntimeImage
	default:
		return Matched, ReasonConsistent
	}
}
