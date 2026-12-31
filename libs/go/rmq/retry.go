package rmq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Headers the consumer sets on a message it has republished for a delayed retry.
const (
	// HeaderRoutingKey holds the routing key the message was first delivered
	// with; a retried or dead-lettered copy is addressed to a queue instead.
	HeaderRoutingKey = "x-rmq-routing-key"
	// HeaderAttempts counts failed attempts of any kind (drives backoff).
	HeaderAttempts = "x-rmq-attempts"
	// HeaderPermanentAttempts counts attempts that failed with a PermanentError.
	HeaderPermanentAttempts = "x-rmq-permanent-attempts"
	// HeaderExpiresAt is the Unix-millisecond deadline of a message published
	// with an expiry; the broker's own expiration does not survive a retry.
	HeaderExpiresAt = "x-rmq-expires-at"
	// HeaderReceivedAt is the Unix-millisecond time the consumer first
	// received a message.
	HeaderReceivedAt = "x-rmq-received-at"
)

const (
	defaultMaxPermanentAttempts = 1
	defaultRetryMinDelay        = 1 * time.Second
	defaultRetryMaxDelay        = 30 * time.Second

	retryQueuePrefix = "rmq-retry."
	// ephemeralRetryGrace is how long an unused retry queue of a non-durable
	// consumer outlives its TTL.
	ephemeralRetryGrace = 5 * time.Minute
	retryPublishTimeout = 10 * time.Second
	// retryWarnEvery throttles the warning for a message that keeps failing.
	retryWarnEvery = 20
)

// RetryPolicy controls how a Consumer retries messages whose handler failed.
// Zero fields take the defaults.
type RetryPolicy struct {
	// MaxPermanentAttempts is how many times a message failing with a
	// PermanentError is handled before it is dead-lettered (or dropped when the
	// queue has no dead-letter routing). Default 1: no retry.
	MaxPermanentAttempts int
	// MinDelay is the wait before the first retry; it doubles on each further
	// failure up to MaxDelay. Defaults 1s and 30s.
	MinDelay time.Duration
	MaxDelay time.Duration
	// PreserveOrder holds a transiently failing message at the head of the
	// queue (wait, then requeue) instead of moving it to a delay queue, so
	// later messages cannot overtake it. For handlers whose writes depend on
	// delivery order; one failing message blocks the queue.
	PreserveOrder bool
}

// SetRetryPolicy replaces the consumer's retry policy. Call before Start.
func (c *Consumer) SetRetryPolicy(p RetryPolicy) {
	c.retry = p
}

func (p RetryPolicy) withDefaults() RetryPolicy {
	if p.MaxPermanentAttempts <= 0 {
		p.MaxPermanentAttempts = defaultMaxPermanentAttempts
	}
	if p.MinDelay <= 0 {
		p.MinDelay = defaultRetryMinDelay
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = defaultRetryMaxDelay
	}
	if p.MaxDelay < p.MinDelay {
		p.MaxDelay = p.MinDelay
	}
	return p
}

// delay returns the backoff after the given number of failed attempts (>= 1).
func (p RetryPolicy) delay(attempts int) time.Duration {
	d := p.MinDelay
	for i := 1; i < attempts && d < p.MaxDelay; i++ {
		d *= 2
	}
	return min(d, p.MaxDelay)
}

// retryScheduler hands msg to the broker so that it returns to queue after
// delay. It returns nil only once the broker has taken responsibility for it.
type retryScheduler func(ctx context.Context, queue string, delay time.Duration, msg amqp.Publishing) error

