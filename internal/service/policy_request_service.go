package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// policyRequestService is the approval queue that sits between the catalog and the policy book.
//
// A client cannot file a policy: the policy is the agency's record, and its numbers (policy number,
// premium, dates, sum assured) are things only the advisor holds. What a client can do is ask to be
// put on a product they can see — and this service is that ask, the admin's decision on it, and the
// link to whatever record the decision produced.
type policyRequestService struct {
	repo     domain.PolicyRequestRepository
	products domain.ProductRepository
	users    domain.UserRepository
	access   domain.ClientProductAccessService
	life     domain.LifeInsuranceRepository
	health   domain.HealthInsuranceRepository
	motor    domain.GeneralInsuranceRepository
	deposits domain.FixedDepositRepository
}

// NewPolicyRequestService initializes a new PolicyRequestService.
func NewPolicyRequestService(
	repo domain.PolicyRequestRepository,
	products domain.ProductRepository,
	users domain.UserRepository,
	access domain.ClientProductAccessService,
	life domain.LifeInsuranceRepository,
	health domain.HealthInsuranceRepository,
	motor domain.GeneralInsuranceRepository,
	deposits domain.FixedDepositRepository,
) domain.PolicyRequestService {
	return &policyRequestService{
		repo:     repo,
		products: products,
		users:    users,
		access:   access,
		life:     life,
		health:   health,
		motor:    motor,
		deposits: deposits,
	}
}

// policyRequestPageDefaults clamps paging the same way the other list endpoints do.
func policyRequestPageDefaults(query domain.PolicyRequestQuery) domain.PolicyRequestQuery {
	if query.Page < 1 {
		query.Page = 1
	}
	if query.Limit < 1 || query.Limit > 100 {
		query.Limit = 20
	}
	query.Status = domain.NormalizePolicyRequestStatus(query.Status)
	return query
}

// Submit files a client's request for a catalog product.
//
// Every field on the stored request except the note comes from the server's own reading of the
// caller's account and the catalog. That is the point: the client names a product and nothing else,
// so there is no way to request a product they cannot see, to request one on another client's
// behalf, or to write a product name that was never in the catalog.
func (s *policyRequestService) Submit(ctx context.Context, requesterRole, requesterID string, dto *domain.CreatePolicyRequestDTO) (*domain.PolicyRequest, error) {
	// Staff file policies directly; sending them through their own approval queue would only put
	// their work behind a decision they are the one making. Everyone else is a client-side account —
	// `advisor` accounts are client-side on this platform, and are granted catalog access the same
	// way (see ClientProductAccessService.SetForClient), so they ask the same way too.
	if isAgencyStaff(requesterRole) {
		return nil, errors.New("only a client can request a product — agency staff file the policy directly")
	}

	userID, err := bson.ObjectIDFromHex(requesterID)
	if err != nil {
		return nil, fmt.Errorf("invalid user ID format: %w", err)
	}

	productID, err := bson.ObjectIDFromHex(strings.TrimSpace(dto.ProductID))
	if err != nil {
		return nil, errors.New("invalid product ID format")
	}

	product, err := s.products.FindByID(ctx, productID)
	if err != nil {
		return nil, err
	}
	if product == nil {
		return nil, errors.New("product not found")
	}
	if !product.IsActive {
		return nil, errors.New("this product is not currently offered")
	}

	// The same per-client visibility the catalog itself is filtered by. Checking it again here is
	// what stops a client requesting a product by ID that their admin chose not to show them.
	visibility, err := s.access.ResolveVisibility(ctx, requesterRole, requesterID)
	if err != nil {
		return nil, err
	}
	if !visibility.Allows(productID) {
		return nil, errors.New("product not found")
	}

	existing, err := s.repo.FindPending(ctx, userID, productID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, errors.New("you already have a pending request for this product — your advisor will be in touch")
	}

	caller, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if caller == nil {
		return nil, errors.New("account not found")
	}

	return s.repo.Create(ctx, &domain.PolicyRequest{
		UserID:          userID,
		ProductID:       productID,
		ProductName:     product.Name,
		ProductCategory: product.Category,
		CompanyName:     product.CompanyName,
		PlanCode:        product.PlanCode,
		AgencyID:        caller.AgencyID,
		ClientNote:      strings.TrimSpace(dto.ClientNote),
		Status:          domain.PolicyRequestPending,
	})
}

