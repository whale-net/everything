package main

import (
	"context"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
	"github.com/whale-net/everything/leaflab/sensorchange"
)

// AddSensorChip records one sensor per named measurement and sends the board its
// whole composed config.
func (s *LeafLabAPIServer) AddSensorChip(ctx context.Context, req *pb.AddSensorChipRequest) (*pb.AddSensorChipResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	if err := s.authorizeSensorChange(ctx, req.BoardId); err != nil {
		return nil, err
	}
	defer s.lockBoardWrite(req.BoardId)()
	// Names are stored as the UI's add form sends them.
	for _, sensor := range req.Sensors {
		sensor.Name = strings.TrimSpace(sensor.GetName())
	}
	sub, err := addChipSubmission(req)
	if err != nil {
		return nil, err
	}
	deviceID, in, err := s.boardComposeInput(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}
	consent, err := ValidateSensorChange(in, sub)
	if err != nil {
		return nil, err
	}
	chip, err := s.addableChip(ctx, req)
	if err != nil {
		return nil, err
	}

	record := sensorchange.Submission{
		BoardID: req.BoardId, Kind: sensorchange.KindAdd, ChipType: req.ChipType, I2CAddress: req.I2CAddress,
	}
	if req.Mux != nil {
		record.MuxPath = []*configpb.MuxHop{req.Mux}
	}
	for _, sensor := range req.Sensors {
		record.Sensors = append(record.Sensors, changeSensor(nil, sensor.GetSensorType(), sensor.GetName()))
	}
	changeID, err := s.submitSensorChange(ctx, deviceID, consent, sensorChangeWrite{Submission: record, ChipName: chip})
	if err != nil {
		return nil, err
	}
	recs, err := s.writeSensorChangeRecords(ctx, req.BoardId, in, consent)
	if err != nil {
		return nil, err
	}
	if err := s.recordBoardChanges(ctx, recs...); err != nil {
		return nil, err
	}
	return &pb.AddSensorChipResponse{ChangeId: changeID}, nil
}

// RewireChip moves every sensor on a chip to its new address and position.
func (s *LeafLabAPIServer) RewireChip(ctx context.Context, req *pb.RewireChipRequest) (*pb.RewireChipResponse, error) {
	if err := s.refuseSupportCall(ctx); err != nil {
		return nil, err
	}
	boardID, ok, err := s.repo.GetBoardIDForSensor(ctx, req.SensorId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "sensor lookup: %v", err)
	}
	if !ok {
		return nil, status.Errorf(codes.NotFound, "sensor %d not found", req.SensorId)
	}
	if err := s.authorizeSensorChange(ctx, boardID); err != nil {
		return nil, err
	}
	defer s.lockBoardWrite(boardID)()
	deviceID, in, err := s.boardComposeInput(ctx, boardID)
	if err != nil {
		return nil, err
	}
	sub, err := rewireSubmission(in, req)
	if err != nil {
		return nil, err
	}
	sensors, target, err := chipSensors(in, req.SensorId)
	if err != nil {
		return nil, err
	}
	replaced := replacedAdds(in, sensors)
	consent, err := ValidateSensorChange(withoutChanges(in, replaced), sub)
	if err != nil {
		return nil, err
	}
	chip, err := s.chipName(ctx, target.GetChipType())
	if err != nil {
		return nil, err
	}

	record := sensorchange.Submission{
		BoardID: boardID, Kind: sensorchange.KindRewire, ChipType: target.GetChipType(), I2CAddress: req.I2CAddress,
	}
	if req.Mux != nil {
		record.MuxPath = []*configpb.MuxHop{req.Mux}
	}
	for _, sensor := range sensors {
		var id *int64
		if sensor.SensorID != 0 {
			id = &sensor.SensorID
		}
		record.Sensors = append(record.Sensors, changeSensor(id, sensor.Config.GetSensorType(), sensor.Config.GetName()))
	}
	changeID, err := s.submitSensorChange(ctx, deviceID, consent,
		sensorChangeWrite{Submission: record, ChipName: chip, SupersedeChangeIDs: replaced})
	if err != nil {
		return nil, err
	}
	recs, err := s.writeSensorChangeRecords(ctx, boardID, in, consent)
	if err != nil {
		return nil, err
	}
	if err := s.recordBoardChanges(ctx, recs...); err != nil {
		return nil, err
	}
	return &pb.RewireChipResponse{ChangeId: changeID}, nil
}

