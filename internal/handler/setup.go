package handler

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/mailer"
	"github.com/amjaradat01/burnerbyte/internal/middleware"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// Thin wrappers for testability
var (
	smtpDial = func(addr string) (*smtp.Client, error) {
		conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
		if err != nil {
			return nil, err
		}
		if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			_ = conn.Close()
			return nil, err
		}
		host, _, _ := net.SplitHostPort(addr)
		client, err := smtp.NewClient(conn, host)
		if err != nil {
			conn.Close()
			return nil, err
		}
		// Clear deadline — individual operations set their own via the smtp.Client
		if err := conn.SetDeadline(time.Time{}); err != nil {
			_ = client.Close()
			return nil, err
		}
		return client, nil
	}
	smtpPlainAuth = smtp.PlainAuth
	smtpTLSDial   = func(addr, host string) (net.Conn, error) {
		return tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", addr, &tls.Config{ServerName: host})
	}
	smtpNewClient = func(conn net.Conn, host string) (*smtp.Client, error) { return smtp.NewClient(conn, host) }
)

// smtpDialTest opens an SMTP connection (authenticating if a username is given),
// closes it, and reports the round-trip time. It performs NO SSRF validation:
// callers that accept untrusted input (the unauthenticated setup endpoint) must
// validate the host first. Authenticated callers testing an operator-configured
// relay (which may legitimately sit on a private network) call it directly.
func smtpDialTest(host string, port int, username, password string, useTLS bool) (time.Duration, error) {
	return smtpDialTestAt(fmt.Sprintf("%s:%d", host, port), host, username, password, useTLS)
}

// smtpDialTestAt connects to addr — which may be a validated IP literal —
// while continuing to use host as the TLS server name and the AUTH realm.
// Separating the two is what closes the DNS-rebinding window: the name is
// resolved once, by the caller, and the address it produced is what reaches
// the kernel.
func smtpDialTestAt(addr, host string, username, password string, useTLS bool) (time.Duration, error) {
	start := time.Now()
	if useTLS {
		conn, err := smtpTLSDial(addr, host)
		if err != nil {
			return time.Since(start), err
		}
		client, err := smtpNewClient(conn, host)
		if err != nil {
			return time.Since(start), err
		}
		defer client.Close()
		if username != "" {
			if err := client.Auth(smtpPlainAuth("", username, password, host)); err != nil {
				return time.Since(start), fmt.Errorf("authentication failed: %w", err)
			}
		}
		// The test has passed; a failed QUIT only means the server hung up first.
		_ = client.Quit()
		return time.Since(start), nil
	}
	conn, err := smtpDial(addr)
	if err != nil {
		return time.Since(start), err
	}
	defer conn.Close()
	// Explicitly issue EHLO so extensions (like STARTTLS) are populated.
	if err := conn.Hello("localhost"); err != nil {
		return time.Since(start), fmt.Errorf("EHLO failed: %w", err)
	}
	// Port 587 (submission) typically requires STARTTLS before AUTH.
	if ok, _ := conn.Extension("STARTTLS"); ok {
		if err := conn.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return time.Since(start), fmt.Errorf("STARTTLS failed: %w", err)
		}
	}
	if username != "" {
		if err := conn.Auth(smtpPlainAuth("", username, password, host)); err != nil {
			return time.Since(start), fmt.Errorf("authentication failed: %w", err)
		}
	}
	// The test has passed; a failed QUIT only means the server hung up first.
	_ = conn.Quit()
	return time.Since(start), nil
}

type SetupHandler struct {
	pool          *pgxpool.Pool
	userRepo      *postgres.UserRepo
	orgRepo       *postgres.OrgRepo
	domainRepo    *postgres.DomainRepo
	teamRepo      *postgres.TeamRepo
	sessionRepo   *postgres.SessionRepo
	sysConfigRepo *postgres.SystemConfigRepo
	tokens        *auth.TokenManager
	mailer        *mailer.Mailer
	cfg           *config.Config
	storageAdmin  *service.StorageAdminService
}

// SetStorageAdmin installs the storage provider service the wizard's storage
// step uses to test and save the chosen provider.
func (h *SetupHandler) SetStorageAdmin(s *service.StorageAdminService) { h.storageAdmin = s }

