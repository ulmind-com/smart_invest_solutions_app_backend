package service

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"
	"github.com/rs/zerolog/log"
	"github.com/smart-invest-solutions/backend/internal/domain"
	"github.com/smart-invest-solutions/backend/pkg/email"
	"github.com/smart-invest-solutions/backend/pkg/utils"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// licCompanyName is stamped on every policy created from an LIC due list — the file format is
// LIC's own, so the insurer is never in question.
const licCompanyName = "Life Insurance Corporation of India"

type agencySyncService struct {
	lifeInsuranceRepo   domain.LifeInsuranceRepository
	importedPolicyRepo  domain.ImportedPolicyRepository
	fixedDepositRepo    domain.FixedDepositRepository
	importedDepositRepo domain.ImportedDepositRepository
	familyMemberRepo    domain.FamilyMemberRepository
	userRepo            domain.UserRepository
	emailSvc            email.EmailService
}

// SetEmailService sets the email service for postal/agency sync notifications.
func (s *agencySyncService) SetEmailService(emailSvc email.EmailService) {
	s.emailSvc = emailSvc
}

// NewAgencySyncService initializes a new AgencySyncService.
func NewAgencySyncService(
	lifeInsuranceRepo domain.LifeInsuranceRepository,
	importedPolicyRepo domain.ImportedPolicyRepository,
	fixedDepositRepo domain.FixedDepositRepository,
	importedDepositRepo domain.ImportedDepositRepository,
	familyMemberRepo domain.FamilyMemberRepository,
	userRepo domain.UserRepository,
) domain.AgencySyncService {
	return &agencySyncService{
		lifeInsuranceRepo:   lifeInsuranceRepo,
		importedPolicyRepo:  importedPolicyRepo,
		fixedDepositRepo:    fixedDepositRepo,
		importedDepositRepo: importedDepositRepo,
		familyMemberRepo:    familyMemberRepo,
		userRepo:            userRepo,
	}
}

// resolveSyncAgency settles which agency this sync acts on, and never returns an empty one.
//
// Agency Sync is always *somebody's* book: a due list belongs to the agency that sells those policies,
// and an inbox row can only be attached to a client of that same agency. So unlike a listing, there is
// no "whole platform" mode here — an empty agency would mean writing rows nobody can ever claim.
//
//   - A plain admin acts on their own agency, whatever the request says. They have exactly one book,
//     and it is not theirs to widen.
//   - A super_admin has no book of their own, so they name the agency they are working on behalf of.
//     It must be a real staff account; a typo is refused rather than silently creating an orphan book.
func (s *agencySyncService) resolveSyncAgency(ctx context.Context, requesterRole, requesterID, requestedAgencyID string) (string, error) {
	if requesterRole == domain.RoleSuperAdmin {
		requested := strings.ToUpper(strings.TrimSpace(requestedAgencyID))
		if requested == "" {
			return "", fmt.Errorf("choose which agency this applies to — a super admin has no agency book of their own")
		}
		owner, err := s.userRepo.FindByAdminID(ctx, requested)
		if err != nil || owner == nil || (owner.Role != domain.RoleAdmin && owner.Role != domain.RoleSuperAdmin) {
			return "", fmt.Errorf("unknown Agency ID %s — pick an agency from the list", requested)
		}
		return owner.AdminID, nil
	}

	agencyID := resolveCallerAgencyID(ctx, s.userRepo, requesterRole, requesterID)
	if agencyID == "" {
		return "", fmt.Errorf("unable to resolve your agency — contact support")
	}
	return agencyID, nil
}

// ProcessLICDueList parses an uploaded LIC Premium Due List PDF and reconciles it with the app:
//
//  1. every row is stored in the agency's policy inbox (imported_policies), so the agency's whole
//     book lives in the app — including policies whose owner has no app account yet;
//  2. rows whose policy number already belongs to a client of this agency have their premium,
//     payment mode, next due date and DOC refreshed from the PDF.
//
// Everything is scoped to the calling admin's own agency, so a policy number that happens to
// coincide with another agency's client is never read or written.
func (s *agencySyncService) ProcessLICDueList(ctx context.Context, requesterRole, requesterID, agencyID string, fileBytes []byte) (*domain.SyncResultDTO, error) {
	if len(fileBytes) == 0 {
		return nil, fmt.Errorf("uploaded file is empty")
	}

	agencyID, err := s.resolveSyncAgency(ctx, requesterRole, requesterID, agencyID)
	if err != nil {
		return nil, err
	}

	rawText, err := extractTextFromPDF(fileBytes)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rawText) == "" {
		return nil, fmt.Errorf("unable to read text from PDF file (the file contains no selectable text or is a scanned image)")
	}

	header, parsedRecords, unparsedPolicyNos := parseLICDueList(rawText)
	if unparsedPolicyNos == nil {
		unparsedPolicyNos = []string{}
	}

	result := &domain.SyncResultDTO{
		DueMonth:                header.DueMonth,
		AgentCode:               header.AgentCode,
		AgentName:               header.AgentName,
		TotalPoliciesFoundInPDF: len(parsedRecords),
		UnparsedPolicyNumbers:   unparsedPolicyNos,
		UnmappedPolicies:        []domain.UnmappedPolicy{},
		FailedPolicies:          []domain.FailedSyncPolicy{},
	}

	if len(parsedRecords) == 0 {
		// Nothing readable in the file. Still report the running inbox size so the screen isn't blank.
		if unclaimed, _, err := s.importedPolicyRepo.CountByStatus(ctx, agencyID); err == nil {
			result.UnclaimedTotal = int(unclaimed)
		}
		return result, nil
	}

	// Step 1: persist every row into the agency's policy inbox (idempotent on agency+policy number).
	inbox := make([]*domain.ImportedPolicy, 0, len(parsedRecords))
	for _, rec := range parsedRecords {
		inbox = append(inbox, &domain.ImportedPolicy{
			AgencyID:            agencyID,
			PolicyNo:            rec.PolicyNo,
			AssuredName:         rec.AssuredName,
			DOC:                 parseDueListDate(rec.DOC),
			PlanCode:            rec.PlanCode,
			Term:                rec.Term,
			Mode:                rec.Mode,
			FUP:                 rec.FUP,
			Flag:                rec.Flag,
			InstallmentPremium:  rec.Premium,
			DueCount:            rec.DueCount,
			TotalPremium:        rec.TotalPremium,
			EstimatedCommission: rec.EstimatedCommission,
			NextDueDate:         rec.CalculatedNextDueDate,
			AgentCode:           header.AgentCode,
			DueMonth:            header.DueMonth,
		})
	}

	newlyImported, err := s.importedPolicyRepo.BulkUpsertFromSync(ctx, inbox)
	if err != nil {
		return nil, fmt.Errorf("failed to store imported policies: %w", err)
	}
	result.NewlyImported = int(newlyImported)

	// Step 2: refresh the policies that already belong to a client of this agency.
	policyNos := make([]string, 0, len(parsedRecords))
	for _, rec := range parsedRecords {
		policyNos = append(policyNos, rec.PolicyNo)
	}

	existingMap, err := s.lifeInsuranceRepo.GetExistingPolicyNumbers(ctx, policyNos, agencyID)
	if err != nil {
		return nil, fmt.Errorf("failed to query existing policies from database: %w", err)
	}

	var matchedRecords []domain.LICParsedRecord
	for _, rec := range parsedRecords {
		if existingMap[rec.PolicyNo] {
			matchedRecords = append(matchedRecords, rec)
			continue
		}
		result.UnmappedPolicies = append(result.UnmappedPolicies, domain.UnmappedPolicy{
			PolicyNo:              rec.PolicyNo,
			AssuredName:           rec.AssuredName,
			DOC:                   rec.DOC,
			FUP:                   rec.FUP,
			Mode:                  rec.Mode,
			Premium:               rec.Premium,
			CalculatedNextDueDate: rec.CalculatedNextDueDate,
		})
	}

	if len(matchedRecords) > 0 {
		updatedCount, failedPolicies, err := s.lifeInsuranceRepo.BulkUpdateFromSync(ctx, matchedRecords, agencyID)
		if err != nil {
			return nil, fmt.Errorf("failed to execute bulk update: %w", err)
		}
		result.SuccessfullyUpdatedInDB = int(updatedCount)
		if failedPolicies != nil {
			result.FailedPolicies = failedPolicies
		}
		result.FailedToUpdateInDB = len(result.FailedPolicies)
		// Everything matched but neither written nor failed was already up to date — the due list
		// carried nothing newer than what the policy already had.
		if current := len(matchedRecords) - result.SuccessfullyUpdatedInDB - result.FailedToUpdateInDB; current > 0 {
			result.AlreadyCurrent = current
		}
	}

	// Step 3: the running follow-up figure — how much of the book still has no client account.
	if unclaimed, _, err := s.importedPolicyRepo.CountByStatus(ctx, agencyID); err == nil {
		result.UnclaimedTotal = int(unclaimed)
	}

	return result, nil
}

