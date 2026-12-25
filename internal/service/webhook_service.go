package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

type WebhookService struct {
	webhookRepo  *postgres.WebhookRepo
	disableAfter int
	// guard judges where a webhook URL may point: internal address space is
	// refused unless security.webhook_allowed_cidrs opens a range of it. The
	// dispatcher applies the same Guard when it dials.
	guard *netguard.Guard
}

func NewWebhookService(webhookRepo *postgres.WebhookRepo) *WebhookService {
	return &WebhookService{webhookRepo: webhookRepo}
}

// SetDisableAfter records the consecutive-failure threshold the dispatcher
// applies (defaults.webhook_disable_after), so responses can report it next
// to consecutive_failures. 0 or less means webhooks are never auto-disabled.
func (s *WebhookService) SetDisableAfter(n int) {
	if n < 0 {
		n = 0
	}
	s.disableAfter = n
}

// SetNetGuard sets the address policy webhook URLs are checked against (nil
// blocks all internal space). It must match the dispatcher's.
func (s *WebhookService) SetNetGuard(g *netguard.Guard) {
	s.guard = g
}

// MaxSecretOverlap caps a rotation's overlap window.
const MaxSecretOverlap = 7 * 24 * time.Hour

// ErrWebhookSecretUnavailableEnable refuses to turn on a webhook whose
// signing secret cannot be read on this server: it would only skip every
// delivery. It is a 409.
var ErrWebhookSecretUnavailableEnable error = &conflictError{msg: "this webhook's signing secret cannot be read on this server, so it cannot be enabled: " +
	"rotate the secret (POST .../rotate-secret), or configure the ENCRYPTION_KEY it was encrypted with, then enable the webhook"}

// newWebhookSecret returns a random signing secret of
// postgres.WebhookSecretLen hex characters (32 random bytes). Every secret
// comes from here; none is ever supplied by a user.
func newWebhookSecret() (string, error) {
	b := make([]byte, postgres.WebhookSecretLen/2)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate webhook secret: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// present prepares a webhook for a response: it never carries the secret
// (create and rotate-secret put it back explicitly) and reports the
// auto-disable threshold.
func (s *WebhookService) present(w *domain.Webhook) {
	w.Secret = ""
	w.PreviousSecret = ""
	w.DisableAfter = s.disableAfter
}

var validEvents = map[string]bool{
	"email.received": true, "inbox.created": true, "inbox.expired": true,
}

func (s *WebhookService) Create(ctx context.Context, teamID, userID uuid.UUID, input domain.CreateWebhookInput) (*domain.Webhook, error) {
	if err := validateWebhookURL(input.URL, s.guard); err != nil {
		return nil, err
	}
	if err := validateWebhookEvents(input.Events); err != nil {
		return nil, err
	}

	secret, err := newWebhookSecret()
	if err != nil {
		return nil, err
	}

	w := &domain.Webhook{
		ID: uuid.New(), TeamID: teamID, CreatedBy: userID,
		URL: input.URL, Secret: secret, Events: input.Events, Active: true,
	}
	if err := s.webhookRepo.Create(ctx, w); err != nil {
		return nil, err
	}
	w.DisableAfter = s.disableAfter
	return w, nil
}

func (s *WebhookService) List(ctx context.Context, teamID uuid.UUID, page, perPage int) ([]domain.Webhook, int, error) {
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)
	webhooks, total, err := s.webhookRepo.ListByTeam(ctx, teamID, page, perPage)
	if err != nil {
		return nil, 0, err
	}
	for i := range webhooks {
		s.present(&webhooks[i])
	}
	return webhooks, total, nil
}

// Summary counts the team's webhooks by state (the list's header).
func (s *WebhookService) Summary(ctx context.Context, teamID uuid.UUID) (postgres.WebhookSummary, error) {
	return s.webhookRepo.SummaryByTeam(ctx, teamID)
}

func (s *WebhookService) GetByID(ctx context.Context, teamID, id uuid.UUID) (*domain.Webhook, error) {
	w, err := s.webhookRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if w.TeamID != teamID {
		return nil, notFound("webhook not found")
	}
	s.present(w)
	return w, nil
}

func (s *WebhookService) Update(ctx context.Context, teamID, id uuid.UUID, input domain.UpdateWebhookInput) (*domain.Webhook, error) {
	w, err := s.webhookRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if w.TeamID != teamID {
		return nil, notFound("webhook not found")
	}
	if input.URL != nil {
		if err := validateWebhookURL(*input.URL, s.guard); err != nil {
			return nil, err
		}
		w.URL = *input.URL
	}
	if input.Events != nil {
		// Same rule as Create: an unknown event used to be stored verbatim and
		// silently never fire.
		if err := validateWebhookEvents(input.Events); err != nil {
			return nil, err
		}
		w.Events = input.Events
	}
	if input.Active != nil {
		// Turning a webhook on whose secret cannot be read (encrypted with
		// a key this server does not have, or ciphertext that lost its
		// encryption flag in a 000059 rollback) would sign nothing: every
		// delivery is skipped. Rotating the secret clears the state.
		if *input.Active && !w.Active && w.SecretUnavailable {
			return nil, ErrWebhookSecretUnavailableEnable
		}
		w.Active = *input.Active
	}
	if err := s.webhookRepo.Update(ctx, w); err != nil {
		return nil, err
	}
	// Re-read: re-activation resets the failure streak and disable reason
	// in SQL, and the response must show the stored state.
	fresh, err := s.webhookRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	s.present(fresh)
	return fresh, nil
}

