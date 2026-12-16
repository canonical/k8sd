package localpv

import (
	"fmt"

	"github.com/canonical/k8sd/pkg/k8sd/images"
)

func init() {
	images.Register(
		// Rawfile LocalPV CSI driver image.
		fmt.Sprintf("%s/%s:%s", imageRegistry, imageRepo, ImageTag),
		// CSI sidecar images.
		fmt.Sprintf("%s/%s:%s", imageRegistry, csiNodeDriverRegistrarRepo, csiNodeDriverRegistrarTag),
		fmt.Sprintf("%s/%s:%s", imageRegistry, csiProvisionerRepo, csiProvisionerTag),
		fmt.Sprintf("%s/%s:%s", imageRegistry, csiResizerRepo, csiResizerTag),
		fmt.Sprintf("%s/%s:%s", imageRegistry, csiSnapshotterRepo, csiSnapshotterTag),
	)
}
