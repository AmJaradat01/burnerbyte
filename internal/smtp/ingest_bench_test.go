package smtp

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/audit"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
	"github.com/amjaradat01/burnerbyte/internal/webhook"
)

// BenchmarkIngest measures how fast smtpd stores received mail: each
// operation stores one message for benchRecipients recipients through the
// real Handler (PostgreSQL, Redis, audit, realtime publish, webhook lookup),
// with benchWorkers messages in flight, as the spool workers run them.
// Run it with
//
//	TEST_DATABASE_URL=... TEST_REDIS_URL=... go test -run '^$' -bench Ingest -benchtime 2000x ./internal/smtp
const (
	benchRecipients = 3
	benchWorkers    = 4
)

func benchPool(b *testing.B) *pgxpool.Pool {
	b.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		b.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		b.Skip(err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		pool.Close()
		b.Skip(err)
	}
	b.Cleanup(pool.Close)
	return pool
}

func BenchmarkIngest(b *testing.B) {
	pool := benchPool(b)
	ctx := context.Background()

	org, team, dom, asg, user := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	short := org.String()[:8]
	domainName := "bench-" + dom.String()[:12] + ".example.com"
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, name, slug, settings) VALUES ($1,$2,$3,'{}'::jsonb)`, []any{org, "Bench " + short, "bench-" + short}},
		{`INSERT INTO teams (id, org_id, name, slug, is_archived, settings) VALUES ($1,$2,$3,$4,false,'{}'::jsonb)`, []any{team, org, "Bench " + short, "bench-" + short}},
		{`INSERT INTO domains (id, org_id, domain_name, mx_verified, txt_verified) VALUES ($1,$2,$3,true,true)`, []any{dom, org, domainName}},
		{`INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, []any{asg, team, dom}},
		{`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,$3,false)`, []any{user, "bench-" + user.String()[:12] + "@corp.test", "Bench"}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			b.Fatal(err)
		}
	}
	b.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, org)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, user)
	})
	addrs := make([]string, benchRecipients)
	for i := range addrs {
		id := uuid.New()
		local := "b" + id.String()[:10]
		addrs[i] = local + "@" + domainName
		if _, err := pool.Exec(ctx,
			`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
			 VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7)`,
			id, asg, dom, user, local, addrs[i], time.Now().Add(time.Hour)); err != nil {
			b.Fatal(err)
		}
	}

	h := benchHandler(b, pool)
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Cleanup(func() { slog.SetDefault(prev) })
	subj := fmt.Sprintf("bench %s", short)
	var seq atomic.Int64
	b.ResetTimer()
	start := time.Now()
	var wg sync.WaitGroup
	next := make(chan int)
	errs := make(chan error, benchWorkers)
	for w := 0; w < benchWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range next {
				n := seq.Add(1)
				key := fmt.Sprintf("%032x", uuid.New())
				for _, to := range addrs {
					err := h.Process(ctx, &InboundEmail{
						MessageID: fmt.Sprintf("<%d@bench.test>", n), From: "sender@bench.test", To: to,
						Subject: subj, BodyText: "Hello from the ingest benchmark.", Headers: map[string]string{"From": "sender@bench.test", "Date": "x"},
						SizeBytes: 512, ReceivedAt: time.Now(), DeliveryKey: key,
					})
					if err != nil {
						select {
						case errs <- err:
						default:
						}
						return
					}
				}
			}
		}()
	}
	for i := 0; i < b.N; i++ {
		next <- i
	}
	close(next)
	wg.Wait()
	elapsed := time.Since(start)
	b.StopTimer()
	select {
	case err := <-errs:
		b.Fatal(err)
	default:
	}
	b.ReportMetric(float64(b.N)/elapsed.Seconds(), "msgs/s")
	b.ReportMetric(float64(b.N*benchRecipients)/elapsed.Seconds(), "emails/s")
}

func benchHandler(b *testing.B, pool *pgxpool.Pool) *Handler {
	b.Helper()
	client := redistest.Client(b)
	auditRec := audit.NewRecorder(service.NewAuditService(postgres.NewAuditRepo(pool)))
	dispatcher := webhook.NewDispatcher(postgres.NewWebhookRepo(pool), time.Second, 1)
	return NewHandler(postgres.NewInboxRepo(pool), redisrepo.NewInboxRepo(client), postgres.NewEmailRepo(pool),
		postgres.NewDomainAssignmentRepo(pool), dispatcher, nil, nil, nil, nil, realtime.NewPublisher(client), auditRec)
}
