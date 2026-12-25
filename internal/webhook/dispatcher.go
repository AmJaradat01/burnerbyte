// Package webhook delivers signed event notifications to team-configured
// HTTP endpoints.
//
// Delivery contract (also documented in openapi.json, WebhookEventPayload):
//
//   - POST with Content-Type application/json; body is an EventPayload.
//   - X-BurnerByte-Event:        event name.
//   - X-BurnerByte-Event-ID:     the event's id, also the body's "id". An
//     event can reach an endpoint more than once (delivery is at least once:
//     smtpd re-sends an email.received event whose delivery a crash or a
//     restart cut short); every copy carries the same id and the same body,
//     so receivers de-duplicate on it.
//   - X-BurnerByte-Delivery-ID:  "<event id>:<webhook id>", identical for
//     every attempt and every redelivery of one event to one webhook.
//   - X-BurnerByte-Timestamp:    Unix seconds at which this attempt was signed.
//   - X-BurnerByte-Signature-V1: "v1=" + hex(HMAC-SHA256(secret, timestamp + "." + body)).
//     Verify it with a constant-time compare and reject timestamps outside a
//     tolerance window (e.g. 5 minutes) to defeat replay. While a secret
//     rotation's overlap window is open the header is a comma-separated list,
//     "v1=<new>,v1=<previous>": a receiver accepts the request when any v1
//     entry matches the secret it holds (see VerifyV1).
//   - X-BurnerByte-Signature:    legacy hex(HMAC-SHA256(secret, body)) with the
//     current secret only, kept for existing receivers. It does not cover the
//     timestamp, so it does not protect against replay; migrate to the V1
//     header.
//
// A webhook whose stored secret cannot be decrypted (encryption.key missing
// or changed) is skipped with an error log; that is a configuration problem,
// not the endpoint's, so it does not count towards auto-disabling.
//
// Any 2xx response is success. Redirects are NOT followed: a 3xx counts as a
// failed attempt. Endpoints must answer directly — following a redirect
// would let an endpoint bounce a signed payload to another host or downgrade
// https to http.
//
// Deliveries run on a bounded pool per process: at most `workers`
// deliveries are in flight, and at most `queueSize` more wait for a worker.
// An event arriving while the queue is full is dropped and logged rather than
// starting another goroutine and socket; an SMTP flood into an inbox whose
// team has slow endpoints can no longer pile them up without limit.
// Background jobs use DispatchWait instead, which waits for room (bounded)
// so a burst of events they produce is paced by the pool, not dropped.
//
// A delivery makes 1 + maxRetries attempts with backoff between them. After
// disableAfter consecutive deliveries that exhausted every attempt, the
// webhook is deactivated with a recorded reason; re-activating it through
// the API clears the streak.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// Header names.
const (
	HeaderEvent       = "X-BurnerByte-Event"
	HeaderEventID     = "X-BurnerByte-Event-ID"
	HeaderDeliveryID  = "X-BurnerByte-Delivery-ID"
	HeaderTimestamp   = "X-BurnerByte-Timestamp"
	HeaderSignature   = "X-BurnerByte-Signature"
	HeaderSignatureV1 = "X-BurnerByte-Signature-V1"
)

// DefaultDisableAfter is the number of consecutive failed deliveries after
// which a webhook is automatically deactivated.
const DefaultDisableAfter = 20

// defaultBackoffs are the waits before retry 1, 2, 3, ...; the last value
// repeats for further retries.
var defaultBackoffs = []time.Duration{1 * time.Second, 5 * time.Second, 25 * time.Second}

// store is the persistence the dispatcher needs; *postgres.WebhookRepo
// implements it.
type store interface {
	ListActiveByTeamAndEvent(ctx context.Context, teamID uuid.UUID, event string) ([]domain.Webhook, error)
	LogDelivery(ctx context.Context, log *domain.WebhookDeliveryLog) error
	RecordDeliverySuccess(ctx context.Context, id uuid.UUID, status int) error
	RecordDeliveryFailure(ctx context.Context, id uuid.UUID, status int, disableAfter int, reason string) (bool, int, error)
}

// Defaults for the delivery pool (defaults.webhook_workers and
// defaults.webhook_queue_size).
const (
	DefaultWorkers   = 16
	DefaultQueueSize = 1000
)