// GetSensorChange returns one submitted change and where it stands. A change
// the caller cannot see is NotFound, the same as an unknown id.
func (s *LeafLabAPIServer) GetSensorChange(ctx context.Context, req *pb.GetSensorChangeRequest) (*pb.GetSensorChangeResponse, error) {
	notFound := status.Errorf(codes.NotFound, "sensor change %d not found", req.ChangeId)
	rec, found, err := s.repo.GetSensorChange(ctx, req.ChangeId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get sensor change: %v", err)
	}
	if !found {
		return nil, notFound
	}
	v, hidden, err := s.callerBoardReadWindow(ctx, rec.BoardID)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, notFound
	}
	visible, ok := changeInWindow(rec, *v, hidden)
	if !ok {
		return nil, notFound
	}
	supportReq, supportActive, err := s.resolveSupportForRequest(ctx)
	if err != nil {
		return nil, err
	}
	if supportActive {
		views := make([]supportView, 0, 1+len(visible.Sensors))
		bv, err := s.supportBoardView(ctx, rec.BoardID)
		if err != nil {
			return nil, err
		}
		views = append(views, bv)
		for _, sensor := range visible.Sensors {
			if sensor.SensorID != nil {
				views = append(views, s.supportSensorView(ctx, *sensor.SensorID, sensor.Name))
			}
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	return &pb.GetSensorChangeResponse{Change: sensorChangeProto(visible, time.Now())}, nil
}

// ListSensorChanges returns a board's submitted changes, newest first, from
// the start of the caller's ownership of the board.
func (s *LeafLabAPIServer) ListSensorChanges(ctx context.Context, req *pb.ListSensorChangesRequest) (*pb.ListSensorChangesResponse, error) {
	v, err := s.visibleBoard(ctx, req.BoardId)
	if err != nil {
		return nil, err
	}
	if !v.OwnerViews() {
		return nil, status.Errorf(codes.NotFound, "board %d not found", req.BoardId)
	}
	hidden, err := s.hiddenSensorIDsForCaller(ctx)
	if err != nil {
		return nil, err
	}
	records, err := s.repo.ListSensorChanges(ctx, req.BoardId)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list sensor changes: %v", err)
	}
	resp := &pb.ListSensorChangesResponse{}
	now := time.Now()
	for _, rec := range records {
		visible, ok := changeInWindow(rec, v, hidden)
		if !ok {
			continue
		}
		resp.Changes = append(resp.Changes, sensorChangeProto(visible, now))
	}
	supportReq, supportActive, err := s.resolveSupportForRequest(ctx)
	if err != nil {
		return nil, err
	}
	if supportActive {
		views := make([]supportView, 0, 1+len(resp.Changes))
		bv, err := s.supportBoardView(ctx, req.BoardId)
		if err != nil {
			return nil, err
		}
		views = append(views, bv)
		for _, change := range resp.Changes {
			for _, sensor := range change.Sensors {
				if sensor.GetSensorId() != 0 {
					views = append(views, s.supportSensorView(ctx, sensor.GetSensorId(), sensor.GetName()))
				}
			}
		}
		if err := s.recordSupportViews(ctx, supportReq, views...); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// changeInWindow returns rec as the caller may read it. ok is false when the
// change was submitted before the caller's history window. Otherwise sensors
// the caller cannot see are dropped and a last-heard time from before the
// window reads as never heard.
func changeInWindow(rec sensorchange.Record, v VisibleBoard, hidden map[int64]bool) (sensorchange.Record, bool) {
	if !v.Sees(rec.SubmittedAt) {
		return sensorchange.Record{}, false
	}
	rec.BoardLastHeardAt = historyWindowTime(v, rec.BoardLastHeardAt)
	kept := rec.Sensors[:0:0]
	for _, sensor := range rec.Sensors {
		if sensor.SensorID != nil && hidden[*sensor.SensorID] {
			continue
		}
		kept = append(kept, sensor)
	}
	rec.Sensors = kept
	return rec, true
}

// callerBoardReadWindow returns the caller's window on boardID and the sensors
// hidden from them. A nil VisibleBoard means the board is not visible.
func (s *LeafLabAPIServer) callerBoardReadWindow(ctx context.Context, boardID int64) (*VisibleBoard, map[int64]bool, error) {
	v, err := s.visibleBoard(ctx, boardID)
	if status.Code(err) == codes.NotFound {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !v.OwnerViews() {
		return nil, nil, nil
	}
	hidden, err := s.hiddenSensorIDsForCaller(ctx)
	if err != nil {
		return nil, nil, err
	}
	return &v, hidden, nil
}

// hiddenSensorIDsForCaller returns the sensors the caller may not see because
// they were retired before the caller's ownership began.
func (s *LeafLabAPIServer) hiddenSensorIDsForCaller(ctx context.Context) (map[int64]bool, error) {
	readerID, err := s.callerUserIDForRead(ctx)
	if err != nil {
		return nil, err
	}
	hidden, err := s.repo.HiddenSensorIDs(ctx, readerID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list hidden sensors: %v", err)
	}
	return hidden, nil
}

var sensorChangeStatuses = map[sensorchange.Status]pb.SensorChangeStatus{
	sensorchange.StatusWaiting:              pb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING,
	sensorchange.StatusRejected:             pb.SensorChangeStatus_SENSOR_CHANGE_STATUS_REJECTED,
	sensorchange.StatusAcceptedNotReported:  pb.SensorChangeStatus_SENSOR_CHANGE_STATUS_ACCEPTED_NOT_REPORTED,
	sensorchange.StatusConfiguredNoReadings: pb.SensorChangeStatus_SENSOR_CHANGE_STATUS_CONFIGURED_NO_READINGS,
	sensorchange.StatusLive:                 pb.SensorChangeStatus_SENSOR_CHANGE_STATUS_LIVE,
}

var sensorChangeKinds = map[sensorchange.Kind]pb.SensorChangeKind{
	sensorchange.KindAdd:    pb.SensorChangeKind_SENSOR_CHANGE_KIND_ADD,
	sensorchange.KindRewire: pb.SensorChangeKind_SENSOR_CHANGE_KIND_REWIRE,
}

func sensorChangeProto(rec sensorchange.Record, now time.Time) *pb.SensorChange {
	out := &pb.SensorChange{
		ChangeId: rec.ChangeID, BoardId: rec.BoardID, Kind: sensorChangeKinds[rec.Kind],
		ChipType: rec.ChipType, I2CAddress: rec.I2CAddress,
		SubmittedAt:  timestamppb.New(rec.SubmittedAt),
		Status:       sensorChangeStatuses[rec.Status()],
		BoardOffline: !boardOnline(rec.BoardLastHeardAt, now),
		Superseded:   rec.Superseded,
	}
	if len(rec.MuxPath) > 0 {
		out.Mux = rec.MuxPath[0]
	}
	if rec.Status() == sensorchange.StatusRejected {
		out.RejectionReason = rec.AnswerReason
	}
	for _, sensor := range rec.Sensors {
		out.Sensors = append(out.Sensors, &pb.ChangeSensor{
			SensorId: sensor.SensorID, SensorType: sensor.SensorType, Name: sensor.Name,
		})
	}
	return out
}

// ListChipTypes returns the chips that can be added to a board.
func (s *LeafLabAPIServer) ListChipTypes(ctx context.Context, _ *pb.ListChipTypesRequest) (*pb.ListChipTypesResponse, error) {
	if _, isClaim := claimCallerFromContext(ctx); isClaim {
		if _, err := s.callerUserIDForRead(ctx); err != nil {
			return nil, err
		}
	}
	chips, err := s.repo.ListChipTypes(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list chip types: %v", err)
	}
	resp := &pb.ListChipTypesResponse{}
	for _, c := range chips {
		chipType := configcompose.ChipTypeFromName(c.Name)
		if chipType == 0 {
			continue // no board can be told to drive it
		}
		info := &pb.ChipTypeInfo{ChipType: chipType, Name: c.Name, Description: c.Description}
		for _, m := range c.Measurements {
			info.Measurements = append(info.Measurements, &pb.ChipMeasurement{
				SensorType: desiredstate.SensorTypeFromName(m.TypeName), Name: m.TypeName, Unit: m.Unit,
			})
		}
		for _, a := range c.Addresses {
			info.Addresses = append(info.Addresses, &pb.ChipAddress{
				I2CAddress: a.I2CAddress, IsDefault: a.IsDefault, AddrConfig: a.AddrConfig,
			})
		}
		resp.ChipTypes = append(resp.ChipTypes, info)
	}
	return resp, nil
}

// addableChip returns the catalog name of the requested chip, refusing a
// measurement it does not provide.
func (s *LeafLabAPIServer) addableChip(ctx context.Context, req *pb.AddSensorChipRequest) (string, error) {
	resp, err := s.ListChipTypes(ctx, &pb.ListChipTypesRequest{})
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(resp.ChipTypes, func(c *pb.ChipTypeInfo) bool { return c.ChipType == req.ChipType })
	if i < 0 {
		return "", invalid(RefusalInvalidArgument, "chip type %s cannot be added", req.ChipType)
	}
	chip := resp.ChipTypes[i]
	for _, sensor := range req.Sensors {
		if !slices.ContainsFunc(chip.Measurements, func(m *pb.ChipMeasurement) bool {
			return m.SensorType == sensor.GetSensorType()
		}) {
			return "", invalid(RefusalInvalidArgument, "sensor %q: %s does not measure %s",
				sensor.GetName(), chip.Name, sensor.GetSensorType())
		}
	}
	return chip.Name, nil
}

// chipName is the catalog name of a recorded chip type.
func (s *LeafLabAPIServer) chipName(ctx context.Context, chipType configpb.ChipType) (string, error) {
	chips, err := s.repo.ListChipTypes(ctx)
	if err != nil {
		return "", status.Errorf(codes.Internal, "list chip types: %v", err)
	}
	for _, c := range chips {
		if configcompose.ChipTypeFromName(c.Name) == chipType {
			return c.Name, nil
		}
	}
	return strings.TrimPrefix(chipType.String(), "CHIP_TYPE_"), nil
}

func changeSensor(id *int64, sensorType firmwarepb.SensorType, name string) sensorchange.Sensor {
	return sensorchange.Sensor{
		SensorID: id, SensorType: sensorType, Name: name,
		TypeName: strings.ToLower(strings.TrimPrefix(sensorType.String(), "SENSOR_TYPE_")),
	}
}

// submitSensorChange saves a validated change and sends the board its config.
// A change the broker does not take is still accepted: leaflab-processor sends
// it again.
func (s *LeafLabAPIServer) submitSensorChange(ctx context.Context, deviceID string, consent configcompose.Consent, write sensorChangeWrite) (int64, error) {
	userID, err := s.callerUserID(ctx)
	if err != nil {
		return 0, err
	}
	write.Submission.SubmittedByUserID = userID
	if id, ok := credentialIDFromContext(ctx); ok {
		write.Submission.CredentialID = &id
	}

	cfg := &configpb.DeviceConfig{DeviceId: deviceID, Sensors: configcompose.Compose(consent.Input)}
	write.ConfigJSON, err = protojson.Marshal(cfg)
	if err != nil {
		return 0, status.Errorf(codes.Internal, "protojson marshal: %v", err)
	}
	write.Changes = consent.Changes
	write.RetireSensorIDs = consent.RetireIDs()

	changeID, version, err := s.repo.SubmitSensorChange(ctx, write)
	if err != nil {
		return 0, status.Errorf(codes.Internal, "record sensor change: %v", err)
	}
	cfg.Version = uint64(version)
	if err := s.publishDeviceConfig(ctx, cfg); err != nil {
		s.logger.Warn("sensor change saved but not sent, will be sent again",
			"device_id", deviceID, "change_id", changeID, "version", version, "err", err)
		return changeID, nil
	}
	s.logger.Info("sensor change submitted", "device_id", deviceID, "change_id", changeID,
		"kind", write.Submission.Kind, "version", version, "retired_sensor_ids", write.RetireSensorIDs)
	return changeID, nil
}

func (s *LeafLabAPIServer) boardComposeInput(ctx context.Context, boardID int64) (string, configcompose.ComposeInput, error) {
	deviceID, err := s.repo.GetBoardDeviceID(ctx, boardID)
	if err != nil {
		return "", configcompose.ComposeInput{}, status.Errorf(codes.Internal, "get device for board: %v", err)
	}
	in, err := s.composeInput(ctx, boardID, deviceID)
	return deviceID, in, err
}
