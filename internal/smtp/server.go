package smtp

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/config"
)

// Processor stores one inbound email for one recipient. *Handler implements
// it. An error wrapping ErrPermanent means retrying cannot succeed (unknown
// or expired inbox, quota exceeded); any other error is retried.
type Processor interface {
	Process(ctx context.Context, email *InboundEmail) error
}

// Accept errors, mapped by the listener to SMTP replies.
var (
	// ErrQueueFull: the in-memory processing budget is exhausted (451).
	ErrQueueFull = errors.New("processing queue full")
	// ErrUnavailable: the message could not be made durable, or the server
	// is shutting down (451).
	ErrUnavailable = errors.New("service temporarily unavailable")
)

// Server is the inbound processing pipeline: accepted messages are written
// to the durable spool, then parsed and stored by a fixed pool of workers.
// A message leaves the spool only once every recipient has been stored (or
// has failed permanently), so a crash, restart or database outage after the
// 250 reply delays delivery instead of losing it.
//
// Each message has one owner at a time (see inflight), and a job records the
// recipients it stored before giving the message up, so a retry only
// delivers the recipients still pending. A crash after a recipient is
// stored but before the spool records it replays that recipient on the next
// start; the replay carries the message's DeliveryKey, which makes the
// store idempotent (Handler.Process keys the email row on it), so the
// recipient still gets one copy.
type Server struct {
	cfg     config.SMTPConfig
	limits  Limits
	handler Processor
	spool   *Spool
	parser  *parsePool

	queue       chan *spoolJob
	queuedBytes atomic.Int64
	// inflight holds the IDs of messages that are queued or being processed.
	// A message has at most one owner: Accept claims a new message before
	// its metadata is committed, the scanner claims a listed one with
	// claim (never a plain Store), and only the owner's job releases it,
	// after its last write to the spool.
	inflight sync.Map // spool id -> struct{}
	stopped  atomic.Bool

	processTimeout time.Duration
	// sanitizeTimeout bounds each sanitiser pass over a message's HTML
	// body (see sanitizeBodyHTML).
	sanitizeTimeout time.Duration
	now             func() time.Time

	// Test hooks, nil outside tests: afterSpoolWrite runs in Accept once
	// the message is committed to the spool and before it is queued;
	// afterSpoolList runs in scanSpool between listing the spool and
	// claiming what it found. Both mark windows where another goroutine
	// can see the spool change.
	afterSpoolWrite func(id string)
	afterSpoolList  func()
	// beforeSpoolUpdate runs in processJob after the recipients are
	// processed and before the spool is updated; returning true ends the
	// job there without touching the spool, as a crash at that point would.
	beforeSpoolUpdate func() bool
}

type spoolJob struct {
	meta SpoolMeta
	data []byte // nil: load from the spool when processed
	size int64  // bytes reserved against the queue budget
}

// NewServer builds the pipeline. The spool directory is created if needed;
// if it cannot be used, a directory under the OS temp dir is used instead
// (with a warning, since it may not survive a container replacement).
func NewServer(cfg config.SMTPConfig, handler Processor) *Server {
	limits := LimitsFromConfig(cfg)
	spool, err := OpenSpool(limits.SpoolDir)
	if err != nil {
		fallback := filepath.Join(os.TempDir(), "burnerbyte-spool")
		slog.Warn("smtp: spool dir unusable, falling back to temp dir; mount a persistent volume and set smtp.spool_dir",
			"spool_dir", limits.SpoolDir, "fallback", fallback, "error", err)
		spool, err = OpenSpool(fallback)
		if err != nil {
			slog.Error("smtp: no usable spool directory; inbound mail will be deferred with 451", "error", err)
		}
	}
	return newServer(cfg, limits, handler, spool)
}

func newServer(cfg config.SMTPConfig, limits Limits, handler Processor, spool *Spool) *Server {
	return &Server{
		cfg:             cfg,
		limits:          limits,
		handler:         handler,
		spool:           spool,
		parser:          newParsePool(limits.ParseWorkers, limits.ParseTimeout, limits.MaxMIMEParts),
		queue:           make(chan *spoolJob, limits.QueueSize),
		processTimeout:  2 * time.Minute,
		sanitizeTimeout: defaultSanitizeTimeout,
		now:             time.Now,
	}
}

// Limits returns the effective limits.
func (s *Server) Limits() Limits { return s.limits }

// reserve claims n bytes of the in-memory queue budget.
func (s *Server) reserve(n int64) bool {
	for {
		cur := s.queuedBytes.Load()
		if cur+n > s.limits.QueueMaxBytes {
			return false
		}
		if s.queuedBytes.CompareAndSwap(cur, cur+n) {
			return true
		}
	}
}

func (s *Server) release(n int64) { s.queuedBytes.Add(-n) }

// claim makes the caller the owner of a spool message. It fails if the
// message is already queued or being processed.
func (s *Server) claim(id string) bool {
	_, taken := s.inflight.LoadOrStore(id, struct{}{})
	return !taken
}