type Dispatcher struct {
	store        store
	client       *http.Client
	timeout      time.Duration
	maxRetries   int
	backoffs     []time.Duration
	disableAfter int
	now          func() time.Time

	// Delivery pool. Workers are background tasks (see internal/bgtask)
	// started on demand up to maxWorkers; each drains the queue and returns
	// once it is empty, so an idle dispatcher holds no goroutines and
	// shutdown waits for queued deliveries as it does for running ones.
	tasks      *bgtask.Group
	maxWorkers int
	queue      chan delivery
	mu         sync.Mutex
	workers    int
	dropped    atomic.Int64
}

// delivery is one event for one webhook, waiting for a worker.
type delivery struct {
	wh      domain.Webhook
	event   string
	eventID uuid.UUID
	body    []byte
	// done, when set, is called once the delivery has run to its end (true:
	// delivered, or every attempt failed and the failure is recorded) or
	// has been given up without finishing (false: dropped from a full
	// queue, cut short by shutdown, or panicked).
	done func(finished bool)
}

// Option customises a Dispatcher.
type Option func(*Dispatcher)

// WithDisableAfter sets how many consecutive failed deliveries deactivate a
// webhook. 0 or less disables auto-deactivation.
func WithDisableAfter(n int) Option {
	return func(d *Dispatcher) { d.disableAfter = n }
}

// WithWorkers caps how many deliveries run at once in this process. 0 or
// less uses DefaultWorkers.
func WithWorkers(n int) Option {
	return func(d *Dispatcher) {
		if n > 0 {
			d.maxWorkers = n
		}
	}
}

// WithNetGuard sets the address policy deliveries are dialled under, so
// that security.webhook_allowed_cidrs reaches the dialer. Without it every
// internal address is refused. It only takes effect on a dispatcher built by
// NewDispatcher.
func WithNetGuard(g *netguard.Guard) Option {
	return func(d *Dispatcher) {
		if t, ok := d.client.Transport.(*http.Transport); ok && g != nil {
			t.DialContext = g.DialContext(dialTimeout)
		}
	}
}

// WithQueueSize caps how many deliveries may wait for a worker. Beyond it new
// deliveries are dropped and logged. 0 or less uses DefaultQueueSize.
func WithQueueSize(n int) Option {
	return func(d *Dispatcher) {
		if n > 0 {
			d.queue = make(chan delivery, n)
		}
	}
}

// withTaskGroup runs workers on g instead of bgtask.Default (tests).
func withTaskGroup(g *bgtask.Group) Option {
	return func(d *Dispatcher) { d.tasks = g }
}

// dialTimeout bounds connecting to a webhook endpoint.
const dialTimeout = 10 * time.Second

// NewDispatcher builds a dispatcher. timeout bounds each attempt; maxRetries
// is the number of retries after the first attempt.
func NewDispatcher(webhookRepo *postgres.WebhookRepo, timeout time.Duration, maxRetries int, opts ...Option) *Dispatcher {
	var s store
	if webhookRepo != nil {
		s = webhookRepo
	}
	// Resolves, rejects internal space and then dials the validated literal,
	// so a rebound DNS record cannot redirect the connection.
	transport := &http.Transport{
		DialContext:           netguard.DialContext(dialTimeout),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       90 * time.Second,
	}
	return newDispatcher(s, &http.Client{Transport: transport}, timeout, maxRetries, opts...)
}

func newDispatcher(s store, client *http.Client, timeout time.Duration, maxRetries int, opts ...Option) *Dispatcher {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if maxRetries < 0 {
		maxRetries = 0
	}
	if maxRetries == 0 {
		maxRetries = 3
	}
	// Never follow redirects: the endpoint must answer itself. Following
	// would hand a signed payload to whatever host the endpoint names,
	// including a plain-http one.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Timeout = 0 // per-attempt timeout is applied via context
	d := &Dispatcher{
		store:        s,
		client:       client,
		timeout:      timeout,
		maxRetries:   maxRetries,
		backoffs:     defaultBackoffs,
		disableAfter: DefaultDisableAfter,
		now:          time.Now,
		tasks:        bgtask.Default,
		maxWorkers:   DefaultWorkers,
	}
	for _, o := range opts {
		o(d)
	}
	if d.queue == nil {
		d.queue = make(chan delivery, DefaultQueueSize)
	}
	return d
}

