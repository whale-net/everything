package main

import (
	"context"
	"fmt"
	"strings"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"google.golang.org/protobuf/encoding/protojson"
)

// correctiveConfigExchange is the AMQP exchange the corrective push is
// published to -- the same exchange leaflab/api/server.go's PushDeviceConfig
// uses (mqttExchange there).
const correctiveConfigExchange = "amq.topic"

// maxCorrectivePushAttempts is NFR4's sequential/reconnect-storm guard
// bound: leaflab-processor stops auto-issuing corrective pushes for a
// sensor after this many acked-but-unconverged reconnect-triggered
// round trips.
const maxCorrectivePushAttempts = 3

// converge composes and publishes a corrective DeviceConfig for a single
// sensor whose device-reported name (handleManifest's drift detection, FR9)
// differs from the database's current name for that sensor. The composed
// sensor list comes from leaflab/configcompose.Compose, the same composer
// leaflab/api's PushDeviceConfig uses.
//
// paired is the version just sent for the same connect's firmware report, or 0.
// It returns the version sent, or 0.
//
// Both of NFR4's storm guards are enforced here, in order, before any
// composition/publish work happens:
//
//  1. Concurrent guard: if a corrective push for this sensor is already
//     outstanding (issued, not yet acked), do not issue a second one.
//  2. Sequential/reconnect-storm guard: attempts counts reconnect-triggered
//     corrective pushes already issued for this sensor that failed to
//     converge (the device acked accepted=true each time -- clearing the
//     outstanding marker -- but its next manifest still reported the stale
//     name, meaning it never persisted the correction to NVS). At
//     maxCorrectivePushAttempts, stop auto-issuing and log ERROR (giving
//     up, per AGENTS.md § Logging Levels); the first two detections of an
//     unconverged prior attempt log WARNING instead (the system retried to
//     keep going). Both counters live in Postgres (GetCorrectivePushState),
//     never in-memory -- see #1772 §6 / NFR4 "Counter persistence".
func (h *MessageHandler) converge(ctx context.Context, deviceID string, boardID, sensorID int64, reported *firmwarepb.SensorDescriptor, paired uint64) (uint64, error) {
	attempts, outstandingVersion, err := h.repo.GetCorrectivePushState(ctx, sensorID)
	if err != nil {
		return 0, fmt.Errorf("get corrective push state for sensor %d: %w", sensorID, err)
	}

	if outstandingVersion != nil {
		// Concurrent guard: a corrective push for this sensor is already in
		// flight. The next manifest after it acks will re-evaluate drift
		// (and, if still drifted, the sequential guard below) on its own.
		h.logger.Info("corrective push already outstanding for sensor, not issuing another",
			"device_id", deviceID, "sensor_id", sensorID, "outstanding_version", *outstandingVersion)
		return 0, nil
	}

	if attempts >= maxCorrectivePushAttempts {
		h.logger.Error("giving up on corrective push convergence: device is not persisting the correction",
			"device_id", deviceID, "sensor_id", sensorID, "attempts", attempts)
		return 0, nil
	}

	input, err := h.composeInput(ctx, deviceID, boardID)
	if err != nil {
		return 0, err
	}
	cfgProto := &configpb.DeviceConfig{DeviceId: deviceID, Sensors: configcompose.Compose(input)}
	// The stored name can trail the board, as after a wiped board is sent the
	// wanted config again: a board reporting the wanted name needs nothing.
	if wantsReportedName(cfgProto.Sensors, reported) {
		return 0, nil
	}

	// The board publishes its manifest before its ack: a config already on its
	// way with the same content needs no second version.
	latest, err := h.repo.GetLatestSentConfig(ctx, boardID)
	if err != nil {
		return 0, err
	}
	if latest != nil && (!latest.Acked || latest.Config.Version == paired) &&
		configcompose.SameSensors(cfgProto.Sensors, latest.Config.Sensors) {
		h.logger.Info("corrective config already in flight",
			"device_id", deviceID, "sensor_id", sensorID, "version", latest.Config.Version)
		return 0, nil
	}
	if attempts > 0 {
		h.logger.Warn("prior corrective push did not converge, retrying",
			"device_id", deviceID, "sensor_id", sensorID, "attempts", attempts)
	}
	if err := h.publishCorrectiveConfig(ctx, deviceID, boardID, sensorID, cfgProto); err != nil {
		return 0, err
	}
	return cfgProto.Version, nil
}

