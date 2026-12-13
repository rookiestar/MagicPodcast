package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackgroundLeaseWaitsForActivationAndPreviousProcess(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "owner.lock")
	oldActivation := filepath.Join(dir, "old")
	newActivation := filepath.Join(dir, "new")
	if err := os.WriteFile(oldActivation, nil, 0600); err != nil {
		t.Fatal(err)
	}
	old, err := acquireBackgroundLease(context.Background(), oldActivation, lock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	tryCandidate := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		file, err := acquireBackgroundLease(ctx, newActivation, lock)
		if file != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("candidate acquired ownership too early: %v %v", file, err)
		}
	}
	tryCandidate()
	if err := os.WriteFile(newActivation, nil, 0600); err != nil {
		t.Fatal(err)
	}
	tryCandidate()
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	newOwner, err := acquireBackgroundLease(ctx, newActivation, lock)
	if err != nil || newOwner == nil {
		t.Fatalf("candidate failed to take ownership: %v", err)
	}
	_ = newOwner.Close()
}