// scopeForCaller narrows a query to what this caller may read: a client sees only their own
// requests, a plain admin only their own agency's, and a super admin the whole platform or one
// agency of it.
func (s *policyRequestService) scopeForCaller(ctx context.Context, requesterRole, requesterID string, query domain.PolicyRequestQuery) (domain.PolicyRequestQuery, bool) {
	query = policyRequestPageDefaults(query)

	if !isAgencyStaff(requesterRole) {
		// Pinned to the caller, whatever the request asked for.
		query.UserID = requesterID
		query.AgencyID = ""
		return query, true
	}

	agency, allowed := resolveListingAgencyID(ctx, s.users, requesterRole, requesterID, query.AgencyID)
	if !allowed {
		return query, false
	}
	query.AgencyID = agency
	// Staff read the inbox, never one client's list through this path.
	query.UserID = ""
	return query, true
}

func (s *policyRequestService) List(ctx context.Context, requesterRole, requesterID string, query domain.PolicyRequestQuery) ([]*domain.PolicyRequestWithClient, int64, error) {
	scoped, allowed := s.scopeForCaller(ctx, requesterRole, requesterID, query)
	if !allowed {
		return []*domain.PolicyRequestWithClient{}, 0, nil
	}
	return s.repo.FindAll(ctx, scoped)
}

func (s *policyRequestService) GetCounts(ctx context.Context, requesterRole, requesterID string, query domain.PolicyRequestQuery) (*domain.PolicyRequestCounts, error) {
	scoped, allowed := s.scopeForCaller(ctx, requesterRole, requesterID, query)
	if !allowed {
		return &domain.PolicyRequestCounts{}, nil
	}
	return s.repo.Counts(ctx, scoped)
}

// loadForDecision fetches a request and checks this caller is allowed to decide it.
func (s *policyRequestService) loadForDecision(ctx context.Context, requesterRole, requesterID, idStr string) (*domain.PolicyRequest, bson.ObjectID, error) {
	var zero bson.ObjectID

	if !isAgencyStaff(requesterRole) {
		return nil, zero, errors.New("only agency staff can decide a policy request")
	}

	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return nil, zero, errors.New("invalid request ID format")
	}

	deciderID, err := bson.ObjectIDFromHex(requesterID)
	if err != nil {
		return nil, zero, fmt.Errorf("invalid user ID format: %w", err)
	}

	req, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return nil, zero, err
	}

	callerAgency := resolveCallerAgencyID(ctx, s.users, requesterRole, requesterID)
	if !canAccessAgencyScopedRecord(requesterRole, callerAgency, req.AgencyID) {
		// Same wording as "not found" on purpose: an admin has no business learning that a request
		// exists in another agency.
		return nil, zero, errors.New("policy request not found")
	}

	return req, deciderID, nil
}

// recordOwner returns who owns the record of this kind, so an approval cannot be linked to a record
// belonging to somebody other than the client who asked.
func (s *policyRequestService) recordOwner(ctx context.Context, kind string, recordID bson.ObjectID) (bson.ObjectID, error) {
	var zero bson.ObjectID

	switch kind {
	case domain.RenewalKindLife:
		record, err := s.life.GetByID(ctx, recordID)
		if err != nil {
			return zero, err
		}
		return record.UserID, nil
	case domain.RenewalKindHealth:
		record, err := s.health.GetByID(ctx, recordID)
		if err != nil {
			return zero, err
		}
		return record.UserID, nil
	case domain.RenewalKindMotor:
		record, err := s.motor.FindByID(ctx, recordID)
		if err != nil {
			return zero, err
		}
		return record.UserID, nil
	case domain.RenewalKindDeposit:
		record, err := s.deposits.GetByID(ctx, recordID)
		if err != nil {
			return zero, err
		}
		return record.UserID, nil
	default:
		return zero, fmt.Errorf("unknown record kind %q", kind)
	}
}

