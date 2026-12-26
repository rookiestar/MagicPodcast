// Package testconfig scopes process-wide configuration to serial Go tests.
package testconfig

import (
	"testing"

	"magicpodcast/internal/config"

	"github.com/spf13/viper"
)

// Set restores the caller's configuration even if a subtest fails or skips.
// Tests using the process-wide configuration must not run in parallel.
func Set(t testing.TB, value *config.Config) {
	t.Helper()
	previous := config.Get()
	t.Cleanup(func() { config.SetTestConfig(previous) })
	config.SetTestConfig(value)
}

// Load registers cleanup before loading because validation can fail after
// config.Load has replaced the global configuration.
func Load(t testing.TB, path string) {
	t.Helper()
	Set(t, nil)
	viper.Reset()
	t.Cleanup(viper.Reset)
	if _, err := config.Load(path); err != nil {
		t.Fatalf("load test config: %v", err)
	}
}
