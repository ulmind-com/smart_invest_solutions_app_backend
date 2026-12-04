package service

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/smart-invest-solutions/backend/internal/domain"
	"github.com/smart-invest-solutions/backend/pkg/email"
	"go.mongodb.org/mongo-driver/v2/bson"
)

type cronService struct {
	userRepo       domain.UserRepository
	userService    domain.UserService
	renewalService domain.RenewalService
	emailSvc       email.EmailService
	reminderLog    domain.ReminderLogRepository
}

// NewCronService creates a new instance of CronService.
func NewCronService(
	userRepo domain.UserRepository,
	userService domain.UserService,
	renewalService domain.RenewalService,
	emailSvc email.EmailService,
) domain.CronService {
	return &cronService{
		userRepo:       userRepo,
		userService:    userService,
		renewalService: renewalService,
		emailSvc:       emailSvc,
	}
}

// SetReminderLog wires persistent deduplication for client renewal reminders.
func (s *cronService) SetReminderLog(repo domain.ReminderLogRepository) {
	s.reminderLog = repo
}

// RunDailyMaintenance executes scheduled system maintenance:
// 1. Checks all admin accounts nearing expiration or already expired, and emails reminders (throttled).
// 2. Aggregates upcoming premium renewals across all policy types and deposits.
// 3. Produces a comprehensive JSON execution report with timing and task metrics.
func (s *cronService) RunDailyMaintenance(ctx context.Context) (*domain.CronExecutionResult, error) {
	start := time.Now()
	nowUTC := start.UTC()

	result := &domain.CronExecutionResult{
		Status:          "success",
		ExecutedAt:      nowUTC,
		RenewalsSummary: make(map[string]interface{}),
	}

	// Task 1: Check admin expiries & send automated warning alerts
	expiringAdmins, err := s.userService.ListExpiringAdmins(ctx, 2)
	if err != nil {
		log.Error().Err(err).Msg("[Cron] Failed to query expiring admins")
	} else {
		result.AdminAccountsChecked = len(expiringAdmins)
		for _, admin := range expiringAdmins {
			if admin.AdminExpiryDate != nil {
				if nowUTC.After(*admin.AdminExpiryDate) {
					result.ActiveAdminsExpired++
				}

				if alertErr := s.userService.SendAdminExpiryAlert(ctx, admin.ID.Hex()); alertErr != nil {
					// Could be cooldown (throttled) or email error
					log.Debug().Err(alertErr).Str("admin_id", admin.AdminID).Msg("[Cron] Admin expiry alert skipped or throttled")
				} else {
					result.AdminExpiryAlertsSent++
					log.Info().Str("admin_id", admin.AdminID).Msg("[Cron] Sent automated expiry alert email")
				}
			}
		}
	}

	// Task 2: Aggregated renewal book check
	if s.renewalService != nil {
		query := domain.RenewalQuery{
			Window: domain.RenewalWindowAll,
			Page:   1,
			Limit:  1,
		}
		renewals, err := s.renewalService.GetRenewals(ctx, domain.RoleSuperAdmin, "", query)
		if err != nil {
			log.Warn().Err(err).Msg("[Cron] Failed to compile renewals snapshot")
		} else if renewals != nil && renewals.Summary != nil {
			result.RenewalsSummary["overdue_count"] = renewals.Summary.Overdue
			result.RenewalsSummary["due_in_7_days"] = renewals.Summary.DueIn7
			result.RenewalsSummary["due_in_30_days"] = renewals.Summary.DueIn30
			result.RenewalsSummary["amount_overdue"] = renewals.Summary.AmountOverdue
			result.RenewalsSummary["amount_due_in_30"] = renewals.Summary.AmountDueIn30
			result.RenewalsSummary["total_life_due"] = renewals.Summary.Life
			result.RenewalsSummary["total_health_due"] = renewals.Summary.Health
			result.RenewalsSummary["total_motor_due"] = renewals.Summary.Motor
			result.RenewalsSummary["total_deposits_due"] = renewals.Summary.Deposits
		}
	}

	// Task 3: Send client renewal reminders for upcoming/overdue policies across all pages
	if s.emailSvc != nil && s.renewalService != nil {
		userCache := make(map[string]*domain.User)
		advisorCache := make(map[string]*domain.User)
		sentInRun := make(map[string]bool)

		for pageNum := int64(1); ; pageNum++ {
			query := domain.RenewalQuery{
				Window: domain.RenewalWindow30,
				Page:   pageNum,
				Limit:  200,
			}
			page, err := s.renewalService.GetRenewals(ctx, domain.RoleSuperAdmin, "", query)
			if err != nil {
				log.Warn().Err(err).Int64("page", pageNum).Msg("[Cron] Failed to fetch renewals for client reminder dispatch")
				break
			}
			if page == nil || len(page.Items) == 0 {
				break
			}

			for _, row := range page.Items {
				milestone, cooldown, ok := renewalReminderMilestone(row)
				if !ok || row.ClientID == "" {
					continue
				}

				dueDateKey := row.DueDate.UTC().Format("2006-01-02")
				runKey := row.RecordID + "|" + dueDateKey + "|" + milestone
				if sentInRun[runKey] {
					continue
				}
				if s.reminderLog != nil {
					alreadySent, checkErr := s.reminderLog.HasSentWithin(ctx, row.RecordID, dueDateKey, milestone, cooldown)
					if checkErr != nil {
						log.Warn().Err(checkErr).Str("record_id", row.RecordID).Msg("[Cron] Reminder log check failed")
					} else if alreadySent {
						continue
					}
				}

				user, seenUser := userCache[row.ClientID]
				if !seenUser {
					clientObjID, parseErr := bson.ObjectIDFromHex(row.ClientID)
					if parseErr != nil {
						continue
					}
					u, findErr := s.userRepo.FindByID(ctx, clientObjID)
					if findErr == nil && u != nil {
						user = u
						userCache[row.ClientID] = u
					} else {
						userCache[row.ClientID] = nil
					}
				}

				if user == nil || user.Email == "" || !user.IsActive {
					continue
				}

				advisorName := row.AgencyName
				advisorPhone := ""
				if row.AgencyID != "" {
					advisor, seenAdvisor := advisorCache[row.AgencyID]
					if !seenAdvisor {
						if a, findErr := s.userRepo.FindByAdminID(ctx, row.AgencyID); findErr == nil && a != nil {
							advisor = a
						}
						advisorCache[row.AgencyID] = advisor
					}
					if advisor != nil {
						if advisorName == "" {
							advisorName = advisor.Name
						}
						advisorPhone = advisor.Phone
					}
				}

				reminderData := email.RenewalReminderData{
					PolicyType:     row.Kind,
					PolicyNo:       row.Reference,
					PlanName:       row.Title,
					CompanyName:    row.Company,
					InsuredName:    row.InsuredName,
					AmountDue:      row.Amount,
					DueDate:        row.DueDate,
					DaysLeft:       row.DaysLeft,
					IsOverdue:      row.IsOverdue,
					PaymentMode:    row.PaymentMode,
					AdvisorName:    advisorName,
					AdvisorContact: advisorPhone,
				}
				if reminderData.PaymentMode == "" {
					reminderData.PaymentMode = row.Label
				}

				if sendErr := s.emailSvc.SendRenewalReminderEmail(ctx, user.Email, user.Name, reminderData); sendErr != nil {
					log.Warn().Err(sendErr).Str("policy_no", row.Reference).Msg("[Cron] Failed to send renewal reminder email")
				} else {
					sentInRun[runKey] = true
					if s.reminderLog != nil {
						_ = s.reminderLog.MarkSent(ctx, row.RecordID, dueDateKey, milestone)
					}
					result.ClientRenewalAlertsSent++
					log.Info().Str("client", user.Email).Str("policy_no", row.Reference).Str("milestone", milestone).Msg("[Cron] Sent automated renewal reminder email")
				}
			}

			if pageNum >= page.TotalPages {
				break
			}
		}
	}

	result.DurationMs = time.Since(start).Milliseconds()
	result.Message = "Daily maintenance completed successfully"

	log.Info().
		Int("alerts_sent", result.AdminExpiryAlertsSent).
		Int("admins_checked", result.AdminAccountsChecked).
		Int("admins_expired", result.ActiveAdminsExpired).
		Int("client_reminders_sent", result.ClientRenewalAlertsSent).
		Int64("duration_ms", result.DurationMs).
		Msg("[Cron] RunDailyMaintenance finished")

	return result, nil
}

// renewalReminderMilestone maps a renewal's days-left to its reminder bucket and repeat cooldown
// so clients receive timely notices (30d, 7d, due day, and weekly while overdue) without daily spam.
func renewalReminderMilestone(row *domain.RenewalRow) (string, time.Duration, bool) {
	switch {
	case row.IsOverdue:
		return "overdue", 7 * 24 * time.Hour, true
	case row.DaysLeft == 0:
		return "0d", 48 * time.Hour, true
	case row.DaysLeft > 0 && row.DaysLeft <= 7:
		return "7d", 8 * 24 * time.Hour, true
	case row.DaysLeft == 30:
		return "30d", 35 * 24 * time.Hour, true
	default:
		return "", 0, false
	}
}
