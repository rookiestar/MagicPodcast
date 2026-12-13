package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadTargetsRejectsLoopbackProxyRecursion(t *testing.T) {
	file := filepath.Join(t.TempDir(), "targets.json")
	for _, tc := range []struct {
		name  string
		value string
		valid bool
	}{
		{"valid", `{"frontendPort":13001,"backendPort":18081}`, true},
		{"frontend alias loops", `{"frontendPort":13000,"backendPort":18081}`, false},
		{"backend alias loops", `{"frontendPort":13001,"backendPort":18080}`, false},
		{"shared upstream", `{"frontendPort":13001,"backendPort":13001}`, false},
		{"partial target", `{"frontendPort":13001}`, false},
		{"invalid JSON", `{`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(file, []byte(tc.value), 0600); err != nil {
				t.Fatal(err)
			}
			targets, err := readTargets(file, 13000, 18080)
			if (err == nil) != tc.valid {
				t.Fatalf("targets = %+v, err = %v, want valid = %v", targets, err, tc.valid)
			}
		})
	}
}