// EventPayload is the body of every delivery. ID identifies the event: every
// delivery of one event, to any webhook and however often it is repeated,
// carries the same ID (also sent as X-BurnerByte-Event-ID).
type EventPayload struct {
	ID        uuid.UUID `json:"id"`
	Event     string    `json:"event"`
	Timestamp time.Time `json:"timestamp"`
	Data      any       `json:"data"`
}

// Dispatch sends an event to all active webhooks for the team.
func (d *Dispatcher) Dispatch(ctx context.Context, teamID uuid.UUID, event string, data any) {
	eventID := uuid.New()
	webhooks, body, err := d.prepare(ctx, teamID, eventID, event, d.now(), data)
	if err != nil {
		return
	}
	for _, wh := range webhooks {
		d.enqueue(delivery{wh: wh, event: event, eventID: eventID, body: body})
	}
}

// DispatchEvent queues an event that has an ID of its own (an outbox event)
// for every active webhook of the team, without blocking. The body (with
// occurredAt as its timestamp) and the delivery IDs depend only on the
// arguments, so calling it again for the same event, after a crash or a
// failure, sends receivers an identical copy they can de-duplicate.
//
// The returned channel receives one value once every queued delivery has
// run to its end: nil when each was delivered or exhausted its attempts
// (that failure is recorded against the webhook, as for any delivery), or
// an error when one was given up without finishing (shutdown cut it short),
// which the caller retries. A nil channel means nothing was queued (the
// team has no webhook for the event). An error means the deliveries could
// not all be queued (listing the webhooks failed, or the queue is full);
// those that were queued still run.
func (d *Dispatcher) DispatchEvent(ctx context.Context, teamID, eventID uuid.UUID, event string, occurredAt time.Time, data any) (<-chan error, error) {
	webhooks, body, err := d.prepare(ctx, teamID, eventID, event, occurredAt, data)
	if err != nil {
		return nil, err
	}
	if len(webhooks) == 0 {
		return nil, nil
	}
	result := make(chan error, 1)
	var mu sync.Mutex
	left, abandoned := len(webhooks), 0
	done := func(finished bool) {
		mu.Lock()
		defer mu.Unlock()
		left--
		if !finished {
			abandoned++
		}
		if left == 0 {
			if abandoned > 0 {
				result <- fmt.Errorf("%d of %d deliveries of %s %s did not finish", abandoned, len(webhooks), event, eventID)
			} else {
				result <- nil
			}
		}
	}
	dropped := 0
	for _, wh := range webhooks {
		if !d.enqueue(delivery{wh: wh, event: event, eventID: eventID, body: body, done: done}) {
			dropped++
		}
	}
	if dropped > 0 {
		return nil, fmt.Errorf("%w: %d of %d deliveries of %s %s dropped", ErrQueueFull, dropped, len(webhooks), event, eventID)
	}
	return result, nil
}

// DeliveryID is the X-BurnerByte-Delivery-ID of an event's delivery to a
// webhook.
func DeliveryID(eventID, webhookID uuid.UUID) string {
	return eventID.String() + ":" + webhookID.String()
}

// ErrQueueFull is returned by DispatchWait when deliveries could not be
// queued before its wait ran out. The dropped deliveries are logged and
// counted in Dropped.
var ErrQueueFull = errors.New("webhook delivery queue is full")

// DispatchWait is Dispatch for background jobs that can afford to wait: when
// the queue is full it blocks for a free slot, up to maxWait for the whole
// event (and never past ctx), instead of dropping the delivery at once. That
// lets a job emitting many events, such as the cleanup worker expiring
// thousands of inboxes, keep pace with the delivery pool rather than
// overflow it. Deliveries still unqueued when the wait ends are dropped,
// logged and counted, and the error wraps ErrQueueFull, so the caller can
// stop producing more. maxWait <= 0 waits for nothing (like Dispatch, but
// reporting drops). A failure to list the team's webhooks is returned too.
func (d *Dispatcher) DispatchWait(ctx context.Context, teamID uuid.UUID, event string, data any, maxWait time.Duration) error {
	eventID := uuid.New()
	webhooks, body, err := d.prepare(ctx, teamID, eventID, event, d.now(), data)
	if err != nil {
		return err
	}
	if len(webhooks) == 0 {
		return nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, max(maxWait, 0))
	defer cancel()
	dropped := 0
	for _, wh := range webhooks {
		if !d.enqueueWait(waitCtx, delivery{wh: wh, event: event, eventID: eventID, body: body}) {
			dropped++
		}
	}
	if dropped > 0 {
		return fmt.Errorf("%w: %d of %d deliveries of %s dropped", ErrQueueFull, dropped, len(webhooks), event)
	}
	return nil
}