func NewSetupHandler(
	pool *pgxpool.Pool,
	userRepo *postgres.UserRepo,
	orgRepo *postgres.OrgRepo,
	domainRepo *postgres.DomainRepo,
	teamRepo *postgres.TeamRepo,
	sessionRepo *postgres.SessionRepo,
	sysConfigRepo *postgres.SystemConfigRepo,
	tokens *auth.TokenManager,
	mailer *mailer.Mailer,
	cfg *config.Config,
) *SetupHandler {
	return &SetupHandler{
		pool: pool, userRepo: userRepo, orgRepo: orgRepo,
		domainRepo: domainRepo, teamRepo: teamRepo,
		sessionRepo: sessionRepo, sysConfigRepo: sysConfigRepo,
		tokens: tokens, mailer: mailer, cfg: cfg,
	}
}

func (h *SetupHandler) Routes(r chi.Router, rl *middleware.RateLimiter) {
	r.Route("/setup", func(r chi.Router) {
		r.With(rl.PublicLimiter).Get("/status", h.Status)
		// Unauthenticated until setup completes, and the connectivity tests
		// report distinguishable errors plus a round-trip time — enough to
		// scan with. Rate-limited like the other public endpoints.
		r.With(rl.LoginLimiter).Post("/complete", h.Complete)
		r.With(rl.LoginLimiter).Post("/test-smtp", h.TestSMTP)
		r.With(rl.LoginLimiter).Post("/test-storage", h.TestStorage)
		r.With(rl.PublicLimiter).Get("/storage/kinds", h.StorageKinds)
	})
}

type SetupInput struct {
	// UseCookie opts into the httpOnly refresh-token cookie (browser clients);
	// the refresh token is then omitted from the JSON response.
	UseCookie bool `json:"use_cookie"`

	// Step 1: Admin (required)
	Admin struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
	} `json:"admin"`

	// Step 2: Organization (required)
	Org struct {
		Name    string  `json:"name"`
		Slug    string  `json:"slug,omitempty"`
		LogoURL *string `json:"logo_url,omitempty"`
	} `json:"org"`

	// Step 3: SMTP (required)
	SMTP struct {
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Password string `json:"password"`
		FromAddr string `json:"from_address"`
		FromName string `json:"from_name"`
	} `json:"smtp"`

	// Step 4: Storage (optional; the bundled storage when absent)
	Storage *setupStorageInput `json:"storage,omitempty"`

	// Step 5: Domain (required)
	Domain struct {
		DomainName string `json:"domain_name"`
	} `json:"domain"`

	// Step 6: Team (optional)
	Team *struct {
		Name string `json:"name"`
	} `json:"team,omitempty"`

	// Step 6: Branding (optional)
	Branding *struct {
		LogoURL *string `json:"logo_url,omitempty"`
	} `json:"branding,omitempty"`

	// Step 7: Invites (optional)
	Invites []struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	} `json:"invites,omitempty"`
}

// redactDSN reduces a connection string to "host:port/database" — enough for an
// operator to confirm which instance they are about to write to, with the
// credentials removed. Both URL DSNs and libpq keyword/value DSNs
// ("host=db port=5432 dbname=app password=...") are understood. A DSN that will
// not parse is reported as "(unparsable)" rather than echoed back, so a
// malformed value can never leak its password.
func redactDSN(dsn string) string {
	if strings.TrimSpace(dsn) == "" {
		return "(not configured)"
	}
	if !strings.Contains(dsn, "://") && strings.Contains(dsn, "=") {
		return redactKeywordDSN(dsn)
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return "(unparsable)"
	}
	if path := strings.TrimPrefix(u.Path, "/"); path != "" {
		return u.Host + "/" + path
	}
	return u.Host
}

