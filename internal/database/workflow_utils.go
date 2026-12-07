package database

import (
	"fmt"
	"strings"

	"github.com/odvcencio/orchard/internal/models"
)

func workflowSyncKey(repoID int64, workflowID *int64, workflowName, trigger string, runNumber, attempt int) string {
	workflowPart := strings.TrimSpace(workflowName)
	if workflowID != nil {
		workflowPart = fmt.Sprintf("workflow-%d", *workflowID)
	}
	if workflowPart == "" {
		workflowPart = "workflow"
	}
	triggerPart := strings.TrimSpace(trigger)
	if triggerPart == "" {
		triggerPart = "run"
	}
	return fmt.Sprintf("repo-%d:%s:%s:%d:%d", repoID, workflowPart, triggerPart, runNumber, attempt)
}

func normalizeWorkflowName(name string) string {
	return models.NormalizeWorkflowSlug(name)
}
