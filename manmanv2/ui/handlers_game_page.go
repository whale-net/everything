package main

import (
	"context"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// gameDefaultEnv returns the game's default environment: the KEY=VALUE
// lines of the env strategy's game-scoped base template, sorted by key.
// A game with no env strategy has no default environment.
func (app *App) gameDefaultEnv(ctx context.Context, gameID int64) ([]pages.GameEnvVar, error) {
	return nil, nil
}

// buildGameConfigRows lists the game's configs with their deployment counts.
func buildGameConfigRows(configs []*manmanpb.GameConfig, sgcCounts map[int64]int) []pages.GameConfigRow {
	return nil
}
