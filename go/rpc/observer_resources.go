package rpc

import (
	"context"
	"encoding/json"
	"math"
	"time"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
)

const (
	// DefaultObserverResourcePageSize is used when ObserverResourceQuery.PageSize is zero.
	DefaultObserverResourcePageSize int64 = 100
	// MaxObserverResourcePageSize matches the server's pageSize bound.
	MaxObserverResourcePageSize int64 = 1000
	// MaxObserverResourceItems matches the server's filtered total bound.
	MaxObserverResourceItems int64 = 1000
)

// ObserverResourceQuery selects one page of the scoped resource tree. Name is
// an exact filter. For Events it is matched against involvedObject.name.
type ObserverResourceQuery struct {
	Name     string
	PageNum  int64
	PageSize int64
}

// ReplicaSetObservation is a redacted ReplicaSet owned by a target Deployment.
type ReplicaSetObservation struct {
	Kind              string     `json:"kind"`
	ClusterID         string     `json:"clusterId"`
	ClusterName       string     `json:"clusterName"`
	Name              string     `json:"name"`
	UID               string     `json:"uid"`
	DeploymentName    string     `json:"deploymentName"`
	DeploymentUID     string     `json:"deploymentUID"`
	Replicas          int32      `json:"replicas"`
	ReadyReplicas     int32      `json:"readyReplicas"`
	AvailableReplicas int32      `json:"availableReplicas"`
	CreatedAt         *time.Time `json:"createdAt,omitempty"`
	Deleting          bool       `json:"deleting"`
}

// PodObservation is a redacted Pod owned through a target Deployment's
// ReplicaSet. Image contains only the configured target container image.
type PodObservation struct {
	Kind           string     `json:"kind"`
	ClusterID      string     `json:"clusterId"`
	ClusterName    string     `json:"clusterName"`
	Name           string     `json:"name"`
	UID            string     `json:"uid"`
	DeploymentName string     `json:"deploymentName"`
	ReplicaSetName string     `json:"replicaSetName"`
	Phase          string     `json:"phase"`
	NodeName       string     `json:"nodeName,omitempty"`
	Image          string     `json:"image"`
	Ready          bool       `json:"ready"`
	Restarts       int32      `json:"restarts"`
	Deleting       bool       `json:"deleting"`
	CreatedAt      *time.Time `json:"createdAt,omitempty"`
}

// EventObservation is a redacted Event whose involvedObject belongs to the
// target Deployment tree. Message is truncated by the server to 4 KiB.
type EventObservation struct {
	Kind           string     `json:"kind"`
	ClusterID      string     `json:"clusterId"`
	ClusterName    string     `json:"clusterName"`
	Name           string     `json:"name"`
	UID            string     `json:"uid"`
	Type           string     `json:"type"`
	Reason         string     `json:"reason"`
	Message        string     `json:"message"`
	Count          int32      `json:"count"`
	FirstTimestamp *time.Time `json:"firstTimestamp,omitempty"`
	LastTimestamp  *time.Time `json:"lastTimestamp,omitempty"`
	InvolvedKind   string     `json:"involvedKind"`
	InvolvedName   string     `json:"involvedName"`
	DeploymentName string     `json:"deploymentName,omitempty"`
}

// ServicePortObservation is one redacted Service port.
type ServicePortObservation struct {
	Name     string `json:"name,omitempty"`
	Port     int32  `json:"port"`
	Protocol string `json:"protocol"`
}

// ServiceObservation is a Service whose non-empty selector matches target Pods
// and no Pod outside the target tree. DeploymentNames lists every authorized
// Deployment it belongs to.
type ServiceObservation struct {
	Kind            string                   `json:"kind"`
	ClusterID       string                   `json:"clusterId"`
	ClusterName     string                   `json:"clusterName"`
	Name            string                   `json:"name"`
	UID             string                   `json:"uid"`
	DeploymentNames []string                 `json:"deploymentNames"`
	Type            string                   `json:"type"`
	Ports           []ServicePortObservation `json:"ports"`
	CreatedAt       *time.Time               `json:"createdAt,omitempty"`
	Deleting        bool                     `json:"deleting"`
}

func observerResourceWindow(q ObserverResourceQuery) (window, error) {
	n, size := q.PageNum, q.PageSize
	if n == 0 {
		n = 1
	}
	if size == 0 {
		size = DefaultObserverResourcePageSize
	}
	if n < 1 || size < 1 || size > MaxObserverResourcePageSize || n-1 > math.MaxInt64/size {
		return window{}, kubuddy.ErrBadRequest
	}
	return window{n, size}, nil
}

func (scope DeploymentScope) target(name string) bool {
	_, ok := scope.Targets[name]
	return ok
}

func observerItemMatches(v *K8sCacheItem, scope DeploymentScope, rowClusterID, rowClusterName, rowUID string) bool {
	return v != nil && v.Id != "" && rowUID != "" && v.Id == rowUID && v.ClusterId == scope.ClusterID &&
		v.ClusterName == scope.ClusterName && rowClusterID == scope.ClusterID && rowClusterName == scope.ClusterName &&
		v.DeleteTime == "" && len(v.PayloadJson) != 0 && len(v.PayloadJson) <= 128<<10
}

func decodeObserverReplicaSet(v *K8sCacheItem, scope DeploymentScope, name string) (ReplicaSetObservation, string, error) {
	var row ReplicaSetObservation
	if json.Unmarshal([]byte(v.PayloadJson), &row) != nil || !observerItemMatches(v, scope, row.ClusterID, row.ClusterName, row.UID) ||
		row.Kind != "ReplicaSet" || row.Name == "" || !scope.target(row.DeploymentName) || row.DeploymentUID == "" ||
		row.Replicas < 0 || row.ReadyReplicas < 0 || row.AvailableReplicas < 0 || (name != "" && row.Name != name) {
		return ReplicaSetObservation{}, "", ErrInvalidResponse
	}
	return row, row.UID, nil
}

