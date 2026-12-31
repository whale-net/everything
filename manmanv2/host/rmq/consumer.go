package rmq

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/whale-net/everything/libs/go/rmq"
)

// CommandHandler handles incoming commands
type CommandHandler interface {
	HandleStartSession(ctx context.Context, cmd *StartSessionCommand) error
	HandleStopSession(ctx context.Context, cmd *StopSessionCommand) error
	HandleKillSession(ctx context.Context, cmd *KillSessionCommand) error
	HandleSendInput(ctx context.Context, cmd *SendInputCommand) error
	HandleDownloadAddon(ctx context.Context, cmd *DownloadAddonCommand) error
	HandleRemoveAddon(ctx context.Context, cmd *RemoveAddonCommand) error
	HandleBackup(ctx context.Context, cmd *BackupCommand) error
	// HandleVerifyCacheEntry handles the additive cache_verify command (#2186, plan #2175
	// FR11): an Admin's on-demand SteamCMD verify of a single cache entry, independent of
	// any install. See VerifyCacheEntryCommand's doc comment for the full contract.
	HandleVerifyCacheEntry(ctx context.Context, cmd *VerifyCacheEntryCommand) error
}

// Consumer consumes commands from RabbitMQ
type Consumer struct {
	consumer *rmq.Consumer
	handler  CommandHandler
	serverID int64
}

// NewConsumer creates a new command consumer
func NewConsumer(conn *rmq.Connection, serverID int64, handler CommandHandler) (*Consumer, error) {
	queueName := fmt.Sprintf("host-%d-commands", serverID)
	
	consumer, err := rmq.NewConsumer(conn, queueName)
	if err != nil {
		return nil, fmt.Errorf("failed to create consumer: %w", err)
	}

	// Bind to command exchange with routing keys for this server
	exchange := "manman"
	routingKeys := []string{
		fmt.Sprintf("command.host.%d.session.start", serverID),
		fmt.Sprintf("command.host.%d.session.stop", serverID),
		fmt.Sprintf("command.host.%d.session.kill", serverID),
		fmt.Sprintf("command.host.%d.session.send_input", serverID),
		fmt.Sprintf("command.host.%d.workshop.download", serverID),
		fmt.Sprintf("command.host.%d.workshop.remove", serverID),
		// cache_verify (#2186, plan #2175 FR11) is additive alongside the
		// existing workshop.download/remove keys above (NFR3): a new binding,
		// not a modification of an existing one. Handler wiring (CommandHandler
		// method + dispatch) lands in the Implementation phase of #2186.
		fmt.Sprintf("command.host.%d.workshop.cache_verify", serverID),
		fmt.Sprintf("command.host.%d.backup", serverID),
	}

	if err := consumer.BindExchange(exchange, routingKeys); err != nil {
		consumer.Close()
		return nil, fmt.Errorf("failed to bind exchange: %w", err)
	}

	c := &Consumer{
		consumer: consumer,
		handler:  handler,
		serverID: serverID,
	}

	// Register handlers for each routing key pattern
	// Use exact match for now - the consumer will match based on routing key
	startKey := fmt.Sprintf("command.host.%d.session.start", serverID)
	stopKey := fmt.Sprintf("command.host.%d.session.stop", serverID)
	killKey := fmt.Sprintf("command.host.%d.session.kill", serverID)
	sendInputKey := fmt.Sprintf("command.host.%d.session.send_input", serverID)
	downloadAddonKey := fmt.Sprintf("command.host.%d.workshop.download", serverID)
	removeAddonKey := fmt.Sprintf("command.host.%d.workshop.remove", serverID)
	backupKey := fmt.Sprintf("command.host.%d.backup", serverID)
	verifyCacheEntryKey := fmt.Sprintf("command.host.%d.workshop.cache_verify", serverID)

	consumer.RegisterHandler(startKey, c.handleStartSession)
	consumer.RegisterHandler(stopKey, c.handleStopSession)
	consumer.RegisterHandler(killKey, c.handleKillSession)
	consumer.RegisterHandler(sendInputKey, c.handleSendInput)
	consumer.RegisterHandler(downloadAddonKey, c.handleDownloadAddon)
	consumer.RegisterHandler(removeAddonKey, c.handleRemoveAddon)
	consumer.RegisterHandler(backupKey, c.handleBackup)
	consumer.RegisterHandler(verifyCacheEntryKey, c.handleVerifyCacheEntry)

	return c, nil
}

