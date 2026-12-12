package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	k8sdmock "github.com/canonical/k8sd/pkg/client/k8sd/mock"
	snapmock "github.com/canonical/k8sd/pkg/snap/mock"
	. "github.com/onsi/gomega"
)

func TestEnsureRunningServicesClearsStalePostRefreshLock(t *testing.T) {
	t.Run("RemovesLockWhenUninitialized", func(t *testing.T) {
		g := NewWithT(t)

		lockPath := filepath.Join(t.TempDir(), "post-refresh")
		g.Expect(os.WriteFile(lockPath, nil, 0o600)).To(Succeed())

		a := &App{
			snap: &snapmock.Snap{
				Mock: snapmock.Mock{
					PostRefreshLockPath: lockPath,
					K8sdClient:          &k8sdmock.Mock{NodeStatusInitialized: false},
				},
			},
		}

		g.Expect(a.ensureRunningServices(context.Background(), nil)).To(Succeed())
		_, err := os.Stat(lockPath)
		g.Expect(err).To(MatchError(os.ErrNotExist))
	})

	t.Run("SucceedsWhenLockAbsentAndUninitialized", func(t *testing.T) {
		g := NewWithT(t)

		lockPath := filepath.Join(t.TempDir(), "post-refresh")
		a := &App{
			snap: &snapmock.Snap{
				Mock: snapmock.Mock{
					PostRefreshLockPath: lockPath,
					K8sdClient:          &k8sdmock.Mock{NodeStatusInitialized: false},
				},
			},
		}

		g.Expect(a.ensureRunningServices(context.Background(), nil)).To(Succeed())
	})

	t.Run("KeepsLockWhenInitialized", func(t *testing.T) {
		g := NewWithT(t)

		dir := t.TempDir()
		lockPath := filepath.Join(dir, "post-refresh")
		g.Expect(os.WriteFile(lockPath, nil, 0o600)).To(Succeed())

		// Make IsWorker fail (LockFilesDir points to a regular file) so
		// ensureRunningServices stops right after the !initialized branch.
		blockingFile := filepath.Join(dir, "not-a-dir")
		g.Expect(os.WriteFile(blockingFile, nil, 0o600)).To(Succeed())

		a := &App{
			snap: &snapmock.Snap{
				Mock: snapmock.Mock{
					PostRefreshLockPath: lockPath,
					LockFilesDir:        blockingFile,
					K8sdClient:          &k8sdmock.Mock{NodeStatusInitialized: true},
				},
			},
		}

		g.Expect(a.ensureRunningServices(context.Background(), nil)).To(HaveOccurred())
		_, err := os.Stat(lockPath)
		g.Expect(err).NotTo(HaveOccurred())
	})
}

func TestOnPreInitClearsStalePostRefreshLock(t *testing.T) {
	t.Run("RemovesStaleLockBeforeBootstrap", func(t *testing.T) {
		g := NewWithT(t)

		lockPath := filepath.Join(t.TempDir(), "post-refresh")
		g.Expect(os.WriteFile(lockPath, nil, 0o600)).To(Succeed())

		a := &App{
			snap: &snapmock.Snap{
				Mock: snapmock.Mock{
					PostRefreshLockPath: lockPath,
				},
			},
		}

		g.Expect(a.onPreInit(context.Background(), nil, true, nil)).To(Succeed())
		_, err := os.Stat(lockPath)
		g.Expect(err).To(MatchError(os.ErrNotExist))
	})

	t.Run("RemovesStaleLockBeforeJoin", func(t *testing.T) {
		g := NewWithT(t)

		lockPath := filepath.Join(t.TempDir(), "post-refresh")
		g.Expect(os.WriteFile(lockPath, nil, 0o600)).To(Succeed())

		a := &App{
			snap: &snapmock.Snap{
				Mock: snapmock.Mock{
					PostRefreshLockPath: lockPath,
				},
			},
		}

		// Invalid join config causes onPreInit to stop after clearing the lock.
		g.Expect(a.onPreInit(context.Background(), nil, false, map[string]string{"controlPlaneJoinConfig": "{"})).To(HaveOccurred())
		_, err := os.Stat(lockPath)
		g.Expect(err).To(MatchError(os.ErrNotExist))
	})

	t.Run("SucceedsWhenLockAbsent", func(t *testing.T) {
		g := NewWithT(t)

		lockPath := filepath.Join(t.TempDir(), "post-refresh")
		a := &App{
			snap: &snapmock.Snap{
				Mock: snapmock.Mock{
					PostRefreshLockPath: lockPath,
				},
			},
		}

		g.Expect(a.onPreInit(context.Background(), nil, true, nil)).To(Succeed())
	})
}
