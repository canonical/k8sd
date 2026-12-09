package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	apiv2 "github.com/canonical/k8s-snap-api/v2/api"
	"github.com/canonical/k8sd/pkg/k8sd/api/impl"
	"github.com/canonical/k8sd/pkg/snap"
	snaputil "github.com/canonical/k8sd/pkg/snap/util"
	"github.com/canonical/k8sd/pkg/utils"
	mctypes "github.com/canonical/microcluster/v3/microcluster/types"
)

func (e *Endpoints) getNodeStatus(s mctypes.State, r *http.Request) mctypes.Response {
	snap := e.provider.Snap()

	status, err := impl.GetLocalNodeStatus(r.Context(), s, snap)
	if err != nil {
		return mctypes.InternalError(err)
	}

	taints, err := getNodeTaints(snap)
	if err != nil {
		return mctypes.InternalError(fmt.Errorf("failed to get node taints: %w", err))
	}

	return mctypes.SyncResponse(true, &apiv2.NodeStatusResponse{
		NodeStatus: status,
		Taints:     taints,
	})
}

// getNodeTaints retrieves the taints the local node registers with.
// A --register-with-taints flag overrides the kubelet configuration files.
func getNodeTaints(snap snap.Snap) ([]string, error) {
	args, err := utils.ParseArgumentFile(filepath.Join(snap.ServiceArgumentsDir(), "kubelet"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read kubelet arguments: %w", err)
	}
	if taints, ok := args["--register-with-taints"]; ok {
		return strings.Split(taints, ","), nil
	}
	if args["--config"] != snaputil.KubeletConfigFile(snap) {
		return nil, nil
	}

	config, err := snaputil.KubeletConfig(snap)
	if err != nil {
		return nil, err
	}
	list, _ := config["registerWithTaints"].([]any)
	taints := make([]string, 0, len(list))
	for _, item := range list {
		taint, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid taint %v in kubelet configuration", item)
		}
		key, _ := taint["key"].(string)
		value, _ := taint["value"].(string)
		effect, _ := taint["effect"].(string)
		taints = append(taints, fmt.Sprintf("%s=%s:%s", key, value, effect))
	}
	return taints, nil
}