// ParseSecretOverlap parses a rotation's overlap window: "" or "0" for none,
// otherwise a Go duration between 1m and MaxSecretOverlap.
func ParseSecretOverlap(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid overlap: use a duration such as 24h")
	}
	if d == 0 {
		return 0, nil
	}
	if d < time.Minute || d > MaxSecretOverlap {
		return 0, fmt.Errorf("overlap must be between 1m and %s", MaxSecretOverlap)
	}
	return d, nil
}

// RotateSecret replaces the webhook's signing secret and returns the webhook
// with the new secret, which is shown this once. During overlap the old
// secret also signs every delivery, so receivers can switch without
// rejecting events; 0 retires it at once.
func (s *WebhookService) RotateSecret(ctx context.Context, teamID, id uuid.UUID, overlap time.Duration) (*domain.Webhook, error) {
	if overlap < 0 || overlap > MaxSecretOverlap {
		return nil, fmt.Errorf("overlap must be between 0 and %s", MaxSecretOverlap)
	}
	w, err := s.webhookRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("webhook not found")
		}
		return nil, err
	}
	if w.TeamID != teamID {
		return nil, notFound("webhook not found")
	}
	if w.SecretUnavailable && overlap > 0 {
		// The old secret cannot sign anything, so an overlap would not help
		// receivers; refuse rather than pretend.
		return nil, fmt.Errorf("the current secret cannot be decrypted, so it cannot overlap with the new one; rotate without an overlap")
	}
	secret, err := newWebhookSecret()
	if err != nil {
		return nil, err
	}
	rotated, err := s.webhookRepo.RotateSecret(ctx, id, secret, overlap)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("webhook not found")
		}
		return nil, err
	}
	s.present(rotated)
	rotated.Secret = secret
	return rotated, nil
}

func (s *WebhookService) Delete(ctx context.Context, teamID, id uuid.UUID) error {
	w, err := s.webhookRepo.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return notFound("webhook not found")
		}
		return err
	}
	if w.TeamID != teamID {
		return notFound("webhook not found")
	}
	return s.webhookRepo.Delete(ctx, id)
}

func (s *WebhookService) ListDeliveryLogs(ctx context.Context, teamID, webhookID uuid.UUID, page, perPage int) ([]domain.WebhookDeliveryLog, int, error) {
	w, err := s.webhookRepo.GetByID(ctx, webhookID)
	if err != nil {
		return nil, 0, err
	}
	if w.TeamID != teamID {
		return nil, 0, notFound("webhook not found")
	}
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)
	return s.webhookRepo.ListDeliveryLogs(ctx, webhookID, page, perPage)
}

// GetWebhookStats returns delivery statistics for a webhook of the given team.
// The webhook is bound to the team (as in ListDeliveryLogs) so a team member
// cannot read another team's — or another org's — webhook stats by id.
func (s *WebhookService) GetWebhookStats(ctx context.Context, teamID, webhookID uuid.UUID) (*domain.WebhookStats, error) {
	w, err := s.webhookRepo.GetByID(ctx, webhookID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("webhook not found")
		}
		return nil, err
	}
	if w.TeamID != teamID {
		return nil, notFound("webhook not found")
	}
	return s.webhookRepo.GetWebhookStats(ctx, webhookID)
}

func validateWebhookEvents(events []string) error {
	for _, e := range events {
		if !validEvents[e] {
			return fmt.Errorf("invalid event: %s", e)
		}
	}
	return nil
}

// validateWebhookURL checks that a webhook URL is syntactically valid and
// does not point to private/internal IP ranges (SSRF prevention), other than
// those the guard lets through.
func validateWebhookURL(rawURL string, guard *netguard.Guard) error {
	u, err := url.ParseRequestURI(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("webhook URL must use http or https")
	}
	// Over http the payload and its HMAC signature travel in clear text, so
	// anyone on the path reads every delivered event. Internal hosts are
	// rejected further down regardless, which leaves plain-http webhooks
	// pointing at public endpoints — always the wrong choice.
	//
	// Validation runs on create and update only, so webhooks already stored
	// keep delivering; an operator is asked to switch to https the next time
	// they edit one.
	if u.Scheme == "http" && !allowInsecureWebhookURLs {
		return fmt.Errorf("webhook URL must use https")
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("webhook URL must have a hostname")
	}
	// Block obvious internal hostnames
	lower := strings.ToLower(host)
	if lower == "localhost" || lower == "127.0.0.1" || lower == "::1" || lower == "0.0.0.0" {
		return fmt.Errorf("webhook URL cannot target localhost")
	}
	if strings.HasSuffix(lower, ".internal") || strings.HasSuffix(lower, ".local") {
		return fmt.Errorf("webhook URL cannot target internal hostnames")
	}
	// Resolve and reject internal space. This is a friendly up-front error;
	// the dispatcher re-validates at dial time, which is what actually holds
	// against a record that changes between now and delivery.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := guard.ResolveSafe(ctx, host); err != nil {
		var blocked *netguard.ErrBlocked
		if errors.As(err, &blocked) {
			return fmt.Errorf("webhook URL resolves to a private/internal IP address")
		}
		return fmt.Errorf("cannot resolve webhook hostname: %s", host)
	}
	return nil
}

// allowInsecureWebhookURLs relaxes the https requirement. It exists so tests
// and local development can point a webhook at a plain-HTTP listener; it is
// never set in a running server.
var allowInsecureWebhookURLs = false
