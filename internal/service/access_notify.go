package service

import (
	"context"

	"github.com/amjaradat01/burnerbyte/internal/auth"
)

// accessHook announces changes that may withdraw someone's access, so the
// live sockets concerned re-validate at once instead of at their next
// periodic check (see handler.LiveSocketGuard). Services embed it; without a
// notifier set it does nothing.
type accessHook struct {
	notifier auth.AccessNotifier
}

// SetAccessNotifier sets where access changes are announced.
func (h *accessHook) SetAccessNotifier(n auth.AccessNotifier) {
	h.notifier = n
}

// accessChanged announces c. Call it after the change has been committed:
// a socket woken earlier would re-validate against the old state.
func (h *accessHook) accessChanged(ctx context.Context, c auth.AccessChange) {
	if h == nil || h.notifier == nil || c.IsZero() {
		return
	}
	h.notifier.AccessChanged(ctx, c)
}
