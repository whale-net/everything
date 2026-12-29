package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/whale-net/everything/libs/go/rmq"
	"github.com/whale-net/everything/tools/app_registry/events"
)

const (
	// promotionEventsBinding matches every promotion event and no release-run one.
	promotionEventsBinding   = "promotion.*"
	promotionSyncRetryMin    = 15 * time.Second
	promotionReconnectMax    = time.Minute
	promotionSyncReadTimeout = 30 * time.Second
)

// firmwarePromotion is one row of an environment's promotion history.
type firmwarePromotion struct {
	PromotionID string
	ArtifactID  string
	BuildNumber int64
	ValidFrom   time.Time
	ValidTo     *time.Time // nil while current
}

// promotionReader reads the whole promotion history of the sensorboard
// firmware in one environment.
type promotionReader interface {
	ListFirmwarePromotions(ctx context.Context, environment string) ([]firmwarePromotion, error)
}

type promotionStore interface {
	ReplaceFirmwarePromotions(ctx context.Context, promotions []firmwarePromotion) error
}

// parseFirmwareBuild reads App Registry's b<N> firmware version.
func parseFirmwareBuild(version string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(version, "b"), 10, 64)
	if err != nil || !strings.HasPrefix(version, "b") || n <= 0 {
		return 0, fmt.Errorf("firmware version %q is not of the form b<N>", version)
	}
	return n, nil
}

// promotionSync keeps the stored promotion history equal to App Registry's. It
// re-reads when triggered and every interval; a failed read keeps the stored
// history and is retried with backoff.
type promotionSync struct {
	reader      promotionReader
	store       promotionStore
	environment string
	interval    time.Duration
	trigger     chan struct{}
	logger      *slog.Logger
}

func newPromotionSync(reader promotionReader, store promotionStore, environment string, interval time.Duration, logger *slog.Logger) *promotionSync {
	return &promotionSync{
		reader: reader, store: store, environment: environment, interval: interval,
		trigger: make(chan struct{}, 1), logger: logger,
	}
}

// Trigger asks for a re-read; triggers arriving before it starts coalesce.
func (p *promotionSync) Trigger() {
	select {
	case p.trigger <- struct{}{}:
	default:
	}
}

func (p *promotionSync) syncOnce(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, promotionSyncReadTimeout)
	defer cancel()
	promotions, err := p.reader.ListFirmwarePromotions(ctx, p.environment)
	if err != nil {
		return fmt.Errorf("read promotion history: %w", err)
	}
	if err := p.store.ReplaceFirmwarePromotions(ctx, promotions); err != nil {
		return fmt.Errorf("store promotion history: %w", err)
	}
	p.logger.Debug("firmware promotion history synced", "environment", p.environment, "promotions", len(promotions))
	return nil
}

// Run syncs until ctx ends.
func (p *promotionSync) Run(ctx context.Context) {
	retry := promotionSyncRetryMin
	for {
		wait := p.interval
		if err := p.syncOnce(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			p.logger.Error("firmware promotion sync failed; keeping the last history read", "environment", p.environment, "error", err)
			wait = min(retry, p.interval)
			retry = min(retry*2, p.interval)
		} else {
			retry = promotionSyncRetryMin
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-p.trigger:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// listenForPromotions calls trigger on every App Registry promotion event, and
// after each (re)subscribe to cover events missed meanwhile. The broker being
// unreachable only delays it.
func listenForPromotions(ctx context.Context, url, queuePrefix string, trigger func(), logger *slog.Logger) {
	delay := time.Second
	for ctx.Err() == nil {
		subscribed, err := consumePromotionEvents(ctx, url, queuePrefix, trigger)
		if ctx.Err() != nil {
			return
		}
		if subscribed {
			delay = time.Second
		}
		logger.Warn("App Registry event subscription lost, retrying", "retry_in", delay.String(), "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, promotionReconnectMax)
	}
}

// consumePromotionEvents runs one subscription until it breaks. The queue is
// private to this process and goes away with it. The exchange is App
// Registry's to declare, so binding fails until it exists.
func consumePromotionEvents(ctx context.Context, url, queuePrefix string, trigger func()) (bool, error) {
	conn, err := rmq.NewConnectionFromURL(url)
	if err != nil {
		return false, err
	}
	defer conn.Close() //nolint:errcheck
	ch, err := conn.Channel()
	if err != nil {
		return false, fmt.Errorf("open channel: %w", err)
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return false, err
	}
	queue, err := ch.QueueDeclare(queuePrefix+"."+hex.EncodeToString(suffix), false, true, true, false, nil)
	if err != nil {
		return false, fmt.Errorf("declare queue: %w", err)
	}
	if err := ch.QueueBind(queue.Name, promotionEventsBinding, events.ExchangeName, false, nil); err != nil {
		return false, fmt.Errorf("bind to %s: %w", events.ExchangeName, err)
	}
	deliveries, err := ch.Consume(queue.Name, "", true, true, false, false, nil)
	if err != nil {
		return false, fmt.Errorf("consume: %w", err)
	}
	closed := conn.NotifyClose(make(chan *amqp.Error, 1))
	trigger()
	for {
		select {
		case <-ctx.Done():
			return true, nil
		case err := <-closed:
			return true, fmt.Errorf("connection closed: %v", err)
		case _, ok := <-deliveries:
			if !ok {
				return true, fmt.Errorf("delivery channel closed")
			}
			trigger()
		}
	}
}
