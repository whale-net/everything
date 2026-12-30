package main

import (
	"context"
	"testing"
	"time"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/libs/go/rmq"
	"google.golang.org/protobuf/proto"
)

type reportRepo struct {
	convergenceRepo
	reports []FirmwareReportRow
}

func (r *reportRepo) InsertFirmwareReport(_ context.Context, _ int64, row FirmwareReportRow) error {
	r.reports = append(r.reports, row)
	return nil
}

func (r *reportRepo) GetLatestSentConfig(_ context.Context, _ int64) (*SentConfig, error) {
	for _, cfg := range r.lastAccepted {
		return &SentConfig{Config: cfg, Accepted: true, Acked: true}, nil
	}
	return nil, nil
}

func sendReport(t *testing.T, h *MessageHandler, deviceID string, rep *firmwarepb.FirmwareReport) {
	t.Helper()
	body, err := proto.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Handle(context.Background(), rmq.Message{RoutingKey: "leaflab." + deviceID + ".firmware.report", Body: body}); err != nil {
		t.Fatal(err)
	}
}

func TestFirmwareReport_IngestAndLoginKind(t *testing.T) {
	repo := &reportRepo{}
	pub := &fakePublisher{}
	h := newTestHandlerWithPublisher(repo, pub)

	sendReport(t, h, "leaflab-a", &firmwarepb.FirmwareReport{
		RunningBuild: 7, HardwareTarget: "esp32", DevOta: true,
		LastUpdateResult: firmwarepb.UpdateResult_UPDATE_RESULT_REJECTED, UpdateReason: "bad sig",
		MqttUsername: "leaflab-a",
	})
	sendReport(t, h, "leaflab-b", &firmwarepb.FirmwareReport{MqttUsername: "rabbit"})

	if len(repo.reports) != 2 {
		t.Fatalf("want 2 rows, got %d", len(repo.reports))
	}
	a := repo.reports[0]
	if a.LoginKind != "own" || a.RunningBuild != 7 || !a.DevOTA || a.LastUpdateResult != "rejected" || a.LastUpdateReason != "bad sig" {
		t.Errorf("unexpected row: %+v", a)
	}
	if repo.reports[1].LoginKind != "shared" {
		t.Errorf("want shared, got %q", repo.reports[1].LoginKind)
	}
	if a.ConnectedAt.IsZero() || time.Since(a.ConnectedAt) > time.Minute {
		t.Errorf("connect time not set: %v", a.ConnectedAt)
	}
}

func TestFirmwareReport_ResendsLastAcceptedConfig(t *testing.T) {
	cfg := &configpb.DeviceConfig{DeviceId: "leaflab-a", Version: 3}
	cases := []struct {
		name       string
		hash       []byte
		wantResend bool
	}{
		{"no config", nil, true},
		{"different config", configcompose.ConfigHash(&configpb.DeviceConfig{DeviceId: "leaflab-a", Version: 2}), true},
		{"matching config", configcompose.ConfigHash(cfg), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &reportRepo{convergenceRepo: convergenceRepo{lastAccepted: map[string]*configpb.DeviceConfig{"leaflab-a": cfg}}}
			pub := &fakePublisher{}
			h := newTestHandlerWithPublisher(repo, pub)
			sendReport(t, h, "leaflab-a", &firmwarepb.FirmwareReport{ConfigHash: tc.hash})
			if got := len(pub.published); (got == 1) != tc.wantResend || got > 1 {
				t.Fatalf("resend=%v, published %d", tc.wantResend, got)
			}
			if tc.wantResend {
				m := pub.published[0]
				if m.routingKey != "leaflab.leaflab-a.config" {
					t.Errorf("routing key %q", m.routingKey)
				}
				var got configpb.DeviceConfig
				if err := proto.Unmarshal(m.body.([]byte), &got); err != nil || got.Version != 3 {
					t.Errorf("resent config wrong: %v %v", &got, err)
				}
			}
		})
	}
}

func TestFirmwareReport_NoAcceptedConfigNoResend(t *testing.T) {
	repo := &reportRepo{}
	pub := &fakePublisher{}
	h := newTestHandlerWithPublisher(repo, pub)
	sendReport(t, h, "leaflab-a", &firmwarepb.FirmwareReport{})
	if len(pub.published) != 0 {
		t.Fatalf("unexpected publish")
	}
}