// redactKeywordDSN summarises a libpq keyword/value DSN from its host, port and
// dbname keys only; no other value (password, sslkey, ...) can reach the
// output. Only the first host of a multi-host list is shown.
func redactKeywordDSN(dsn string) string {
	kv, ok := parseKeywordDSN(dsn)
	if !ok {
		return "(unparsable)"
	}
	host := strings.TrimSpace(strings.Split(kv["host"], ",")[0])
	if host == "" {
		host = strings.TrimSpace(strings.Split(kv["hostaddr"], ",")[0])
	}
	if host == "" {
		return "(unparsable)"
	}
	if strings.HasPrefix(host, "/") {
		host = "unix:" + host
	}
	if port := strings.TrimSpace(strings.Split(kv["port"], ",")[0]); port != "" {
		host += ":" + port
	}
	if db := kv["dbname"]; db != "" {
		return host + "/" + db
	}
	return host
}

// parseKeywordDSN parses libpq keyword/value syntax: whitespace-separated
// key=value pairs, spaces allowed around "=", values optionally single-quoted
// with \' and \\ escapes. It reports false on any syntax error.
func parseKeywordDSN(s string) (map[string]string, bool) {
	out := map[string]string{}
	i, n := 0, len(s)
	skipSpace := func() {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
	}
	for {
		skipSpace()
		if i >= n {
			return out, len(out) > 0
		}
		start := i
		for i < n && s[i] != '=' && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		key := s[start:i]
		skipSpace()
		if key == "" || i >= n || s[i] != '=' {
			return nil, false
		}
		i++ // '='
		skipSpace()
		var val strings.Builder
		if i < n && s[i] == '\'' {
			i++
			closed := false
			for i < n {
				c := s[i]
				if c == '\\' && i+1 < n {
					val.WriteByte(s[i+1])
					i += 2
					continue
				}
				if c == '\'' {
					closed = true
					i++
					break
				}
				val.WriteByte(c)
				i++
			}
			if !closed {
				return nil, false
			}
		} else {
			for i < n && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
				if s[i] == '\\' && i+1 < n {
					i++
				}
				val.WriteByte(s[i])
				i++
			}
		}
		out[key] = val.String()
	}
}

func (h *SetupHandler) Status(w http.ResponseWriter, r *http.Request) {
	completed, err := h.isSetupCompleted(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check setup status")
		return
	}

	body := map[string]any{"completed": completed}

	// Which datastores this instance is wired to. Database and Redis are the two
	// settings the wizard cannot change — they are resolved before the process
	// can connect — so showing them is the only way an operator can confirm they
	// are configuring the intended instance rather than, say, a local Postgres
	// left over from a previous run. Credentials are stripped, and the field is
	// withheld once setup completes, matching the test-* endpoints: before that
	// point anyone reachable can claim the instance anyway, so a hostname is not
	// the sensitive part.
	if !completed {
		body["datastores"] = map[string]string{
			"postgres": redactDSN(h.cfg.Database.URL),
			"redis":    redactDSN(h.cfg.Redis.URL),
		}
	}

	writeJSON(w, http.StatusOK, body)
}