func decodeObserverPod(v *K8sCacheItem, scope DeploymentScope, name string) (PodObservation, string, error) {
	var row PodObservation
	if json.Unmarshal([]byte(v.PayloadJson), &row) != nil || !observerItemMatches(v, scope, row.ClusterID, row.ClusterName, row.UID) ||
		row.Kind != "Pod" || row.Name == "" || !scope.target(row.DeploymentName) || row.ReplicaSetName == "" ||
		row.Restarts < 0 || (name != "" && row.Name != name) {
		return PodObservation{}, "", ErrInvalidResponse
	}
	return row, row.UID, nil
}

func decodeObserverEvent(v *K8sCacheItem, scope DeploymentScope, name string) (EventObservation, string, error) {
	var row EventObservation
	if json.Unmarshal([]byte(v.PayloadJson), &row) != nil || !observerItemMatches(v, scope, row.ClusterID, row.ClusterName, row.UID) ||
		row.Kind != "Event" || row.Name == "" || row.InvolvedName == "" || !scope.target(row.DeploymentName) ||
		(row.InvolvedKind != "Deployment" && row.InvolvedKind != "ReplicaSet" && row.InvolvedKind != "Pod") ||
		(name != "" && row.InvolvedName != name) {
		return EventObservation{}, "", ErrInvalidResponse
	}
	return row, row.UID, nil
}

func decodeObserverService(v *K8sCacheItem, scope DeploymentScope, name string) (ServiceObservation, string, error) {
	var row ServiceObservation
	if json.Unmarshal([]byte(v.PayloadJson), &row) != nil || !observerItemMatches(v, scope, row.ClusterID, row.ClusterName, row.UID) ||
		row.Kind != "Service" || row.Name == "" || len(row.DeploymentNames) == 0 || (name != "" && row.Name != name) {
		return ServiceObservation{}, "", ErrInvalidResponse
	}
	for _, deployment := range row.DeploymentNames {
		if deployment == "" || !scope.target(deployment) {
			return ServiceObservation{}, "", ErrInvalidResponse
		}
	}
	for _, port := range row.Ports {
		if port.Port < 1 || port.Port > 65535 || port.Protocol == "" {
			return ServiceObservation{}, "", ErrInvalidResponse
		}
	}
	return row, row.UID, nil
}

func fetchObserverResource[T any](ctx context.Context, o *DeploymentObserver, resource, group string, q ObserverResourceQuery,
	decode func(*K8sCacheItem, DeploymentScope, string) (T, string, error)) (*kubuddy.Page[T], error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(q.Name) > 253 {
		return nil, kubuddy.ErrBadRequest
	}
	if err := o.acquire(ctx); err != nil {
		return nil, err
	}
	defer o.release()
	scope, token, err := readObserverCredential(o.file, o.scope)
	if err != nil {
		return nil, err
	}
	if o.allowCluster != nil && !o.allowCluster(scope.ClusterID, scope.ClusterName) {
		return nil, ErrInvalidCredential
	}
	w, err := observerResourceWindow(q)
	if err != nil {
		return nil, err
	}
	clusterID := scope.ClusterID
	req := &ListK8sObjectsReq{ClusterId: &clusterID, ApiGroup: &group, Resource: &resource, PageNum: &w.number, PageSize: &w.size}
	if q.Name != "" {
		name := q.Name
		req.Name = &name
	}
	resp, err := o.reader.ListK8sObjects(context.WithValue(ctx, credentialKey{}, token), req)
	if err != nil {
		return nil, Classify(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if resp == nil || resp.Total < 0 || resp.Total > MaxObserverResourceItems {
		return nil, ErrInvalidResponse
	}
	return decodePage(ctx, w, resp.PageNum, resp.PageSize, resp.Total, resp.List, func(v *K8sCacheItem) (T, string, error) {
		if v == nil || v.Id == "" || v.ClusterId != scope.ClusterID || v.ClusterName != scope.ClusterName ||
			v.DeleteTime != "" || len(v.PayloadJson) == 0 || len(v.PayloadJson) > 128<<10 {
			return zero, "", ErrInvalidResponse
		}
		return decode(v, scope, q.Name)
	})
}

// ListReplicaSets reads one page of ReplicaSets owned by the configured target Deployments.
func (o *DeploymentObserver) ListReplicaSets(ctx context.Context, q ObserverResourceQuery) (*kubuddy.Page[ReplicaSetObservation], error) {
	return fetchObserverResource(ctx, o, "replicasets", "apps", q, decodeObserverReplicaSet)
}

// ListPods reads one page of Pods owned through target ReplicaSets.
func (o *DeploymentObserver) ListPods(ctx context.Context, q ObserverResourceQuery) (*kubuddy.Page[PodObservation], error) {
	return fetchObserverResource(ctx, o, "pods", "", q, decodeObserverPod)
}

// ListEvents reads one page of Events whose involvedObject is a target Deployment, ReplicaSet or Pod.
func (o *DeploymentObserver) ListEvents(ctx context.Context, q ObserverResourceQuery) (*kubuddy.Page[EventObservation], error) {
	return fetchObserverResource(ctx, o, "events", "", q, decodeObserverEvent)
}

// ListServices reads one page of Services attributed to the configured target Deployments by Pod selector.
func (o *DeploymentObserver) ListServices(ctx context.Context, q ObserverResourceQuery) (*kubuddy.Page[ServiceObservation], error) {
	return fetchObserverResource(ctx, o, "services", "", q, decodeObserverService)
}