// ProcessCommissionReport parses an LIC Agency Commission Bill / Adjustment Report PDF (Annexure-A),
// aggregates all paid installments per policy, advances next due dates according to policy payment mode,
// and idempotently updates database records without duplicates.
func (s *agencySyncService) ProcessCommissionReport(ctx context.Context, requesterRole, requesterID, agencyID string, fileBytes []byte) (*domain.CommissionSyncResultDTO, error) {
	if len(fileBytes) == 0 {
		return nil, fmt.Errorf("uploaded file is empty")
	}

	agencyID, err := s.resolveSyncAgency(ctx, requesterRole, requesterID, agencyID)
	if err != nil {
		return nil, err
	}

	rawText, err := extractTextFromPDF(fileBytes)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rawText) == "" {
		return nil, fmt.Errorf("unable to read text from PDF file (contains no selectable text or is a scanned image)")
	}

	header, parsedRecords, _ := parseCommissionReport(rawText)

	result := &domain.CommissionSyncResultDTO{
		AgentCode:          header.AgentCode,
		AgentName:          header.AgentName,
		BranchCode:         header.BranchCode,
		BatchMonth:         header.BatchMonth,
		VoucherProcessedOn: header.VoucherProcessedOn,
		TotalEntriesInPDF:  len(parsedRecords),
		UpdatedPolicies:    []domain.CommissionUpdatedPolicy{},
		FailedPolicies:     []domain.FailedSyncPolicy{},
	}

	if len(parsedRecords) == 0 {
		return result, nil
	}

	policyOrder, groups := groupCommissionRecords(parsedRecords)

	result.DistinctPoliciesInPDF = len(groups)

	// Fetch matching policies in database belonging to this agency
	existingPolicies, err := s.lifeInsuranceRepo.FindByPolicyNumbers(ctx, policyOrder, agencyID)
	if err != nil {
		return nil, fmt.Errorf("failed to query existing policies: %w", err)
	}
	existingMap := make(map[string]*domain.LifeInsurance, len(existingPolicies))
	for _, p := range existingPolicies {
		existingMap[p.PolicyDetails.PolicyNo] = p
	}

	// Fetch matching inbox policies to get mode or update inbox
	inboxPolicies, _ := s.importedPolicyRepo.FindByPolicyNumbers(ctx, agencyID, policyOrder)
	inboxMap := make(map[string]*domain.ImportedPolicy, len(inboxPolicies))
	for _, ip := range inboxPolicies {
		inboxMap[ip.PolicyNo] = ip
	}

	var updates []domain.CommissionPolicyUpdate
	var candidateUpdatedPolicies []domain.CommissionUpdatedPolicy
	var newInboxRows []*domain.ImportedPolicy

	for _, policyNo := range policyOrder {
		g := groups[policyNo]
		existing, isRegistered := existingMap[policyNo]

		if isRegistered {
			// The next due date is the last paid installment plus one interval, so the interval has
			// to be known before anything is written to a client's policy. It comes from the policy
			// itself, else the inbox row the due list filled in, else the voucher's own installment
			// pattern. If none of the three can say, the policy is reported untouched rather than
			// advanced on an assumption — a wrong next due date sends a client a reminder for a
			// premium that is not owed, or hides one that is.
			mode := normalizeMode(existing.PremiumDetails.PaymentMode)
			if mode == "" {
				if ip, ok := inboxMap[policyNo]; ok {
					mode = normalizeMode(ip.Mode)
				}
			}
			if mode == "" {
				mode = inferModeFromInstallments(g.PaidDueDates)
			}
			if mode == "" {
				result.FailedPolicies = append(result.FailedPolicies, domain.FailedSyncPolicy{
					PolicyNo: policyNo,
					Reason:   "payment mode is not set on this policy and the bill does not show one — set it on the policy, then upload again",
				})
				result.FailedToUpdateInDB++
				continue
			}

			// Advance from the latest paid installment date by the payment mode
			candidateNextDue := AdvanceDueDateByMode(g.LatestPaidDue, mode)

			// Idempotency: only advance if candidateNextDue is strictly newer than the database next_due_date
			if !existing.PremiumDetails.NextDueDate.IsZero() &&
				(existing.PremiumDetails.NextDueDate.After(candidateNextDue) || existing.PremiumDetails.NextDueDate.Equal(candidateNextDue)) {
				result.AlreadyCurrent++
				continue
			}

			prevDue := existing.PremiumDetails.NextDueDate
			avgPremium := utils.RoundCurrency(g.TotalPremiumPaid / float64(g.InstallmentsPaid))
			updates = append(updates, domain.CommissionPolicyUpdate{
				PolicyNo:       policyNo,
				NewNextDueDate: candidateNextDue,
				Premium:        avgPremium,
			})
			candidateUpdatedPolicies = append(candidateUpdatedPolicies, domain.CommissionUpdatedPolicy{
				PolicyNo:         policyNo,
				ClientName:       g.ClientName,
				InstallmentsPaid: g.InstallmentsPaid,
				TotalPaidAmount:  g.TotalPremiumPaid,
				PreviousDueDate:  &prevDue,
				NewNextDueDate:   candidateNextDue,
				PaymentMode:      mode,
			})
		} else {
			// Unmapped policy: no client of this agency holds it yet.
			result.UnmappedPoliciesCount++

			if ip, ok := inboxMap[policyNo]; ok {
				// Already in the inbox. The only thing this voucher adds is a fresher due date, and
				// only where the row's mode says what "next" means — a due list carries that column,
				// a commission bill does not, and advancing by a guessed mode would print a date on
				// the agent's screen that nothing supports.
				if normalizeMode(ip.Mode) != "" && !g.LatestPaidDue.IsZero() {
					candidateNextDue := AdvanceDueDateByMode(g.LatestPaidDue, ip.Mode)
					_ = s.importedPolicyRepo.UpdateNextDueDateByPolicyNo(ctx, agencyID, policyNo, candidateNextDue)
				}
				continue
			}

			// A policy number the agency has never seen — not under a client, not in the inbox.
			// It belongs in the inbox so the agent can link it, with exactly what the bill states
			// and nothing more. Mode, FUP and the next due date come only from installments this
			// voucher can actually prove; sum assured and PPT appear on no commission bill at all
			// and stay blank for the agent to fill from the bond.
			newInboxRows = append(newInboxRows, buildCommissionInboxRow(agencyID, header.AgentCode, g))
		}
	}

	// Written before the policy updates so that a failure here cannot be mistaken for one of those,
	// and reported rather than swallowed: the agent is told how many new policies the bill brought in.
	if len(newInboxRows) > 0 {
		inserted, err := s.importedPolicyRepo.InsertNewOnly(ctx, newInboxRows)
		result.NewPoliciesAddedToInbox = int(inserted)
		if err != nil {
			// Partial success is normal here (another upload may have filed the same policy a
			// moment earlier), so the count stands and the sync carries on to the updates.
			log.Warn().Err(err).
				Str("agency_id", agencyID).
				Int("attempted", len(newInboxRows)).
				Int64("inserted", inserted).
				Msg("some new policies from the commission bill could not be added to the inbox")
		}
	}

	if len(updates) > 0 {
		modifiedCount, failedList, err := s.lifeInsuranceRepo.BulkUpdateFromCommission(ctx, updates, agencyID)
		if err != nil {
			return nil, fmt.Errorf("failed to bulk update policies: %w", err)
		}
		result.SuccessfullyUpdatedInDB = int(modifiedCount)
		if len(failedList) > 0 {
			// Appended, not assigned: policies skipped earlier for an unknown payment mode are
			// already in this list and the agent needs to see both kinds together.
			result.FailedPolicies = append(result.FailedPolicies, failedList...)
			result.FailedToUpdateInDB += len(failedList)
		}

		// Keep candidate updated policies that did not fail
		failedSet := make(map[string]bool)
		for _, f := range failedList {
			failedSet[f.PolicyNo] = true
		}
		for _, cup := range candidateUpdatedPolicies {
			if !failedSet[cup.PolicyNo] {
				result.UpdatedPolicies = append(result.UpdatedPolicies, cup)
			}
		}

		// If fewer were modified than attempted and not failed, the difference was already current in DB
		alreadyCurrentDB := len(updates) - result.SuccessfullyUpdatedInDB - len(failedList)
		if alreadyCurrentDB > 0 {
			result.AlreadyCurrent += alreadyCurrentDB
		}
	}

	return result, nil
}