func (h *SetupHandler) Complete(w http.ResponseWriter, r *http.Request) {
	var input SetupInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Store addresses in canonical form: users.email and invites.email are
	// matched exactly at login and invite acceptance.
	input.Admin.Email = domain.NormalizeEmail(input.Admin.Email)

	// Validate required fields
	if input.Admin.Email == "" || input.Admin.Password == "" || input.Admin.DisplayName == "" {
		writeError(w, http.StatusBadRequest, "admin email, password, and display name are required")
		return
	}
	if _, err := mail.ParseAddress(input.Admin.Email); err != nil {
		writeError(w, http.StatusBadRequest, "invalid admin email format")
		return
	}
	if err := auth.ValidateDisplayName(input.Admin.DisplayName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	orgName, err := service.ValidateOrgName(input.Org.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	input.Org.Name = orgName
	if input.SMTP.Host == "" || input.SMTP.Port == 0 || input.SMTP.FromAddr == "" {
		writeError(w, http.StatusBadRequest, "SMTP host, port, and from address are required")
		return
	}
	if strings.TrimSpace(input.Domain.DomainName) == "" {
		writeError(w, http.StatusBadRequest, "at least one domain is required")
		return
	}
	// The same rules as the normal endpoints. The wizard used to store the
	// domain name and logo URLs exactly as sent.
	domainName, err := service.NormalizeDomainName(input.Domain.DomainName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	input.Domain.DomainName = domainName
	if input.Org.LogoURL, err = setupLogoURL(input.Org.LogoURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if input.Branding != nil {
		if input.Branding.LogoURL, err = setupLogoURL(input.Branding.LogoURL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	var teamName string
	if input.Team != nil {
		teamName = strings.TrimSpace(input.Team.Name)
		if len(teamName) > 200 {
			writeError(w, http.StatusBadRequest, "team name must not exceed 200 characters")
			return
		}
	}
	invites, err := validateSetupInvites(input.Admin.Email, input.Invites)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Validate password policy
	if err := auth.ValidatePassword(input.Admin.Password, h.cfg.PasswordPolicy()); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Storage: a provider other than the bundled one is validated and
	// tested for real before anything is written, like a provider added by
	// the owner later. Refused settings leave setup open.
	var chosen *service.StorageProviderInput
	var chosenTest storage.ProbeResult
	if in, bundled := input.Storage.provider(); !bundled {
		if h.storageAdmin == nil {
			writeError(w, http.StatusServiceUnavailable, "storage providers cannot be configured here")
			return
		}
		if completed, _ := h.isSetupCompleted(r.Context()); completed {
			writeError(w, http.StatusConflict, "setup already completed")
			return
		}
		prepared, res, err := h.storageAdmin.PrepareSetupProvider(r.Context(), in)
		if err != nil {
			writeSetupStorageError(w, err, res)
			return
		}
		chosen, chosenTest = &prepared, res
	}

	// Run everything in a transaction
	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())

	// Check setup inside transaction with row lock to prevent TOCTOU race
	var completed bool
	if err := tx.QueryRow(r.Context(), "SELECT completed FROM setup_state WHERE id = TRUE FOR UPDATE").Scan(&completed); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check setup status")
		return
	}
	if completed {
		writeError(w, http.StatusConflict, "setup already completed")
		return
	}

	userRepoTx := h.userRepo.WithTx(tx)
	orgRepoTx := h.orgRepo.WithTx(tx)
	domainRepoTx := h.domainRepo.WithTx(tx)
	sessionRepoTx := h.sessionRepo.WithTx(tx)

	// Step 1: Create admin user
	hash, err := auth.HashPassword(input.Admin.Password, h.cfg.PasswordPolicy())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}
	now := time.Now()
	adminUser := &domain.User{
		ID:                uuid.New(),
		Email:             input.Admin.Email,
		DisplayName:       input.Admin.DisplayName,
		PasswordHash:      &hash,
		IsSystemAdmin:     true,
		EmailVerified:     true,
		PasswordChangedAt: &now,
	}
	if err := userRepoTx.Create(r.Context(), adminUser); err != nil {
		if errors.Is(err, postgres.ErrConflict) {
			writeError(w, http.StatusConflict, "admin email already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create admin user")
		return
	}

	// Step 2: Create organization
	slug := generateSlug(strings.TrimSpace(input.Org.Slug))
	if slug == "" {
		slug = generateSlug(input.Org.Name)
	}
	org := &domain.Organization{
		ID:      uuid.New(),
		Name:    input.Org.Name,
		Slug:    slug,
		LogoURL: input.Org.LogoURL,
	}
	if err := orgRepoTx.Create(r.Context(), org); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create organization")
		return
	}

	// Add admin as org owner
	membership := &domain.OrgMembership{
		ID:     uuid.New(),
		UserID: adminUser.ID,
		OrgID:  org.ID,
		Role:   "owner",
	}
	if err := orgRepoTx.CreateMembership(r.Context(), membership); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add admin to org")
		return
	}

	// Step 3: Save SMTP config to DB (within transaction)
	sysConfigRepoTx := h.sysConfigRepo.WithTx(tx)
	smtpConfig := config.MailerConfig{
		Host:     input.SMTP.Host,
		Port:     input.SMTP.Port,
		Username: input.SMTP.Username,
		Password: input.SMTP.Password,
		From:     input.SMTP.FromAddr,
	}
	if err := sysConfigRepoTx.Set(r.Context(), "mailer", smtpConfig); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save SMTP config")
		return
	}

	// Step 4: Storage. The chosen provider becomes the active one; without
	// one the bootstrap provider (bundled MinIO or local disk, from the
	// configuration) stays active.
	if chosen != nil {
		if _, err := h.storageAdmin.SaveSetupProvider(r.Context(), tx, *chosen, chosenTest, adminUser.ID); err != nil {
			if errors.Is(err, postgres.ErrSecretNeedsKey) {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to save the storage provider")
			return
		}
	}

	// Step 5: Add domain
	domainEntry := &domain.Domain{
		ID:         uuid.New(),
		OrgID:      org.ID,
		DomainName: input.Domain.DomainName,
	}
	if err := domainRepoTx.Create(r.Context(), domainEntry); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to add domain")
		return
	}

	// Step 6: Create team (optional)
	var teamEntry *domain.Team
	if teamName != "" {
		teamRepoTx := h.teamRepo.WithTx(tx)
		teamEntry = &domain.Team{
			ID:    uuid.New(),
			OrgID: org.ID,
			Name:  teamName,
			Slug:  generateSlug(teamName),
		}
		if err := teamRepoTx.Create(r.Context(), teamEntry); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create team")
			return
		}
		// Add admin as team lead
		teamMember := &domain.TeamMembership{
			ID:     uuid.New(),
			UserID: adminUser.ID,
			TeamID: teamEntry.ID,
			Role:   "lead",
		}
		if err := teamRepoTx.CreateMembership(r.Context(), teamMember); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to add admin to team")
			return
		}
		// Assign the wizard's domain to the team, as the step promises, with
		// the defaults of an assignment made from the Teams page: full access,
		// no settings overrides, assigned by the admin. The domain is not
		// verified yet; that is fine here because inbox creation refuses an
		// unverified domain, so the assignment becomes usable exactly when the
		// DNS records check out, with no further step.
		assignment := &domain.DomainAssignment{
			ID:          uuid.New(),
			TeamID:      teamEntry.ID,
			DomainID:    domainEntry.ID,
			AccessLevel: "full",
			AssignedBy:  &adminUser.ID,
		}
		if err := postgres.NewDomainAssignmentRepo(tx).Create(r.Context(), assignment); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to assign the domain to the team")
			return
		}
	}

	// Step 6: Branding (optional)
	if input.Branding != nil {
		if input.Branding.LogoURL != nil {
			org.LogoURL = input.Branding.LogoURL
		}
		if err := orgRepoTx.Update(r.Context(), org); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save branding")
			return
		}
	}

	// Step 7: Invites (optional, create records in DB before commit)
	type inviteWithToken struct {
		Email string
		Role  string
		Token string
	}
	var inviteRecords []inviteWithToken
	for _, inv := range invites {
		b := make([]byte, 32)
		rand.Read(b)
		token := hex.EncodeToString(b)
		invite := &domain.Invite{
			ID:        uuid.New(),
			OrgID:     org.ID,
			Email:     inv.Email,
			OrgRole:   inv.Role,
			Token:     token,
			InvitedBy: &adminUser.ID,
			ExpiresAt: time.Now().Add(h.cfg.RuntimeDefaults().InviteExpiryTTL),
		}
		if invite.ExpiresAt.Before(time.Now()) {
			invite.ExpiresAt = time.Now().Add(h.cfg.RuntimeDefaults().InviteExpiryTTL)
		}
		if err := orgRepoTx.CreateInvite(r.Context(), invite); err != nil {
			slog.Error("failed to create invite", "error", err, "email", inv.Email)
			writeError(w, http.StatusInternalServerError, "failed to create invite for "+inv.Email)
			return
		}
		inviteRecords = append(inviteRecords, inviteWithToken{Email: inv.Email, Role: inv.Role, Token: token})
	}

	// The account that completes setup is the platform owner: the one
	// account that can change storage and hand the role on.
	if err := postgres.NewPlatformOwnerRepo(tx).Assign(r.Context(), adminUser.ID, "setup"); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to record the platform owner")
		return
	}

	// Mark setup as completed
	_, err = tx.Exec(r.Context(),
		"UPDATE setup_state SET completed = TRUE, completed_at = $1, completed_by = $2 WHERE id = TRUE",
		now, adminUser.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to mark setup complete")
		return
	}

	// Create session for admin
	sessionID, family := uuid.New(), uuid.New()
	accessToken, err := h.tokens.GenerateFamilyAccessToken(adminUser.ID, adminUser.Email, adminUser.IsSystemAdmin, sessionID, family)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}
	rawRefresh, refreshHash, err := h.tokens.GenerateRefreshToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}
	session := &domain.Session{
		ID:               sessionID,
		UserID:           adminUser.ID,
		RefreshTokenHash: refreshHash,
		TokenFamily:      family,
		AuthenticatedAt:  &now,
		ExpiresAt:        time.Now().Add(h.tokens.RefreshTTL()),
	}
	if err := sessionRepoTx.Create(r.Context(), session); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit setup")
		return
	}

	// Apply in-memory config changes after successful commit
	h.cfg.Mailer = smtpConfig
	h.mailer.Reconfigure(smtpConfig)
	if chosen != nil {
		// Every process (api and smtpd) loads the new provider.
		h.storageAdmin.Broadcast(r.Context())
	}

	// Send invites asynchronously after commit
	if len(inviteRecords) > 0 {
		bgtask.Go("setup-invite-email", func(ctx context.Context) {
			for _, inv := range inviteRecords {
				inviteURL := fmt.Sprintf("%s/invite?token=%s", h.cfg.Server.FrontendURL, inv.Token)
				if err := h.mailer.SendContext(ctx, inv.Email, "You're invited to "+org.Name, "invite.html", map[string]string{
					"OrgName":     org.Name,
					"InviterName": "The platform admin",
					"AcceptURL":   inviteURL,
					"ExpiresIn":   mailer.HumanDuration(h.cfg.RuntimeDefaults().InviteExpiryTTL),
				}); err != nil {
					slog.Error("failed to send invite", "error", err, "email", inv.Email)
				}
			}
		})
	}

	respTokens := domain.TokenPair{
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
		ExpiresIn:    int64(h.tokens.AccessTTL().Seconds()),
	}
	if input.UseCookie {
		setRefreshCookie(w, r, h.cfg, rawRefresh)
		respTokens.RefreshToken = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":   adminUser,
		"org":    org,
		"tokens": respTokens,
	})
}

