package workshop

import (
	"context"
	"testing"

	"github.com/whale-net/everything/libs/go/rmq"
)

// An undecodable status must not hold the order-preserving queue forever.
func TestWorkshopStatusHandler_UndecodableUpdateIsPermanent(t *testing.T) {
	err := (&WorkshopStatusHandler{}).handleStatusUpdate(context.Background(), rmq.Message{Body: []byte("{")})
	if !rmq.IsPermanentError(err) {
		t.Errorf("err = %v, want a permanent error", err)
	}
}
