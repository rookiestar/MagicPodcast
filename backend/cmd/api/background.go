package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Retain the descriptor until the process exits, even if a shutdown deadline
// expires while an existing job is still unwinding.
var backgroundLease *os.File

func runBackgroundTasks(ctx context.Context, onStart func() error, tasks []func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if len(tasks) == 0 {
		if err := onStart(); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	}
	var workers sync.WaitGroup
	results := make(chan error, len(tasks))
	for _, task := range tasks {
		workers.Add(1)
		go func() {
			defer workers.Done()
			results <- task(ctx)
		}()
	}
	err := onStart()
	if err == nil {
		err = <-results
	}
	cancel()
	workers.Wait()
	return err
}

// acquireBackgroundLease keeps a warmed API from recovering jobs before the
// publisher grants ownership. The kernel releases the lease on process exit,
// including abrupt exit, so recovery can only start after the old owner is gone.
func acquireBackgroundLease(ctx context.Context, activation, lock string) (*os.File, error) {
	if activation == "" && lock == "" {
		return nil, nil
	}
	if !filepath.IsAbs(activation) || !filepath.IsAbs(lock) || activation == lock {
		return nil, errors.New("background ownership requires separate absolute activation and lock paths")
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		_, err := os.Stat(activation)
		switch {
		case err == nil:
			file, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0600)
			if err != nil {
				return nil, fmt.Errorf("open background ownership lock: %w", err)
			}
			err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if err == nil {
				return file, nil
			}
			_ = file.Close()
			if !errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, fmt.Errorf("acquire background ownership: %w", err)
			}
		case !errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("read background activation: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil, ctx.Err()
}