// setupInvite is one validated invite from the wizard.
type setupInvite struct {
	Email string
	Role  string
}

// validateSetupInvites applies the invite endpoints' rules to the wizard's
// invites: canonical, well-formed addresses (NormalizeInviteEmail) and an
// existing org role. Blank rows are skipped, as the form can leave one. An
// invalid row fails the request instead of being dropped with a log line, so
// the admin sees which invite was wrong; nothing has been written yet. The
// admin's own address and duplicates are refused, as the normal endpoint
// refuses inviting an existing member. The MX/DNS lookup the invite endpoint
// performs is not repeated here.
func validateSetupInvites(adminEmail string, in []struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}) ([]setupInvite, error) {
	out := make([]setupInvite, 0, len(in))
	seen := map[string]bool{}
	for _, inv := range in {
		if strings.TrimSpace(inv.Email) == "" {
			continue
		}
		email, err := service.NormalizeInviteEmail(inv.Email)
		if err != nil {
			return nil, fmt.Errorf("invite %q: %v", inv.Email, err)
		}
		role, err := service.ValidateInviteOrgRole(inv.Role)
		if err != nil {
			return nil, fmt.Errorf("invite %q: %v", email, err)
		}
		if email == adminEmail {
			return nil, fmt.Errorf("invite %q: this is the admin account being created", email)
		}
		if seen[email] {
			return nil, fmt.Errorf("invite %q is listed more than once", email)
		}
		seen[email] = true
		out = append(out, setupInvite{Email: email, Role: role})
	}
	return out, nil
}

