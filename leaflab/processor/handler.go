package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/leaflab/sensorchange"
	"github.com/whale-net/everything/libs/go/rmq"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// SensorRepository is the persistence interface used by MessageHandler.
type SensorRepository interface {
	UpsertBoard(ctx context.Context, deviceID string) (int64, error)
	UpsertSensorType(ctx context.Context, name, unit string) (int64, error)
	// UpsertSensors writes one board report's sensors, returning one result per
	// entry. It never writes or returns placement: readings resolve region_id
	// from the sensor row itself at insert time (see InsertReading).
	UpsertSensors(ctx context.Context, boardID int64, sensors []ReportedSensor) ([]SensorUpsert, error)
	UpsertSensorLabel(ctx context.Context, sensorID int64, name string) error
	UpsertSensorHWHistory(ctx context.Context, sensorID int64, hw *HardwareAddress) error
	GetSensor(ctx context.Context, deviceID, sensorName string) (SensorInfo, bool, error)
	// InsertReading writes the reading row. The reading's region_id is
	// resolved from sensor.region_id at insert time -- the sensor's current
	// placement (FR8/FR9) -- not from a manifest-time cache, so a PlaceSensor
	// move attributes subsequent readings immediately.
	InsertReading(ctx context.Context, sensorID int64, value float64, valid bool, uptimeS uint32, recordedAt time.Time, configVersion *int64) error
	UpsertDeviceConfig(ctx context.Context, boardID int64, version int64, configJSON []byte) error
	AckDeviceConfig(ctx context.Context, boardID int64, version int64, accepted bool, reason string) error
	SetSensorChipID(ctx context.Context, sensorID int64, chipModel string) error
	IsKnownChipAddress(ctx context.Context, chipModel string, i2cAddress uint32) (bool, error)

	// -- FR9/NFR4: process-internal corrective push convergence --------------
	// These back leaflab/processor/convergence.go's composition and storm
	// guards. Full desired-state inputs mirror leaflab/api/repository.go's
	// ListSensorInventoryForBoard/GetLatestAcceptedConfig (same data,
	// composed by the same shared leaflab/configcompose.ComposeDesiredSensors
	// function) so FR9's corrective push and FR8's caller-invoked push stay
	// byte-identical for the same DB state.

	// ListSensorInventoryForBoard returns boardID's current sensor
	// inventory -- one of ComposeDesiredSensors' three inputs.
	ListSensorInventoryForBoard(ctx context.Context, boardID int64) ([]configcompose.InventorySensor, error)
	// GetLatestAcceptedConfig returns deviceID's last accepted DeviceConfig
	// (nil if none yet) -- ComposeDesiredSensors' second input.
	GetLatestAcceptedConfig(ctx context.Context, deviceID string) (*configpb.DeviceConfig, error)
	// GetCorrectivePushState reads NFR4's two guard columns for a sensor:
	// attempts bounds the sequential/reconnect-storm guard at 3;
	// outstandingVersion is non-nil while a corrective push for this sensor
	// is issued but not yet acked (the concurrent guard).
	GetCorrectivePushState(ctx context.Context, sensorID int64) (attempts int32, outstandingVersion *int64, err error)
	// InsertCorrectiveConfigNextVersion atomically assigns the next
	// device_config.version for boardID, inserts the corrective config row,
	// increments sensor.corrective_push_attempts, and sets
	// sensor.corrective_push_outstanding_version to that version -- one
	// transaction, using the same atomic conflict-safe next-version pattern
	// as leaflab/api/repository.go's InsertDeviceConfigNextVersion so a
	// user-initiated push and a corrective push for the same board can never
	// collide on one device_config.version.
	InsertCorrectiveConfigNextVersion(ctx context.Context, boardID, sensorID int64, configJSON []byte) (version int64, err error)

	// ListOpenChanges and ListHoldStates are configcompose.Compose's other
	// two inputs.
	// StaleRejections and InsertReissuedConfig back the recovery from a
	// stale_version answer (stale_version.go).
	StaleRejections(ctx context.Context, boardID, rejected int64, window time.Duration) (count int, newest bool, err error)
	InsertReissuedConfig(ctx context.Context, boardID, rejected, floor int64, configJSON []byte) (version int64, err error)

	// ListBoardsAwaitingAnswer backs the periodic resend (resend.go).
	ListBoardsAwaitingAnswer(ctx context.Context, onlineWindow time.Duration) ([]PendingBoard, error)

	ListOpenChanges(ctx context.Context, boardID int64) ([]configcompose.DesiredChange, error)
	ListHoldStates(ctx context.Context, boardID int64) (map[int64]configcompose.HoldState, error)
	GetLatestSentConfig(ctx context.Context, boardID int64) (*SentConfig, error)
	MarkChangesReflected(ctx context.Context, boardID, version int64, accepted bool) error

	// MarkChangesReported and MarkFirstReading advance submitted sensor changes
	// (change_status.go).
	MarkChangesReported(ctx context.Context, boardID int64, reported []ReportedWiring, at time.Time) (bool, error)
	MarkFirstReading(ctx context.Context, sensorID int64, at time.Time) (bool, error)

	// InsertFirmwareReport appends a board_firmware_report row.
	InsertFirmwareReport(ctx context.Context, boardID int64, r FirmwareReportRow) error

	// MarkFirmwareApprovalInstalled closes the board's pending release approval
	// when the release's build is the one it reports running.
	MarkFirmwareApprovalInstalled(ctx context.Context, boardID int64, runningBuild uint64) error
}

