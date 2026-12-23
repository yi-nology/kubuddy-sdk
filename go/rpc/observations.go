package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/cloudwego/kitex/client/callopt"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
	"github.com/yi-nology/kubuddy-sdk/go/internal/observerconfig"
)

// DeploymentScope specifies the exact response expected by the caller. Only
// ClusterID is sent. The server, not this map, determines read permissions.
type DeploymentScope struct {
	ClusterID   string
	ClusterName string
	Namespace   string
	Targets     map[string]string // Deployment name -> container name
}

// ObservedPod reports the configured image and the runtime's imageID separately.
// Terminating Pods remain visible. No environment or full Pod is returned.
type ObservedPod struct {
	Name        string `json:"name"`
	Ready       bool   `json:"ready"`
	Terminating bool   `json:"terminating"`
	Image       string `json:"image"`
	ImageID     string `json:"imageID"`
	Restarts    int32  `json:"restarts"`
}

// DeploymentObservation is a redacted apps/v1 Deployment in Data, with a
// separate live sample of the Pods owned through its ReplicaSets. Timestamps
// are Unix seconds. Consumers must apply their own freshness and health rules.
type DeploymentObservation struct {
	kubuddy.ClusterCacheItem
	Rollout struct {
		Schema     int           `json:"schema"`
		SyncedAt   int64         `json:"syncedAt"`
		ObservedAt int64         `json:"observedAt"`
		Container  string        `json:"container"`
		Pods       []ObservedPod `json:"pods"`
	} `json:"rollout"`
}

// DeploymentReader is implemented by Client. It only needs ListK8sObjects.
type DeploymentReader interface {
	ListK8sObjects(context.Context, *ListK8sObjectsReq, ...callopt.Option) (*ListK8sObjectsResp, error)
}

// ErrInvalidObservation rejects missing, mixed, deleted or out-of-scope data.
// The error never includes the upstream payload.
var ErrInvalidObservation = errors.New("rpc: incomplete or unexpected deployment observation")

// ObserveDeployments uses an operator-provisioned observation credential and
// returns one complete, bounded result keyed by Deployment name. It does not
// retry with a broader query or another credential on older servers.
func ObserveDeployments(ctx context.Context, cli DeploymentReader, scope DeploymentScope) (map[string]DeploymentObservation, error) {
	snapshot, err := ObserveDeploymentSnapshot(ctx, cli, scope)
	if err != nil {
		return nil, err
	}
	if len(snapshot.Missing) != 0 {
		return nil, ErrInvalidObservation
	}
	return snapshot.Items, nil
}

// DeploymentSnapshot separates absent targets from validated observations.
// Missing is ordered by Deployment name. An absent target is never healthy.
type DeploymentSnapshot struct {
	Items   map[string]DeploymentObservation
	Missing []string
}

// ObserveDeploymentSnapshot reads one bounded page for diagnostic displays.
// Only an absent row can become Missing. An invalid row, unexpected workload,
// duplicate, truncated page, or inconsistent sample rejects the entire page.
// Use ObserveDeployments when all expected targets are required.
func ObserveDeploymentSnapshot(ctx context.Context, cli DeploymentReader, scope DeploymentScope) (*DeploymentSnapshot, error) {
	const size = MaxObserverTargets
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cli == nil || !observerconfig.ClusterID(scope.ClusterID) || !observerconfig.ClusterName(scope.ClusterName) || !validTargets(scope) {
		return nil, ErrInvalidObservation
	}
	id, group, resource, n, limit := scope.ClusterID, "apps", "deployments", int64(1), int64(size)
	page, err := cli.ListK8sObjects(ctx, &ListK8sObjectsReq{
		ClusterId: &id, ApiGroup: &group, Resource: &resource, PageNum: &n, PageSize: &limit,
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if page == nil || page.PageNum != 1 || page.PageSize != size || len(page.List) > len(scope.Targets) || page.Total != int64(len(page.List)) {
		return nil, ErrInvalidObservation
	}
	out := make(map[string]DeploymentObservation, len(page.List))
	var batch observationBatch
	for _, item := range page.List {
		if item == nil || len(item.PayloadJson) > 128<<10 || item.DeleteTime != "" {
			return nil, ErrInvalidObservation
		}
		var v DeploymentObservation
		if json.Unmarshal([]byte(item.PayloadJson), &v) != nil || v.ID != item.Id || v.ClusterID != item.ClusterId ||
			v.ClusterName != item.ClusterName || v.HealthValue != item.HealthValue {
			return nil, ErrInvalidObservation
		}
		d, err := batch.add(scope, v)
		if err != nil {
			return nil, err
		}
		out[d.Name] = v
	}
	snapshot := &DeploymentSnapshot{Items: out}
	for name := range scope.Targets {
		if _, ok := out[name]; !ok {
			snapshot.Missing = append(snapshot.Missing, name)
		}
	}
	slices.Sort(snapshot.Missing)
	return snapshot, nil
}

// Revalidate snapshots before assessment too. Snapshots are exported values
// and may have been saved, decoded or modified since the wire read.
type observationBatch struct {
	ids, names, uids, pods map[string]bool
	synced, observed       int64
}

func (b *observationBatch) add(scope DeploymentScope, v DeploymentObservation) (DeploymentState, error) {
	if b.ids == nil {
		b.ids, b.names, b.uids, b.pods = map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	}
	var obj deploymentJSON
	if v.ID == "" || b.ids[v.ID] || v.ClusterID != scope.ClusterID || v.ClusterName != scope.ClusterName ||
		v.DeleteTime != nil || len(v.Data) > 128<<10 || json.Unmarshal(v.Data, &obj) != nil ||
		obj.Kind != "Deployment" || obj.APIVersion != "apps/v1" || obj.Metadata.Namespace != scope.Namespace ||
		obj.Metadata.UID == "" || b.uids[obj.Metadata.UID] || obj.Metadata.ResourceVersion == "" {
		return DeploymentState{}, ErrInvalidObservation
	}
	name, r := obj.Metadata.Name, v.Rollout
	container, ok := scope.Targets[name]
	if !ok || b.names[name] || r.Schema != 1 || r.Container != container || r.SyncedAt <= 0 ||
		r.ObservedAt <= 0 || r.Pods == nil || len(r.Pods) > 100 ||
		(b.synced != 0 && (r.SyncedAt != b.synced || r.ObservedAt != b.observed)) {
		return DeploymentState{}, ErrInvalidObservation
	}
	for _, pod := range r.Pods {
		if !observerconfig.Name(pod.Name) || b.pods[pod.Name] || pod.Restarts < 0 {
			return DeploymentState{}, ErrInvalidObservation
		}
		b.pods[pod.Name] = true
	}
	b.ids[v.ID], b.names[name], b.uids[obj.Metadata.UID] = true, true, true
	b.synced, b.observed = r.SyncedAt, r.ObservedAt
	return obj.state(container), nil
}