func (s *Server) unclaim(id string) { s.inflight.Delete(id) }

func (s *Server) owned(id string) bool {
	_, ok := s.inflight.Load(id)
	return ok
}

// Accept makes a message durable and queues it for processing. It returns
// only after the message is fsynced to the spool, so the caller may answer
// 250. ErrQueueFull and ErrUnavailable mean the caller should answer 451.
func (s *Server) Accept(from string, rcpts []string, data []byte, remoteIP string) (string, error) {
	if s.stopped.Load() || s.spool == nil {
		return "", ErrUnavailable
	}
	size := int64(len(data))
	if len(s.queue) >= cap(s.queue) || !s.reserve(size) {
		return "", ErrQueueFull
	}
	// Own the message before its metadata is committed: from that moment a
	// concurrent scan can list it, and must see it as taken rather than
	// queue it a second time.
	id := newSpoolID()
	s.claim(id) // a fresh random ID; nobody else can hold it
	meta, err := s.spool.Write(SpoolMeta{
		ID: id, From: from, Recipients: rcpts, RemoteIP: remoteIP, ReceivedAt: s.now().UTC(),
	}, data)
	if err != nil {
		s.unclaim(id)
		s.release(size)
		slog.Error("smtp: failed to spool message", "error", err)
		return "", ErrUnavailable
	}
	if s.afterSpoolWrite != nil {
		s.afterSpoolWrite(id)
	}
	select {
	case s.queue <- &spoolJob{meta: meta, data: data, size: size}:
	default:
		// Lost a race for the last slot. The message is durable; releasing
		// it lets the spool scanner pick it up.
		s.release(size)
		s.unclaim(id)
	}
	return id, nil
}

// Start runs the workers and the spool scanner until ctx is cancelled. On
// shutdown it stops accepting, lets each worker finish its current message
// and returns; anything still queued stays in the spool for the next start.
func (s *Server) Start(ctx context.Context) error {
	var wg sync.WaitGroup
	for i := 0; i < s.limits.Workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			s.worker(ctx, id)
		}(i)
	}

	slog.Info("smtp server started",
		"listen", s.cfg.Listen, "hostname", s.cfg.Hostname,
		"queue_size", s.limits.QueueSize, "queue_max_bytes", s.limits.QueueMaxBytes,
		"workers", s.limits.Workers, "spool_dir", s.spoolDir())

	if s.spool != nil {
		s.scanSpool(true)
		ticker := time.NewTicker(s.limits.SpoolRetryInterval)
		defer ticker.Stop()
	loop:
		for {
			select {
			case <-ctx.Done():
				break loop
			case <-ticker.C:
				s.scanSpool(false)
			}
		}
	} else {
		<-ctx.Done()
	}
	s.stopped.Store(true)
	wg.Wait()
	return nil
}

func (s *Server) spoolDir() string {
	if s.spool == nil {
		return ""
	}
	return s.spool.Dir()
}

// scanSpool queues spooled messages that are due and not already queued
// (all of them on startup, which is how mail accepted before a crash is
// recovered). Queued items are loaded from disk lazily and still count
// against the byte budget, so recovery cannot exhaust memory.
//
// The listing is only a snapshot: between reading it and claiming a
// message, the message's previous owner may have finished with it, having
// recorded deliveries, scheduled a later attempt or removed it. So each
// message is claimed first and its metadata read again as its owner, and
// only that copy decides whether, and with what state, it is queued.
func (s *Server) scanSpool(startup bool) {
	metas, err := s.spool.List(s.owned)
	if err != nil {
		slog.Error("smtp spool: scan failed", "error", err)
		return
	}
	if s.afterSpoolList != nil {
		s.afterSpoolList()
	}
	due := func(m SpoolMeta) bool { return startup || !m.NextAttempt.After(s.now()) }
	queued := 0
	for _, listed := range metas {
		if !due(listed) || !s.claim(listed.ID) {
			continue
		}
		m, err := s.spool.ReadMeta(listed.ID)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				slog.Error("smtp spool: cannot read metadata", "spool_id", listed.ID, "error", err)
			}
			s.unclaim(listed.ID)
			continue
		}
		if !due(m) {
			s.unclaim(m.ID)
			continue
		}
		if len(s.queue) >= cap(s.queue) || !s.reserve(m.Size) {
			s.unclaim(m.ID)
			break // budget exhausted; the rest wait for the next scan
		}
		select {
		case s.queue <- &spoolJob{meta: m, size: m.Size}:
			queued++
		default:
			s.release(m.Size)
			s.unclaim(m.ID)
		}
	}
	if queued > 0 {
		slog.Info("smtp spool: queued spooled messages", "count", queued, "recovery", startup)
	}
}

func (s *Server) worker(ctx context.Context, id int) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.queue:
			s.processJob(id, job)
		}
	}
}