// SentConfig is a recorded config, with its version filled in, and the board's
// answer to it so far.
type SentConfig struct {
	Config   *configpb.DeviceConfig
	Accepted bool
	Acked    bool
}

// correctivePublisher is the one *rmq.Publisher method the FR9 convergence
// path (leaflab/processor/convergence.go) calls, extracted the same way
// leaflab/api/server.go's configPublisher is -- so tests can substitute a
// fake without a live AMQP connection. *rmq.Publisher satisfies this as-is.
type correctivePublisher interface {
	Publish(ctx context.Context, exchange, routingKey string, body interface{}) error
}

// MessageHandler decodes leaflab MQTT messages and persists them.
type MessageHandler struct {
	logger    *slog.Logger
	repo      SensorRepository
	cache     *SensorCache
	publisher correctivePublisher
	// sharedUsername is the broker user legacy boards share; any other
	// reported username is a board's own login.
	sharedUsername string
	// events receives BoardEvents; nil publishes none.
	events correctivePublisher

	seenMu       sync.Mutex
	reports      map[int64]string      // board_id -> last report
	read         map[int64]bool        // sensor_id -> read since it was last reported anew
	connectSends map[int64]connectSend // board_id -> send awaiting the connect's other message

	unknownMu sync.Mutex
	unknown   map[string]unknownSensor // device_id/name -> readings no sensor matches
}

func NewMessageHandler(logger *slog.Logger, repo SensorRepository, cache *SensorCache, publisher correctivePublisher) *MessageHandler {
	return &MessageHandler{logger: logger, repo: repo, cache: cache, publisher: publisher, sharedUsername: "rabbit",
		reports: map[int64]string{}, read: map[int64]bool{}, connectSends: map[int64]connectSend{}, unknown: map[string]unknownSensor{}}
}

// Handle processes one board message. A returned error names the board and is
// classified for the consumer's retry policy.
func (h *MessageHandler) Handle(ctx context.Context, msg rmq.Message) error {
	parts := strings.Split(msg.RoutingKey, ".")
	if len(parts) < 3 || parts[0] != "leaflab" {
		return &rmq.PermanentError{Err: fmt.Errorf("unexpected routing key: %s", msg.RoutingKey)}
	}

	deviceID := parts[1]

	ctx, cancel := context.WithTimeout(ctx, handleTimeout)
	defer cancel()

	if err := h.dispatch(ctx, deviceID, parts, msg); err != nil {
		return classifyErr(fmt.Errorf("board %s: %w", deviceID, err))
	}
	return nil
}

