//go:build integration

package main

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/whale-net/everything/tools/app_registry/events"
)

// The stored history decides what is promoted: ever promoted here, up to the
// current build.
func TestFirmwarePromotions_Integration(t *testing.T) {
	ctx := context.Background()
	repo := NewRepository(newLeafLabTestPool(t))
	var releases []FirmwareReleaseRow
	for _, build := range []int64{4, 5, 6, 7} {
		row, err := repo.InsertFirmwareRelease(ctx, releaseTestInput(build, "esp32"))
		require.NoError(t, err)
		releases = append(releases, row)
	}
	builds := func() (out []int64) {
		rows, err := repo.ListPublishedFirmwareReleases(ctx, "esp32", true)
		require.NoError(t, err)
		for _, r := range rows {
			out = append(out, r.BuildNumber)
		}
		return out
	}
	at := time.Now().Truncate(time.Second)
	promotion := func(id string, release int, current bool) firmwarePromotion {
		p := firmwarePromotion{PromotionID: id, ArtifactID: releases[release].RegistryArtifactID,
			BuildNumber: releases[release].BuildNumber, ValidFrom: at}
		if !current {
			p.ValidTo = &at
		}
		return p
	}
	replace := func(p ...firmwarePromotion) { require.NoError(t, repo.ReplaceFirmwarePromotions(ctx, p)) }

	assert.Empty(t, builds(), "never read")
	replace(promotion("a", 0, false), promotion("b", 2, true))
	assert.Equal(t, []int64{6, 4}, builds(), "5 was never promoted, 7 is newer")
	// Rolled back within the same second: the open row is the current one.
	replace(promotion("a", 0, false), promotion("b", 2, false), promotion("c", 0, true))
	assert.Equal(t, []int64{4}, builds())
	ok, err := repo.IsFirmwareReleasePromoted(ctx, releases[2].ReleaseID)
	require.NoError(t, err)
	assert.False(t, ok)
	replace()
	assert.Empty(t, builds())
}

// Events reach the listener using only the broker permissions deployed for
// leaflab-api on App Registry's vhost.
func TestListenForPromotions_LeastPrivilege_Integration(t *testing.T) {
	ctx := context.Background()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "rabbitmq:4.4",
			ExposedPorts: []string{"5672/tcp"},
			WaitingFor:   wait.ForListeningPort("5672/tcp").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Terminate(ctx) })
	ctl := func(args ...string) {
		code, _, err := c.Exec(ctx, append([]string{"rabbitmqctl"}, args...))
		require.NoError(t, err)
		require.Zero(t, code, strings.Join(args, " "))
	}
	ctl("await_startup")
	ctl("add_vhost", "registry")
	ctl("add_user", "admin", "pw")
	ctl("set_permissions", "-p", "registry", "admin", ".*", ".*", ".*")
	ctl("add_user", "leaflab", "pw")
	ctl("set_permissions", "-p", "registry", "leaflab",
		`^leaflab-dev-api\.promotions\..+$`, `^leaflab-dev-api\.promotions\..+$`,
		`^(leaflab-dev-api\.promotions\..+|app-registry\.htmxsse)$`)

	endpoint, err := c.PortEndpoint(ctx, "5672/tcp", "")
	require.NoError(t, err)
	conn, err := amqp.Dial("amqp://admin:pw@" + endpoint + "/registry")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	require.NoError(t, err)
	declare := func() {
		kind, durable, autoDelete, internal, noWait, args := events.DeclareArgs()
		require.NoError(t, ch.ExchangeDeclare(events.ExchangeName, kind, durable, autoDelete, internal, noWait, args))
	}
	// A topic permission needs its exchange to exist; it outlives the delete.
	declare()
	ctl("set_topic_permissions", "-p", "registry", "leaflab", events.ExchangeName, `^$`, `^promotion\.`)
	require.NoError(t, ch.ExchangeDelete(events.ExchangeName, false, false))

	var triggers atomic.Int64
	listenCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		listenForPromotions(listenCtx, "amqp://leaflab:pw@"+endpoint+"/registry", "leaflab-dev-api.promotions",
			func() { triggers.Add(1) }, slog.Default())
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })

	// App Registry declares its exchange after the listener is already trying.
	time.Sleep(time.Second)
	assert.Zero(t, triggers.Load())
	declare()

	require.Eventually(t, func() bool { return triggers.Load() == 1 }, 30*time.Second, 50*time.Millisecond, "subscribed")
	publish := func(key string) {
		require.NoError(t, ch.PublishWithContext(ctx, events.ExchangeName, key, false, false, amqp.Publishing{Body: []byte("{}")}))
	}
	publish(events.TopicForReleaseRun("run"))
	publish(events.TopicForPromotion("p1"))
	require.Eventually(t, func() bool { return triggers.Load() == 2 }, 10*time.Second, 20*time.Millisecond)
	time.Sleep(500 * time.Millisecond)
	assert.EqualValues(t, 2, triggers.Load(), "release-run events are not subscribed")
}