// LinkRecordsToClient attaches multiple unmapped policies and/or deposits to a client account in a single operation.
func (s *agencySyncService) LinkRecordsToClient(ctx context.Context, requesterRole, requesterID, agencyID, clientID string, dto *domain.LinkClientRecordsDTO) (*domain.LinkClientRecordsResultDTO, error) {
	if dto == nil {
		return nil, fmt.Errorf("missing request payload")
	}

	agencyID, err := s.resolveSyncAgency(ctx, requesterRole, requesterID, agencyID)
	if err != nil {
		return nil, err
	}

	clientObjID, err := bson.ObjectIDFromHex(clientID)
	if err != nil {
		return nil, fmt.Errorf("invalid client ID: %w", err)
	}

	client, err := s.userRepo.FindByID(ctx, clientObjID)
	if err != nil || client == nil {
		return nil, fmt.Errorf("client account not found")
	}

	// Verify agency boundary
	if requesterRole == domain.RoleAdmin && client.AgencyID != agencyID {
		return nil, fmt.Errorf("this client belongs to another agency")
	}

	result := &domain.LinkClientRecordsResultDTO{
		Errors: []string{},
	}

	// Link life policies
	for _, policyIDStr := range dto.ImportedPolicyIDs {
		linkDTO := &domain.LinkImportedPolicyDTO{
			UserID:         clientID,
			FamilyMemberID: dto.FamilyMemberID,
			NomineeName:    dto.NomineeName,
			SumAssured:     dto.SumAssured,
		}
		_, err := s.LinkImportedPolicy(ctx, requesterRole, requesterID, agencyID, policyIDStr, linkDTO)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("policy %s: %s", policyIDStr, err.Error()))
		} else {
			result.LinkedPoliciesCount++
		}
	}

	// Link deposits
	for _, depositIDStr := range dto.ImportedDepositIDs {
		linkDTO := &domain.LinkImportedDepositDTO{
			UserID:         clientID,
			FamilyMemberID: dto.FamilyMemberID,
			NomineeName:    dto.NomineeName,
		}
		_, err := s.LinkImportedDeposit(ctx, requesterRole, requesterID, agencyID, depositIDStr, linkDTO)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("deposit %s: %s", depositIDStr, err.Error()))
		} else {
			result.LinkedDepositsCount++
		}
	}

	return result, nil
}

