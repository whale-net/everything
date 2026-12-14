package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/whale-net/everything/manmanv2/models"
)

type ActionRepository struct {
	db *pgxpool.Pool
}

func NewActionRepository(db *pgxpool.Pool) *ActionRepository {
	return &ActionRepository{db: db}
}

// Get retrieves an action definition with its input fields and options
func (r *ActionRepository) Get(ctx context.Context, actionID int64) (*manman.ActionDefinition, []*ActionInputFieldWithOptions, error) {
	// Get the action definition
	action := &manman.ActionDefinition{}
	query := `
		SELECT action_id, definition_level, entity_id, name, label, description, command_template,
		       display_order, group_name, button_style, icon, requires_confirmation,
		       confirmation_message, enabled, created_at, updated_at
		FROM action_definitions
		WHERE action_id = $1 AND deleted_at IS NULL
	`

	err := r.db.QueryRow(ctx, query, actionID).Scan(
		&action.ActionID,
		&action.DefinitionLevel,
		&action.EntityID,
		&action.Name,
		&action.Label,
		&action.Description,
		&action.CommandTemplate,
		&action.DisplayOrder,
		&action.GroupName,
		&action.ButtonStyle,
		&action.Icon,
		&action.RequiresConfirmation,
		&action.ConfirmationMessage,
		&action.Enabled,
		&action.CreatedAt,
		&action.UpdatedAt,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get action: %w", err)
	}

	// Get input fields with options
	fields, err := r.getInputFieldsWithOptions(ctx, actionID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get input fields: %w", err)
	}

	return action, fields, nil
}

// ActionInputFieldWithOptions wraps an input field with its options
type ActionInputFieldWithOptions struct {
	Field   *manman.ActionInputField
	Options []*manman.ActionInputOption
}

