package testenv

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	k8sdclient "github.com/canonical/k8sd/pkg/client/k8sd"
	k8sdmock "github.com/canonical/k8sd/pkg/client/k8sd/mock"
	"github.com/canonical/k8sd/pkg/client/kubernetes"
	"github.com/canonical/k8sd/pkg/k8sd/app"
	"github.com/canonical/k8sd/pkg/snap/mock"
	mctypes "github.com/canonical/microcluster/v3/microcluster/types"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	// microclusterDatabaseInitTimeout is the timeout for microcluster database initialization operations.
	microclusterDatabaseInitTimeout = 3 * time.Second
	// microclusterDatabaseShutdownTimeout is the timeout for microcluster database shutdown operations.
	microclusterDatabaseShutdownTimeout = 3 * time.Second
)

// nextIdx gives each microcluster instance in a test binary its own name.
var nextIdx int

// WithState can be used to run isolated tests against the microcluster database.
// The Database() can be accessed by calling s.Database().
//
// Example usage:
//
//	func TestKubernetesAuthTokens(t *testing.T) {
//		t.Run("ValidToken", func(t *testing.T) {
//			g := NewWithT(t)
//			WithState(t, func(ctx context.Context, s types.State) {
//				err := db.Transaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
//					token, err := s.Database().GetOrCreateToken(ctx, tx, "user1", []string{"group1", "group2"})
//					if !g.Expect(err).To(Not(HaveOccurred())) {
//						return err
//					}
//					g.Expect(token).To(Not(BeEmpty()))
//					return nil
//				})
//				g.Expect(err).To(Not(HaveOccurred()))
//			})
//		})
//	}
func WithState(t *testing.T, f func(context.Context, mctypes.State)) {
	runApp(t, app.Config{
		StateDir: t.TempDir(),
		Snap: &mock.Snap{
			// PreRemove runs during bootstrap/join rollback too, so it needs a working client.
			Mock: mock.Mock{K8sdClient: &k8sdmock.Mock{GetClusterMemberErr: k8sdclient.ErrNotFound}},
		},
	}, f)
}

// WithK8sd runs a k8sd daemon that serves its API on the local socket and hands the test
// a real client for it. Kubernetes is a fake clientset and all controllers are off.
func WithK8sd(t *testing.T, f func(context.Context, k8sdclient.Client, mctypes.State)) {
	stateDir := t.TempDir()
	client, err := k8sdclient.New(stateDir, "")
	if err != nil {
		t.Fatalf("failed to create k8sd client: %v", err)
	}

	runApp(t, app.Config{
		StateDir: stateDir,
		Snap: &mock.Snap{Mock: mock.Mock{
			KubernetesClient: &kubernetes.Client{Interface: fake.NewSimpleClientset()},
			K8sdClient:       client,
		}},
		DisableNodeConfigController:         true,
		DisableNodeLabelController:          true,
		DisableControlPlaneConfigController: true,
		DisableUpdateNodeConfigController:   true,
		DisableFeatureController:            true,
		DisableDNSRebalancerController:      true,
		DisableCSRSigningController:         true,
		DisableUpgradeController:            true,
		DisableServiceArgsController:        true,
	}, func(ctx context.Context, s mctypes.State) {
		f(ctx, client, s)
	})
}

// runApp bootstraps a single-node k8sd app from cfg, runs f against its state and stops it.
func runApp(t *testing.T, cfg app.Config, f func(context.Context, mctypes.State)) {
	ctx, cancel := context.WithCancel(mctypes.ContextWithLogger(context.Background()))
	defer cancel()

	app, err := app.New(cfg)
	if err != nil {
		t.Fatalf("failed to create microcluster app: %v", err)
	}

	stateChan := make(chan mctypes.State, 1)
	doneCh := make(chan error, 1)
	// stateChan and doneCh are intentionally never closed: they are single-use,
	// buffered (cap 1) signal channels read at most once via select, never
	// ranged over. The background goroutine below may still be writing to them
	// after runApp returns via one of the t.Fatalf timeout paths (e.g. slow
	// CI runner); closing here would race with that write and panic with
	// "send on closed channel". Leaving them open is safe: an unread buffered
	// value is simply garbage collected once the channel goes out of scope.

	// app.Run() is blocking, so we get the state handle through a channel
	go func() {
		doneCh <- app.Run(ctx, &mctypes.Hooks{
			PostBootstrap: func(ctx context.Context, s mctypes.State, initConfig map[string]string) error {
				stateChan <- s
				return nil
			},
			OnStart: func(ctx context.Context, s mctypes.State) error {
				return nil
			},
		})
	}()

	if err := app.MicroCluster().Ready(ctx); err != nil {
		t.Fatalf("microcluster app was not ready in time: %v", err)
	}

	nextIdx++
	if err := app.MicroCluster().NewCluster(ctx, fmt.Sprintf("test-%d", nextIdx), fmt.Sprintf("127.0.0.1:%d", freePort(t)), nil); err != nil {
		t.Fatalf("microcluster app failed to bootstrap: %v", err)
	}

	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("microcluster app failed: %v", err)
		}
	default:
	}

	select {
	case <-time.After(microclusterDatabaseInitTimeout):
		t.Fatalf("timed out waiting for microcluster to start")
	case state := <-stateChan:
		f(ctx, state)
	}

	// cancel context to stop the microcluster instance, and wait for it to shutdown
	cancel()
	select {
	case <-doneCh:
	case <-time.After(microclusterDatabaseShutdownTimeout):
		t.Fatalf("timed out waiting for microcluster to shutdown")
	}
}

// freePort returns a TCP port on 127.0.0.1 that is free right now. Fixed ports collide
// when several test binaries bootstrap daemons at the same time.
func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to find a free port: %v", err)
	}
	defer l.Close()

	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("unexpected listener address type %T", l.Addr())
	}
	return addr.Port
}