// prepare lists the team's active webhooks for event and encodes the payload.
// Errors are logged here; a nil store yields no webhooks.
func (d *Dispatcher) prepare(ctx context.Context, teamID, eventID uuid.UUID, event string, at time.Time, data any) ([]domain.Webhook, []byte, error) {
	if d.store == nil {
		return nil, nil, nil
	}
	webhooks, err := d.store.ListActiveByTeamAndEvent(ctx, teamID, event)
	if err != nil {
		slog.Error("webhook dispatch: list failed", "error", err)
		return nil, nil, fmt.Errorf("list webhooks: %w", err)
	}
	if len(webhooks) == 0 {
		return nil, nil, nil
	}
	payload := EventPayload{ID: eventID, Event: event, Timestamp: at.UTC(), Data: data}
	body, err := json.Marshal(payload)
	if err != nil {
		slog.Error("webhook: failed to marshal payload", "event", event, "error", err)
		return nil, nil, fmt.Errorf("marshal payload: %w", err)
	}
	usable := make([]domain.Webhook, 0, len(webhooks))
	for _, wh := range webhooks {
		if wh.SecretUnavailable || wh.Secret == "" {
			slog.Error("webhook delivery skipped: signing secret cannot be read (encrypted with a key this server does not have, or ciphertext stored as plaintext); configure ENCRYPTION_KEY or rotate the secret",
				"webhook_id", wh.ID, "team_id", wh.TeamID, "event", event)
			continue
		}
		usable = append(usable, wh)
	}
	return usable, body, nil
}

// Dropped reports how many deliveries were dropped because the queue was full.
func (d *Dispatcher) Dropped() int64 { return d.dropped.Load() }

// enqueue queues a delivery without blocking the caller (an HTTP or SMTP
// request) and makes sure a worker will pick it up. A full queue drops the
// delivery: the alternative, blocking the request, would turn a slow endpoint
// into slow mail acceptance. It reports whether the delivery was queued.
func (d *Dispatcher) enqueue(job delivery) bool {
	select {
	case d.queue <- job:
	default:
		d.drop(job)
		return false
	}
	d.ensureWorker()
	return true
}

// enqueueWait queues a delivery, waiting for a free slot until ctx is done.
// It reports whether the delivery was queued; a delivery that was not is
// dropped and logged.
func (d *Dispatcher) enqueueWait(ctx context.Context, job delivery) bool {
	select {
	case d.queue <- job:
	default:
		select {
		case d.queue <- job:
		case <-ctx.Done():
			d.drop(job)
			return false
		}
	}
	d.ensureWorker()
	return true
}

func (d *Dispatcher) drop(job delivery) {
	if job.done != nil {
		job.done(false)
	}
	n := d.dropped.Add(1)
	slog.Warn("webhook delivery dropped: delivery queue is full",
		"webhook_id", job.wh.ID, "team_id", job.wh.TeamID, "event", job.event,
		"queue_size", cap(d.queue), "workers", d.maxWorkers, "dropped_total", n)
}

// ensureWorker starts a worker for a job just queued unless enough are
// running already.
func (d *Dispatcher) ensureWorker() {
	d.mu.Lock()
	if d.workers >= d.maxWorkers {
		// A running worker will reach the job: workers only exit after
		// seeing the queue empty under this lock, which cannot happen before
		// the job just queued is taken.
		d.mu.Unlock()
		return
	}
	d.workers++
	d.mu.Unlock()
	d.tasks.Go("webhook-delivery", d.work)
}