// retryDelay backs off from the scan interval up to an hour.
func (s *Server) retryDelay(attempts int) time.Duration {
	d := s.limits.SpoolRetryInterval
	for i := 1; i < attempts && d < time.Hour; i++ {
		d *= 2
	}
	if d > time.Hour {
		d = time.Hour
	}
	return d
}

// processJob parses a spooled message once and stores it for every
// recipient not yet delivered, then removes it from the spool or schedules
// a retry.
//
// The job owns the message until it returns. Ownership is released last,
// after the delivered recipients and the retry state are written (or the
// message is removed or parked), so whoever claims the message next reads
// every recipient this attempt stored and never delivers it again.
func (s *Server) processJob(workerID int, job *spoolJob) {
	defer func() {
		s.release(job.size)
		s.unclaim(job.meta.ID)
	}()
	meta := job.meta

	data := job.data
	if data == nil {
		var err error
		if data, err = s.spool.ReadData(meta.ID); err != nil {
			slog.Error("smtp spool: cannot read message", "spool_id", meta.ID, "error", err)
			return
		}
	}

	pm := s.parse(meta, data)
	pending := meta.pending()
	var base InboundEmail
	if len(pending) > 0 {
		// Clean and sanitise the message once; only the recipient differs.
		base = InboundEmail{
			MessageID:    pm.MessageID,
			From:         meta.From,
			Subject:      pm.Subject,
			BodyText:     pm.Text,
			BodyHTML:     pm.HTML,
			Headers:      pm.Headers,
			SizeBytes:    meta.Size,
			Attachments:  pm.Attachments,
			ReceivedAt:   meta.ReceivedAt,
			ConnectingIP: meta.RemoteIP,
			DeliveryKey:  meta.DeliveryKey,
		}
		sanitizeInbound(&base)
		if base.BodyHTML != "" {
			base.BodyHTML = sanitizeBodyHTML(context.Background(), base.BodyHTML, s.sanitizeTimeout)
		}
		base.htmlSanitized = true
	}
	var lastErr error
	for _, rcpt := range pending {
		email := base
		email.To = clip(cleanText(rcpt), 320)

		// Detached from the server context so a shutdown does not abort an
		// insert half-way; bounded so a hung database cannot hold a worker.
		ctx, cancel := context.WithTimeout(context.Background(), s.processTimeout)
		err := s.handler.Process(ctx, &email)
		cancel()
		switch {
		case err == nil:
			meta.Delivered = append(meta.Delivered, rcpt)
		case errors.Is(err, ErrPermanent):
			slog.Warn("smtp: message not deliverable to recipient, dropping",
				"spool_id", meta.ID, "message_id", pm.MessageID, "to", rcpt, "from", meta.From, "reason", err)
			meta.Delivered = append(meta.Delivered, rcpt)
		default:
			lastErr = err
			slog.Error("smtp: failed to store message, will retry",
				"worker_id", workerID, "spool_id", meta.ID, "message_id", pm.MessageID,
				"to", rcpt, "from", meta.From, "attempt", meta.Attempts+1, "error", err)
		}
	}

	if s.beforeSpoolUpdate != nil && s.beforeSpoolUpdate() {
		return
	}
	if lastErr == nil {
		if err := s.spool.Remove(meta.ID); err != nil {
			slog.Error("smtp spool: failed to remove processed message", "spool_id", meta.ID, "error", err)
		}
		return
	}

	meta.Attempts++
	meta.LastError = lastErr.Error()
	meta.NextAttempt = s.now().Add(s.retryDelay(meta.Attempts))
	if s.now().Sub(meta.ReceivedAt) > s.limits.SpoolMaxAge {
		slog.Error("smtp spool: giving up on message after max age, moved to failed/",
			"spool_id", meta.ID, "message_id", pm.MessageID, "attempts", meta.Attempts, "error", lastErr)
		if err := s.spool.MoveToFailed(meta); err != nil {
			slog.Error("smtp spool: failed to park message", "spool_id", meta.ID, "error", err)
		}
		return
	}
	if err := s.spool.UpdateMeta(meta); err != nil {
		slog.Error("smtp spool: failed to record retry state", "spool_id", meta.ID, "error", err)
	}
}

// parse turns raw bytes into a parsedMessage, falling back to the raw text
// when the structure exceeds the limits (possible for messages spooled
// under older limits), the parser errors, or it exceeds its time budget.
func (s *Server) parse(meta SpoolMeta, data []byte) *parsedMessage {
	if err := ScanMIME(data, s.limits.MaxMIMEDepth, s.limits.MaxMIMEParts); err != nil {
		slog.Warn("smtp: message exceeds MIME limits, storing raw", "spool_id", meta.ID, "reason", err)
		return fallbackMessage(data)
	}
	env, err := s.parser.Parse(context.Background(), data)
	if err != nil {
		pm := fallbackMessage(data)
		slog.Warn("smtp: MIME parse failed, storing raw text",
			"spool_id", meta.ID, "message_id", pm.MessageID, "from", meta.From, "error", err)
		return pm
	}
	return fromEnvelope(env)
}
