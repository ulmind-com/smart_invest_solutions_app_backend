package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/smart-invest-solutions/backend/internal/domain"
	"github.com/smart-invest-solutions/backend/pkg/email"
	"go.mongodb.org/mongo-driver/v2/bson"
)

type lifeInsuranceService struct {
	repo             domain.LifeInsuranceRepository
	userRepo         domain.UserRepository
	familyMemberRepo domain.FamilyMemberRepository
	emailSvc         email.EmailService
	productRepo      domain.ProductRepository
	productAccessSvc domain.ClientProductAccessService
}

// NewLifeInsuranceService creates a new instance of LifeInsuranceService.
func NewLifeInsuranceService(repo domain.LifeInsuranceRepository, userRepo domain.UserRepository, familyMemberRepo domain.FamilyMemberRepository) domain.LifeInsuranceService {
	return &lifeInsuranceService{
		repo:             repo,
		userRepo:         userRepo,
		familyMemberRepo: familyMemberRepo,
	}
}

// SetEmailService injects the email service for transactional policy notifications.
func (s *lifeInsuranceService) SetEmailService(emailSvc email.EmailService) {
	s.emailSvc = emailSvc
}

// SetProductCatalog wires the catalog repository & access rules so client policy creation can
// require and validate a Super Admin-created product.
func (s *lifeInsuranceService) SetProductCatalog(productRepo domain.ProductRepository, productAccessSvc domain.ClientProductAccessService) {
	s.productRepo = productRepo
	s.productAccessSvc = productAccessSvc
}

func (s *lifeInsuranceService) resolveAdvisor(ctx context.Context, agencyID string) (string, string) {
	if agencyID == "" {
		return "Smart Invest Solutions", ""
	}
	advisor, err := s.userRepo.FindByAdminID(ctx, agencyID)
	if err != nil || advisor == nil {
		return "Smart Invest Solutions", ""
	}
	return advisor.Name, advisor.Phone
}

// resolveTargetUserID determines which client account a policy belongs to: a client always acts
// on their own account; admin/super_admin may target any client via dto.UserID ("Select Member"
// flow on the admin side starts from picking a client first).
func (s *lifeInsuranceService) resolveTargetUserID(requesterRole, requesterID, dtoUserID string) (bson.ObjectID, error) {
	targetIDStr := requesterID
	if (requesterRole == domain.RoleAdmin || requesterRole == domain.RoleSuperAdmin) && dtoUserID != "" {
		targetIDStr = dtoUserID
	}
	return bson.ObjectIDFromHex(targetIDStr)
}

// checkOwnership enforces that a client requester may only touch their own policies; super_admin
// bypasses this check completely, and a plain admin may only touch a policy whose owning client
// belongs to their own agency (same resolveCallerAgencyID/canAccessAgencyScopedRecord pattern used
// for the admin master list) — a cross-agency policy reports "not found" rather than "forbidden".
func (s *lifeInsuranceService) checkOwnership(ctx context.Context, requesterRole, requesterID string, ownerID bson.ObjectID) error {
	if requesterRole == domain.RoleSuperAdmin {
		return nil
	}
	if requesterRole == domain.RoleAdmin {
		owner, err := s.userRepo.FindByID(ctx, ownerID)
		if err != nil || owner == nil {
			return fmt.Errorf("policy not found")
		}
		agencyFilter := resolveCallerAgencyID(ctx, s.userRepo, requesterRole, requesterID)
		if !canAccessAgencyScopedRecord(requesterRole, agencyFilter, owner.AgencyID) {
			return fmt.Errorf("policy not found")
		}
		return nil
	}
	requesterObjID, err := bson.ObjectIDFromHex(requesterID)
	if err != nil {
		return fmt.Errorf("invalid requester ID format: %w", err)
	}
	if ownerID != requesterObjID {
		return fmt.Errorf("access denied: policy does not belong to you")
	}
	return nil
}