func (h *MessageHandler) dispatch(ctx context.Context, deviceID string, parts []string, msg rmq.Message) error {
	switch {
	case len(parts) == 3 && parts[2] == "manifest":
		return h.handleManifest(ctx, deviceID, msg.Body)
	case len(parts) >= 4 && parts[2] == "sensor":
		// A name containing '.' or '/' spans several words of the routing key.
		return h.handleSensorReading(ctx, deviceID, strings.Join(parts[3:], "."), msg)
	case len(parts) == 4 && parts[2] == "firmware" && parts[3] == "report":
		return h.handleFirmwareReport(ctx, deviceID, msg.Body)
	case len(parts) == 3 && parts[2] == "config":
		return h.handleConfigPush(ctx, deviceID, msg.Body)
	case len(parts) == 4 && parts[2] == "config" && parts[3] == "ack":
		return h.handleConfigAck(ctx, deviceID, msg.Body)
	default:
		h.logger.Warn("unhandled routing key", "key", msg.RoutingKey)
		return nil
	}
}

// handleManifest upserts the board and all its sensors, then populates the
// cache.
//
// FR9 drift detection: before doing any of this manifest's own writes, it
// snapshots each already-known sensor's current DB display name (the same
// COALESCE(sensor_name_history.name, sensor.name) value
// ListSensorInventoryForBoard/ComposeDesiredSensors use). This snapshot is
// the baseline handleManifest's existing per-sensor writes are compared
// against below -- capturing it after those writes would be too late,
// since UpsertSensorLabel unconditionally records the device's own
// self-reported name into sensor_name_history (existing, unmodified
// behavior; see its own doc comment and #1772's "why this is safe" note).
// A difference between the snapshot and the device-reported name hands off
// to the convergence path (convergence.go); it does not change any of the
// existing upsert calls themselves.
func (h *MessageHandler) handleManifest(ctx context.Context, deviceID string, body []byte) error {
	var manifest firmwarepb.DeviceManifest
	if err := proto.Unmarshal(body, &manifest); err != nil {
		return &rmq.PermanentError{Err: fmt.Errorf("unmarshal DeviceManifest: %w", err)}
	}

	boardID, err := h.repo.UpsertBoard(ctx, deviceID)
	if err != nil {
		return err
	}
	h.logger.Info("board registered", "device_id", deviceID, "board_id", boardID)
	paired := h.takePairedSend(boardID, connectManifest)

	priorNames, err := h.priorSensorNames(ctx, boardID)
	if err != nil {
		// Non-fatal: drift detection is best-effort on top of manifest
		// ingest, which must not fail because of it. No corrective pushes
		// will be triggered for this manifest, but ordinary ingest below
		// proceeds unaffected.
		h.logger.Warn("failed to load prior sensor names for drift detection", "device_id", deviceID, "err", err)
	}

	// Reported to the consumer, which logs it; see preferRetryable.
	var failed error
	var descriptors []*firmwarepb.SensorDescriptor
	var reported []ReportedSensor
	for _, sd := range manifest.Sensors {
		sensorTypeID, err := h.repo.UpsertSensorType(ctx, sensorTypeName(sd.Type), sd.Unit)
		if err != nil {
			h.logger.Debug("failed to upsert sensor_type", "device_id", deviceID, "name", sensorTypeName(sd.Type), "err", err)
			failed = preferRetryable(failed, fmt.Errorf("sensor %q: %w", sd.Name, err))
			continue
		}

		// Build hardware address. Firmware currently sends single-hop mux via
		// scalar fields; multi-hop will be added when the firmware proto is updated.
		var hw *HardwareAddress
		if sd.I2CAddress > 0 {
			hw = &HardwareAddress{I2CAddress: sd.I2CAddress}
			if sd.MuxAddress > 0 {
				hw.MuxPath = []MuxHop{{MuxAddress: sd.MuxAddress, MuxChannel: sd.MuxChannel}}
			}
		}
		descriptors = append(descriptors, sd)
		reported = append(reported, ReportedSensor{
			SensorTypeID: sensorTypeID, Name: sd.Name, Unit: sd.Unit, ChipModel: sd.ChipModel, HW: hw,
		})
	}

	results, err := h.repo.UpsertSensors(ctx, boardID, reported)
	if err != nil {
		return preferRetryable(failed, err)
	}

	var wirings []ReportedWiring
	for i, res := range results {
		sd, hw, sensorID := descriptors[i], reported[i].HW, res.SensorID
		typeName := sensorTypeName(sd.Type)
		if res.Err != nil {
			h.logger.Debug("failed to upsert sensor", "device_id", deviceID, "name", sd.Name, "err", res.Err)
			failed = preferRetryable(failed, fmt.Errorf("sensor %q: %w", sd.Name, res.Err))
			continue
		}

		if err := h.repo.UpsertSensorLabel(ctx, sensorID, res.Name); err != nil {
			h.logger.Warn("failed to upsert sensor label", "name", sd.Name, "err", err)
		}

		if err := h.repo.UpsertSensorHWHistory(ctx, sensorID, hw); err != nil {
			h.logger.Error("failed to upsert sensor hw history", "name", sd.Name, "err", err)
		}

		if err := h.repo.SetSensorChipID(ctx, sensorID, sd.ChipModel); err != nil {
			h.logger.Warn("failed to set sensor_chip_id", "name", sd.Name, "chip_model", sd.ChipModel, "err", err)
		}

		if sd.ChipModel != "" && sd.I2CAddress > 0 {
			if ok, err := h.repo.IsKnownChipAddress(ctx, sd.ChipModel, sd.I2CAddress); err != nil {
				h.logger.Warn("chip address check failed", "name", sd.Name, "err", err)
			} else if !ok {
				h.logger.Warn("sensor reports unrecognised address for chip — possible misconfiguration",
					"name", sd.Name,
					"chip_model", sd.ChipModel,
					"i2c_address", fmt.Sprintf("0x%02x", sd.I2CAddress),
				)
			}
		}

		// FR9: the device's self-reported name for this sensor has drifted
		// from what the DB held immediately before this manifest (the
		// snapshot taken above, before UpsertSensorLabel's unconditional
		// write). priorNames only has entries for sensors this board
		// already had on file, so a brand-new sensor's first manifest never
		// triggers this. Best-effort: a convergence failure is logged, not
		// propagated as failed -- it must not fail manifest ingest.
		if priorName, ok := priorNames[sensorID]; ok && priorName != sd.Name {
			version, err := h.converge(ctx, deviceID, boardID, sensorID, sd, paired)
			if err != nil {
				h.logger.Error("corrective config convergence failed",
					"device_id", deviceID, "sensor", sd.Name, "sensor_id", sensorID, "err", err)
			}
			h.noteConnectSend(boardID, connectManifest, version)
		}

		wirings = append(wirings, ReportedWiring{
			SensorID: sensorID, Name: sd.Name, TypeName: typeName, ChipModel: sd.ChipModel, HW: hw,
		})
		h.cache.Set(deviceID, sd.Name, SensorInfo{SensorID: sensorID, BoardID: boardID})
		h.forgetUnknown(deviceID, sd.Name)
		h.logger.Info("sensor registered",
			"device_id", deviceID,
			"sensor", sd.Name,
			"type", typeName,
			"unit", sd.Unit,
			"sensor_id", sensorID,
			"i2c_address", sd.I2CAddress,
			"mux_address", sd.MuxAddress,
			"mux_channel", sd.MuxChannel,
			"chip_model", sd.ChipModel,
		)
	}

	advanced, err := h.repo.MarkChangesReported(ctx, boardID, wirings, time.Now())
	if err != nil {
		failed = preferRetryable(failed, err)
	}
	if h.noteReport(boardID, wirings) {
		h.publishBoardEvent(ctx, boardID, sensorchange.EventSensorReport)
	}
	if advanced {
		h.publishBoardEvent(ctx, boardID, sensorchange.EventChangeStatus)
	}

	return failed
}