// handleFailure settles a delivery whose handler returned err. The delivery is
// never left unacknowledged while waiting, so other messages keep flowing.
func (c *Consumer) handleFailure(ctx context.Context, delivery amqp.Delivery, err error) {
	policy := c.retry.withDefaults()
	attempts := headerInt(delivery.Headers, HeaderAttempts) + 1
	permanentAttempts := headerInt(delivery.Headers, HeaderPermanentAttempts)
	permanent := IsPermanentError(err)
	queue := c.queueName()
	log := slog.With("queue", queue, "routing_key", delivery.RoutingKey, "error", err)

	if permanent {
		permanentAttempts++
		if permanentAttempts >= int64(policy.MaxPermanentAttempts) {
			log.ErrorContext(ctx, "permanent message failure, dead-lettering (dropped if the queue has no DLQ)",
				"attempts", permanentAttempts)
			delivery.Nack(false, false)
			return
		}
	}

	if !permanent && policy.PreserveOrder {
		c.holdAndRequeue(ctx, delivery, policy, log)
		return
	}

	now := time.Now()
	expiresAt := expiryDeadline(delivery, now)
	delay := policy.delay(int(attempts))
	if expiresAt > 0 && now.Add(delay).UnixMilli() >= expiresAt {
		log.WarnContext(ctx, "message expired before it could be retried, discarding")
		delivery.Nack(false, false)
		return
	}

	msg := retryPublishing(delivery, attempts, permanentAttempts, expiresAt)
	schedule := c.scheduleRetry
	if schedule == nil {
		schedule = c.publishRetry
	}
	// A shutdown that fails the handler must not also fail the hand-off.
	if scheduleErr := schedule(context.WithoutCancel(ctx), queue, delay, msg); scheduleErr != nil {
		if permanent {
			log.ErrorContext(ctx, "permanent message failure and retry unavailable, dead-lettering (dropped if the queue has no DLQ)",
				"retry_error", scheduleErr)
			delivery.Nack(false, false)
			return
		}
		c.retryAtTail(ctx, delivery, queue, policy, msg, attempts, log.With("retry_error", scheduleErr))
		return
	}

	if attempts == 1 || attempts%retryWarnEvery == 0 {
		log.WarnContext(ctx, "message handling failed, retrying with delay", "attempts", attempts, "delay", delay)
	}
	delivery.Ack(false)
}

// retryAtTail is the fallback when no delay queue can be used (for example the
// broker user may not declare one): after a short pause the message goes to the
// back of its own queue, so the messages behind it are still handled.
func (c *Consumer) retryAtTail(ctx context.Context, delivery amqp.Delivery, queue string, policy RetryPolicy, msg amqp.Publishing, attempts int64, log *slog.Logger) {
	warn := attempts == 1 || attempts%retryWarnEvery == 0
	if warn {
		log.WarnContext(ctx, "could not schedule delayed retry, moving message to the back of the queue", "attempts", attempts)
	}
	// Spaces out attempts when nothing else is queued.
	pause(ctx, policy.MinDelay)

	republish := c.republish
	if republish == nil {
		republish = c.publishToQueue
	}
	if err := republish(context.WithoutCancel(ctx), queue, msg); err != nil {
		// Keep the message: wait here, then hand it back to the broker.
		log.WarnContext(ctx, "could not republish message, requeuing", "republish_error", err, "delay", policy.MaxDelay)
		pause(ctx, policy.MaxDelay)
		delivery.Nack(false, true)
		return
	}
	delivery.Ack(false)
}

// pause sleeps for d or until ctx is cancelled.
func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// holdAndRequeue waits out the backoff and returns the delivery to the head of
// its queue. The broker still applies any message expiry.
func (c *Consumer) holdAndRequeue(ctx context.Context, delivery amqp.Delivery, policy RetryPolicy, log *slog.Logger) {
	// A requeue cannot update headers, so attempts are counted here.
	c.held++
	delay := policy.delay(c.held)
	if c.held == 1 || c.held%retryWarnEvery == 0 {
		log.WarnContext(ctx, "message handling failed, holding the queue for retry", "attempts", c.held, "delay", delay)
	}
	pause(ctx, delay)
	delivery.Nack(false, true)
}

// retryPublishing copies a delivery for republishing with updated retry state.
func retryPublishing(d amqp.Delivery, attempts, permanentAttempts, expiresAt int64) amqp.Publishing {
	headers := amqp.Table{}
	for k, v := range d.Headers {
		switch k {
		// Broker dead-letter history; left in place it grows without bound and
		// can make the broker drop the message as a dead-letter cycle.
		case "x-death", "x-first-death-exchange", "x-first-death-queue", "x-first-death-reason",
			"x-last-death-exchange", "x-last-death-queue", "x-last-death-reason":
		default:
			headers[k] = v
		}
	}
	headers[HeaderRoutingKey] = d.RoutingKey
	headers[HeaderAttempts] = attempts
	headers[HeaderPermanentAttempts] = permanentAttempts
	if expiresAt > 0 {
		headers[HeaderExpiresAt] = expiresAt
	}
	return amqp.Publishing{
		Headers:         headers,
		ContentType:     d.ContentType,
		ContentEncoding: d.ContentEncoding,
		Priority:        d.Priority,
		AppId:           d.AppId,
		DeliveryMode:    amqp.Persistent,
		CorrelationId:   d.CorrelationId,
		ReplyTo:         d.ReplyTo,
		MessageId:       d.MessageId,
		Timestamp:       d.Timestamp,
		Type:            d.Type,
		Body:            d.Body,
	}
}

