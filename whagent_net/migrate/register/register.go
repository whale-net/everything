// Package register creates the agent definitions declared in agents.yaml
// that never existed. It never updates or revives an existing agent.
package register

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/whale-net/everything/whagent_net/config"
	"github.com/whale-net/everything/whagent_net/session"
)

// Run ensures each model definition exists, then registers each agent that
// has no row yet, returning how many were created.
func Run(ctx context.Context, q session.Querier, modelDefs []config.ModelDefinitionConfig, agents []config.AgentDefinitionConfig, logger *slog.Logger) (int, error) {
	modelIDs := make(map[string]uuid.UUID, len(modelDefs))
	for _, md := range modelDefs {
		def := &session.ModelDefinition{
			Name:  md.Name,
			Model: md.Model,
			Provider: session.ProviderPreferences{
				Only: md.Provider.Only, Ignore: md.Provider.Ignore, Order: md.Provider.Order,
				Quantizations: md.Provider.Quantizations, Sort: md.Provider.Sort,
				AllowFallbacks: md.Provider.AllowFallbacks, RequireParameters: md.Provider.RequireParameters,
				DataCollection: md.Provider.DataCollection,
			},
		}
		if err := session.EnsureModelDefinition(ctx, q, def); err != nil {
			return 0, fmt.Errorf("model definition %q: %w", md.Name, err)
		}
		modelIDs[md.Name] = def.ID
	}

	created := 0
	for _, a := range agents {
		codeExecution := true
		if a.CodeExecution != nil {
			codeExecution = *a.CodeExecution
		}
		def := &session.AgentDefinition{
			AgentID:               a.AgentID,
			Scope:                 a.Scope,
			MaxTurns:              a.MaxTurns,
			MaxCostUSD:            a.MaxCostUSD,
			MaxToolIterations:     a.MaxToolIterations,
			ToolLoadingMode:       session.ToolLoadingMode(a.ToolLoadingMode),
			ToolResultOffloadMode: session.ToolResultOffloadMode(a.ToolResultOffloadMode),
			ToolSet:               make([]session.ToolServerRef, 0, len(a.ToolSet)),
			WebSearch:             a.WebSearch,
			CodeExecution:         codeExecution,
			PrivateSessions:       a.PrivateSessions,
		}
		if a.WebSearchMaxSearches != nil {
			def.WebSearchMaxSearches = *a.WebSearchMaxSearches
		}
		if a.Model != "" {
			m := a.Model
			def.Model = &m
		}
		if a.ModelDefinition != "" {
			id := modelIDs[a.ModelDefinition]
			def.ModelDefinitionID = &id
		}
		if a.RequiredRole != "" {
			r := a.RequiredRole
			def.RequiredRole = &r
		}
		if a.IdleTimeout != "" {
			d, err := session.ParseIdleTimeout("idle_timeout", a.IdleTimeout)
			if err != nil {
				return created, fmt.Errorf("agent %q: %w", a.AgentID, err)
			}
			secs := session.IdleTimeoutSeconds(d)
			def.IdleTimeoutSeconds = &secs
		}
		if a.SystemPrompt != "" {
			p := a.SystemPrompt
			def.SystemPrompt = &p
		}
		for _, ref := range a.ToolSet {
			def.ToolSet = append(def.ToolSet, session.ToolServerRef{ServerURL: ref.ServerURL, AllowedTools: ref.AllowedTools})
		}

		ok, err := session.RegisterAgentDefinition(ctx, q, def)
		if errors.Is(err, session.ErrModelDefinitionRetired) {
			logger.Warn("skipped agent definition referencing a retired model definition", "agent_id", a.AgentID, "model_definition", a.ModelDefinition)
			continue
		}
		if err != nil {
			return created, fmt.Errorf("agent %q: %w", a.AgentID, err)
		}
		if ok {
			created++
			logger.Info("registered agent definition", "agent_id", a.AgentID, "id", def.ID)
		} else {
			logger.Debug("agent definition already exists or is retired, skipped", "agent_id", a.AgentID)
		}
	}
	return created, nil
}

// Seeder is a migrate.Seeder that registers the embedded agents.yaml.
func Seeder(ctx context.Context, db *sql.DB) error {
	modelDefs, agents, err := config.Load()
	if err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection: %w", err)
	}
	defer conn.Close()
	return conn.Raw(func(driverConn any) error {
		c, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("unexpected driver connection %T", driverConn)
		}
		_, err := Run(ctx, c.Conn(), modelDefs, agents, slog.Default())
		return err
	})
}
