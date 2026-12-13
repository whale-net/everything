package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manman "github.com/whale-net/everything/manmanv2/models"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// renderGamePage renders the M10 Game page for /games/{id}.
func (app *App) renderGamePage(w http.ResponseWriter, r *http.Request, gameID int64) {
	ctx := r.Context()
	user := htmxauth.GetUser(ctx)

	game, err := app.grpc.GetGame(ctx, gameID)
	if err != nil {
		log.Printf("Error fetching game %d: %v", gameID, err)
		http.Error(w, "Game not found", http.StatusNotFound)
		return
	}

	configs, err := app.grpc.ListGameConfigs(ctx, gameID)
	if err != nil {
		log.Printf("Warning: failed to fetch configs for game %d: %v", gameID, err)
		configs = nil
	}

	sgcCounts := make(map[int64]int)
	allSGCs, err := app.grpc.ListServerGameConfigs(ctx, 0)
	if err != nil {
		log.Printf("Warning: failed to fetch deployment counts: %v", err)
	}
	for _, sgc := range allSGCs {
		sgcCounts[sgc.GetGameConfigId()]++
	}

	defaultEnv, err := app.gameDefaultEnv(ctx, gameID)
	if err != nil {
		log.Printf("Warning: failed to read default environment for game %d: %v", gameID, err)
		defaultEnv = nil
	}

	layoutData, err := app.buildTemplLayoutData(r, game.GetName(), "Games", user, nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Failed to build layout", http.StatusInternalServerError)
		return
	}

	data := pages.GamePageData{
		Layout:     layoutData,
		Game:       game,
		IsAdmin:    components.HasAdminRole(user),
		DefaultEnv: defaultEnv,
		Configs:    buildGameConfigRows(configs, sgcCounts),
	}
	RenderTempl(w, r, game.GetName(), pages.GamePage(data))
}

// gameDefaultEnv returns the game's default environment: the KEY=VALUE
// lines of the env strategy's game-scoped base template, sorted by key.
// A game with no env strategy has no default environment.
func (app *App) gameDefaultEnv(ctx context.Context, gameID int64) ([]pages.GameEnvVar, error) {
	resp, err := app.grpc.ListConfigurationStrategies(ctx, &manmanpb.ListConfigurationStrategiesRequest{GameId: gameID})
	if err != nil {
		return nil, fmt.Errorf("failed to list configuration strategies: %w", err)
	}
	for _, s := range resp.GetStrategies() {
		if s.GetStrategyType() != manman.StrategyTypeEnvVars {
			continue
		}
		vars := parsePropertiesContent(s.GetBaseTemplate())
		out := make([]pages.GameEnvVar, 0, len(vars))
		for k, v := range vars {
			out = append(out, pages.GameEnvVar{Key: k, Value: v})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
		return out, nil
	}
	return nil, nil
}

// buildGameConfigRows lists the game's configs with their deployment counts.
func buildGameConfigRows(configs []*manmanpb.GameConfig, sgcCounts map[int64]int) []pages.GameConfigRow {
	rows := make([]pages.GameConfigRow, 0, len(configs))
	for _, c := range configs {
		rows = append(rows, pages.GameConfigRow{
			ConfigID:        c.GetConfigId(),
			Name:            c.GetName(),
			Image:           c.GetImage(),
			DeploymentCount: sgcCounts[c.GetConfigId()],
		})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}
