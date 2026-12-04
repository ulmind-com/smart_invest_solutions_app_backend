package domain

import (
	"context"
	"time"
)

// CronExecutionResult contains the detailed report of a completed background maintenance run.
type CronExecutionResult struct {
	Status                string                 `json:"status"`
	ExecutedAt            time.Time              `json:"executed_at"`
	DurationMs            int64                  `json:"duration_ms"`
	AdminExpiryAlertsSent int                    `json:"admin_expiry_alerts_sent"`
	AdminAccountsChecked  int                    `json:"admin_accounts_checked"`
	ActiveAdminsExpired   int                    `json:"active_admins_expired"`
	ClientRenewalAlertsSent int                  `json:"client_renewal_alerts_sent"`
	RenewalsSummary       map[string]interface{} `json:"renewals_summary"`
	Message               string                 `json:"message"`
}

// CronService provides scheduled maintenance operations across the platform.
type CronService interface {
	RunDailyMaintenance(ctx context.Context) (*CronExecutionResult, error)
}

// ReminderLogRepository deduplicates automated renewal reminder emails across cron runs and
// container restarts so clients never receive repeat spam for the same milestone.
type ReminderLogRepository interface {
	HasSentWithin(ctx context.Context, recordID, dueDateKey, milestone string, cooldown time.Duration) (bool, error)
	MarkSent(ctx context.Context, recordID, dueDateKey, milestone string) error
}
