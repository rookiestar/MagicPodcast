package main

import (
	"fmt"
	"testing"

	"magicpodcast/internal/config"
	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestValidatePersistedWorkflowLLMConfigsReadsStoredBudget(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:api_workflow_config_"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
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

	err = validatePersistedWorkflowLLMConfigs(db, config.LLMConfig{Enabled: true, MaxTokensPerRequest: 2000})
	require.EqualError(t, err, fmt.Sprintf("workflow %d (\"教育每周四精选\"): llm_max_tokens必须在100-2000之间", workflow.ID))
}
