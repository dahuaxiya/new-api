package common

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestConsumePasswordResetCode checks the single-use contract when consumers share a key.
func TestConsumePasswordResetCode(t *testing.T) {
	const key = "single-use@example.test"
	RegisterVerificationCodeWithKey(key, "first", PasswordResetPurpose)
	RegisterVerificationCodeWithKey(key, "second", PasswordResetPurpose)
	if ConsumeCodeWithKey(key, "first", PasswordResetPurpose) {
		t.Fatal("replaced code was accepted")
	}
	var winners atomic.Int32
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if ConsumeCodeWithKey(key, "second", PasswordResetPurpose) {
				winners.Add(1)
			}
		})
	}
	group.Wait()
	if winners.Load() != 1 {
		t.Fatalf("expected one successful consumer, got %d", winners.Load())
	}
	verificationMutex.Lock()
	verificationMap[PasswordResetPurpose+key] = verificationValue{code: "expired", time: time.Now().Add(-time.Duration(VerificationValidMinutes) * time.Minute)}
	verificationMutex.Unlock()
	if ConsumeCodeWithKey(key, "expired", PasswordResetPurpose) {
		t.Fatal("expired code was accepted")
	}
}
