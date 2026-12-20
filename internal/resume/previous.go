package resume

import (
	"context"

	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

// ChildLister is the part of the index Previous reads.
type ChildLister interface {
	Children(ctx context.Context, uid string) ([]index.SessionInfo, error)
}

// Previous finds the newest earlier import of uid into harness on host
// hostID (default profile) that still exists there.
func Previous(ctx context.Context, idx ChildLister, uid, hostID string, harness model.Harness) (index.SessionInfo, bool, error) {
	kids, err := idx.Children(ctx, uid)
	if err != nil {
		return index.SessionInfo{}, false, err
	}
	var best index.SessionInfo
	found := false
	for _, k := range kids {
		if k.Parent == nil || k.Parent.Kind != model.RelResume || k.HostID != hostID || k.Harness != harness ||
			k.SourceDeleted || k.Profile != model.DefaultProfile {
			continue
		}
		if !found || k.StartedAt.After(best.StartedAt) {
			best, found = k, true
		}
	}
	return best, found, nil
}