// undecodable marks a command body that no redelivery can make readable.
func undecodable(err error) error {
	return &rmq.PermanentError{Err: err}
}

// Start starts consuming commands
func (c *Consumer) Start(ctx context.Context) error {
	return c.consumer.Start(ctx)
}

// Close closes the consumer
func (c *Consumer) Close() error {
	return c.consumer.Close()
}

func (c *Consumer) handleStartSession(ctx context.Context, msg rmq.Message) error {
	var cmd StartSessionCommand
	if err := json.Unmarshal(msg.Body, &cmd); err != nil {
		return undecodable(fmt.Errorf("failed to unmarshal start session command: %w", err))
	}
	slog.Info("received command", "command", "start_session", "session_id", cmd.SessionID, "sgc_id", cmd.SGCID, "routing_key", msg.RoutingKey)

	// Run in a goroutine to avoid blocking the RMQ consumer. Addon downloads can
	// take several minutes, and QoS=1 means no other messages (stop, kill, etc.)
	// would be processable while this handler blocks. The API gets an immediate
	// "acknowledged" reply; session progress is reported via status updates.
	// Keep the trace for async work, but not the handler's cancellation.
	asyncCtx := context.WithoutCancel(ctx)
	go func() {
		if err := c.handler.HandleStartSession(asyncCtx, &cmd); err != nil {
			slog.Error("session start failed", "session_id", cmd.SessionID, "error", err)
		} else {
			slog.Info("command completed", "command", "start_session", "session_id", cmd.SessionID)
		}
	}()

	return nil
}

func (c *Consumer) handleStopSession(ctx context.Context, msg rmq.Message) error {
	var cmd StopSessionCommand
	if err := json.Unmarshal(msg.Body, &cmd); err != nil {
		return undecodable(fmt.Errorf("failed to unmarshal stop session command: %w", err))
	}
	slog.Info("received command", "command", "stop_session", "session_id", cmd.SessionID, "force", cmd.Force, "routing_key", msg.RoutingKey)

	// Run in a goroutine to avoid blocking the RMQ consumer, mirroring
	// handleStartSession. Stopping a container can take up to ~30s (SIGTERM
	// grace period before SIGKILL), and QoS=1 means no other messages would be
	// processable while this handler blocks. The API gets an immediate
	// "acknowledged" reply; session progress is reported via the "stopping"/
	// "stopped" status updates HandleStopSession already publishes independently.
	asyncCtx := context.WithoutCancel(ctx)
	go func() {
		if err := c.handler.HandleStopSession(asyncCtx, &cmd); err != nil {
			slog.Error("session stop failed", "session_id", cmd.SessionID, "error", err)
		} else {
			slog.Info("command completed", "command", "stop_session", "session_id", cmd.SessionID)
		}
	}()

	return nil
}

func (c *Consumer) handleKillSession(ctx context.Context, msg rmq.Message) error {
	var cmd KillSessionCommand
	if err := json.Unmarshal(msg.Body, &cmd); err != nil {
		return undecodable(fmt.Errorf("failed to unmarshal kill session command: %w", err))
	}
	slog.Info("received command", "command", "kill_session", "session_id", cmd.SessionID, "routing_key", msg.RoutingKey)
	if err := c.handler.HandleKillSession(ctx, &cmd); err != nil {
		return err
	}
	slog.Info("command completed", "command", "kill_session", "session_id", cmd.SessionID)
	return nil
}

func (c *Consumer) handleSendInput(ctx context.Context, msg rmq.Message) error {
	var cmd SendInputCommand
	if err := json.Unmarshal(msg.Body, &cmd); err != nil {
		return undecodable(fmt.Errorf("failed to unmarshal send input command: %w", err))
	}
	slog.Debug("received command", "command", "send_input", "session_id", cmd.SessionID, "input_length", len(cmd.Input), "routing_key", msg.RoutingKey)
	if err := c.handler.HandleSendInput(ctx, &cmd); err != nil {
		return err
	}
	slog.Debug("command completed", "command", "send_input", "session_id", cmd.SessionID)
	return nil
}

