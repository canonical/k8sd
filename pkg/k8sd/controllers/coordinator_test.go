package controllers

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/canonical/k8sd/pkg/client/kubernetes"
	"github.com/canonical/k8sd/pkg/k8sd/types"
	"github.com/canonical/k8sd/pkg/snap/mock"
	"github.com/go-logr/logr"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

type fakeManager struct {
	manager.Manager
	scheme    *runtime.Scheme
	client    ctrlclient.Client
	cache     cache.Cache
	logger    logr.Logger
	ctrlOpts  ctrlconfig.Controller
	baseCtx   context.Context
	runnables []manager.Runnable
	startFn   func(context.Context) error
}

type noopCache struct {
	cache.Cache
}

type staticRESTClientGetter struct {
	genericclioptions.RESTClientGetter
	cfg *rest.Config
}

func (f *fakeManager) GetScheme() *runtime.Scheme                  { return f.scheme }
func (f *fakeManager) GetClient() ctrlclient.Client                { return f.client }
func (f *fakeManager) GetCache() cache.Cache                       { return f.cache }
func (f *fakeManager) GetLogger() logr.Logger                      { return f.logger }
func (f *fakeManager) GetControllerOptions() ctrlconfig.Controller { return f.ctrlOpts }
func (f *fakeManager) GetRESTMapper() meta.RESTMapper              { return f.client.RESTMapper() }
func (f *fakeManager) Add(r manager.Runnable) error {
	f.runnables = append(f.runnables, r)
	return nil
}
func (f *fakeManager) Start(ctx context.Context) error { return f.startFn(ctx) }

func (g *staticRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	return g.cfg, nil
}

func newTestCoordinatorSnap(t *testing.T) *mock.Snap {
	t.Helper()
	client, err := kubernetes.NewClient(&staticRESTClientGetter{
		cfg: &rest.Config{Host: "https://127.0.0.1:6443"},
	})
	if err != nil {
		t.Fatalf("failed to create test kubernetes client: %v", err)
	}
	return &mock.Snap{
		Mock: mock.Mock{
			LockFilesDir:     t.TempDir(),
			KubernetesClient: client,
		},
	}
}

func TestCoordinatorRestartsAfterLeaderElectionLoss(t *testing.T) {
	g := NewWithT(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var attempts atomic.Int32
	var firstBaseCtx context.Context
	restarted := make(chan struct{})

	c := NewCoordinator(
		newTestCoordinatorSnap(t),
		func() {},
		UpgradeControllerOptions{},
		CSRSigningControllerOptions{},
		DNSRebalancerControllerOptions{},
	)
	c.retryDelay = 10 * time.Millisecond
	c.newManager = func(_ *rest.Config, opts manager.Options) (manager.Manager, error) {
		attempt := attempts.Add(1)
		baseCtx := opts.BaseContext()
		fakeClient := ctrlfake.NewClientBuilder().WithScheme(opts.Scheme).Build()
		return &fakeManager{
			scheme:   opts.Scheme,
			client:   fakeClient,
			cache:    &noopCache{},
			logger:   opts.Logger,
			ctrlOpts: opts.Controller,
			baseCtx:  baseCtx,
			startFn: func(runCtx context.Context) error {
				if attempt == 1 {
					firstBaseCtx = baseCtx
					return errors.New("leader election lost")
				}
				close(restarted)
				<-runCtx.Done()
				return nil
			},
		}, nil
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- c.Run(ctx, func(context.Context) (types.ClusterConfig, error) {
			return types.ClusterConfig{}, nil
		})
	}()

	g.Eventually(restarted, 2*time.Second).Should(BeClosed())
	g.Expect(attempts.Load()).To(Equal(int32(2)))
	g.Expect(firstBaseCtx.Err()).To(MatchError(context.Canceled))

	cancel()
	g.Eventually(errCh, 2*time.Second).Should(Receive(BeNil()))
}

func TestCoordinatorRetriesAfterManagerCreationError(t *testing.T) {
	g := NewWithT(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var attempts atomic.Int32
	started := make(chan struct{})

	c := NewCoordinator(
		newTestCoordinatorSnap(t),
		func() {},
		UpgradeControllerOptions{Disable: true},
		CSRSigningControllerOptions{Disable: true},
		DNSRebalancerControllerOptions{Disable: true},
	)
	c.retryDelay = 10 * time.Millisecond
	c.newManager = func(_ *rest.Config, opts manager.Options) (manager.Manager, error) {
		if attempts.Add(1) == 1 {
			return nil, errors.New("apiserver temporarily unavailable")
		}
		fakeClient := ctrlfake.NewClientBuilder().WithScheme(opts.Scheme).Build()
		return &fakeManager{
			scheme:   opts.Scheme,
			client:   fakeClient,
			cache:    &noopCache{},
			logger:   opts.Logger,
			ctrlOpts: opts.Controller,
			startFn: func(runCtx context.Context) error {
				close(started)
				<-runCtx.Done()
				return nil
			},
		}, nil
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- c.Run(ctx, func(context.Context) (types.ClusterConfig, error) {
			return types.ClusterConfig{}, nil
		})
	}()

	g.Eventually(started, 2*time.Second).Should(BeClosed())
	g.Expect(attempts.Load()).To(Equal(int32(2)))

	cancel()
	g.Eventually(errCh, 2*time.Second).Should(Receive(BeNil()))
}

func TestCoordinatorStopsDuringRetryBackoff(t *testing.T) {
	g := NewWithT(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	failed := make(chan struct{})

	c := NewCoordinator(
		newTestCoordinatorSnap(t),
		func() {},
		UpgradeControllerOptions{Disable: true},
		CSRSigningControllerOptions{Disable: true},
		DNSRebalancerControllerOptions{Disable: true},
	)
	c.retryDelay = time.Hour
	c.newManager = func(_ *rest.Config, _ manager.Options) (manager.Manager, error) {
		close(failed)
		return nil, errors.New("transient error")
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- c.Run(ctx, func(context.Context) (types.ClusterConfig, error) {
			return types.ClusterConfig{}, nil
		})
	}()

	g.Eventually(failed, 2*time.Second).Should(BeClosed())
	cancel()
	g.Eventually(errCh, 2*time.Second).Should(Receive(BeNil()))
}
