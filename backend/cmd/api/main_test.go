package main

import (
	"fmt"
	"testing"

	"magicpodcast/internal/config"
	"magicpodcast/internal/models"
	"magicpodcast/internal/testdb"

	"github.com/stretchr/testify/require"
)

func TestValidatePersistedWorkflowLLMConfigsReadsStoredBudget(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Workflow{}))

	workflow := &models.Workflow{
		Name:      "教育每周四精选",
		Schedule:  "0 0 * * *",
		ScopeType: models.ScopeTypeAllSubscribed,
		RulesConfig: models.RulesConfig{
			LLMEnabled:   true,
			LLMMaxTokens: 4000,
		},
	}
	require.NoError(t, db.Create(workflow).Error)

	err := validatePersistedWorkflowLLMConfigs(db, config.LLMConfig{Enabled: true, MaxTokensPerRequest: 2000})
	require.EqualError(t, err, fmt.Sprintf("workflow %d (\"教育每周四精选\"): llm_max_tokens必须在100-2000之间", workflow.ID))
}