func (c *Consumer) handleDownloadAddon(ctx context.Context, msg rmq.Message) error {
	var cmd DownloadAddonCommand
	if err := json.Unmarshal(msg.Body, &cmd); err != nil {
		return undecodable(fmt.Errorf("failed to unmarshal download addon command: %w", err))
	}
	slog.Info("received command", "command", "download_addon", "installation_id", cmd.InstallationID, "sgc_id", cmd.SGCID, "addon_id", cmd.AddonID, "workshop_id", cmd.WorkshopID, "routing_key", msg.RoutingKey)
	if err := c.handler.HandleDownloadAddon(ctx, &cmd); err != nil {
		return err
	}
	slog.Info("command completed", "command", "download_addon", "installation_id", cmd.InstallationID)
	return nil
}

func (c *Consumer) handleRemoveAddon(ctx context.Context, msg rmq.Message) error {
	var cmd RemoveAddonCommand
	if err := json.Unmarshal(msg.Body, &cmd); err != nil {
		return undecodable(fmt.Errorf("failed to unmarshal remove addon command: %w", err))
	}
	slog.Info("received command", "command", "remove_addon", "installation_id", cmd.InstallationID, "sgc_id", cmd.SGCID, "addon_id", cmd.AddonID, "routing_key", msg.RoutingKey)
	asyncCtx := context.WithoutCancel(ctx)
	go func() {
		if err := c.handler.HandleRemoveAddon(asyncCtx, &cmd); err != nil {
			slog.Error("remove addon failed", "installation_id", cmd.InstallationID, "error", err)
		} else {
			slog.Info("command completed", "command", "remove_addon", "installation_id", cmd.InstallationID)
		}
	}()
	return nil
}

// handleVerifyCacheEntry processes the additive cache_verify command (#2186, plan #2175
// FR11). Run in a goroutine like handleDownloadAddon/handleRemoveAddon: a verify drives a
// SteamCMD container (VerifyWorkshopItem) that can take a while, and QoS=1 means no other
// message on this queue would be processable while it blocks. There is no reply message
// for this command -- the outcome is reported asynchronously on the existing
// status.host.<serverID>.workshop.cache key, so nothing here waits on it.
func (c *Consumer) handleVerifyCacheEntry(ctx context.Context, msg rmq.Message) error {
	var cmd VerifyCacheEntryCommand
	if err := json.Unmarshal(msg.Body, &cmd); err != nil {
		return undecodable(fmt.Errorf("failed to unmarshal verify cache entry command: %w", err))
	}
	slog.Info("received command", "command", "verify_cache_entry", "cache_entry_id", cmd.CacheEntryID, "workshop_id", cmd.WorkshopID, "routing_key", msg.RoutingKey)

	asyncCtx := context.WithoutCancel(ctx)
	go func() {
		if err := c.handler.HandleVerifyCacheEntry(asyncCtx, &cmd); err != nil {
			slog.Error("verify cache entry failed", "cache_entry_id", cmd.CacheEntryID, "error", err)
		} else {
			slog.Info("command completed", "command", "verify_cache_entry", "cache_entry_id", cmd.CacheEntryID)
		}
	}()
	return nil
}

const backupCommandMaxAge = time.Hour

func (c *Consumer) handleBackup(ctx context.Context, msg rmq.Message) error {
	var cmd BackupCommand
	if err := json.Unmarshal(msg.Body, &cmd); err != nil {
		return undecodable(fmt.Errorf("failed to unmarshal backup command: %w", err))
	}
	slog.Info("received command", "command", "backup", "backup_id", cmd.BackupID, "sgc_id", cmd.SGCID, "routing_key", msg.RoutingKey)

	if !cmd.CreatedAt.IsZero() && time.Since(cmd.CreatedAt) > backupCommandMaxAge {
		slog.Warn("discarding expired backup command", "backup_id", cmd.BackupID, "sgc_id", cmd.SGCID, "age", time.Since(cmd.CreatedAt).Round(time.Second))
		return nil
	}

	asyncCtx := context.WithoutCancel(ctx)
	go func() {
		if err := c.handler.HandleBackup(asyncCtx, &cmd); err != nil {
			slog.Error("backup failed", "backup_id", cmd.BackupID, "error", err)
		}
	}()
	return nil
}