// CreatePolicy adds a new life insurance policy after verifying the target client exists, the
// family member actually belongs to that client (prevents ID spoofing), and the policy dates are
// chronologically sound (DOC before MaturityDate).
func (s *lifeInsuranceService) CreatePolicy(ctx context.Context, requesterRole, requesterID string, dto *domain.CreateLifeInsuranceDTO) (*domain.LifeInsurance, error) {
	userID, err := s.resolveTargetUserID(requesterRole, requesterID, dto.UserID)
	if err != nil {
		return nil, fmt.Errorf("invalid user ID format: %w", err)
	}

	targetUser, err := s.userRepo.FindByID(ctx, userID)
	if err != nil || targetUser == nil {
		return nil, fmt.Errorf("target user not found")
	}

	// A plain admin may only create a policy on behalf of a client under their own agency.
	if requesterRole == domain.RoleAdmin {
		agencyFilter := resolveCallerAgencyID(ctx, s.userRepo, requesterRole, requesterID)
		if !canAccessAgencyScopedRecord(requesterRole, agencyFilter, targetUser.AgencyID) {
			return nil, fmt.Errorf("target user not found")
		}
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
		return nil, fmt.Errorf("family member does not belong to the specified client")
	}

	if !dto.PolicyDetails.DOC.Before(dto.PolicyDetails.MaturityDate) {
		return nil, fmt.Errorf("date of commencement must be before the maturity date")
	}
	if dto.PolicyDetails.PPT > dto.PolicyDetails.Term {
		return nil, fmt.Errorf("premium paying term (%d years) cannot be longer than the policy term (%d years)", dto.PolicyDetails.PPT, dto.PolicyDetails.Term)
	}

	product, err := resolveCatalogProductForPolicy(
		ctx, s.productRepo, s.productAccessSvc,
		requesterRole, requesterID, dto.ProductID, domain.ProductCategoryLife,
	)
	if err != nil {
		return nil, err
	}

	companyName := strings.TrimSpace(dto.CompanyName)
	planName := strings.TrimSpace(dto.PolicyDetails.PlanName)
	var productID *bson.ObjectID
	if product != nil {
		idCopy := product.ID
		productID = &idCopy
		if !isAgencyStaff(requesterRole) || planName == "" {
			planName = product.Name
		}
		if strings.TrimSpace(product.CompanyName) != "" && (!isAgencyStaff(requesterRole) || companyName == "") {
			companyName = strings.TrimSpace(product.CompanyName)
		}
	}

	policy := &domain.LifeInsurance{
		UserID:         userID,
		FamilyMemberID: familyMemberID,
		ProductID:      productID,
		CompanyName:    companyName,
		PolicyDetails: domain.PolicyDetails{
			PolicyNo:        dto.PolicyDetails.PolicyNo,
			PlanName:        planName,
			LifeInsuredName: familyMember.Name, // derived from the family member, cached for record-keeping
			NomineeName:     dto.PolicyDetails.NomineeName,
			SumAssured:      dto.PolicyDetails.SumAssured,
			Term:            dto.PolicyDetails.Term,
			PPT:             dto.PolicyDetails.PPT,
			DOC:             dto.PolicyDetails.DOC,
			MaturityDate:    dto.PolicyDetails.MaturityDate,
		},
		PremiumDetails: domain.PremiumDetails{
			InstallmentPremium: dto.PremiumDetails.InstallmentPremium,
			NextDueDate:        dto.PremiumDetails.NextDueDate,
			PaymentMode:        dto.PremiumDetails.PaymentMode,
		},
		IsMapped: dto.IsMapped && isAgencyStaff(requesterRole),
		// Whoever files the record maintains it: staff filing on a client's behalf makes it
		// agency-managed, a client adding their own policy keeps it self-managed.
		ManagedBy: domain.ManagedByForRole(requesterRole),
	}

	created, err := s.repo.Create(ctx, policy)
	if err != nil {
		return nil, err
	}

	if s.emailSvc != nil && targetUser != nil && targetUser.Email != "" && targetUser.IsActive {
		advisorName, advisorContact := s.resolveAdvisor(ctx, targetUser.AgencyID)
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
			AdvisorContact:     advisorContact,
		}
		toEmail := targetUser.Email
		toName := targetUser.Name
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Error().Interface("panic", r).Msg("[Email] Panic recovered during policy created email")
				}
			}()
			_ = s.emailSvc.SendPolicyCreatedEmail(context.Background(), toEmail, toName, emailData)
		}()
	}

	return created, nil
}

