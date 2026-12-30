package main

import (
	"errors"
	"fmt"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// apiError reports a leaflab-api refusal to the agent with the API's own code,
// reason and, when the change needs consent, the sensors it would retire.
func apiError(tool string, err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return fmt.Errorf("%s: %w", tool, err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s: %s", tool, st.Code(), st.Message())
	for _, detail := range st.Details() {
		switch d := detail.(type) {
		case *errdetails.ErrorInfo:
			fmt.Fprintf(&b, " (reason %s)", d.GetReason())
		case *leaflabapipb.RetireConsentRequired:
			b.WriteString("; to agree, resubmit with these in retire_sensor_ids:")
			for _, s := range d.GetSensors() {
				fmt.Fprintf(&b, " %d %q (needs its %s)", s.GetSensorId(), s.GetName(), s.GetNeed())
			}
		}
	}
	return errors.New(b.String())
}