// stampReceived returns when d was first received, recording now on a first
// delivery so that a republished retry carries it.
func stampReceived(d *amqp.Delivery, now time.Time) time.Time {
	if ms := headerInt(d.Headers, HeaderReceivedAt); ms > 0 {
		return time.UnixMilli(ms)
	}
	headers := amqp.Table{}
	for k, v := range d.Headers {
		headers[k] = v
	}
	headers[HeaderReceivedAt] = now.UnixMilli()
	d.Headers = headers
	return now
}

// expiryDeadline returns the message's deadline in Unix milliseconds, or 0.
func expiryDeadline(d amqp.Delivery, now time.Time) int64 {
	if at := headerInt(d.Headers, HeaderExpiresAt); at > 0 {
		return at
	}
	ms, err := strconv.ParseInt(d.Expiration, 10, 64)
	if err != nil || ms <= 0 {
		return 0
	}
	return now.UnixMilli() + ms
}

func headerInt(headers amqp.Table, key string) int64 {
	switch v := headers[key].(type) {
	case int64:
		return v
	case int32:
		return int64(v)
	case int:
		return int64(v)
	default:
		return 0
	}
}

// retryQueue describes the delay queue for one (queue, delay) pair: messages
// sit for the TTL, then the broker dead-letters them back to queue.
func retryQueue(queue string, durable bool, delay time.Duration) (string, amqp.Table) {
	ms := delay.Milliseconds()
	args := amqp.Table{
		"x-message-ttl":             ms,
		"x-dead-letter-exchange":    "",
		"x-dead-letter-routing-key": queue,
	}
	if !durable {
		args["x-expires"] = ms + ephemeralRetryGrace.Milliseconds()
	}
	return fmt.Sprintf("%s%s.%d", retryQueuePrefix, queue, ms), args
}

// publishRetry is the broker-backed retryScheduler.
func (c *Consumer) publishRetry(ctx context.Context, queue string, delay time.Duration, msg amqp.Publishing) error {
	name, args := retryQueue(queue, c.durable, delay)
	return c.publishConfirmed(ctx, name, msg, func(ch *amqp.Channel) error {
		// Declared on every publish: idempotent, and restores a deleted queue.
		if _, err := ch.QueueDeclare(name, c.durable, false, false, false, args); err != nil {
			return fmt.Errorf("failed to declare retry queue %s: %w", name, err)
		}
		return nil
	})
}

// publishToQueue appends msg to an existing queue.
func (c *Consumer) publishToQueue(ctx context.Context, queue string, msg amqp.Publishing) error {
	return c.publishConfirmed(ctx, queue, msg, nil)
}

// publishConfirmed publishes msg to the named queue on the retry channel and
// waits for the broker's confirm. prepare, if set, runs on that channel first.
func (c *Consumer) publishConfirmed(ctx context.Context, name string, msg amqp.Publishing, prepare func(*amqp.Channel) error) (err error) {
	ctx, cancel := context.WithTimeout(ctx, retryPublishTimeout)
	defer cancel()

	c.retryMu.Lock()
	defer c.retryMu.Unlock()

	if c.retryChannel == nil || c.retryChannel.IsClosed() {
		ch, err := c.conn.Channel()
		if err != nil {
			return fmt.Errorf("failed to open retry channel: %w", err)
		}
		if err := ch.Confirm(false); err != nil {
			ch.Close()
			return fmt.Errorf("failed to enable publisher confirms: %w", err)
		}
		c.retryChannel = ch
	}
	defer func() {
		if err != nil {
			c.retryChannel.Close()
			c.retryChannel = nil
		}
	}()

	if prepare != nil {
		if err := prepare(c.retryChannel); err != nil {
			return err
		}
	}

	confirm, err := c.retryChannel.PublishWithDeferredConfirmWithContext(ctx, "", name, false, false, msg)
	if err != nil {
		return fmt.Errorf("failed to publish to queue %s: %w", name, err)
	}
	acked, err := confirm.WaitContext(ctx)
	if err != nil {
		return fmt.Errorf("no confirm from queue %s: %w", name, err)
	}
	if !acked {
		return errors.New("broker refused publish to queue " + name)
	}
	return nil
}
