package localpv

import (
	"path/filepath"

	"github.com/canonical/k8sd/pkg/client/helm"
)

var (
	// Chart represents manifests to deploy Rawfile LocalPV CSI.
	Chart = helm.InstallableChart{
		Name:         "ck-storage",
		Namespace:    "kube-system",
		ManifestPath: filepath.Join("charts", "rawfile-localpv-0.16.0.tgz"),
	}

	// imageRegistry is the OCI registry shared by the driver and CSI sidecar rocks.
	imageRegistry = "ghcr.io"

	// imageRepo is the repository (without registry) for Rawfile LocalPV CSI.
	imageRepo = "canonical/rawfile-localpv"
	// ImageTag is the image tag to use for Rawfile LocalPV CSI.
	ImageTag = "0.16.0-ck0"

	// csiNodeDriverRegistrarRepo is the repository (without registry) for csi-node-driver-registrar.
	csiNodeDriverRegistrarRepo = "canonical/csi-node-driver-registrar"
	// csiNodeDriverRegistrarTag is the tag for csi-node-driver-registrar.
	csiNodeDriverRegistrarTag = "2.17.0-ck0"

	// csiProvisionerRepo is the repository (without registry) for csi-provisioner.
	csiProvisionerRepo = "canonical/csi-provisioner"
	// csiProvisionerTag is the tag for csi-provisioner.
	csiProvisionerTag = "6.3.0-ck0"

	// csiResizerRepo is the repository (without registry) for csi-resizer.
	csiResizerRepo = "canonical/csi-resizer"
	// csiResizerTag is the tag for csi-resizer.
	csiResizerTag = "2.2.1-ck0"

	// csiSnapshotterRepo is the repository (without registry) for csi-snapshotter.
	csiSnapshotterRepo = "canonical/csi-snapshotter"
	// csiSnapshotterTag is the tag for csi-snapshotter.
	csiSnapshotterTag = "8.6.0-ck0"
)
