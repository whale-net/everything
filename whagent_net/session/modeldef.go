package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ProviderPreferences is a `model_definition` row's `provider` JSONB
// column: OpenRouter's own provider-routing request object
// (https://openrouter.ai/docs/features/provider-routing), carried
// through whagent-net's storage layer. whagent_net/llm.ProviderPreferences
// is the identical shape for the wire client -- duplicated rather than
// shared because this package must stay import-free of llm
// (ARCHITECTURE.md "Service boundary vs. package boundary": llm is a
// worker-side wire client, session is the shared storage layer both api
// and worker import); worker/activities.go converts between the two at
// the one call site that needs both.
type ProviderPreferences struct {
	Only              []string `json:"only,omitempty"`
	Ignore            []string `json:"ignore,omitempty"`
	Order             []string `json:"order,omitempty"`
	Quantizations     []string `json:"quantizations,omitempty"`
	Sort              string   `json:"sort,omitempty"`
	AllowFallbacks    *bool    `json:"allow_fallbacks,omitempty"`
	RequireParameters *bool    `json:"require_parameters,omitempty"`
	DataCollection    string   `json:"data_collection,omitempty"`
}

// ModelDefinition is a `model_definition` row: a named, reusable model id
// plus OpenRouter provider-routing preferences an agent_definition may
// reference (AgentDefinition.ModelDefinitionID) instead of duplicating
// routing config per agent.
type ModelDefinition struct {
	ID        uuid.UUID
	Name      string
	Model     string
	Provider  ProviderPreferences
	CreatedAt time.Time
	// RetiredAt is nil while the definition may be chosen for agent writes.
	RetiredAt *time.Time
}

// ModelDefinitionStore is the `model_definition` table's repository
// interface. Unlike AgentDefinitionStore, model_definition is NOT
// versioned/SCD2 -- it is a plain named lookup table, upserted by Name.
//
// A model_definition already referenced by a seeded agent_definition row
// that needs different routing preferences should get a NEW name (and a
// new agent_definition version pointing at it), never an in-place edit of
// an existing name's row -- editing one retroactively changes routing for
// every agent_definition version that already references it, breaking
// the same "a session sees exactly what it was assigned" guarantee
// agent_definition's own versioning exists for (agentdef.go's doc
// comment). Upsert does not enforce this; it is a seeding/authoring
// discipline documented here, not a database constraint.
type ModelDefinitionStore interface {
	// GetByID returns nil (not an error) when id has no row.
	GetByID(ctx context.Context, id uuid.UUID) (*ModelDefinition, error)
	// GetByName returns nil (not an error) when name has no row.
	GetByName(ctx context.Context, name string) (*ModelDefinition, error)
	// Upsert inserts def or, on a Name conflict, replaces model/provider
	// in place -- see this type's doc comment for why a config author
	// should prefer a new Name over relying on this replace behavior.
	Upsert(ctx context.Context, def *ModelDefinition) error
	// Create inserts def, filling ID and CreatedAt. Returns
	// ErrModelDefinitionExists when any row, retired or not, holds def.Name.
	Create(ctx context.Context, def *ModelDefinition) error
	// Update replaces model and provider. Returns ErrModelDefinitionNotFound
	// when id is unknown or retired and ErrModelDefinitionReferenced when any
	// agent_definition row, current or closed, references it.
	Update(ctx context.Context, id uuid.UUID, model string, provider ProviderPreferences) (*ModelDefinition, error)
	// Retire marks id retired. Returns ErrModelDefinitionNotFound when id is
	// unknown or already retired and *ModelDefinitionInUseError while any
	// current agent definition references it.
	Retire(ctx context.Context, id uuid.UUID) (*ModelDefinition, error)
	// List returns every row, retired included, ordered by model then id.
	List(ctx context.Context) ([]*ModelDefinition, error)
}

var (
	// ErrModelDefinitionExists: Create found a row holding the name.
	ErrModelDefinitionExists = errors.New("model definition name already exists")
	// ErrModelDefinitionNotFound: the id is unknown or retired.
	ErrModelDefinitionNotFound = errors.New("model definition not found")
	// ErrModelDefinitionReferenced: an agent definition references the row.
	ErrModelDefinitionReferenced = errors.New("model definition is referenced by an agent definition")
	// ErrModelDefinitionRetired: an agent write chose a retired model definition.
	ErrModelDefinitionRetired = errors.New("model definition is retired")
)

// ModelDefinitionInUseError: Retire found current agent definitions
// referencing the model definition.
type ModelDefinitionInUseError struct{ AgentIDs []string }

func (e *ModelDefinitionInUseError) Error() string {
	return "model definition is in use by agents: " + strings.Join(e.AgentIDs, ", ")
}

// modelDefinitionStore is the Postgres-backed ModelDefinitionStore
// implementation.
type modelDefinitionStore struct{ pool *pgxpool.Pool }

var _ ModelDefinitionStore = modelDefinitionStore{}

const modelDefinitionColumns = `id, name, model, provider, created_at, retired_at`