// setupLogoURL trims an optional logo URL: empty means none, anything else
// must pass the org branding rule.
func setupLogoURL(v *string) (*string, error) {
	if v == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*v)
	if trimmed == "" {
		return nil, nil
	}
	if err := service.ValidateLogoURL(trimmed); err != nil {
		return nil, err
	}
	return &trimmed, nil
}

func (h *SetupHandler) isSetupCompleted(ctx context.Context) (bool, error) {
	var completed bool
	err := h.pool.QueryRow(ctx, "SELECT completed FROM setup_state WHERE id = TRUE").Scan(&completed)
	if err != nil {
		return false, err
	}
	return completed, nil
}

func generateSlug(name string) string {
	slug := ""
	for _, c := range name {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			slug += string(c)
		} else if c >= 'A' && c <= 'Z' {
			slug += string(c + 32)
		} else if c == ' ' {
			slug += "-"
		}
	}
	return slug
}

// TestSMTP tests SMTP connectivity with the provided credentials.
// This is an unauthenticated endpoint available during setup.
func (h *SetupHandler) TestSMTP(w http.ResponseWriter, r *http.Request) {
	completed, _ := h.isSetupCompleted(r.Context())
	if completed {
		writeError(w, http.StatusForbidden, "setup already completed")
		return
	}

	var input struct {
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Password string `json:"password"`
		TLS      bool   `json:"tls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if input.Host == "" || input.Port == 0 {
		writeError(w, http.StatusBadRequest, "host and port are required")
		return
	}

	// Resolve once and dial the address that resolution produced. Handing the
	// hostname to the dialer instead would resolve it a second time, and a
	// record with a short TTL could answer 127.0.0.1 on that second lookup.
	resolveHost := input.Host
	if h2, _, err := net.SplitHostPort(resolveHost); err == nil {
		resolveHost = h2
	}
	ips, err := netguard.ResolveSafe(r.Context(), resolveHost)
	if err != nil {
		var blocked *netguard.ErrBlocked
		if errors.As(err, &blocked) {
			writePrivateAddressRefused(w)
			return
		}
		writeError(w, http.StatusBadRequest, "cannot resolve host")
		return
	}

	dialAddr := net.JoinHostPort(ips[0].String(), strconv.Itoa(input.Port))
	elapsed, testErr := smtpDialTestAt(dialAddr, resolveHost, input.Username, input.Password, input.TLS)
	if testErr != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success":       false,
			"message":       testErr.Error(),
			"response_time": elapsed.String(),
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":       true,
		"message":       fmt.Sprintf("Connected to %s:%d successfully", input.Host, input.Port),
		"response_time": elapsed.String(),
	})
}

// setupStorageInput is the wizard's storage step. kind "bundled" (or no
// storage step at all) keeps the storage configured in config.yaml /
// BB_MINIO_* (the bundled MinIO, or the local directory). Any other kind is
// a provider with its settings in config and secret, as the admin API takes
// them. The 1.29 wizard's flat fields (provider, endpoint, access_key,
// secret_key, bucket, region, use_ssl) are still accepted and mean a MinIO
// or S3-compatible endpoint.
type setupStorageInput struct {
	Kind   string                 `json:"kind,omitempty"`
	Name   string                 `json:"name,omitempty"`
	Config storage.ProviderConfig `json:"config"`
	Secret storage.ProviderSecret `json:"secret"`

	Provider  string `json:"provider,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	SecretKey string `json:"secret_key,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Region    string `json:"region,omitempty"`
	UseSSL    bool   `json:"use_ssl,omitempty"`
}

// setupKindBundled is the wizard's name for the configured storage.
const setupKindBundled = "bundled"

// provider maps the step to a provider, or reports the bundled storage.
func (in *setupStorageInput) provider() (service.StorageProviderInput, bool) {
	if in == nil {
		return service.StorageProviderInput{}, true
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == setupKindBundled {
		return service.StorageProviderInput{}, true
	}
	if kind == "" {
		if strings.TrimSpace(in.Endpoint) == "" {
			return service.StorageProviderInput{}, true
		}
		cfg := storage.ProviderConfig{
			Endpoint: in.Endpoint, Bucket: in.Bucket, UseSSL: in.UseSSL,
			AuthMode: storage.AuthAccessKey, AccessKeyID: in.AccessKey, CreateBucket: true,
		}
		if cfg.Bucket == "" {
			cfg.Bucket = "burnerbyte"
		}
		kind = storage.KindMinIO
		if in.Provider == storage.KindS3 {
			kind = storage.KindS3
			cfg.Region = in.Region
			if cfg.Region == "" {
				cfg.Region = "us-east-1"
			}
		}
		return service.StorageProviderInput{Kind: kind, Name: in.Name, Config: cfg,
			Secret: storage.ProviderSecret{SecretAccessKey: in.SecretKey}}, false
	}
	return service.StorageProviderInput{Kind: kind, Name: in.Name, Config: in.Config, Secret: in.Secret}, false
}

// storagePrivateAddressMessage explains why the wizard refuses a storage
// endpoint on a private network. Unlike the mail relay, storage settings the
// wizard cannot test are not saved: a provider is only ever saved after a
// passing connection test.
const storagePrivateAddressMessage = "This storage endpoint is on a private network, so the setup wizard cannot use it. " +
	"Choose the bundled storage, or allow the network with security.storage_allowed_cidrs (BB_SECURITY_STORAGE_ALLOWED_CIDRS) and try again."

// writeSetupStorageError answers a refused storage step.
func writeSetupStorageError(w http.ResponseWriter, err error, res storage.ProbeResult) {
	var pf *service.ProbeFailedError
	switch {
	case errors.Is(err, service.ErrEndpointBlocked):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": storagePrivateAddressMessage, "code": "private_address"})
	case storage.IsValidationError(err):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.As(err, &pf):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error": "the storage connection test failed: " + res.Message, "code": "storage_test_failed", "test": res,
		})
	default:
		slog.Error("setup storage step", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to check the storage settings")
	}
}

// StorageKinds lists the storage providers the wizard can choose from, with
// the settings and sign-in methods each takes. "bundled" is the storage
// configured for this install.
func (h *SetupHandler) StorageKinds(w http.ResponseWriter, r *http.Request) {
	bundled := "local"
	if h.cfg.MinIO.Endpoint != "" {
		bundled = storage.KindMinIO
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bundled": map[string]any{"kind": bundled, "endpoint_configured": h.cfg.MinIO.Endpoint != ""},
		"kinds":   storage.KindCatalog(),
	})
}