// resolveApprovalRecord validates the record an approval claims to have produced.
//
// Linking is optional — a MutualFund product has no instrument on this platform, so approving such
// a request is the advisor taking the enquiry on rather than filing anything. But a link that *is*
// sent has to be real: the right kind for the product's category, an existing record, and owned by
// the client who asked. Otherwise an approval could point a client's request at another client's
// policy.
func (s *policyRequestService) resolveApprovalRecord(ctx context.Context, req *domain.PolicyRequest, dto *domain.ApprovePolicyRequestDTO) (string, *bson.ObjectID, error) {
	kind := strings.TrimSpace(dto.RecordKind)
	rawID := strings.TrimSpace(dto.RecordID)

	if kind == "" && rawID == "" {
		return "", nil, nil
	}
	if kind == "" || rawID == "" {
		return "", nil, errors.New("send both record_kind and record_id, or neither")
	}

	expected := domain.PolicyRequestRecordKindForCategory(req.ProductCategory)
	if expected == "" {
		return "", nil, fmt.Errorf("a %s product has no policy record on this platform — approve it without one", req.ProductCategory)
	}
	if kind != expected {
		return "", nil, fmt.Errorf("a %s product is filed as a %s record, not %s", req.ProductCategory, expected, kind)
	}

	recordID, err := bson.ObjectIDFromHex(rawID)
	if err != nil {
		return "", nil, errors.New("invalid record ID format")
	}

	owner, err := s.recordOwner(ctx, kind, recordID)
	if err != nil {
		return "", nil, err
	}
	if owner != req.UserID {
		return "", nil, errors.New("that record belongs to a different client")
	}

	return kind, &recordID, nil
}

func (s *policyRequestService) Approve(ctx context.Context, requesterRole, requesterID, idStr string, dto *domain.ApprovePolicyRequestDTO) (*domain.PolicyRequest, error) {
	req, deciderID, err := s.loadForDecision(ctx, requesterRole, requesterID, idStr)
	if err != nil {
		return nil, err
	}

	kind, recordID, err := s.resolveApprovalRecord(ctx, req, dto)
	if err != nil {
		return nil, err
	}

	return s.repo.ClaimDecision(ctx, req.ID, domain.PolicyRequestApproved, strings.TrimSpace(dto.AdminNotes), kind, recordID, deciderID)
}

func (s *policyRequestService) Reject(ctx context.Context, requesterRole, requesterID, idStr string, dto *domain.RejectPolicyRequestDTO) (*domain.PolicyRequest, error) {
	req, deciderID, err := s.loadForDecision(ctx, requesterRole, requesterID, idStr)
	if err != nil {
		return nil, err
	}
	return s.repo.ClaimDecision(ctx, req.ID, domain.PolicyRequestRejected, strings.TrimSpace(dto.Reason), "", nil, deciderID)
}

func (s *policyRequestService) Cancel(ctx context.Context, requesterRole, requesterID, idStr string) (*domain.PolicyRequest, error) {
	if isAgencyStaff(requesterRole) {
		return nil, errors.New("only the client who asked can withdraw a request")
	}

	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return nil, errors.New("invalid request ID format")
	}
	userID, err := bson.ObjectIDFromHex(requesterID)
	if err != nil {
		return nil, fmt.Errorf("invalid user ID format: %w", err)
	}

	// Ownership is enforced inside the update rather than by reading first: one atomic statement
	// cannot be raced between the check and the write.
	return s.repo.Cancel(ctx, id, userID)
}
