package rpc

import (
	"context"
	"encoding/json"
	"strings"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
)

// DeploymentQuery selects cached Deployments of one cluster.
//
// Namespace is applied on the client: the RPC contract of ListK8sObjects has no
// namespace field, so a namespace-scoped dashboard must still page the whole
// cluster cache. Prefer one cluster per call to keep that scan bounded.
// Container selects whose image is reported; empty means the first container.
type DeploymentQuery struct {
	ClusterID string
	Namespace string
	Name      string
	Container string
	PageNum   int64
	PageSize  int64
}

// ListDeployments decodes cached apps/v1 Deployments into DeploymentState.
//
// The result is the projection ListK8sObjects supports today: no Pod spec, no
// environment, no Secret payload. Objects of other namespaces are dropped
// after decoding instead of being returned filtered server-side.
func (r *Reader) ListDeployments(ctx context.Context, q DeploymentQuery) ([]DeploymentState, error) {
	if strings.TrimSpace(q.ClusterID) == "" {
		return nil, kubuddy.ErrBadRequest
	}
	out := make([]DeploymentState, 0, 8)
	objects := ObjectQuery{
		ClusterID: q.ClusterID, APIGroup: "apps", Resource: "deployments", Name: q.Name,
		PageNum: q.PageNum, PageSize: q.PageSize,
	}
	for item, err := range r.IterK8sObjects(ctx, objects) {
		if err != nil {
			return nil, err
		}
		container := q.Container
		if container == "" {
			if container, err = firstContainer(item.Data); err != nil {
				return nil, err
			}
		}
		state, err := DecodeDeployment(item.Data, container)
		if err != nil {
			return nil, err
		}
		if q.Namespace != "" && state.Namespace != q.Namespace {
			continue
		}
		out = append(out, state)
	}
	return out, nil
}

// firstContainer returns the first container name of an apps/v1 Deployment.
func firstContainer(raw []byte) (string, error) {
	var probe struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Name string `json:"name"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	}
	if json.Unmarshal(raw, &probe) != nil || len(probe.Spec.Template.Spec.Containers) == 0 {
		return "", ErrInvalidObservation
	}
	return probe.Spec.Template.Spec.Containers[0].Name, nil
}