// ListImportedPolicies returns the calling admin's policy inbox with live link status.
func (s *agencySyncService) ListImportedPolicies(ctx context.Context, requesterRole, requesterID, agencyID, status, search string, page, limit int64) ([]*domain.ImportedPolicyView, int64, error) {
	agencyID, err := s.resolveSyncAgency(ctx, requesterRole, requesterID, agencyID)
	if err != nil {
		return nil, 0, err
	}

	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	switch status {
	case domain.ImportedPolicyStatusUnclaimed, domain.ImportedPolicyStatusLinked, domain.ImportedPolicyStatusAll:
	default:
		status = domain.ImportedPolicyStatusAll
	}

	return s.importedPolicyRepo.FindAll(ctx, agencyID, status, strings.TrimSpace(search), page, limit)
}

// LinkImportedPolicy attaches an unclaimed inbox row to a real client account by creating the Life
// Insurance record for it. The policy number carries over untouched — it is the identity that lets
// every later due-list upload keep this policy's premium and due date current automatically.
//
// Field ownership after linking: the sync owns the money and the dates (premium, payment mode,
// next due date, DOC) and refreshes them monthly; the admin owns sum assured, nominee, plan name,
// term and PPT, and the sync never overwrites those.
func (s *agencySyncService) LinkImportedPolicy(ctx context.Context, requesterRole, requesterID, agencyID, idStr string, dto *domain.LinkImportedPolicyDTO) (*domain.LifeInsurance, error) {
	agencyID, err := s.resolveSyncAgency(ctx, requesterRole, requesterID, agencyID)
	if err != nil {
		return nil, err
	}

	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return nil, fmt.Errorf("invalid imported policy ID format: %w", err)
	}

	imported, err := s.importedPolicyRepo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	// Same "not found" wording as a genuinely missing row, so another agency's inbox can't be probed.
	if imported.AgencyID != agencyID {
		return nil, fmt.Errorf("imported policy not found")
	}

	userID, err := bson.ObjectIDFromHex(dto.UserID)
	if err != nil {
		return nil, fmt.Errorf("invalid client ID format: %w", err)
	}

	targetUser, err := s.userRepo.FindByID(ctx, userID)
	if err != nil || targetUser == nil {
		return nil, fmt.Errorf("client account not found")
	}
	// Checked against the agency being acted for, not against the caller's role. A super_admin
	// importing on behalf of one agency must not be able to attach that agency's row to another
	// agency's client — the row and the client have to belong to the same book, which is the same
	// rule an admin follows.
	if targetUser.AgencyID == "" || targetUser.AgencyID != agencyID {
		return nil, fmt.Errorf("client account not found")
	}

	familyMemberID, err := bson.ObjectIDFromHex(dto.FamilyMemberID)
	if err != nil {
		return nil, fmt.Errorf("invalid family member ID format: %w", err)
	}

	familyMember, err := s.familyMemberRepo.FindByID(ctx, familyMemberID)
	if err != nil || familyMember == nil {
		return nil, fmt.Errorf("family member not found")
	}
	if familyMember.UserID != userID {
		return nil, fmt.Errorf("family member does not belong to the selected client")
	}

	// Nothing below is invented. An LIC due list has no sum assured column and no premium-paying
	// term, and a commission voucher has no term at all; whatever the agent has not supplied stays
	// blank, so the record shows plainly what still needs filling from the policy bond. A figure
	// estimated from the premium would read on screen exactly like one copied off the bond, and on
	// a record that decides what a family is owed that is the more dangerous of the two.
	sumAssured := dto.SumAssured
	if sumAssured < 0 {
		sumAssured = 0
	}
	term := imported.Term
	if term < 0 {
		term = 0
	}
	ppt := dto.PPT
	if ppt < 0 {
		ppt = 0
	}
	if ppt > 0 && term > 0 && ppt > term {
		return nil, fmt.Errorf("premium paying term (%d years) cannot be longer than the policy term (%d years)", ppt, term)
	}

	// A due list prints the mode; a commission voucher does not. What the agent picked wins, then
	// the row's own mode, and if neither exists the policy is stored without one — marking a
	// premium paid will then ask for it rather than scheduling a date on a guess.
	paymentMode := strings.TrimSpace(dto.PaymentMode)
	if paymentMode == "" {
		paymentMode = normalizeMode(imported.Mode)
	}

	// Maturity is the date of commencement plus the term, which is a fact only when both are
	// known. Otherwise it waits for the agent rather than being counted from a zero date.
	maturityDate := time.Time{}
	if dto.MaturityDate != nil {
		maturityDate = dto.MaturityDate.UTC()
	} else if !imported.DOC.IsZero() && term > 0 {
		maturityDate = imported.DOC.AddDate(term, 0, 0)
	}
	if !imported.DOC.IsZero() && !maturityDate.IsZero() && !imported.DOC.Before(maturityDate) {
		return nil, fmt.Errorf("maturity date must be after the date of commencement (%s)", imported.DOC.Format("02 Jan 2006"))
	}

	// A commission bill records the installment it paid for but not when the next one falls, since
	// that needs the mode it does not print. With the mode now in hand the date is arithmetic on a
	// figure read off the bill — the same step the sync performs on a policy already on file — so
	// the agent does not have to work out and type a date the system can already account for.
	nextDueDate := imported.NextDueDate
	if nextDueDate.IsZero() && paymentMode != "" && !imported.LastPaidDueDate.IsZero() {
		nextDueDate = AdvanceDueDateByMode(imported.LastPaidDueDate, paymentMode)
	}

	planName := strings.TrimSpace(dto.PlanName)
	if planName == "" && imported.PlanCode != "" {
		planName = fmt.Sprintf("LIC Plan %s", imported.PlanCode)
	}
	if planName == "" {
		planName = "LIC Policy"
	}

	policy := &domain.LifeInsurance{
		UserID:         userID,
		FamilyMemberID: familyMemberID,
		CompanyName:    licCompanyName,
		PolicyDetails: domain.PolicyDetails{
			PolicyNo: imported.PolicyNo,
			PlanName: planName,
			// The insured's name is cached from the family member the admin picked, matching how
			// every other Life policy in the app is created.
			LifeInsuredName: familyMember.Name,
			NomineeName:     strings.TrimSpace(dto.NomineeName),
			SumAssured:      sumAssured,
			Term:            term,
			PPT:             ppt,
			DOC:             imported.DOC,
			MaturityDate:    maturityDate,
		},
		PremiumDetails: domain.PremiumDetails{
			InstallmentPremium: imported.InstallmentPremium,
			NextDueDate:        nextDueDate,
			PaymentMode:        paymentMode,
		},
		IsMapped:  true,
		ManagedBy: domain.ManagedByAgency,
	}

	created, err := s.lifeInsuranceRepo.Create(ctx, policy)
	if err != nil {
		return nil, err
	}

	if s.emailSvc != nil && targetUser != nil && targetUser.Email != "" && targetUser.IsActive {
		advisorName := agencyID
		advisorPhone := ""
		if advisor, err := s.userRepo.FindByAdminID(ctx, agencyID); err == nil && advisor != nil {
			advisorName = advisor.Name
			advisorPhone = advisor.Phone
		}
		emailData := email.PolicyNotificationData{
			PolicyType:         "Life Insurance",
			PolicyNo:           created.PolicyDetails.PolicyNo,
			PlanName:           created.PolicyDetails.PlanName,
			CompanyName:        created.CompanyName,
			InsuredName:        created.PolicyDetails.LifeInsuredName,
			NomineeName:        created.PolicyDetails.NomineeName,
			SumAssured:         created.PolicyDetails.SumAssured,
			InstallmentPremium: created.PremiumDetails.InstallmentPremium,
			PaymentMode:        created.PremiumDetails.PaymentMode,
			NextDueDate:        created.PremiumDetails.NextDueDate,
			DOC:                created.PolicyDetails.DOC,
			MaturityDate:       created.PolicyDetails.MaturityDate,
			AdvisorName:        advisorName,
			AdvisorContact:     advisorPhone,
		}
		toEmail := targetUser.Email
		toName := targetUser.Name
		go func() {
			defer func() {
				if r := recover(); r != nil {
					_ = r
				}
			}()
			_ = s.emailSvc.SendPolicyCreatedEmail(context.Background(), toEmail, toName, emailData)
		}()
	}

	return created, nil
}