// TestStorage tests storage settings before setup: a real write, read, list
// and delete of a probe object. kind "bundled" tests the configured storage;
// any other kind is checked against the SSRF guard first. Unauthenticated
// until setup completes.
func (h *SetupHandler) TestStorage(w http.ResponseWriter, r *http.Request) {
	completed, _ := h.isSetupCompleted(r.Context())
	if completed {
		writeError(w, http.StatusForbidden, "setup already completed")
		return
	}
	if h.storageAdmin == nil {
		writeError(w, http.StatusServiceUnavailable, "storage providers cannot be tested here")
		return
	}
	var input setupStorageInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	start := time.Now()
	in, bundled := input.provider()
	var res storage.ProbeResult
	kind := in.Kind
	if bundled {
		var err error
		if res, kind, err = h.storageAdmin.TestBootstrap(r.Context()); err != nil {
			writeInternalError(w, err)
			return
		}
	} else {
		var err error
		if res, err = h.storageAdmin.TestUnsaved(r.Context(), in); err != nil {
			writeSetupStorageError(w, err, res)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":       res.OK,
		"message":       res.Message,
		"kind":          kind,
		"steps":         res.Steps,
		"response_time": time.Since(start).String(),
	})
}

// privateAddressMessage explains why the wizard refuses to test a host on a
// private network. Before setup completes these endpoints answer anyone, so
// letting them connect to internal addresses would turn the wizard into a
// probe of the operator's network. The same settings are saved regardless and
// can be tested from Settings → System, which only signed-in admins reach.
const privateAddressMessage = "This host is on a private network, so the setup wizard cannot test it before an admin account exists. " +
	"The settings are still saved when you finish; test them from Settings → System after setup."

// writePrivateAddressRefused answers 400 with code "private_address", which
// the wizard shows as "not tested" rather than as a failed connection.
func writePrivateAddressRefused(w http.ResponseWriter) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": privateAddressMessage, "code": "private_address"})
}