func scanModelDefinition(row pgx.Row) (*ModelDefinition, error) {
	var def ModelDefinition
	var provider json.RawMessage
	if err := row.Scan(&def.ID, &def.Name, &def.Model, &provider, &def.CreatedAt, &def.RetiredAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(provider, &def.Provider); err != nil {
		return nil, fmt.Errorf("unmarshal provider: %w", err)
	}
	return &def, nil
}

func (s modelDefinitionStore) GetByID(ctx context.Context, id uuid.UUID) (*ModelDefinition, error) {
	def, err := scanModelDefinition(s.pool.QueryRow(ctx, `
		SELECT `+modelDefinitionColumns+`
		FROM model_definition
		WHERE id = $1
	`, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get model definition by id: %w", err)
	}
	return def, nil
}

func (s modelDefinitionStore) GetByName(ctx context.Context, name string) (*ModelDefinition, error) {
	def, err := scanModelDefinition(s.pool.QueryRow(ctx, `
		SELECT `+modelDefinitionColumns+`
		FROM model_definition
		WHERE name = $1
	`, name))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get model definition by name: %w", err)
	}
	return def, nil
}

func (s modelDefinitionStore) Upsert(ctx context.Context, def *ModelDefinition) error {
	provider, err := json.Marshal(def.Provider)
	if err != nil {
		return fmt.Errorf("marshal provider: %w", err)
	}

	err = s.pool.QueryRow(ctx, `
		INSERT INTO model_definition (name, model, provider)
		VALUES ($1, $2, $3)
		ON CONFLICT (name) DO UPDATE SET
			model = EXCLUDED.model,
			provider = EXCLUDED.provider
		RETURNING id, created_at
	`, def.Name, def.Model, provider).Scan(&def.ID, &def.CreatedAt)
	if err != nil {
		return fmt.Errorf("upsert model definition: %w", err)
	}
	return nil
}

func (s modelDefinitionStore) List(ctx context.Context) ([]*ModelDefinition, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+modelDefinitionColumns+`
		FROM model_definition
		ORDER BY model, id
	`)
	if err != nil {
		return nil, fmt.Errorf("list model definitions: %w", err)
	}
	defer rows.Close()
	var out []*ModelDefinition
	for rows.Next() {
		def, err := scanModelDefinition(rows)
		if err != nil {
			return nil, fmt.Errorf("scan model definition: %w", err)
		}
		out = append(out, def)
	}
	return out, rows.Err()
}

func (s modelDefinitionStore) Create(ctx context.Context, def *ModelDefinition) error {
	provider, err := json.Marshal(def.Provider)
	if err != nil {
		return fmt.Errorf("marshal provider: %w", err)
	}
	err = s.pool.QueryRow(ctx, `
		INSERT INTO model_definition (name, model, provider)
		VALUES ($1, $2, $3)
		ON CONFLICT (name) DO NOTHING
		RETURNING id, created_at
	`, def.Name, def.Model, provider).Scan(&def.ID, &def.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrModelDefinitionExists
	}
	if err != nil {
		return fmt.Errorf("create model definition: %w", err)
	}
	return nil
}

// lockLive locks a non-retired row against concurrent agent writes, which
// hold it FOR SHARE, so reference checks made after it stay true.
func lockLive(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var retiredAt *time.Time
	err := tx.QueryRow(ctx, `SELECT retired_at FROM model_definition WHERE id = $1 FOR UPDATE`, id).Scan(&retiredAt)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && retiredAt != nil) {
		return ErrModelDefinitionNotFound
	}
	if err != nil {
		return fmt.Errorf("lock model definition: %w", err)
	}
	return nil
}

func (s modelDefinitionStore) Update(ctx context.Context, id uuid.UUID, model string, prefs ProviderPreferences) (*ModelDefinition, error) {
	provider, err := json.Marshal(prefs)
	if err != nil {
		return nil, fmt.Errorf("marshal provider: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := lockLive(ctx, tx, id); err != nil {
		return nil, err
	}
	var referenced bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_definition WHERE model_definition_id = $1)`, id).Scan(&referenced); err != nil {
		return nil, fmt.Errorf("check model definition references: %w", err)
	}
	if referenced {
		return nil, ErrModelDefinitionReferenced
	}
	def, err := scanModelDefinition(tx.QueryRow(ctx, `
		UPDATE model_definition SET model = $2, provider = $3
		WHERE id = $1
		RETURNING `+modelDefinitionColumns, id, model, provider))
	if err != nil {
		return nil, fmt.Errorf("update model definition: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return def, nil
}

func (s modelDefinitionStore) Retire(ctx context.Context, id uuid.UUID) (*ModelDefinition, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if err := lockLive(ctx, tx, id); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `
		SELECT agent_id FROM agent_definition
		WHERE model_definition_id = $1 AND valid_to IS NULL
		ORDER BY agent_id
	`, id)
	if err != nil {
		return nil, fmt.Errorf("list referencing agents: %w", err)
	}
	agentIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list referencing agents: %w", err)
	}
	if len(agentIDs) > 0 {
		return nil, &ModelDefinitionInUseError{AgentIDs: agentIDs}
	}
	def, err := scanModelDefinition(tx.QueryRow(ctx, `
		UPDATE model_definition SET retired_at = clock_timestamp()
		WHERE id = $1
		RETURNING `+modelDefinitionColumns, id))
	if err != nil {
		return nil, fmt.Errorf("retire model definition: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return def, nil
}

// EnsureModelDefinition creates def under its Name if absent and leaves an
// existing row untouched; either way def.ID is set to the row's id.
func EnsureModelDefinition(ctx context.Context, q Querier, def *ModelDefinition) error {
	provider, err := json.Marshal(def.Provider)
	if err != nil {
		return fmt.Errorf("marshal provider: %w", err)
	}
	err = q.QueryRow(ctx, `
		WITH ins AS (
			INSERT INTO model_definition (name, model, provider)
			VALUES ($1, $2, $3)
			ON CONFLICT (name) DO NOTHING
			RETURNING id, created_at
		)
		SELECT id, created_at FROM ins
		UNION ALL
		SELECT id, created_at FROM model_definition WHERE name = $1
		LIMIT 1
	`, def.Name, def.Model, provider).Scan(&def.ID, &def.CreatedAt)
	if err != nil {
		return fmt.Errorf("ensure model definition: %w", err)
	}
	return nil
}