// DeleteImportedPolicy removes an inbox row — used when the wrong file was uploaded. A row that is
// already linked to a client's policy is refused, so this can never be mistaken for a way to
// delete the client's actual policy.
func (s *agencySyncService) DeleteImportedPolicy(ctx context.Context, requesterRole, requesterID, agencyID, idStr string) error {
	agencyID, err := s.resolveSyncAgency(ctx, requesterRole, requesterID, agencyID)
	if err != nil {
		return err
	}

	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return fmt.Errorf("invalid imported policy ID format: %w", err)
	}

	imported, err := s.importedPolicyRepo.FindByID(ctx, id)
	if err != nil {
		return err
	}
	if imported.AgencyID != agencyID {
		return fmt.Errorf("imported policy not found")
	}

	existing, err := s.lifeInsuranceRepo.GetExistingPolicyNumbers(ctx, []string{imported.PolicyNo}, agencyID)
	if err != nil {
		return fmt.Errorf("failed to check whether this policy is linked: %w", err)
	}
	if existing[imported.PolicyNo] {
		return fmt.Errorf("this policy is linked to a client account — remove it from that client's policies first")
	}

	return s.importedPolicyRepo.Delete(ctx, id)
}

// extractTextFromPDF reads all text content from an in-memory PDF byte slice using ledongthuc/pdf.
func extractTextFromPDF(fileBytes []byte) (text string, err error) {
	// The PDF library panics on some malformed or encrypted files. Turn that into an ordinary error
	// so the admin gets "this PDF couldn't be read" instead of a generic 500.
	defer func() {
		if r := recover(); r != nil {
			text, err = "", fmt.Errorf("the PDF could not be read (it may be damaged, scanned or password-protected)")
		}
	}()

	r, err := pdf.NewReader(bytes.NewReader(fileBytes), int64(len(fileBytes)))
	if err != nil {
		return "", fmt.Errorf("invalid or corrupted PDF file: %w", err)
	}

	numPages := r.NumPage()
	if numPages <= 0 {
		return "", fmt.Errorf("the PDF file contains no readable pages")
	}

	var buf bytes.Buffer
	for pageIndex := 1; pageIndex <= numPages; pageIndex++ {
		p := r.Page(pageIndex)
		if p.V.IsNull() {
			continue
		}

		text, err := p.GetPlainText(nil)
		if err == nil && strings.TrimSpace(text) != "" {
			buf.WriteString(text)
			buf.WriteString("\n")
		} else {
			// Fallback to Content.Text objects if GetPlainText returns empty
			content := p.Content()
			for _, textObj := range content.Text {
				buf.WriteString(textObj.S)
				buf.WriteString(" ")
			}
			buf.WriteString("\n")
		}
	}

	extracted := strings.TrimSpace(buf.String())
	if extracted == "" {
		return "", fmt.Errorf("this PDF contains %d page(s) but has no selectable text (it appears to be a scanned image or photo). The sync engine requires the original digital PDF directly downloaded from the portal, not a photo or scan", numPages)
	}

	return extracted, nil
}

// licRowRegex matches one complete row of an LIC Premium Due List, in the exact column order the
// report prints them:
//
//	S.No | PolicyNo | Name of Assured | D.o.C | Pln/Tm | Mod | FUP | Flg | InstPrem | Due | GST | TotPrem | EstCom
//
// Anchoring on the *whole* row rather than a few landmarks is what makes the amounts trustworthy:
// a looser pattern happily reads the year out of the D.o.C or the plan number out of "Pln/Tm" and
// writes it into a client's premium. Every column is therefore matched in sequence, and anything
// that doesn't fit the shape is reported as unreadable instead of being guessed at.
var licRowRegex = regexp.MustCompile(
	`\b(\d{9})\s+` + // 1  policy number
		`([A-Z][A-Z .,'()\-]*?)\s+` + // 2  name of assured
		`(\d{2}/\d{2}/\d{4})\s+` + // 3  date of commencement
		`(\d{1,3})/(\d{1,3})\s+` + // 4  plan code, 5 term (the "Pln/Tm" column)
		`(?i:(Yly|Hly|Qly|Mly|SSS))\s+` + // 6  mode
		`(\d{1,2}/\d{4})\s+` + // 7  first unpaid premium (MM/YYYY)
		`(?:(FY|ST|MT|LP)\s+)?` + // 8  flag (absent on renewal rows)
		`(\d+(?:\.\d{1,2})?)\s+` + // 9  installment premium
		`(\d+)\s+` + // 10 number of instalments due
		`(\d+(?:\.\d{1,2})?)\s+` + // 11 GST
		`(\d+(?:\.\d{1,2})?)\s+` + // 12 total premium
		`(\d+(?:\.\d{1,2})?)\b`, // 13 estimated commission
)