// wantsReportedName reports whether sensors names the reported wiring as the
// board does.
func wantsReportedName(sensors []*configpb.SensorConfig, reported *firmwarepb.SensorDescriptor) bool {
	at := &configpb.SensorConfig{I2CAddress: reported.GetI2CAddress(), SensorType: reported.GetType()}
	if reported.GetMuxAddress() > 0 {
		at.MuxPath = []*configpb.MuxHop{{MuxAddress: reported.GetMuxAddress(), MuxChannel: reported.GetMuxChannel()}}
	}
	for _, s := range sensors {
		if configcompose.HardwareKey(s) == configcompose.HardwareKey(at) {
			return s.GetName() == reported.GetName()
		}
	}
	return false
}

// composeInput loads what every automatic send composes from.
func (h *MessageHandler) composeInput(ctx context.Context, deviceID string, boardID int64) (configcompose.ComposeInput, error) {
	var in configcompose.ComposeInput
	var err error
	if in.Inventory, err = h.repo.ListSensorInventoryForBoard(ctx, boardID); err != nil {
		return in, fmt.Errorf("list sensor inventory for board %d: %w", boardID, err)
	}
	lastAccepted, err := h.repo.GetLatestAcceptedConfig(ctx, deviceID)
	if err != nil {
		return in, fmt.Errorf("get latest accepted config for %s: %w", deviceID, err)
	}
	in.LastAccepted = lastAccepted.GetSensors()
	if in.Changes, err = h.repo.ListOpenChanges(ctx, boardID); err != nil {
		return in, err
	}
	if in.Holds, err = h.repo.ListHoldStates(ctx, boardID); err != nil {
		return in, err
	}
	return in, nil
}

// publishCorrectiveConfig marshals and publishes a composed corrective
// DeviceConfig, after atomically recording it via
// InsertCorrectiveConfigNextVersion (which also increments
// sensor.corrective_push_attempts and sets
// sensor.corrective_push_outstanding_version -- the NFR4 guard state
// converge's callers check next time). Routing key shape matches
// leaflab/api/server.go's PushDeviceConfig ("leaflab.<device_id>.config").
func (h *MessageHandler) publishCorrectiveConfig(ctx context.Context, deviceID string, boardID, sensorID int64, cfgProto *configpb.DeviceConfig) error {
	// configJSON (the device_config.config_json column) is protojson, same
	// as leaflab/api/repository.go's InsertDeviceConfigNextVersion stores;
	// the wire payload published below is binary proto, same as
	// leaflab/api/server.go's PushDeviceConfig.
	configJSON, err := protojson.Marshal(cfgProto)
	if err != nil {
		return fmt.Errorf("marshal corrective config for %s: %w", deviceID, err)
	}

	version, err := h.repo.InsertCorrectiveConfigNextVersion(ctx, boardID, sensorID, configJSON)
	if err != nil {
		return fmt.Errorf("record corrective config push for board %d: %w", boardID, err)
	}

	cfgProto.Version = uint64(version)
	if err := h.publishConfig(ctx, deviceID, cfgProto); err != nil {
		return err
	}

	h.logger.Info("corrective config pushed",
		"device_id", deviceID,
		"sensor_id", sensorID,
		"version", version,
		"sensors", len(cfgProto.GetSensors()),
	)
	return nil
}

func (h *MessageHandler) publishConfig(ctx context.Context, deviceID string, cfg *configpb.DeviceConfig) error {
	wire, err := configcompose.EncodeForBoard(cfg)
	if err != nil {
		return fmt.Errorf("encode config for %s: %w", deviceID, err)
	}
	routingKey := fmt.Sprintf("leaflab.%s.config", strings.ReplaceAll(deviceID, "/", "."))
	if err := h.publisher.Publish(ctx, correctiveConfigExchange, routingKey, wire); err != nil {
		return fmt.Errorf("publish config for %s: %w", deviceID, err)
	}
	return nil
}