// priorSensorNames returns boardID's hardware-addressed sensors' current
// sensor_id -> display name, as of just before the calling manifest's own
// writes -- FR9 drift detection's baseline. Reuses
// ListSensorInventoryForBoard (ComposeDesiredSensors' own inventory input),
// so "current name" here means exactly what a corrective push would compose
// from: COALESCE(sensor_name_history.name, sensor.name). Sensors with no
// i2c_address are out of scope (ListSensorInventoryForBoard's own scope) --
// those are matched by name on upsert, so a device-side rename there
// creates a new row rather than drifting an existing one. A sensor displaced
// from its name is likewise absent.
func (h *MessageHandler) priorSensorNames(ctx context.Context, boardID int64) (map[int64]string, error) {
	inventory, err := h.repo.ListSensorInventoryForBoard(ctx, boardID)
	if err != nil {
		return nil, fmt.Errorf("list sensor inventory for board %d: %w", boardID, err)
	}
	out := make(map[int64]string, len(inventory))
	for _, inv := range inventory {
		out[inv.SensorID] = inv.Name
	}
	return out, nil
}

// handleSensorReading writes a reading row.
//
// FR8/FR9: the reading's region_id is resolved from sensor.region_id at
// insert time (inside InsertReading, via the same INSERT ... SELECT), i.e.
// the sensor's *current* placement in Postgres -- not a manifest-time cache
// entry. A PlaceSensor move therefore attributes every subsequent reading
// to the new region immediately, with no board reboot or config ack in
// between; readings written before the move keep the region they were
// stamped with (snapshot at insert). The cache's job here is sensor_id
// resolution only.
func (h *MessageHandler) handleSensorReading(ctx context.Context, deviceID, sensorName string, msg rmq.Message) error {
	var reading firmwarepb.SensorReading
	if err := proto.Unmarshal(msg.Body, &reading); err != nil {
		return &rmq.PermanentError{Err: fmt.Errorf("unmarshal SensorReading: %w", err)}
	}

	info, ok := h.cache.Get(deviceID, sensorName)
	if !ok {
		var err error
		info, ok, err = h.repo.GetSensor(ctx, deviceID, sensorName)
		if err != nil {
			return fmt.Errorf("cache miss DB lookup for %s/%s: %w", deviceID, sensorName, err)
		}
		if !ok {
			// The manifest naming it may be waiting on a retry behind us.
			if h.awaitsManifest(deviceID, sensorName, time.Now()) {
				return fmt.Errorf("reading for sensor %q: %w", sensorName, errSensorNotReported)
			}
			h.logger.Warn("reading dropped — sensor not in DB, manifest not received",
				"device_id", deviceID,
				"sensor", sensorName,
			)
			return nil
		}
		h.cache.Set(deviceID, sensorName, info)
	}

	var configVersion *int64
	if v, ok := h.cache.GetConfigVersion(deviceID); ok {
		configVersion = &v
	}

	// Arrival time, so readings held back by an outage do not bunch at its end.
	recordedAt := msg.ReceivedAt
	if recordedAt.IsZero() {
		recordedAt = time.Now()
	}
	if err := h.repo.InsertReading(
		ctx,
		info.SensorID,
		float64(reading.Value),
		true,
		reading.UptimeMs/1000,
		recordedAt,
		configVersion,
	); err != nil {
		return err
	}

	h.afterReading(ctx, info, recordedAt)

	var cvLog any = "none"
	if configVersion != nil {
		cvLog = *configVersion
	}
	h.logger.Debug("reading written",
		"device_id", deviceID,
		"sensor", sensorName,
		"value", reading.Value,
		"uptime_s", reading.UptimeMs/1000,
		"config_version", cvLog,
	)
	return nil
}

