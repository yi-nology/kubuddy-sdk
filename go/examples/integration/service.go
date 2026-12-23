// Package integration shows how a service can use KuBuddy through its own
// NNS client, without importing Kubernetes libraries into the SDK.
package integration

import (
	"context"
	"maps"
	"slices"
	"time"

	nnsclient "github.com/oekit/nns/client"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
	"github.com/yi-nology/kubuddy-sdk/go/rpc"
)

// ReadyClusters uses a reusable Reader. Consume one typed row at a time, and
// discard partial results on cancellation or inconsistent pagination.
func ReadyClusters(ctx context.Context, reader *rpc.Reader) ([]string, error) {
	ids := []string{}
	for cluster, err := range reader.IterClusters(ctx, rpc.ClusterQuery{HealthStatus: "ready", PageSize: 50}) {
		if err != nil {
			return nil, err
		}
		ids = append(ids, cluster.Metadata.UID)
	}
	return ids, nil
}

// ListDeployments should read just the specified targets using the caller's
// own credentials. Return apps/v1 DeploymentList JSON or an error. The API
// server URL, authentication and TLS settings stay in the calling service.
type ListDeployments func(ctx context.Context, clusterID, namespace string, names []string) ([]byte, error)

type Check func(context.Context, map[string]string) (*rpc.DeploymentReport, error)

// NewCheck constructs a per-service observer once. The returned function is
// safe to share when list is concurrency-safe. The approved map is supplied
// per check so a release controller can compare against a specific manifest.
func NewCheck(svc *nnsclient.ServiceClient, scope rpc.DeploymentScope, list ListDeployments) (Check, error) {
	if list == nil {
		return nil, kubuddy.ErrBadRequest
	}
	observer, err := rpc.NewDeploymentObserver(svc, rpc.ObserverConfig{Scope: scope})
	if err != nil {
		return nil, err
	}
	live := func(ctx context.Context, s rpc.DeploymentScope) ([]rpc.DeploymentState, error) {
		names := slices.Sorted(maps.Keys(s.Targets))
		raw, err := list(ctx, s.ClusterID, s.Namespace, names)
		if err != nil {
			return nil, err
		}
		return rpc.DecodeDeploymentList(raw, s)
	}
	return func(ctx context.Context, approved map[string]string) (*rpc.DeploymentReport, error) {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		return observer.Check(ctx, live, rpc.AssessmentPolicy{
			AllowImage: func(name, image string) bool { return approved[name] == image },
		})
	}, nil
}
