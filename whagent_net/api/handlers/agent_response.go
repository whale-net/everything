package handlers

import (
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// validateAgentResponseSettings rejects an invalid response contract before
// any definition row is written. The violation's path and reason are
// preserved so an operator can point at the exact offending node.
func validateAgentResponseSettings(settings *pb.ResponseSettings) error {
	if settings == nil {
		return nil
	}
	if err := responsecontract.ValidateSettings(settings); err != nil {
		return status.Errorf(codes.InvalidArgument, "response_settings: %v", err)
	}
	return nil
}

// agentResponseSettingsToProto returns the settings carried by a definition
// row, leaving absence as nil so legacy rows stay unset on the wire.
func agentResponseSettingsToProto(settings *pb.ResponseSettings) *pb.ResponseSettings {
	if settings == nil || (settings.Schema == nil && settings.AttemptLimit == nil) {
		return nil
	}
	return settings
}
