package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// Nullable is one field of a PATCH body with explicit clear semantics:
// Set is false when the field was absent (no change); Set with a nil Value
// clears the stored value.
type Nullable[T any] struct {
	Set   bool
	Value *T
}

// AdminUserUpdate is a system admin's edit of another user's account.
type AdminUserUpdate struct {
	DisplayName   *string
	IsSystemAdmin *bool
	EmailVerified *bool
	// MaxSessions overrides the platform session limit (1-100); clearing it
	// restores the platform default.
	MaxSessions Nullable[int]
	// Display preferences; clearing one restores the platform default.
	Timezone   Nullable[string]
	DateFormat Nullable[string]
	TimeFormat Nullable[string]
}

// Values the UI offers and the date-format hook understands.
var (
	validDateFormats = map[string]bool{"YYYY-MM-DD": true, "MM/DD/YYYY": true, "DD/MM/YYYY": true}
	validTimeFormats = map[string]bool{"24h": true, "12h": true}
)

// ValidateTimezone accepts an IANA zone name ("Europe/Berlin", "UTC").
func ValidateTimezone(tz string) error {
	if tz == "" || tz == "Local" {
		return fmt.Errorf("invalid timezone")
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return fmt.Errorf("invalid timezone: %s", tz)
	}
	return nil
}

// ValidateDateFormat accepts one of the supported date formats.
func ValidateDateFormat(f string) error {
	if !validDateFormats[f] {
		return fmt.Errorf("date_format must be one of YYYY-MM-DD, MM/DD/YYYY, DD/MM/YYYY")
	}
	return nil
}

// ValidateTimeFormat accepts "24h" or "12h".
func ValidateTimeFormat(f string) error {
	if !validTimeFormats[f] {
		return fmt.Errorf("time_format must be 24h or 12h")
	}
	return nil
}

// Validate checks every field that is being set (not cleared).
func (in AdminUserUpdate) Validate() error {
	if in.DisplayName != nil {
		if err := auth.ValidateDisplayName(*in.DisplayName); err != nil {
			return err
		}
	}
	if in.MaxSessions.Set && in.MaxSessions.Value != nil {
		if n := *in.MaxSessions.Value; n < 1 || n > 100 {
			return fmt.Errorf("max_sessions must be between 1 and 100")
		}
	}
	if in.Timezone.Set && in.Timezone.Value != nil {
		if err := ValidateTimezone(*in.Timezone.Value); err != nil {
			return err
		}
	}
	if in.DateFormat.Set && in.DateFormat.Value != nil {
		if err := ValidateDateFormat(*in.DateFormat.Value); err != nil {
			return err
		}
	}
	if in.TimeFormat.Set && in.TimeFormat.Value != nil {
		if err := ValidateTimeFormat(*in.TimeFormat.Value); err != nil {
			return err
		}
	}
	return nil
}

// apply merges the update into user. Absent fields are left alone; cleared
// fields are set to nil.
func (in AdminUserUpdate) apply(user *domain.User) {
	if in.DisplayName != nil {
		user.DisplayName = *in.DisplayName
	}
	if in.IsSystemAdmin != nil {
		user.IsSystemAdmin = *in.IsSystemAdmin
	}
	if in.EmailVerified != nil {
		user.EmailVerified = *in.EmailVerified
	}
	if in.MaxSessions.Set {
		user.MaxSessions = in.MaxSessions.Value
	}
	if in.Timezone.Set {
		user.Timezone = in.Timezone.Value
	}
	if in.DateFormat.Set {
		user.DateFormat = in.DateFormat.Value
	}
	if in.TimeFormat.Set {
		user.TimeFormat = in.TimeFormat.Value
	}
}

// AdminUpdateUser applies a system admin's edit to a user. Every field the
// admin dialog shows can be set, and the optional ones can be cleared: a
// null max_sessions used to be read as "no change", so an override could
// never be removed, and the timezone and date/time formats were not accepted
// at all.
func (s *AuthService) AdminUpdateUser(ctx context.Context, userID uuid.UUID, in AdminUserUpdate) (*domain.User, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	if in.IsSystemAdmin != nil && !*in.IsSystemAdmin {
		// Clearing the flag must not leave the platform without a system
		// admin; checked under the lock account deletion takes.
		var user *domain.User
		err := withTx(ctx, s.pool, func(tx pgx.Tx) error {
			if err := s.guardSystemAdminRemoval(ctx, tx, userID); err != nil {
				return err
			}
			users := s.userRepo.WithTx(tx)
			u, err := users.GetByID(ctx, userID)
			if err != nil {
				return err
			}
			in.apply(u)
			user = u
			return users.Update(ctx, u)
		})
		if err != nil {
			return nil, err
		}
		// The system-admin flag was taken away: close the admin stats stream.
		s.accessChanged(ctx, auth.AccessChange{UserID: userID})
		return user, nil
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	in.apply(user)
	if err := s.userRepo.Update(ctx, user); err != nil {
		return nil, err
	}
	// A system-admin flag taken away closes the user's admin stats stream.
	s.accessChanged(ctx, auth.AccessChange{UserID: userID})
	return user, nil
}