var (
	licPolicyNoRegex  = regexp.MustCompile(`\b\d{9}\b`)
	licAgentCodeRegex = regexp.MustCompile(`(?i)Agent\s*Code\s*:?\s*([A-Z]{2,4}\d{6,12})`)
	licAgentNameRegex = regexp.MustCompile(`(?i)Agent\s*Name\s*:?\s*([A-Z][A-Za-z .]*?)\s+(?:Agent|Branch|Premium)\b`)
	licBranchRegex    = regexp.MustCompile(`(?i)Branch\s*Code\s*:?\s*(\d{1,6})`)
	licDueMonthRegex  = regexp.MustCompile(`(?i)(?:Due\s*(?:Month)?\s*[: \-]?\s*|For\s+)(\d{1,2}[/-]\d{4})`)
	licWhitespace     = regexp.MustCompile(`\s+`)

	commissionAgentCodeRegex = regexp.MustCompile(`(?i)Agent\s*Code\s*:?\s*([A-Za-z0-9]+)`)
	commissionAgentNameRegex = regexp.MustCompile(`(?i)Agent\s*Name\s*:?\s*([A-Z][A-Za-z .]*?)\s+(?:PO|PS|Pin|Agent|Branch|Pin\s*Code)`)
	commissionBranchRegex    = regexp.MustCompile(`(?i)Branch\s*Code\s*:?\s*(\d{1,6})`)
	commissionBatchRegex     = regexp.MustCompile(`(?i)Batch\s*:?\s*([0-9a-zA-Z\s]+of\s+\d{1,2}/\d{4})`)
	commissionProcessedRegex = regexp.MustCompile(`(?i)Commission\s*Bill\s*Voucher\s*Processed\s*on\s*(\d{2}/\d{2}/\d{4})`)
	commissionRowRegex       = regexp.MustCompile(`(?i)(?:^|\s)(\d+)\s+([A-Z][A-Z\s.,'()\-]*?)\s+(\d{9})\s+(\d{1,4}[-/]\d{1,3})\s+(\d{2}/\d{2}/\d{4})\s+(\d{2}/\d{2}/\d{4})\s+([A-Za-z0-9]+)\s+(\d{2}/\d{2}/\d{4})\s+([0-9,]+(?:\.\d{1,2})?)\s+([0-9,]+(?:\.\d{1,2})?)`)
)

// parseLICDueList extracts the report header and every readable policy row from the PDF's text.
// The third return value lists 9-digit policy numbers that appear in the file but could not be
// read as a complete row — they are surfaced to the admin rather than silently dropped or, worse,
// reconstructed from guessed values.
func parseLICDueList(rawText string) (domain.LICDueListHeader, []domain.LICParsedRecord, []string) {
	normalized := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ", "|", " ").Replace(rawText)
	normalized = licWhitespace.ReplaceAllString(normalized, " ")

	header := domain.LICDueListHeader{}
	if m := licAgentCodeRegex.FindStringSubmatch(normalized); len(m) > 1 {
		header.AgentCode = strings.ToUpper(strings.TrimSpace(m[1]))
	}
	if m := licAgentNameRegex.FindStringSubmatch(normalized); len(m) > 1 {
		header.AgentName = strings.TrimSpace(m[1])
	}
	if m := licBranchRegex.FindStringSubmatch(normalized); len(m) > 1 {
		header.BranchCode = strings.TrimSpace(m[1])
	}
	if m := licDueMonthRegex.FindStringSubmatch(normalized); len(m) > 1 {
		rawDueMonth := strings.TrimSpace(m[1])
		header.DueMonth = strings.ReplaceAll(rawDueMonth, "-", "/")
	}

	// A due list can legitimately repeat a policy number across pages; the map keeps the last read
	// of each so one policy contributes exactly one record.
	recordMap := make(map[string]domain.LICParsedRecord)

	for _, match := range licRowRegex.FindAllStringSubmatch(normalized, -1) {
		policyNo := match[1]
		term, _ := strconv.Atoi(match[5])
		premium, _ := strconv.ParseFloat(match[9], 64)
		dueCount, _ := strconv.Atoi(match[10])
		totalPremium, _ := strconv.ParseFloat(match[12], 64)
		estCommission, _ := strconv.ParseFloat(match[13], 64)

		recordMap[policyNo] = domain.LICParsedRecord{
			PolicyNo:              policyNo,
			AssuredName:           cleanName(match[2]),
			DOC:                   match[3],
			PlanCode:              match[4],
			Term:                  term,
			Mode:                  normalizeMode(match[6]),
			FUP:                   match[7],
			Flag:                  strings.ToUpper(match[8]),
			Premium:               utils.RoundCurrency(premium),
			DueCount:              dueCount,
			TotalPremium:          utils.RoundCurrency(totalPremium),
			EstimatedCommission:   utils.RoundCurrency(estCommission),
			CalculatedNextDueDate: calculateNextDueDate(match[3], match[7]),
		}
	}

	// Anything shaped like a policy number that no complete row claimed is reported as unreadable.
	// Guessing values for these is what previously corrupted premiums, so they are never inferred.
	seenUnparsed := make(map[string]bool)
	var unparsedPolicyNos []string
	for _, policyNo := range licPolicyNoRegex.FindAllString(normalized, -1) {
		if _, parsed := recordMap[policyNo]; parsed || seenUnparsed[policyNo] {
			continue
		}
		seenUnparsed[policyNo] = true
		unparsedPolicyNos = append(unparsedPolicyNos, policyNo)
	}

	records := make([]domain.LICParsedRecord, 0, len(recordMap))
	for _, rec := range recordMap {
		records = append(records, rec)
	}

	return header, records, unparsedPolicyNos
}

// parseDueListDate converts a DD/MM/YYYY date as printed in the due list into a UTC time.
func parseDueListDate(value string) time.Time {
	parsed, err := time.Parse("02/01/2006", strings.TrimSpace(value))
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}

// calculateNextDueDate implements the required Date Math logic:
// Extract Day from DOC (DD/MM/YYYY). Extract Month & Year from FUP (MM/YYYY).
// Combine Year, Month, Day to form CalculatedNextDueDate (UTC).
func calculateNextDueDate(docStr, fupStr string) time.Time {
	docStr = strings.ReplaceAll(docStr, "-", "/")
	fupStr = strings.ReplaceAll(fupStr, "-", "/")
	// Parse DOC for Day
	docParts := strings.Split(docStr, "/")
	docDay := 1
	if len(docParts) == 3 {
		if d, err := strconv.Atoi(docParts[0]); err == nil && d >= 1 && d <= 31 {
			docDay = d
		}
	}

	// Parse FUP for Month and Year
	fupParts := strings.Split(fupStr, "/")
	fupMonth := time.Now().Month()
	fupYear := time.Now().Year()

	if len(fupParts) == 2 {
		if m, err := strconv.Atoi(fupParts[0]); err == nil && m >= 1 && m <= 12 {
			fupMonth = time.Month(m)
		}
		if y, err := strconv.Atoi(fupParts[1]); err == nil && y >= 1900 {
			fupYear = y
		}
	}

	// Calculate maximum days in target month (handles leap years & 28/29/30/31 boundaries)
	firstOfNextMonth := time.Date(fupYear, fupMonth+1, 1, 0, 0, 0, 0, time.UTC)
	lastDayOfMonth := firstOfNextMonth.AddDate(0, 0, -1).Day()

	targetDay := docDay
	if targetDay > lastDayOfMonth {
		targetDay = lastDayOfMonth
	}
	if targetDay < 1 {
		targetDay = 1
	}

	return time.Date(fupYear, fupMonth, targetDay, 0, 0, 0, 0, time.UTC)
}