// GetPolicyByID retrieves a single policy, enforcing that a client requester owns it.
func (s *lifeInsuranceService) GetPolicyByID(ctx context.Context, requesterRole, requesterID, idStr string) (*domain.LifeInsurance, error) {
	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return nil, fmt.Errorf("invalid policy ID format: %w", err)
	}

	policy, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	if err := s.checkOwnership(ctx, requesterRole, requesterID, policy.UserID); err != nil {
		return nil, err
	}
	if err := ensureClientMayModify(requesterRole, policy.ManagedBy); err != nil {
		return nil, err
	}

	return policy, nil
}

// GetMyPolicies retrieves all policies belonging to the authenticated client.
func (s *lifeInsuranceService) GetMyPolicies(ctx context.Context, requesterID string) (*domain.LifeInsuranceListResponse, error) {
	userID, err := bson.ObjectIDFromHex(requesterID)
	if err != nil {
		return nil, fmt.Errorf("invalid user ID format: %w", err)
	}

	policies, total, err := s.repo.GetByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}

	return &domain.LifeInsuranceListResponse{Total: total, Data: policies}, nil
}

// GetPoliciesByUserIDAdmin lets admin/super_admin view a specific client's full, unpaginated
// policy list. A plain admin may only look up a client belonging to their own agency (same
// resolveCallerAgencyID/canAccessAgencyScopedRecord pattern used everywhere else).
func (s *lifeInsuranceService) GetPoliciesByUserIDAdmin(ctx context.Context, requesterRole, requesterID, targetUserIDStr string) (*domain.LifeInsuranceListResponse, error) {
	targetUserID, err := bson.ObjectIDFromHex(targetUserIDStr)
	if err != nil {
		return nil, fmt.Errorf("invalid target user ID format: %w", err)
	}

	if requesterRole == domain.RoleAdmin {
		targetUser, err := s.userRepo.FindByID(ctx, targetUserID)
		if err != nil || targetUser == nil {
			return nil, fmt.Errorf("user not found")
		}
		agencyFilter := resolveCallerAgencyID(ctx, s.userRepo, requesterRole, requesterID)
		if !canAccessAgencyScopedRecord(requesterRole, agencyFilter, targetUser.AgencyID) {
			return nil, fmt.Errorf("user not found")
		}
	}

	policies, total, err := s.repo.GetByUserID(ctx, targetUserID)
	if err != nil {
		return nil, err
	}

	return &domain.LifeInsuranceListResponse{Total: total, Data: policies}, nil
}

// GetAllPolicies returns the paginated Admin master list across every client, optionally filtered
// to unmapped/mapped policies and/or a specific insured family member's LIC Customer ID. A plain
// admin only ever sees policies belonging to their own agency's clients; super_admin sees every
// agency (see resolveCallerAgencyID / canAccessAgencyScopedRecord in user_service.go).
func (s *lifeInsuranceService) GetAllPolicies(ctx context.Context, requesterRole, requesterID string, page, limit int64, isMapped *bool, licCustomerID, agencyID string) ([]*domain.LifeInsuranceWithCustomer, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 10
	}

	// A plain admin is pinned to their own agency; a super_admin may aim the list at one agency, at
	// the records whose owner has no agency, or at the whole platform.
	agencyFilter, allowed := resolveListingAgencyID(ctx, s.userRepo, requesterRole, requesterID, agencyID)
	if !allowed {
		return []*domain.LifeInsuranceWithCustomer{}, 0, nil
	}

	return s.repo.GetAll(ctx, page, limit, isMapped, strings.TrimSpace(licCustomerID), agencyFilter)
}

