package worker

import (
	"context"
	"errors"
	"testing"
)

type fakeSecretStore struct {
	encryptErr, clearErr error
	encrypted, cleared   int
}

func (f *fakeSecretStore) EncryptPlaintextSecrets(context.Context) (int, error) {
	f.encrypted++
	return 2, f.encryptErr
}

func (f *fakeSecretStore) ClearExpiredPreviousSecrets(context.Context) (int64, error) {
	f.cleared++
	return 1, f.clearErr
}

func TestWebhookMaintenanceJob_RunsBothSteps(t *testing.T) {
	f := &fakeSecretStore{}
	if err := WebhookMaintenanceJob(f)(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.encrypted != 1 || f.cleared != 1 {
		t.Fatalf("encrypt=%d clear=%d, want 1 and 1", f.encrypted, f.cleared)
	}
}

func TestWebhookMaintenanceJob_StepFailureDoesNotSkipTheOther(t *testing.T) {
	boom := errors.New("boom")
	f := &fakeSecretStore{encryptErr: boom}
	err := WebhookMaintenanceJob(f)(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if f.cleared != 1 {
		t.Fatal("clearing expired secrets was skipped after the encryption step failed")
	}
}