func normalizeMode(mode string) string {
	switch strings.TrimSpace(strings.ToUpper(mode)) {
	case "YLY", "Y", "YEARLY":
		return domain.PaymentModeYearly
	case "HLY", "H", "HALF-YEARLY", "HALF YEARLY":
		return domain.PaymentModeHalfYearly
	case "QLY", "Q", "QUARTERLY":
		return domain.PaymentModeQuarterly
	case "MLY", "M", "MONTHLY", "SSS":
		return domain.PaymentModeMonthly
	default:
		return "" // unknown code; LinkImportedPolicy falls back to Yearly
	}
}

// cleanName tidies the captured assured name without editorialising it: the row regex already
// constrains what can be captured, so this only collapses whitespace. Suffixes the report itself
// prints — "(LA)", "-LA", "NM" — are left intact, because they are how the agent recognises the
// record in LIC's own paperwork.
func cleanName(raw string) string {
	name := licWhitespace.ReplaceAllString(strings.TrimSpace(raw), " ")
	name = strings.Trim(name, " .,-")
	if len(name) < 2 {
		return "VALUED CLIENT"
	}
	return name
}

// linkedPaymentMode maps an imported row's mode onto one of the four modes a life policy accepts.
func linkedPaymentMode(mode string) string {
	if normalized := normalizeMode(mode); normalized != "" {
		return normalized
	}
	return domain.PaymentModeYearly
}

// AdvanceDueDateByMode advances a paid due date forward by the policy's payment mode.
// Handles leap years and variable month lengths safely without overflowing to subsequent months.
// commissionPolicySummary is everything one voucher says about a single policy number, gathered
// from however many installment lines it took to say it.
type commissionPolicySummary struct {
	PolicyNo         string
	ClientName       string
	InstallmentsPaid int
	TotalPremiumPaid float64
	TotalCommission  float64
	LatestPaidDue    time.Time
	LatestAdjDate    time.Time
	// PlanCode, Term and RiskDate are what the bill states about the policy itself, kept so a
	// policy number nobody has seen before can still be filed with something real on it.
	PlanCode string
	Term     int
	RiskDate time.Time
	// PaidDueDates are the installment dates on this voucher. Two or more of them reveal the
	// payment mode, which the bill never prints — see inferModeFromInstallments.
	PaidDueDates []time.Time
}

// groupCommissionRecords folds a voucher's installment lines into one summary per policy number,
// keeping the order the policies first appeared in so the agent's report reads like the document.
//
// A single policy can be paid for several times in one voucher — arrears, or simply a quarterly
// policy catching up — so the premiums and commissions add up while the dates take the latest. A
// field blank on the first line of a policy is filled from any later line that carries it, because
// the columns describe each installment, not the policy.
func groupCommissionRecords(records []domain.CommissionParsedRecord) ([]string, map[string]*commissionPolicySummary) {
	groups := make(map[string]*commissionPolicySummary, len(records))
	order := make([]string, 0, len(records))

	for _, rec := range records {
		g, exists := groups[rec.PolicyNo]
		if !exists {
			g = &commissionPolicySummary{
				PolicyNo:      rec.PolicyNo,
				ClientName:    rec.PolicyHolderName,
				LatestPaidDue: rec.DueDate,
				LatestAdjDate: rec.AdjDate,
				PlanCode:      rec.PlanCode,
				Term:          rec.Term,
				RiskDate:      rec.RiskDate,
			}
			groups[rec.PolicyNo] = g
			order = append(order, rec.PolicyNo)
		}

		if g.ClientName == "" {
			g.ClientName = rec.PolicyHolderName
		}
		if g.PlanCode == "" {
			g.PlanCode = rec.PlanCode
		}
		if g.Term == 0 {
			g.Term = rec.Term
		}
		if g.RiskDate.IsZero() {
			g.RiskDate = rec.RiskDate
		}
		if !rec.DueDate.IsZero() {
			g.PaidDueDates = append(g.PaidDueDates, rec.DueDate)
		}

		g.InstallmentsPaid++
		g.TotalPremiumPaid = utils.RoundCurrency(g.TotalPremiumPaid + rec.Premium)
		g.TotalCommission = utils.RoundCurrency(g.TotalCommission + rec.Commission)
		if rec.DueDate.After(g.LatestPaidDue) {
			g.LatestPaidDue = rec.DueDate
		}
		if rec.AdjDate.After(g.LatestAdjDate) {
			g.LatestAdjDate = rec.AdjDate
		}
	}

	return order, groups
}

// buildCommissionInboxRow turns a voucher summary into an inbox row for a policy number this agency
// has never seen, carrying what the bill states and nothing else.
//
// A commission voucher has no Mode, no sum assured and no premium-paying term, so those stay blank
// for the agent to fill from the policy bond. The next due date exists only where the mode could be
// read off the installments themselves: without it, "next" is unknowable, and an empty date the
// agent can see is better than a plausible one nothing supports.
func buildCommissionInboxRow(agencyID, agentCode string, g *commissionPolicySummary) *domain.ImportedPolicy {
	mode := inferModeFromInstallments(g.PaidDueDates)

	nextDue := time.Time{}
	fup := ""
	if mode != "" && !g.LatestPaidDue.IsZero() {
		nextDue = AdvanceDueDateByMode(g.LatestPaidDue, mode)
		fup = nextDue.Format("01/2006")
	}

	avgPremium := 0.0
	if g.InstallmentsPaid > 0 {
		avgPremium = utils.RoundCurrency(g.TotalPremiumPaid / float64(g.InstallmentsPaid))
	}

	return &domain.ImportedPolicy{
		AgencyID:            agencyID,
		PolicyNo:            g.PolicyNo,
		AssuredName:         g.ClientName,
		DOC:                 g.RiskDate,
		PlanCode:            g.PlanCode,
		Term:                g.Term,
		Mode:                mode,
		FUP:                 fup,
		InstallmentPremium:  avgPremium,
		TotalPremium:        g.TotalPremiumPaid,
		EstimatedCommission: g.TotalCommission,
		NextDueDate:         nextDue,
		LastPaidDueDate:     g.LatestPaidDue,
		AgentCode:           agentCode,
		Source:              domain.ImportedPolicySourceCommission,
	}
}