// UpdatePolicy modifies an existing policy, enforcing ownership for client requesters,
// re-verifying any reassigned family member belongs to the policy's owner (and refreshing the
// cached LifeInsuredName to match), and re-validating DOC/MaturityDate chronology.
//
// Security patch: IsMapped is an admin-tracking flag. If the requester is a client, whatever
// they sent in IsMapped is discarded (set back to nil) BEFORE hitting the repository, so the
// partial $set update in the repository never touches that field — the existing DB value is
// silently preserved. Only admin/super_admin may actually change it. (Mirrors the same patch
// already applied to Health Insurance and Fixed Deposits.)
func (s *lifeInsuranceService) UpdatePolicy(ctx context.Context, requesterRole, requesterID, idStr string, dto *domain.UpdateLifeInsuranceDTO) (*domain.LifeInsurance, error) {
	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return nil, fmt.Errorf("invalid policy ID format: %w", err)
	}

	existing, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	if err := s.checkOwnership(ctx, requesterRole, requesterID, existing.UserID); err != nil {
		return nil, err
	}

	if err := ensureClientMayModify(requesterRole, existing.ManagedBy); err != nil {
		return nil, err
	}

	if !isAgencyStaff(requesterRole) {
		dto.IsMapped = nil
		// Who manages a record is the agency's call: a client can't hand their own record over,
		// nor claim one the agency maintains.
		dto.ManagedBy = nil
		if existing.ProductID != nil {
			dto.PlanName = nil
		}
	}

	if dto.FamilyMemberID != nil {
		familyMemberID, err := bson.ObjectIDFromHex(*dto.FamilyMemberID)
		if err != nil {
			return nil, fmt.Errorf("invalid family member ID format: %w", err)
		}
		familyMember, err := s.familyMemberRepo.FindByID(ctx, familyMemberID)
		if err != nil || familyMember == nil {
			return nil, fmt.Errorf("family member not found")
		}
		if familyMember.UserID != existing.UserID {
			return nil, fmt.Errorf("family member does not belong to the policy owner")
		}
		dto.LifeInsuredName = &familyMember.Name
	}

	doc := existing.PolicyDetails.DOC
	if dto.DOC != nil {
		doc = *dto.DOC
	}
	maturityDate := existing.PolicyDetails.MaturityDate
	if dto.MaturityDate != nil {
		maturityDate = *dto.MaturityDate
	}
	// Only a real ordering can be wrong. A policy linked from a PDF may have neither date yet, and
	// refusing that edit would leave the agent unable to fill in anything else on the record.
	if !doc.IsZero() && !maturityDate.IsZero() && !doc.Before(maturityDate) {
		return nil, fmt.Errorf("date of commencement must be before the maturity date")
	}
	term := existing.PolicyDetails.Term
	if dto.Term != nil {
		term = *dto.Term
	}
	ppt := existing.PolicyDetails.PPT
	if dto.PPT != nil {
		ppt = *dto.PPT
	}
	// Same reasoning: a blank term is not a term of zero years that every PPT exceeds.
	if ppt > 0 && term > 0 && ppt > term {
		return nil, fmt.Errorf("premium paying term (%d years) cannot be longer than the policy term (%d years)", ppt, term)
	}

	updated, err := s.repo.Update(ctx, id, dto)
	if err != nil {
		return nil, err
	}

	if s.emailSvc != nil && updated != nil {
		owner, err := s.userRepo.FindByID(ctx, updated.UserID)
		if err == nil && owner != nil && owner.Email != "" && owner.IsActive {
			advisorName, advisorContact := s.resolveAdvisor(ctx, owner.AgencyID)
			emailData := email.PolicyNotificationData{
				PolicyType:         "Life Insurance",
				PolicyNo:           updated.PolicyDetails.PolicyNo,
				PlanName:           updated.PolicyDetails.PlanName,
				CompanyName:        updated.CompanyName,
				InsuredName:        updated.PolicyDetails.LifeInsuredName,
				NomineeName:        updated.PolicyDetails.NomineeName,
				SumAssured:         updated.PolicyDetails.SumAssured,
				InstallmentPremium: updated.PremiumDetails.InstallmentPremium,
				PaymentMode:        updated.PremiumDetails.PaymentMode,
				NextDueDate:        updated.PremiumDetails.NextDueDate,
				DOC:                updated.PolicyDetails.DOC,
				MaturityDate:       updated.PolicyDetails.MaturityDate,
				AdvisorName:        advisorName,
				AdvisorContact:     advisorContact,
			}
			toEmail := owner.Email
			toName := owner.Name
			go func() {
				defer func() {
					if r := recover(); r != nil {
						log.Error().Interface("panic", r).Msg("[Email] Panic recovered during policy updated email")
					}
				}()
				_ = s.emailSvc.SendPolicyUpdatedEmail(context.Background(), toEmail, toName, emailData)
			}()
		}
	}

	return updated, nil
}

