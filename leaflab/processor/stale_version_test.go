package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"google.golang.org/protobuf/proto"
)

func (s *stubRepo) StaleRejections(_ context.Context, _, _ int64, _ time.Duration) (int, bool, error) {
	return 0, false, nil
}

func (s *stubRepo) InsertReissuedConfig(_ context.Context, _, _, _ int64, _ []byte) (int64, error) {
	return 0, nil
}

type staleRepo struct {
	*convergenceRepo
	count  int
	newest bool
	floors []int64
}

func (r *staleRepo) StaleRejections(_ context.Context, _, _ int64, _ time.Duration) (int, bool, error) {
	return r.count, r.newest, nil
}

func (r *staleRepo) InsertReissuedConfig(_ context.Context, _, _, floor int64, _ []byte) (int64, error) {
	r.floors = append(r.floors, floor)
	return floor, nil
}

func TestStaleVersionAck_Reissue(t *testing.T) {
	const rejected = 500
	for _, tc := range []struct {
		name      string
		reason    string
		count     int
		newest    bool
		wantFloor int64 // 0: nothing is published
	}{
		{"first rejection", "stale_version", 1, true, rejected + time.Minute.Milliseconds()},
		{"previously accepted version", "stale_version", 0, true, rejected + time.Minute.Milliseconds()},
		{"jumps escalate", "stale_version", 3, true, rejected + (24 * time.Hour).Milliseconds()},
		{"last allowed", "stale_version", len(staleVersionSteps), true, rejected + staleVersionSteps[len(staleVersionSteps)-1].Milliseconds()},
		{"past the cap", "stale_version", len(staleVersionSteps) + 1, true, 0},
		{"newer version pending", "stale_version", 1, false, 0},
		{"other rejection", "duplicate_sensor_name", 1, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &staleRepo{convergenceRepo: newConvergenceRepo(1, 1, 1), count: tc.count, newest: tc.newest}
			pub := &autoPublishRecorder{}
			h := NewMessageHandler(slog.Default(), repo, NewSensorCache(), pub)
			body, err := proto.Marshal(&configpb.DeviceConfigAck{AppliedVersion: rejected, Reason: tc.reason})
			require.NoError(t, err)

			require.NoError(t, h.handleConfigAck(context.Background(), "leaflab-a", body))

			if tc.wantFloor == 0 {
				assert.Empty(t, pub.sent)
				return
			}
			require.Len(t, pub.sent, 1)
			assert.Equal(t, uint64(tc.wantFloor), pub.sent[0].Version)
		})
	}
}

type autoPublishRecorder struct{ sent []*configpb.DeviceConfig }

func (p *autoPublishRecorder) Publish(_ context.Context, _, _ string, body interface{}) error {
	cfg := &configpb.DeviceConfig{}
	if err := proto.Unmarshal(body.([]byte), cfg); err != nil {
		return err
	}
	p.sent = append(p.sent, cfg)
	return nil
}
