package domain

import (
	"time"

	"github.com/google/uuid"
)

type User struct {
	ID                uuid.UUID  `json:"id"`
	Email             string     `json:"email"`
	DisplayName       string     `json:"display_name"`
	PasswordHash      *string    `json:"-"`
	SSOProvider       *string    `json:"sso_provider,omitempty"`
	SSOSubject        *string    `json:"-"`
	IsSystemAdmin     bool       `json:"is_system_admin"`
	EmailVerified     bool       `json:"email_verified"`
	PasswordChangedAt *time.Time `json:"-"`
	AuthMethodLock    *string    `json:"auth_method_lock,omitempty"`
	Timezone          *string    `json:"timezone,omitempty"`
	DateFormat        *string    `json:"date_format,omitempty"`
	TimeFormat        *string    `json:"time_format,omitempty"`
	MaxSessions       *int       `json:"max_sessions,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	LastLoginAt       *time.Time `json:"last_login_at,omitempty"`
}

type CreateUserInput struct {
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
	InviteToken string `json:"invite_token,omitempty"`
}

type LoginInput struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type TokenPair struct {
	AccessToken string `json:"access_token"`
	// RefreshToken is omitted in cookie-mode responses, where it travels only
	// via the httpOnly Set-Cookie header.
	RefreshToken string `json:"refresh_token,omitempty"`
	ExpiresIn    int64  `json:"expires_in"`
}

type RefreshInput struct {
	RefreshToken string `json:"refresh_token"`
}

type ForgotPasswordInput struct {
	Email string `json:"email"`
}

type ResetPasswordInput struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

type ChangePasswordInput struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

type UpdateProfileInput struct {
	DisplayName *string `json:"display_name,omitempty"`
	Timezone    *string `json:"timezone,omitempty"`
	DateFormat  *string `json:"date_format,omitempty"`
	TimeFormat  *string `json:"time_format,omitempty"`
}

type DeleteAccountInput struct {
	Password string `json:"password"`
}

type ResolveLoginInput struct {
	PendingToken    string    `json:"pending_token"`
	RevokeSessionID uuid.UUID `json:"revoke_session_id"`
}

type Session struct {
	ID               uuid.UUID `json:"id"`
	UserID           uuid.UUID `json:"user_id"`
	RefreshTokenHash string    `json:"-"`
	TokenFamily      uuid.UUID `json:"-"`
	IPAddress        *string   `json:"ip_address,omitempty"`
	UserAgent        *string   `json:"user_agent,omitempty"`
	SSOProviderName  *string   `json:"sso_provider_name,omitempty"`
	LastUsedAt       time.Time `json:"last_used_at"`
	ExpiresAt        time.Time `json:"expires_at"`
	Revoked          bool      `json:"-"`
	CreatedAt        time.Time `json:"created_at"`
	// RotatedAt and ReplacedBy are set when a refresh retired this session in
	// favour of ReplacedBy (as opposed to a sign-out or revocation).
	RotatedAt  *time.Time `json:"-"`
	ReplacedBy *uuid.UUID `json:"-"`
	// AuthenticatedAt is when the user last proved their identity for this
	// sign-in (password, SSO, or SSO re-authentication). Rotation carries it
	// forward. Nil when unknown, which counts as "not recent".
	AuthenticatedAt *time.Time `json:"-"`
}
