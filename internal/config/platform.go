package config

import (
	"encoding/json"
	"time"
)

// PlatformSettings is the "platform" record of system_configs: the settings
// a system admin changes at runtime with PUT /admin/platform. The handler and
// LoadFromDB both apply it with ApplyPlatformSettings, so a value saved
// there is the value the platform runs with after a restart.
//
// A number that is zero or negative, and a TTL that is empty, zero or not a
// duration, means "not set": it leaves the current value, which comes from
// the config file or the environment until a value is saved.
type PlatformSettings struct {
	AllowRegistration    bool   `json:"allow_registration"`
	EmailVerification    bool   `json:"email_verification"`
	PasswordMinLength    int    `json:"password_min_length"`
	PasswordRequireUpper bool   `json:"password_require_upper"`
	PasswordRequireLower bool   `json:"password_require_lower"`
	PasswordRequireNum   bool   `json:"password_require_number"`
	PasswordRequireSpec  bool   `json:"password_require_special"`
	LockoutMaxAttempts   int    `json:"lockout_max_attempts"`
	LockoutDurationMins  int    `json:"lockout_duration_mins"`
	Timezone             string `json:"timezone"`
	DateFormat           string `json:"date_format"`
	TimeFormat           string `json:"time_format"`
	DefaultInboxTTL      string `json:"default_inbox_ttl"`
	MaxInboxTTL          string `json:"max_inbox_ttl"`
	MaxAttachmentSizeMB  int    `json:"max_attachment_size_mb"`
	MaxDomains           int    `json:"max_domains"`
	MaxTeams             int    `json:"max_teams"`
	MaxInboxesPerDomain  int    `json:"max_inboxes_per_domain"`
	MaxSessionsPerUser   int    `json:"max_sessions_per_user"`
	DemoEnabled          bool   `json:"demo_enabled"`
}

// PlatformSettings returns the platform settings the server runs with. A
// TTL of zero is reported as "".
func (c *Config) PlatformSettings() PlatformSettings {
	c.mu.RLock()
	defer c.mu.RUnlock()
	ttl := func(d time.Duration) string {
		if d <= 0 {
			return ""
		}
		return d.String()
	}
	return PlatformSettings{
		AllowRegistration:    c.Defaults.AllowRegistration,
		EmailVerification:    c.EmailVerification.Enabled,
		PasswordMinLength:    c.Password.MinLength,
		PasswordRequireUpper: c.Password.RequireUppercase,
		PasswordRequireLower: c.Password.RequireLowercase,
		PasswordRequireNum:   c.Password.RequireNumber,
		PasswordRequireSpec:  c.Password.RequireSpecial,
		LockoutMaxAttempts:   c.Lockout.MaxAttempts,
		LockoutDurationMins:  int(c.Lockout.Duration.Minutes()),
		Timezone:             c.Defaults.Timezone,
		DateFormat:           c.Defaults.DateFormat,
		TimeFormat:           c.Defaults.TimeFormat,
		DefaultInboxTTL:      ttl(c.Defaults.DefaultInboxTTL),
		MaxInboxTTL:          ttl(c.Defaults.MaxInboxTTL),
		MaxAttachmentSizeMB:  c.Defaults.MaxAttachmentSizeMB,
		MaxDomains:           c.Defaults.MaxDomains,
		MaxTeams:             c.Defaults.MaxTeams,
		MaxInboxesPerDomain:  c.Defaults.MaxInboxesPerDomain,
		MaxSessionsPerUser:   c.Defaults.MaxSessionsPerUser,
		DemoEnabled:          c.Demo.Enabled,
	}
}

