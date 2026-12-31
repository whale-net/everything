package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/whale-net/everything/manmanv2/api/repository"
	"github.com/whale-net/everything/manmanv2/host/rmq"
)

type statusRecordingServers struct {
	repository.ServerRepository
	statuses []string
}

func (s *statusRecordingServers) UpdateStatusAndLastSeen(_ context.Context, _ int64, status string, _ time.Time) error {
	s.statuses = append(s.statuses, status)
	return nil
}

type recordingPublisher struct {
	Publisher
	keys []string
}

func (p *recordingPublisher) PublishExternal(_ context.Context, routingKey string, _ interface{}) error {
	p.keys = append(p.keys, routingKey)
	return nil
}

// Workshop cache events share the status.host.# binding but carry no status.
func TestHostStatusHandler_WorkshopCacheEventLeavesServerStatusAlone(t *testing.T) {
	servers := &statusRecordingServers{}
	publisher := &recordingPublisher{}
	registry := NewHandlerRegistry(nil, slog.Default())
	registry.Register("status.host.#", NewHostStatusHandler(&repository.Repository{Servers: servers}, publisher, slog.Default()))

	route := func(key string, msg any) {
		body, err := json.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.Route(context.Background(), key, body); err != nil {
			t.Fatalf("route %s: %v", key, err)
		}
	}
	route("status.host.7.workshop.cache", rmq.WorkshopCacheStatusUpdate{ServerID: 7, Event: "refreshed"})
	if len(servers.statuses) != 0 || len(publisher.keys) != 0 {
		t.Errorf("cache event: status writes = %q, published = %q, want none", servers.statuses, publisher.keys)
	}

	route("status.host.7", rmq.HostStatusUpdate{ServerID: 7, Status: "online"})
	if len(servers.statuses) != 1 || servers.statuses[0] != "online" {
		t.Errorf("host status: writes = %q, want [online]", servers.statuses)
	}
}
