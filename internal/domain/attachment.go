package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrAttachmentTooLarge: an attachment is over the platform's size cap. Mail
// is stored without it.
var ErrAttachmentTooLarge = errors.New("attachment exceeds the maximum size")

type Attachment struct {
	ID          uuid.UUID `json:"id"`
	EmailID     uuid.UUID `json:"email_id"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	StorageKey  string    `json:"-"`
	// ProviderID is the storage provider holding the object
	// (storage_providers.id). Reads and deletes go to it, whichever provider
	// is active now.
	ProviderID  uuid.UUID `json:"-"`
	CreatedAt   time.Time `json:"created_at"`
	DownloadURL string    `json:"download_url,omitempty"`
}