// getInputFieldsWithOptions retrieves all input fields and their options for an action
func (r *ActionRepository) getInputFieldsWithOptions(ctx context.Context, actionID int64) ([]*ActionInputFieldWithOptions, error) {
	// Get input fields
	fieldsQuery := `
		SELECT field_id, action_id, name, label, field_type, required,
		       placeholder, help_text, default_value, display_order,
		       pattern, min_value, max_value, min_length, max_length,
		       created_at, updated_at
		FROM action_input_fields
		WHERE action_id = $1
		ORDER BY display_order, field_id
	`

	rows, err := r.db.Query(ctx, fieldsQuery, actionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*ActionInputFieldWithOptions
	for rows.Next() {
		field := &manman.ActionInputField{}
		err := rows.Scan(
			&field.FieldID,
			&field.ActionID,
			&field.Name,
			&field.Label,
			&field.FieldType,
			&field.Required,
			&field.Placeholder,
			&field.HelpText,
			&field.DefaultValue,
			&field.DisplayOrder,
			&field.Pattern,
			&field.MinValue,
			&field.MaxValue,
			&field.MinLength,
			&field.MaxLength,
			&field.CreatedAt,
			&field.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}

		// Get options for this field
		options, err := r.getFieldOptions(ctx, field.FieldID)
		if err != nil {
			return nil, err
		}

		results = append(results, &ActionInputFieldWithOptions{
			Field:   field,
			Options: options,
		})
	}

	return results, rows.Err()
}

// getFieldOptions retrieves all options for an input field
func (r *ActionRepository) getFieldOptions(ctx context.Context, fieldID int64) ([]*manman.ActionInputOption, error) {
	query := `
		SELECT option_id, field_id, value, label, display_order, is_default,
		       created_at, updated_at
		FROM action_input_options
		WHERE field_id = $1
		ORDER BY display_order, option_id
	`

	rows, err := r.db.Query(ctx, query, fieldID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var options []*manman.ActionInputOption
	for rows.Next() {
		option := &manman.ActionInputOption{}
		err := rows.Scan(
			&option.OptionID,
			&option.FieldID,
			&option.Value,
			&option.Label,
			&option.DisplayOrder,
			&option.IsDefault,
			&option.CreatedAt,
			&option.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}
		options = append(options, option)
	}

	return options, rows.Err()
}

// ListByGame retrieves all enabled actions for a game (only game-level actions)
func (r *ActionRepository) ListByGame(ctx context.Context, gameID int64) ([]*manman.ActionDefinition, error) {
	query := `
		SELECT action_id, definition_level, entity_id, name, label, description, command_template,
		       display_order, group_name, button_style, icon, requires_confirmation,
		       confirmation_message, enabled, created_at, updated_at
		FROM action_definitions
		WHERE definition_level = 'game' AND entity_id = $1 AND enabled = true AND deleted_at IS NULL
		ORDER BY display_order, action_id
	`

	rows, err := r.db.Query(ctx, query, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var actions []*manman.ActionDefinition
	for rows.Next() {
		action := &manman.ActionDefinition{}
		err := rows.Scan(
			&action.ActionID,
			&action.DefinitionLevel,
			&action.EntityID,
			&action.Name,
			&action.Label,
			&action.Description,
			&action.CommandTemplate,
			&action.DisplayOrder,
			&action.GroupName,
			&action.ButtonStyle,
			&action.Icon,
			&action.RequiresConfirmation,
			&action.ConfirmationMessage,
			&action.Enabled,
			&action.CreatedAt,
			&action.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}
		actions = append(actions, action)
	}

	return actions, rows.Err()
}

// GetSessionActions returns a session's effective action list: the config's
// list (game actions with same-name config overrides in their place, hidden
// actions omitted, in saved order), then deployment-level actions. Only
// enabled actions are returned.
func (r *ActionRepository) GetSessionActions(ctx context.Context, sessionID int64) ([]*manman.ActionDefinition, error) {
	var sgcID, configID, gameID int64
	err := r.db.QueryRow(ctx, `
		SELECT sgc.sgc_id, gc.config_id, gc.game_id
		FROM sessions s
		JOIN server_game_configs sgc ON s.sgc_id = sgc.sgc_id
		JOIN game_configs gc ON sgc.game_config_id = gc.config_id
		WHERE s.session_id = $1
	`, sessionID).Scan(&sgcID, &configID, &gameID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get session actions: %w", err)
	}

	entries, err := loadConfigActionList(ctx, r.db, configID, gameID, false)
	if err != nil {
		return nil, fmt.Errorf("failed to get session actions: %w", err)
	}
	sgcActions, err := listLiveActions(ctx, r.db, manman.ActionLevelServerGameConfig, sgcID)
	if err != nil {
		return nil, fmt.Errorf("failed to get session actions: %w", err)
	}

	var actions []*manman.ActionDefinition
	for _, e := range entries {
		if !e.Hidden && e.Action.Enabled {
			actions = append(actions, e.Action)
		}
	}
	for _, a := range sgcActions {
		if a.Enabled {
			actions = append(actions, a)
		}
	}
	return actions, nil
}

// LogExecution records an action execution in the audit log
func (r *ActionRepository) LogExecution(ctx context.Context, execution *manman.ActionExecution) error {
	query := `
		INSERT INTO action_executions (
			action_id, session_id, triggered_by, input_values,
			rendered_command, status, error_message
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING execution_id, executed_at
	`

	err := r.db.QueryRow(ctx, query,
		execution.ActionID,
		execution.SessionID,
		execution.TriggeredBy,
		execution.InputValues,
		execution.RenderedCommand,
		execution.Status,
		execution.ErrorMessage,
	).Scan(&execution.ExecutionID, &execution.ExecutedAt)

	if err != nil {
		return fmt.Errorf("failed to log action execution: %w", err)
	}

	return nil
}

// GetExecutionHistory retrieves execution history for a session
func (r *ActionRepository) GetExecutionHistory(ctx context.Context, sessionID int64, limit int) ([]*manman.ActionExecution, error) {
	if limit <= 0 {
		limit = 50
	}

	query := `
		SELECT execution_id, action_id, session_id, triggered_by, input_values,
		       rendered_command, status, error_message, executed_at
		FROM action_executions
		WHERE session_id = $1
		ORDER BY executed_at DESC
		LIMIT $2
	`

	rows, err := r.db.Query(ctx, query, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var executions []*manman.ActionExecution
	for rows.Next() {
		execution := &manman.ActionExecution{}
		err := rows.Scan(
			&execution.ExecutionID,
			&execution.ActionID,
			&execution.SessionID,
			&execution.TriggeredBy,
			&execution.InputValues,
			&execution.RenderedCommand,
			&execution.Status,
			&execution.ErrorMessage,
			&execution.ExecutedAt,
		)
		if err != nil {
			return nil, err
		}
		executions = append(executions, execution)
	}

	return executions, rows.Err()
}

// Create creates a new action definition with its input fields and options.
// Re-creating a soft-deleted action's (level, entity, name) restores it.
func (r *ActionRepository) Create(ctx context.Context, action *manman.ActionDefinition, fields []*manman.ActionInputField, options []*manman.ActionInputOption) (int64, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	actionID, err := upsertAction(ctx, tx, action)
	if err != nil {
		return 0, err
	}
	if err := writeActionInputs(ctx, tx, actionID, fields, options); err != nil {
		return 0, err
	}
	if err := bumpActionScope(ctx, tx, action.DefinitionLevel, action.EntityID); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("failed to commit transaction: %w", err)
	}
	return actionID, nil
}

// Update updates an action definition with its input fields and options
func (r *ActionRepository) Update(ctx context.Context, action *manman.ActionDefinition, fields []*manman.ActionInputField, options []*manman.ActionInputOption) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	if err := updateActionRow(ctx, tx, action); err != nil {
		return err
	}
	if err := writeActionInputs(ctx, tx, action.ActionID, fields, options); err != nil {
		return err
	}
	if err := bumpActionScope(ctx, tx, action.DefinitionLevel, action.EntityID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

// Delete soft-deletes the action definition: the row is marked with
// deleted_at rather than removed, so its action_executions history is
// retained and the (definition_level, entity_id, name) slot can be
// re-created later (re-creation restores the row).
func (r *ActionRepository) Delete(ctx context.Context, actionID int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	var level string
	var entityID int64
	err = tx.QueryRow(ctx, `
		UPDATE action_definitions SET deleted_at = NOW()
		WHERE action_id = $1 AND deleted_at IS NULL
		RETURNING definition_level, entity_id
	`, actionID).Scan(&level, &entityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("action %d not found or already deleted", actionID)
	}
	if err != nil {
		return fmt.Errorf("failed to delete action: %w", err)
	}
	if err := bumpActionScope(ctx, tx, level, entityID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// upsertAction inserts an action definition, restoring a soft-deleted row
// at the same (definition_level, entity_id, name), and returns its id.
func upsertAction(ctx context.Context, q dbtx, action *manman.ActionDefinition) (int64, error) {
	// The UNIQUE constraint deliberately stays non-partial (migration 037)
	// so this ON CONFLICT arbiter keeps matching soft-deleted rows.
	query := `
		INSERT INTO action_definitions (
			definition_level, entity_id, name, label, description,
			command_template, display_order, group_name, button_style,
			icon, requires_confirmation, confirmation_message, enabled
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (definition_level, entity_id, name) DO UPDATE SET
			label = EXCLUDED.label,
			description = EXCLUDED.description,
			command_template = EXCLUDED.command_template,
			display_order = EXCLUDED.display_order,
			group_name = EXCLUDED.group_name,
			button_style = EXCLUDED.button_style,
			icon = EXCLUDED.icon,
			requires_confirmation = EXCLUDED.requires_confirmation,
			confirmation_message = EXCLUDED.confirmation_message,
			enabled = EXCLUDED.enabled,
			deleted_at = NULL,
			updated_at = NOW()
		RETURNING action_id
	`

	var actionID int64
	err := q.QueryRow(ctx, query,
		action.DefinitionLevel,
		action.EntityID,
		action.Name,
		action.Label,
		action.Description,
		action.CommandTemplate,
		action.DisplayOrder,
		action.GroupName,
		action.ButtonStyle,
		action.Icon,
		action.RequiresConfirmation,
		action.ConfirmationMessage,
		action.Enabled,
	).Scan(&actionID)
	if err != nil {
		return 0, fmt.Errorf("failed to insert action definition: %w", err)
	}
	action.ActionID = actionID
	return actionID, nil
}

// updateActionRow rewrites a live action definition's columns.
func updateActionRow(ctx context.Context, q dbtx, action *manman.ActionDefinition) error {
	updateQuery := `
		UPDATE action_definitions
		SET definition_level = $2,
		    entity_id = $3,
		    name = $4,
		    label = $5,
		    description = $6,
		    command_template = $7,
		    display_order = $8,
		    group_name = $9,
		    button_style = $10,
		    icon = $11,
		    requires_confirmation = $12,
		    confirmation_message = $13,
		    enabled = $14,
		    updated_at = NOW()
		WHERE action_id = $1 AND deleted_at IS NULL
	`

	result, err := q.Exec(ctx, updateQuery,
		action.ActionID,
		action.DefinitionLevel,
		action.EntityID,
		action.Name,
		action.Label,
		action.Description,
		action.CommandTemplate,
		action.DisplayOrder,
		action.GroupName,
		action.ButtonStyle,
		action.Icon,
		action.RequiresConfirmation,
		action.ConfirmationMessage,
		action.Enabled,
	)
	if err != nil {
		return fmt.Errorf("failed to update action definition: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("action not found: %d", action.ActionID)
	}
	return nil
}

// writeActionInputs replaces an action's input fields and options. Option
// payloads reference fields by their 0-based position in fields (FieldID):
// DB field ids don't exist yet and change on every rewrite. An unset FieldID
// (0) means "first field", which seed scripts and single-field payloads send.
func writeActionInputs(ctx context.Context, q dbtx, actionID int64, fields []*manman.ActionInputField, options []*manman.ActionInputOption) error {
	// CASCADE deletes the fields' options.
	if _, err := q.Exec(ctx, `DELETE FROM action_input_fields WHERE action_id = $1`, actionID); err != nil {
		return fmt.Errorf("failed to delete existing input fields: %w", err)
	}

	for fieldIdx, field := range fields {
		fieldQuery := `
			INSERT INTO action_input_fields (
				action_id, name, label, field_type, required, placeholder,
				help_text, default_value, display_order, pattern,
				min_value, max_value, min_length, max_length
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			RETURNING field_id
		`

		var fieldID int64
		err := q.QueryRow(ctx, fieldQuery,
			actionID,
			field.Name,
			field.Label,
			field.FieldType,
			field.Required,
			field.Placeholder,
			field.HelpText,
			field.DefaultValue,
			field.DisplayOrder,
			field.Pattern,
			field.MinValue,
			field.MaxValue,
			field.MinLength,
			field.MaxLength,
		).Scan(&fieldID)
		if err != nil {
			return fmt.Errorf("failed to insert input field: %w", err)
		}

		for _, option := range options {
			if option.FieldID != int64(fieldIdx) {
				continue
			}
			_, err = q.Exec(ctx, `
				INSERT INTO action_input_options (
					field_id, value, label, display_order, is_default
				)
				VALUES ($1, $2, $3, $4, $5)
			`,
				fieldID,
				option.Value,
				option.Label,
				option.DisplayOrder,
				option.IsDefault,
			)
			if err != nil {
				return fmt.Errorf("failed to insert input option: %w", err)
			}
		}
	}
	return nil
}

// ListByLevel retrieves all actions at a specific level and entity
func (r *ActionRepository) ListByLevel(ctx context.Context, level string, entityID int64) ([]*manman.ActionDefinition, error) {
	query := `
		SELECT action_id, definition_level, entity_id, name, label, description, command_template,
		       display_order, group_name, button_style, icon, requires_confirmation,
		       confirmation_message, enabled, created_at, updated_at
		FROM action_definitions
		WHERE definition_level = $1 AND entity_id = $2 AND deleted_at IS NULL
		ORDER BY display_order, action_id
	`

	rows, err := r.db.Query(ctx, query, level, entityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var actions []*manman.ActionDefinition
	for rows.Next() {
		action := &manman.ActionDefinition{}
		err := rows.Scan(
			&action.ActionID,
			&action.DefinitionLevel,
			&action.EntityID,
			&action.Name,
			&action.Label,
			&action.Description,
			&action.CommandTemplate,
			&action.DisplayOrder,
			&action.GroupName,
			&action.ButtonStyle,
			&action.Icon,
			&action.RequiresConfirmation,
			&action.ConfirmationMessage,
			&action.Enabled,
			&action.CreatedAt,
			&action.UpdatedAt,
		)
		if err != nil {
			return nil, err
		}
		actions = append(actions, action)
	}

	return actions, rows.Err()
}
