package rpc

import (
	"context"
	"maps"
	"time"

	nnsclient "github.com/oekit/nns/client"

	kubuddy "github.com/yi-nology/kubuddy-sdk/go"
	"github.com/yi-nology/kubuddy-sdk/go/internal/observerconfig"
)

const (
	// DefaultObserverCredentialFile is the read-only client Secret mount.
	DefaultObserverCredentialFile = "/var/run/secrets/kubuddy-observer/client.json"
	// MaxObserverTargets is the size of the server's single bounded page.
	MaxObserverTargets = observerconfig.MaxTargets
)

// ObserverConfig is copied at construction. The client file supplies the
// cluster identity. Set Scope.ClusterID and/or ClusterName to additionally
// pin it across rotations. Namespace and Targets must always be configured.
type ObserverConfig struct {
	Scope DeploymentScope
	// AllowCluster can further restrict the identity read from the Secret.
	// It runs before each RPC and must be safe for concurrent use.
	AllowCluster   func(clusterID, clusterName string) bool
	CredentialFile string        // default DefaultObserverCredentialFile
	RPCTimeout     time.Duration // default 6s, allowing the server's 5s sample
	MaxInFlight    int           // default 2, excess callers get kubuddy.ErrRateLimited
}

// DeploymentObserver shares a single NNS/Kitex client across goroutines and
// credential rotations. It does not expose a general-purpose RPC client.
type DeploymentObserver struct {
	reader       DeploymentReader
	scope        DeploymentScope
	file         string
	allowCluster func(string, string) bool
	slots        chan struct{}
}

// NewDeploymentObserver never dials a fallback address. The caller owns svc.
// Credentials are read on each request, so startup need not wait for a mount.
func NewDeploymentObserver(svc *nnsclient.ServiceClient, cfg ObserverConfig) (*DeploymentObserver, error) {
	if svc == nil {
		return nil, ErrMissingNNS
	}
	if !validTargets(cfg.Scope) || cfg.RPCTimeout < 0 || cfg.MaxInFlight < 0 ||
		(cfg.Scope.ClusterID != "" && !observerconfig.ClusterID(cfg.Scope.ClusterID)) ||
		(cfg.Scope.ClusterName != "" && !observerconfig.ClusterName(cfg.Scope.ClusterName)) {
		return nil, kubuddy.ErrBadRequest
	}
	if cfg.CredentialFile == "" {
		cfg.CredentialFile = DefaultObserverCredentialFile
	}
	if cfg.RPCTimeout == 0 {
		cfg.RPCTimeout = 6 * time.Second
	}
	if cfg.MaxInFlight == 0 {
		cfg.MaxInFlight = 2
	}
	cli, err := NewServiceClient(svc, WithRPCTimeout(cfg.RPCTimeout), WithAccessKeyProvider(observerCredential))
	if err != nil {
		return nil, err
	}
	cfg.Scope.Targets = maps.Clone(cfg.Scope.Targets)
	return &DeploymentObserver{
		reader: cli, scope: cfg.Scope, file: cfg.CredentialFile,
		allowCluster: cfg.AllowCluster, slots: make(chan struct{}, cfg.MaxInFlight),
	}, nil
}

// Snapshot performs one scoped RPC. Missing targets are retained in Missing.
func (o *DeploymentObserver) Snapshot(ctx context.Context) (*DeploymentSnapshot, error) {
	if err := o.acquire(ctx); err != nil {
		return nil, err
	}
	defer o.release()
	snapshot, _, err := o.snapshot(ctx)
	return snapshot, err
}

// Use the same atomic file read for scope validation and authentication,
// even when Kubernetes swaps the projected Secret during a call.
type credentialKey struct{}
type boundToken string

func (boundToken) String() string   { return "[redacted]" }
func (boundToken) GoString() string { return "[redacted]" }

func observerCredential(ctx context.Context) (string, error) {
	token, ok := ctx.Value(credentialKey{}).(boundToken)
	if !ok {
		return "", ErrInvalidCredential
	}
	return string(token), nil
}

func (o *DeploymentObserver) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if o == nil || o.reader == nil {
		return kubuddy.ErrBadRequest
	}
	select {
	case o.slots <- struct{}{}:
		return nil
	default:
		return kubuddy.ErrRateLimited
	}
}

func (o *DeploymentObserver) release() { <-o.slots }

func (o *DeploymentObserver) snapshot(ctx context.Context) (*DeploymentSnapshot, DeploymentScope, error) {
	scope, token, err := readObserverCredential(o.file, o.scope)
	if err != nil {
		return nil, DeploymentScope{}, err
	}
	if o.allowCluster != nil && !o.allowCluster(scope.ClusterID, scope.ClusterName) {
		return nil, DeploymentScope{}, ErrInvalidCredential
	}
	result, err := ObserveDeploymentSnapshot(context.WithValue(ctx, credentialKey{}, token), o.reader, scope)
	if err != nil {
		return nil, DeploymentScope{}, Classify(err)
	}
	return result, scope, nil
}

func readObserverCredential(file string, pins DeploymentScope) (DeploymentScope, boundToken, error) {
	c, err := observerconfig.ReadCredential(file)
	if err != nil || (pins.ClusterID != "" && pins.ClusterID != c.ClusterID) || (pins.ClusterName != "" && pins.ClusterName != c.ClusterName) {
		return DeploymentScope{}, "", ErrInvalidCredential
	}
	pins.ClusterID, pins.ClusterName = c.ClusterID, c.ClusterName
	return pins, boundToken(c.Token), nil
}

func validTargets(scope DeploymentScope) bool {
	return observerconfig.Targets(scope.Namespace, scope.Targets)
}