// Over returns p with every field that is not set (see PlatformSettings)
// taken from cur. Saving the result records what the server will run with,
// so a restart restores exactly that.
func (p PlatformSettings) Over(cur PlatformSettings) PlatformSettings {
	num := func(v, c int) int {
		if v > 0 {
			return v
		}
		return c
	}
	ttl := func(v, c string) string {
		if positiveDuration(v) > 0 {
			return v
		}
		return c
	}
	p.PasswordMinLength = num(p.PasswordMinLength, cur.PasswordMinLength)
	p.LockoutMaxAttempts = num(p.LockoutMaxAttempts, cur.LockoutMaxAttempts)
	p.LockoutDurationMins = num(p.LockoutDurationMins, cur.LockoutDurationMins)
	p.DefaultInboxTTL = ttl(p.DefaultInboxTTL, cur.DefaultInboxTTL)
	p.MaxInboxTTL = ttl(p.MaxInboxTTL, cur.MaxInboxTTL)
	p.MaxAttachmentSizeMB = num(p.MaxAttachmentSizeMB, cur.MaxAttachmentSizeMB)
	p.MaxDomains = num(p.MaxDomains, cur.MaxDomains)
	p.MaxTeams = num(p.MaxTeams, cur.MaxTeams)
	p.MaxInboxesPerDomain = num(p.MaxInboxesPerDomain, cur.MaxInboxesPerDomain)
	p.MaxSessionsPerUser = num(p.MaxSessionsPerUser, cur.MaxSessionsPerUser)
	return p
}

// ApplyPlatformSettings makes p the running platform settings, under the
// config lock. Fields that are not set (see PlatformSettings) keep their
// current value.
func (c *Config) ApplyPlatformSettings(p PlatformSettings) {
	c.WriteLocked(func(c *Config) { c.applyPlatformLocked(p) })
}

func (c *Config) applyPlatformLocked(p PlatformSettings) {
	setInt := func(dst *int, v int) {
		if v > 0 {
			*dst = v
		}
	}
	c.Defaults.AllowRegistration = p.AllowRegistration
	c.EmailVerification.Enabled = p.EmailVerification
	setInt(&c.Password.MinLength, p.PasswordMinLength)
	c.Password.RequireUppercase = p.PasswordRequireUpper
	c.Password.RequireLowercase = p.PasswordRequireLower
	c.Password.RequireNumber = p.PasswordRequireNum
	c.Password.RequireSpecial = p.PasswordRequireSpec
	setInt(&c.Lockout.MaxAttempts, p.LockoutMaxAttempts)
	if p.LockoutDurationMins > 0 {
		c.Lockout.Duration = time.Duration(p.LockoutDurationMins) * time.Minute
	}
	c.Defaults.Timezone = p.Timezone
	c.Defaults.DateFormat = p.DateFormat
	c.Defaults.TimeFormat = p.TimeFormat
	if d := positiveDuration(p.DefaultInboxTTL); d > 0 {
		c.Defaults.DefaultInboxTTL = d
	}
	if d := positiveDuration(p.MaxInboxTTL); d > 0 {
		c.Defaults.MaxInboxTTL = d
	}
	setInt(&c.Defaults.MaxAttachmentSizeMB, p.MaxAttachmentSizeMB)
	setInt(&c.Defaults.MaxDomains, p.MaxDomains)
	setInt(&c.Defaults.MaxTeams, p.MaxTeams)
	setInt(&c.Defaults.MaxInboxesPerDomain, p.MaxInboxesPerDomain)
	setInt(&c.Defaults.MaxSessionsPerUser, p.MaxSessionsPerUser)
	c.Demo.Enabled = p.DemoEnabled
}

// decodePlatformSettings decodes a stored platform record. A record saved
// before demo_enabled was part of it keeps the configured demo setting.
func decodePlatformSettings(raw json.RawMessage, cur PlatformSettings) (PlatformSettings, error) {
	var p PlatformSettings
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	var present struct {
		DemoEnabled *bool `json:"demo_enabled"`
	}
	if err := json.Unmarshal(raw, &present); err != nil {
		return p, err
	}
	if present.DemoEnabled == nil {
		p.DemoEnabled = cur.DemoEnabled
	}
	return p, nil
}

func positiveDuration(s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0
	}
	return d
}