// safeDeliver contains a panic in one delivery, so the worker keeps its slot
// accounted for and goes on with the queue.
func (d *Dispatcher) safeDeliver(ctx context.Context, job delivery) {
	finished := false
	defer func() {
		if r := recover(); r != nil {
			slog.Error("webhook delivery panicked", "webhook_id", job.wh.ID, "event", job.event, "panic", r)
		}
		if job.done != nil {
			job.done(finished)
		}
	}()
	finished = d.deliver(ctx, job.wh, job.event, job.eventID, job.body)
}

// work delivers queued jobs until the queue is empty, then exits.
func (d *Dispatcher) work(ctx context.Context) {
	for {
		select {
		case job := <-d.queue:
			d.safeDeliver(ctx, job)
		default:
			d.mu.Lock()
			if len(d.queue) == 0 {
				d.workers--
				d.mu.Unlock()
				return
			}
			d.mu.Unlock()
		}
	}
}

// backoff returns the wait before retry number n (1-based).
func (d *Dispatcher) backoff(n int) time.Duration {
	if len(d.backoffs) == 0 {
		return 0
	}
	if n-1 < len(d.backoffs) {
		return d.backoffs[n-1]
	}
	return d.backoffs[len(d.backoffs)-1]
}

// budget is the total time one delivery may take: every attempt's timeout
// plus every backoff, plus slack for logging. The previous budget was
// timeout*(retries+1) with no room for the backoffs, so the context expired
// during the final backoff and the last attempt never ran.
// Budget is the longest one delivery can take, every attempt and backoff
// included. A caller waiting for DispatchEvent's result waits at most about
// this long, plus the time the delivery spends in the queue.
func (d *Dispatcher) Budget() time.Duration { return d.budget() }

func (d *Dispatcher) budget() time.Duration {
	total := time.Duration(d.maxRetries+1) * d.timeout
	for n := 1; n <= d.maxRetries; n++ {
		total += d.backoff(n)
	}
	return total + 5*time.Second
}

// deliver runs one event's delivery with retries. parent is the background
// task's context: not tied to the HTTP/SMTP request that triggered the event
// (delivery must outlive it), and cancelled only when shutdown stops waiting.
// It reports false when shutdown cut the delivery short.
func (d *Dispatcher) deliver(parent context.Context, wh domain.Webhook, event string, eventID uuid.UUID, body []byte) bool {
	ctx, cancel := context.WithTimeout(parent, d.budget())
	defer cancel()

	deliveryID := DeliveryID(eventID, wh.ID)
	attempts := d.maxRetries + 1
	lastStatus := 0
	lastErr := ""

attempts:
	for attempt := 1; attempt <= attempts; attempt++ {
		if attempt > 1 {
			select {
			case <-time.After(d.backoff(attempt - 1)):
			case <-ctx.Done():
				lastErr = "delivery budget exhausted"
				break attempts
			}
		}

		status, respBody, elapsed, err := d.attempt(ctx, wh, event, eventID, deliveryID, body)
		log := &domain.WebhookDeliveryLog{
			ID:             uuid.New(),
			WebhookID:      wh.ID,
			Event:          event,
			Payload:        json.RawMessage(body),
			ResponseTimeMs: &elapsed,
			Attempt:        attempt,
			IdempotencyKey: deliveryID,
		}
		if err != nil {
			lastErr = err.Error()
			errBody := "error: " + lastErr
			log.ResponseBody = &errBody
		} else {
			lastStatus = status
			log.ResponseStatus = &status
			log.ResponseBody = &respBody
			log.Success = status >= 200 && status < 300
			if !log.Success {
				lastErr = "HTTP " + strconv.Itoa(status)
			}
		}
		if lerr := d.store.LogDelivery(ctx, log); lerr != nil {
			slog.Error("webhook: failed to log delivery", "webhook_id", wh.ID, "error", lerr)
		}
		if log.Success {
			if uerr := d.store.RecordDeliverySuccess(ctx, wh.ID, status); uerr != nil {
				slog.Error("webhook: failed to update delivery status", "webhook_id", wh.ID, "error", uerr)
			}
			return true
		}
	}

	// Shutdown cut the delivery short. That says nothing about the endpoint,
	// so it must not count towards auto-disabling it.
	if parent.Err() != nil {
		slog.Warn("webhook delivery abandoned at shutdown", "webhook_id", wh.ID, "event", event, "last_error", lastErr)
		return false
	}

	// Every attempt failed. Use a fresh context: the delivery budget may be
	// what ran out, and the failure must still be recorded.
	recCtx, recCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer recCancel()
	reason := fmt.Sprintf("automatically disabled after %d consecutive failed deliveries (last error: %s)", d.disableAfter, lastErr)
	disabled, streak, err := d.store.RecordDeliveryFailure(recCtx, wh.ID, lastStatus, d.disableAfter, reason)
	if err != nil {
		slog.Error("webhook: failed to update delivery status", "webhook_id", wh.ID, "error", err)
	}
	slog.Warn("webhook delivery failed after retries", "webhook_id", wh.ID, "event", event,
		"attempts", attempts, "consecutive_failures", streak, "last_error", lastErr)
	if disabled {
		slog.Warn("webhook automatically disabled", "webhook_id", wh.ID, "team_id", wh.TeamID, "reason", reason)
	}
	return true
}