// handleConfigPush records a DeviceConfig push observed on the broker.
func (h *MessageHandler) handleConfigPush(ctx context.Context, deviceID string, body []byte) error {
	var cfg configpb.DeviceConfig
	if err := proto.Unmarshal(body, &cfg); err != nil {
		return &rmq.PermanentError{Err: fmt.Errorf("unmarshal DeviceConfig: %w", err)}
	}

	if cfg.Version > 1<<63-1 {
		return &rmq.PermanentError{Err: fmt.Errorf("DeviceConfig.version %d overflows int64", cfg.Version)}
	}

	configJSON, err := protojson.Marshal(&cfg)
	if err != nil {
		return &rmq.PermanentError{Err: fmt.Errorf("protojson DeviceConfig: %w", err)}
	}

	boardID, err := h.repo.UpsertBoard(ctx, deviceID)
	if err != nil {
		return err
	}
	if err := h.repo.UpsertDeviceConfig(ctx, boardID, int64(cfg.Version), configJSON); err != nil {
		return err
	}
	h.logger.Info("device_config recorded", "device_id", deviceID, "version", cfg.Version)
	return nil
}

// handleConfigAck records the device's ack for a config push and, on
// acceptance, updates the config version cache.
//
// NFR4/M3: the ack is never a placement write. SensorConfig.region_id stays
// present on the wire (the device ignores it), but no region value carried
// by a pushed or acked config ever creates or closes a sensor_region_history
// row or touches sensor.region_id -- leaflab-api's PlaceSensor is the sole
// placement writer, so a placement change takes effect for subsequent
// readings without any device round trip.
func (h *MessageHandler) handleConfigAck(ctx context.Context, deviceID string, body []byte) error {
	var ack configpb.DeviceConfigAck
	if err := proto.Unmarshal(body, &ack); err != nil {
		return &rmq.PermanentError{Err: fmt.Errorf("unmarshal DeviceConfigAck: %w", err)}
	}
	if ack.AppliedVersion > 1<<63-1 {
		return &rmq.PermanentError{Err: fmt.Errorf("DeviceConfigAck.applied_version %d overflows int64", ack.AppliedVersion)}
	}
	boardID, err := h.repo.UpsertBoard(ctx, deviceID)
	if err != nil {
		return err
	}
	if err := h.repo.AckDeviceConfig(ctx, boardID, int64(ack.AppliedVersion), ack.Accepted, ack.Reason); err != nil {
		return err
	}
	if ack.Accepted || ack.Reason != desiredstate.StaleVersion {
		h.publishBoardEvent(ctx, boardID, sensorchange.EventChangeStatus)
	}
	if ack.Accepted {
		h.cache.SetConfigVersion(deviceID, int64(ack.AppliedVersion))
		h.logger.Info("device_config acked", "device_id", deviceID, "version", ack.AppliedVersion)
	} else {
		h.logger.Warn("device rejected config",
			"device_id", deviceID,
			"version", ack.AppliedVersion,
			"reason", ack.Reason)
		if ack.Reason == desiredstate.StaleVersion {
			return h.reissueStaleConfig(ctx, deviceID, boardID, int64(ack.AppliedVersion))
		}
	}
	return nil
}

// sensorTypeName converts a proto SensorType to the DB name.
func sensorTypeName(t firmwarepb.SensorType) string {
	raw := t.String()
	name, _ := strings.CutPrefix(raw, "SENSOR_TYPE_")
	return strings.ToLower(name)
}
