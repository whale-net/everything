package main

// Helpers shared by the unit and integration tests of sensor change refusals.

import (
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/status"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	refusalTemp  = firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE
	refusalSHT3x = configpb.ChipType_CHIP_TYPE_SHT3X
)

func refusalNew(name string) *pb.ChipSensorName {
	return &pb.ChipSensorName{Name: name, SensorType: refusalTemp}
}

func refusalReasonOf(err error) string {
	for _, d := range status.Convert(err).Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok && info.Domain == refusalDomain {
			return info.Reason
		}
	}
	return ""
}
