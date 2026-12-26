//go:build patrolrehearsal

package handlers

import syncsvc "magicpodcast/internal/sync"

func init() { overlapCheck = syncsvc.RehearseRecovery }
