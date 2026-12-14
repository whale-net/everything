package backfill

import (
	"context"
	"fmt"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// ListTargets returns a Target for every published binary artifact. The S3
// key app name is the owning app's bare Name.
func ListTargets(ctx context.Context, repo repository.Registry) ([]Target, error) {
	var out []Target
	token := ""
	for {
		arts, next, err := repo.Artifacts().ListArtifacts(ctx, repository.ArtifactListFilter{Kind: repository.ArtifactKindBinary}, 200, token)
		if err != nil {
			return nil, fmt.Errorf("list binary artifacts: %w", err)
		}
		for _, a := range arts {
			if a.State != repository.ArtifactStatePublished {
				continue
			}
			app, err := repo.Apps().GetAppByID(ctx, a.AppID)
			if err != nil {
				return nil, fmt.Errorf("get app %s for artifact %s: %w", a.AppID, a.ArtifactID, err)
			}
			out = append(out, Target{ArtifactID: a.ArtifactID, App: app.Name, Version: a.Version})
		}
		if next == "" {
			return out, nil
		}
		token = next
	}
}
