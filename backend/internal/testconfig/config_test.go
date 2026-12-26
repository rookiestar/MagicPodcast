package testconfig

import (
	"testing"

	"magicpodcast/internal/config"

	"github.com/stretchr/testify/require"
)

func TestRestoreNestedConfiguration(t *testing.T) {
	original := config.Get()
	t.Run("outer", func(t *testing.T) {
		parent := &config.Config{}
		Set(t, parent)
		t.Run("inner", func(t *testing.T) {
			Set(t, nil)
			require.Nil(t, config.Get())
		})
		require.Same(t, parent, config.Get())
	})
	require.Equal(t, original, config.Get())
}