// attempt performs one signed POST bounded by the per-attempt timeout.
func (d *Dispatcher) attempt(ctx context.Context, wh domain.Webhook, event string, eventID uuid.UUID, deliveryID string, body []byte) (int, string, int, error) {
	actx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()

	start := time.Now()
	req, err := http.NewRequestWithContext(actx, http.MethodPost, wh.URL, bytes.NewReader(body))
	if err != nil {
		return 0, "", 0, fmt.Errorf("build request: %w", err)
	}
	now := d.now()
	ts := strconv.FormatInt(now.Unix(), 10)
	secrets := []string{wh.Secret}
	if wh.PreviousSecret != "" && wh.PreviousSecretExpiresAt != nil && now.Before(*wh.PreviousSecretExpiresAt) {
		secrets = append(secrets, wh.PreviousSecret)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "BurnerByte-Webhook/1")
	req.Header.Set(HeaderEvent, event)
	req.Header.Set(HeaderEventID, eventID.String())
	req.Header.Set(HeaderDeliveryID, deliveryID)
	req.Header.Set(HeaderTimestamp, ts)
	req.Header.Set(HeaderSignature, sign(body, wh.Secret))
	req.Header.Set(HeaderSignatureV1, SignatureV1Header(ts, body, secrets...))

	resp, err := d.client.Do(req)
	elapsed := int(time.Since(start).Milliseconds())
	if err != nil {
		return 0, "", elapsed, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	// Drain a little more so the connection can be reused, without letting
	// a hostile endpoint stream forever.
	_, _ = io.CopyN(io.Discard, resp.Body, 64*1024)
	return resp.StatusCode, string(respBody), elapsed, nil
}

// sign is the legacy signature: hex(HMAC-SHA256(secret, body)).
func sign(payload []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// SignV1 computes the versioned signature: hex(HMAC-SHA256(secret,
// timestamp + "." + body)).
func SignV1(timestamp string, body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// SignatureV1Header builds the X-BurnerByte-Signature-V1 value: one
// "v1=<hex>" entry per secret, comma-separated, current secret first.
func SignatureV1Header(timestamp string, body []byte, secrets ...string) string {
	var b strings.Builder
	for i, secret := range secrets {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("v1=")
		b.WriteString(SignV1(timestamp, body, secret))
	}
	return b.String()
}

// VerifyV1 checks an X-BurnerByte-Signature-V1 header value against the
// timestamp header and body, rejecting timestamps further than tolerance
// from now. The header may carry several comma-separated "v1=" entries
// (during a secret rotation's overlap window); the request is accepted when
// any of them matches secret. Entries with another scheme are ignored, so
// future signature versions can be added alongside. Provided as the
// reference implementation for receivers.
func VerifyV1(header, timestamp string, body []byte, secret string, tolerance time.Duration, now time.Time) bool {
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	if tolerance > 0 {
		skew := now.Sub(time.Unix(ts, 0))
		if skew < -tolerance || skew > tolerance {
			return false
		}
	}
	const prefix = "v1="
	want := []byte(SignV1(timestamp, body, secret))
	ok := false
	for _, entry := range strings.Split(header, ",") {
		entry = strings.TrimSpace(entry)
		if len(entry) <= len(prefix) || entry[:len(prefix)] != prefix {
			continue
		}
		// Check every entry, so the time taken does not depend on which
		// one matched.
		if hmac.Equal([]byte(entry[len(prefix):]), want) {
			ok = true
		}
	}
	return ok
}