// inferModeFromInstallments reads the payment mode off the voucher instead of guessing it.
//
// A commission bill has no Mode column, but it does list every installment it paid for. When a
// policy appears more than once, the gap between consecutive installment dates *is* the mode: three
// months apart is quarterly, six is half-yearly. That is a reading of the document, not an estimate.
//
// With a single installment there is nothing to read, and with uneven gaps (a policy catching up on
// arrears) nothing can be concluded safely, so both return "" and the mode is left blank. A wrong
// mode would put a wrong next due date on a client's policy and send them a reminder on the wrong
// month, which is worse than showing the agent a field that plainly needs filling.
func inferModeFromInstallments(dueDates []time.Time) string {
	if len(dueDates) < 2 {
		return ""
	}

	sorted := append([]time.Time(nil), dueDates...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Before(sorted[j]) })

	gap := -1
	for i := 1; i < len(sorted); i++ {
		months := (sorted[i].Year()-sorted[i-1].Year())*12 + int(sorted[i].Month()) - int(sorted[i-1].Month())
		if months == 0 {
			// The same installment twice over; it says nothing about the interval either way.
			continue
		}
		if gap == -1 {
			gap = months
			continue
		}
		if months != gap {
			return ""
		}
	}

	switch gap {
	case 1:
		return domain.PaymentModeMonthly
	case 3:
		return domain.PaymentModeQuarterly
	case 6:
		return domain.PaymentModeHalfYearly
	case 12:
		return domain.PaymentModeYearly
	}
	return ""
}

func AdvanceDueDateByMode(baseDate time.Time, mode string) time.Time {
	months := 3 // default quarterly
	switch normalizeMode(mode) {
	case domain.PaymentModeMonthly:
		months = 1
	case domain.PaymentModeQuarterly:
		months = 3
	case domain.PaymentModeHalfYearly:
		months = 6
	case domain.PaymentModeYearly:
		months = 12
	}

	year := baseDate.Year()
	targetMonth := int(baseDate.Month()) + months
	for targetMonth > 12 {
		year++
		targetMonth -= 12
	}

	origDay := baseDate.Day()
	firstOfNext := time.Date(year, time.Month(targetMonth+1), 1, 0, 0, 0, 0, time.UTC)
	lastDayOfMonth := firstOfNext.AddDate(0, 0, -1).Day()

	targetDay := origDay
	if targetDay > lastDayOfMonth {
		targetDay = lastDayOfMonth
	}
	if targetDay < 1 {
		targetDay = 1
	}

	return time.Date(year, time.Month(targetMonth), targetDay, 0, 0, 0, 0, time.UTC)
}

// parseCommissionReport extracts metadata and table rows from an LIC Commission Voucher (Annexure-A).
func parseCommissionReport(rawText string) (domain.CommissionReportHeader, []domain.CommissionParsedRecord, []string) {
	normalized := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ", "|", " ").Replace(rawText)
	normalized = licWhitespace.ReplaceAllString(normalized, " ")

	header := domain.CommissionReportHeader{}
	if m := commissionAgentCodeRegex.FindStringSubmatch(normalized); len(m) > 1 {
		header.AgentCode = strings.ToUpper(strings.TrimSpace(m[1]))
	}
	if m := commissionAgentNameRegex.FindStringSubmatch(normalized); len(m) > 1 {
		header.AgentName = strings.TrimSpace(m[1])
	}
	if m := commissionBranchRegex.FindStringSubmatch(normalized); len(m) > 1 {
		header.BranchCode = strings.TrimSpace(m[1])
	}
	if m := commissionBatchRegex.FindStringSubmatch(normalized); len(m) > 1 {
		header.BatchMonth = strings.TrimSpace(m[1])
	}
	if m := commissionProcessedRegex.FindStringSubmatch(normalized); len(m) > 1 {
		header.VoucherProcessedOn = strings.TrimSpace(m[1])
	}

	var records []domain.CommissionParsedRecord
	seenRows := make(map[string]bool)
	parsedPolicyNos := make(map[string]bool)

	for _, m := range commissionRowRegex.FindAllStringSubmatch(normalized, -1) {
		sNo := m[1]
		phName := cleanName(m[2])
		policyNo := m[3]
		plnTm := m[4]
		dueDtStr := m[5]
		riskDtStr := m[6]
		cbo := m[7]
		adjDtStr := m[8]
		premStr := strings.ReplaceAll(m[9], ",", "")
		commStr := strings.ReplaceAll(m[10], ",", "")

		// Unique key to prevent double counting if text is duplicated across pages
		dedupKey := fmt.Sprintf("%s_%s_%s_%s", policyNo, dueDtStr, adjDtStr, premStr)
		if seenRows[dedupKey] {
			continue
		}
		seenRows[dedupKey] = true
		parsedPolicyNos[policyNo] = true

		var planCode string
		var term int
		if parts := strings.Split(plnTm, "-"); len(parts) == 2 {
			planCode = parts[0]
			term, _ = strconv.Atoi(parts[1])
		} else if parts := strings.Split(plnTm, "/"); len(parts) == 2 {
			planCode = parts[0]
			term, _ = strconv.Atoi(parts[1])
		} else {
			planCode = plnTm
		}

		dueDt, _ := time.Parse("02/01/2006", dueDtStr)
		riskDt, _ := time.Parse("02/01/2006", riskDtStr)
		adjDt, _ := time.Parse("02/01/2006", adjDtStr)
		prem, _ := strconv.ParseFloat(premStr, 64)
		comm, _ := strconv.ParseFloat(commStr, 64)

		records = append(records, domain.CommissionParsedRecord{
			SerialNo:         sNo,
			PolicyHolderName: phName,
			PolicyNo:         policyNo,
			PlanCode:         planCode,
			Term:             term,
			DueDate:          dueDt.UTC(),
			RiskDate:         riskDt.UTC(),
			CBO:              cbo,
			AdjDate:          adjDt.UTC(),
			Premium:          utils.RoundCurrency(prem),
			Commission:       utils.RoundCurrency(comm),
		})
	}

	// Unparsed policy numbers
	var unparsed []string
	seenUnparsed := make(map[string]bool)
	for _, policyNo := range licPolicyNoRegex.FindAllString(normalized, -1) {
		if !parsedPolicyNos[policyNo] && !seenUnparsed[policyNo] {
			seenUnparsed[policyNo] = true
			unparsed = append(unparsed, policyNo)
		}
	}

	return header, records, unparsed
}
