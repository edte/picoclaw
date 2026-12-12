package qq

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRetryStartWithBackoff_EventualSuccess(t *testing.T) {
	attempts := 0
	err := retryStartWithBackoff(context.Background(), 4, 5*time.Millisecond, func(attempt int) error {
		attempts++
		if attempt < 3 {
			return errors.New("dns temporary failure")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected eventual success, got: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts)
	}
}

func TestRetryStartWithBackoff_ExhaustedAndCancel(t *testing.T) {
	errBoom := errors.New("still failing")
	err := retryStartWithBackoff(context.Background(), 2, 5*time.Millisecond, func(int) error {
		return errBoom
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("expected errBoom, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = retryStartWithBackoff(ctx, 5, time.Second, func(int) error {
		t.Fatal("fn should not be called when ctx already canceled")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