// DeletePolicy removes a policy, enforcing ownership for client requesters.
func (s *lifeInsuranceService) DeletePolicy(ctx context.Context, requesterRole, requesterID, idStr string) error {
	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return fmt.Errorf("invalid policy ID format: %w", err)
	}

	existing, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return err
	}

	if err := s.checkOwnership(ctx, requesterRole, requesterID, existing.UserID); err != nil {
		return err
	}

	if err := ensureClientMayModify(requesterRole, existing.ManagedBy); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		log.Warn().Err(err).Str("policy_id", idStr).Msg("failed to delete life insurance policy")
		return err
	}

	return nil
}

// DeleteAllByUserID removes all life insurance policies associated with a user ID string —
// wired into the account-deletion cascade alongside documents/family members/general insurance.
func (s *lifeInsuranceService) DeleteAllByUserID(ctx context.Context, userIDStr string) error {
	userID, err := bson.ObjectIDFromHex(userIDStr)
	if err != nil {
		return fmt.Errorf("invalid user ID format: %w", err)
	}
	return s.repo.DeleteAllByUserID(ctx, userID)
}

// MarkPremiumPaid advances the policy to its next installment. It refuses once the premium paying
// term (or maturity) has been reached, since there is no further premium to schedule.
func (s *lifeInsuranceService) MarkPremiumPaid(ctx context.Context, requesterRole, requesterID, idStr string) (*domain.LifeInsurance, error) {
	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return nil, fmt.Errorf("invalid policy ID format: %w", err)
	}

	policy, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.checkOwnership(ctx, requesterRole, requesterID, policy.UserID); err != nil {
		return nil, err
	}
	if err := ensureClientMayModify(requesterRole, policy.ManagedBy); err != nil {
		return nil, err
	}

	current := policy.PremiumDetails.NextDueDate
	premiumsEnd := policy.PolicyDetails.MaturityDate
	if policy.PolicyDetails.PPT > 0 && !policy.PolicyDetails.DOC.IsZero() {
		if pptEnd := policy.PolicyDetails.DOC.AddDate(policy.PolicyDetails.PPT, 0, 0); premiumsEnd.IsZero() || pptEnd.Before(premiumsEnd) {
			premiumsEnd = pptEnd
		}
	}
	if !premiumsEnd.IsZero() && !current.IsZero() && !current.Before(premiumsEnd) {
		return nil, fmt.Errorf("all premiums for this policy have already been paid")
	}

	next, err := nextPremiumDueDate(current, policy.PremiumDetails.PaymentMode, policy.PolicyDetails.DOC)
	if err != nil {
		return nil, err
	}
	advanced, err := s.repo.AdvanceNextDueDate(ctx, id, current, next)
	if err != nil {
		return nil, err
	}

	if s.emailSvc != nil && advanced != nil {
		owner, err := s.userRepo.FindByID(ctx, advanced.UserID)
		if err == nil && owner != nil && owner.Email != "" && owner.IsActive {
			advisorName, advisorContact := s.resolveAdvisor(ctx, owner.AgencyID)
			receiptData := email.PaymentReceiptData{
				PolicyType:     "Life Insurance",
				PolicyNo:       advanced.PolicyDetails.PolicyNo,
				PlanName:       advanced.PolicyDetails.PlanName,
				CompanyName:    advanced.CompanyName,
				InsuredName:    advanced.PolicyDetails.LifeInsuredName,
				AmountPaid:     advanced.PremiumDetails.InstallmentPremium,
				PaidAt:         time.Now(),
				NextDueDate:    advanced.PremiumDetails.NextDueDate,
				PaymentMode:    advanced.PremiumDetails.PaymentMode,
				AdvisorName:    advisorName,
				AdvisorContact: advisorContact,
			}
			toEmail := owner.Email
			toName := owner.Name
			go func() {
				defer func() {
					if r := recover(); r != nil {
						log.Error().Interface("panic", r).Msg("[Email] Panic recovered during receipt email")
					}
				}()
				_ = s.emailSvc.SendPremiumPaymentReceiptEmail(context.Background(), toEmail, toName, receiptData)
			}()
		}
	}

	return advanced, nil
}
