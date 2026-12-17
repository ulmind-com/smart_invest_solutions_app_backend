package domain

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Payment mode constants for PremiumDetails.PaymentMode.
const (
	PaymentModeYearly     = "Yearly"
	PaymentModeHalfYearly = "Half-Yearly"
	PaymentModeQuarterly  = "Quarterly"
	PaymentModeMonthly    = "Monthly"
)

// PolicyDetails holds the core policy attributes of a Life Insurance record.
type PolicyDetails struct {
	PolicyNo        string    `bson:"policy_no" json:"policy_no"`
	PlanName        string    `bson:"plan_name" json:"plan_name"`
	LifeInsuredName string    `bson:"life_insured_name" json:"life_insured_name"` // Cached from the linked family member
	NomineeName     string    `bson:"nominee_name" json:"nominee_name"`
	SumAssured      float64   `bson:"sum_assured" json:"sum_assured"`
	Term            int       `bson:"term" json:"term"` // Total policy duration in years
	PPT             int       `bson:"ppt" json:"ppt"`   // Premium Paying Term in years
	DOC             time.Time `bson:"doc" json:"doc"`   // Date of Commencement
	MaturityDate    time.Time `bson:"maturity_date" json:"maturity_date"`
}

// PremiumDetails holds the premium payment schedule of a Life Insurance record.
type PremiumDetails struct {
	InstallmentPremium float64   `bson:"installment_premium" json:"installment_premium"`
	NextDueDate        time.Time `bson:"next_due_date" json:"next_due_date"` // Indexed — powers premium-reminder/dashboard queries
	PaymentMode        string    `bson:"payment_mode" json:"payment_mode"`
}

// LifeInsurance represents a life insurance policy owned by a client (UserID) and mapped to a
// specific insured family member (FamilyMemberID).
type LifeInsurance struct {
	ID             bson.ObjectID  `bson:"_id,omitempty" json:"id"`
	UserID         bson.ObjectID  `bson:"user_id" json:"user_id"`
	FamilyMemberID bson.ObjectID  `bson:"family_member_id" json:"family_member_id"`
	ProductID      *bson.ObjectID `bson:"product_id,omitempty" json:"product_id,omitempty"`
	CompanyName    string         `bson:"company_name" json:"company_name"`
	PolicyDetails  PolicyDetails  `bson:"policy_details" json:"policy_details"`
	PremiumDetails PremiumDetails `bson:"premium_details" json:"premium_details"`
	IsMapped       bool           `bson:"is_mapped" json:"is_mapped"` // Admin flag: formally mapped to their agency portfolio
	// ManagedBy records who maintains this record — see the ManagedBy constants. Stamped at
	// creation from the caller's role; only agency staff can change it afterwards.
	ManagedBy string    `bson:"managed_by,omitempty" json:"managed_by,omitempty"`
	CreatedAt time.Time `bson:"created_at" json:"created_at"`
	UpdatedAt time.Time `bson:"updated_at" json:"updated_at"`
}

// LifeInsuranceWithCustomer represents a life insurance policy enriched with the owning
// customer's name and contact number — used for the Admin master list view so Admin/Super Admin
// can see every client's policies at a glance without looking each client up separately.
type LifeInsuranceWithCustomer struct {
	ID             bson.ObjectID `bson:"_id" json:"id"`
	UserID         bson.ObjectID `bson:"user_id" json:"user_id"`
	FamilyMemberID bson.ObjectID `bson:"family_member_id" json:"family_member_id"`
	CompanyName    string        `bson:"company_name" json:"company_name"`
	CustomerName   string        `bson:"customer_name" json:"customer_name"`
	ContactNo      string        `bson:"contact_no" json:"contact_no"`
	// AgencyID is the owning customer's Agency ID — surfaced so a Super Admin can see which admin's
	// agency each policy belongs to. Empty for unassigned clients.
	AgencyID string `bson:"agency_id,omitempty" json:"agency_id,omitempty"`
	// LICCustomerID is looked up live from the insured family member's record (never cached on the
	// policy itself), so editing it on the family member instantly reflects on every one of their
	// policies here with no risk of going stale.
	LICCustomerID  string         `bson:"lic_customer_id,omitempty" json:"lic_customer_id,omitempty"`
	PolicyDetails  PolicyDetails  `bson:"policy_details" json:"policy_details"`
	PremiumDetails PremiumDetails `bson:"premium_details" json:"premium_details"`
	IsMapped       bool           `bson:"is_mapped" json:"is_mapped"`
	ManagedBy      string         `bson:"managed_by,omitempty" json:"managed_by,omitempty"`
	CreatedAt      time.Time      `bson:"created_at" json:"created_at"`
	UpdatedAt      time.Time      `bson:"updated_at" json:"updated_at"`
}

// CreatePolicyDetailsDTO represents the policy-detail fields on the create payload.
type CreatePolicyDetailsDTO struct {
	PolicyNo     string    `json:"policy_no" binding:"required"`
	PlanName     string    `json:"plan_name" binding:"required"`
	NomineeName  string    `json:"nominee_name" binding:"required"`
	SumAssured   float64   `json:"sum_assured" binding:"required,gt=0"`
	Term         int       `json:"term" binding:"required,gt=0"`
	PPT          int       `json:"ppt" binding:"required,gt=0"`
	DOC          time.Time `json:"doc" binding:"required"`
	MaturityDate time.Time `json:"maturity_date" binding:"required"`
}

// CreatePremiumDetailsDTO represents the premium-schedule fields on the create payload.
type CreatePremiumDetailsDTO struct {
	InstallmentPremium float64   `json:"installment_premium" binding:"required,gt=0"`
	NextDueDate        time.Time `json:"next_due_date" binding:"required"`
	PaymentMode        string    `json:"payment_mode" binding:"required,oneof=Yearly Half-Yearly Quarterly Monthly"`
}

// CreateLifeInsuranceDTO represents the payload for adding a new Life Insurance policy.
// UserID is optional and only honored for admin/super_admin requesters via the "Select Member"
// flow — a client always gets the policy created under their own JWT account regardless of what
// (if anything) is sent here.
type CreateLifeInsuranceDTO struct {
	UserID         string                  `json:"user_id,omitempty" example:"64f1a2b3c4d5e6f7a8b9c0d1"`
	FamilyMemberID string                  `json:"family_member_id" binding:"required"`
	ProductID      string                  `json:"product_id,omitempty"`
	CompanyName    string                  `json:"company_name" binding:"required"`
	PolicyDetails  CreatePolicyDetailsDTO  `json:"policy_details" binding:"required"`
	PremiumDetails CreatePremiumDetailsDTO `json:"premium_details" binding:"required"`
	IsMapped       bool                    `json:"is_mapped,omitempty"`
}

// UpdateLifeInsuranceDTO represents the payload for partially updating an existing policy — only
// supplied (non-nil) fields are modified.
type UpdateLifeInsuranceDTO struct {
	FamilyMemberID *string `json:"family_member_id,omitempty"`
	CompanyName    *string `json:"company_name,omitempty"`

	PolicyNo    *string `json:"policy_no,omitempty"`
	PlanName    *string `json:"plan_name,omitempty"`
	NomineeName *string `json:"nominee_name,omitempty"`
	// gte=0, not gt=0. A policy linked from a PDF carries no sum assured, no premium-paying term
	// and sometimes no term at all, and the agent has to be able to save the nominee or the plan
	// name on such a record without being forced to invent the figures they do not have yet.
	// Clearing a figure back to blank is likewise a legitimate correction of a wrong one.
	SumAssured   *float64   `json:"sum_assured,omitempty" binding:"omitempty,gte=0"`
	Term         *int       `json:"term,omitempty" binding:"omitempty,gte=0"`
	PPT          *int       `json:"ppt,omitempty" binding:"omitempty,gte=0"`
	DOC          *time.Time `json:"doc,omitempty"`
	MaturityDate *time.Time `json:"maturity_date,omitempty"`

	InstallmentPremium *float64   `json:"installment_premium,omitempty" binding:"omitempty,gt=0"`
	NextDueDate        *time.Time `json:"next_due_date,omitempty"`
	PaymentMode        *string    `json:"payment_mode,omitempty" binding:"omitempty,oneof=Yearly Half-Yearly Quarterly Monthly"`

	IsMapped *bool `json:"is_mapped,omitempty"`
	// ManagedBy hands a record over to the agency (or back to the client). Agency staff only —
	// the service clears whatever a client sends.
	ManagedBy *string `json:"managed_by,omitempty" binding:"omitempty,oneof=client agency"`

	// LifeInsuredName is never client-settable (json:"-") — the service populates it
	// automatically when FamilyMemberID changes, keeping the cached name in sync.
	LifeInsuredName *string `json:"-"`
}

// LifeInsuranceListResponse represents a single client's list of life insurance policies.
type LifeInsuranceListResponse struct {
	Total int64            `json:"total"`
	Data  []*LifeInsurance `json:"data"`
}

// CommissionPolicyUpdate represents an update payload for a policy whose premium was paid.
type CommissionPolicyUpdate struct {
	PolicyNo       string    `json:"policy_no"`
	NewNextDueDate time.Time `json:"new_next_due_date"`
	Premium        float64   `json:"premium"`
}

// LifeInsuranceRepository defines database operations for life insurance policies.
type LifeInsuranceRepository interface {
	Create(ctx context.Context, policy *LifeInsurance) (*LifeInsurance, error)
	GetByID(ctx context.Context, id bson.ObjectID) (*LifeInsurance, error)
	GetByUserID(ctx context.Context, userID bson.ObjectID) ([]*LifeInsurance, int64, error)
	// licCustomerID, when non-empty, restricts results to policies whose insured family member
	// carries that exact LIC Customer ID — the "one ID, many policies" lookup. agencyID, when
	// non-empty, restricts results to policies whose owning customer belongs to that agency.
	GetAll(ctx context.Context, page, limit int64, isMapped *bool, licCustomerID, agencyID string) ([]*LifeInsuranceWithCustomer, int64, error)
	Update(ctx context.Context, id bson.ObjectID, dto *UpdateLifeInsuranceDTO) (*LifeInsurance, error)
	Delete(ctx context.Context, id bson.ObjectID) error
	DeleteAllByUserID(ctx context.Context, userID bson.ObjectID) error
	// BulkUpdateFromSync performs an unordered bulk update and returns the number of policies
	// successfully modified along with exactly which policy numbers failed individually and why. A
	// non-nil error is only returned for failures affecting the whole operation (e.g. connectivity
	// issues). agencyID, when non-empty, restricts every write to that agency's own clients'
	// policies.
	BulkUpdateFromSync(ctx context.Context, records []LICParsedRecord, agencyID string) (modifiedCount int64, failedPolicies []FailedSyncPolicy, err error)
	// BulkUpdateFromCommission advances next_due_date idempotently and updates installment premium
	// from an LIC Commission Bill (Annexure-A). agencyID restricts writes strictly to that agency's clients.
	BulkUpdateFromCommission(ctx context.Context, updates []CommissionPolicyUpdate, agencyID string) (modifiedCount int64, failedPolicies []FailedSyncPolicy, err error)
	// FindByPolicyNumbers looks up policies owned by clients of this agency matching any of the given policy numbers.
	FindByPolicyNumbers(ctx context.Context, policyNos []string, agencyID string) ([]*LifeInsurance, error)
	// agencyID, when non-empty, restricts the check to that agency's own clients' policies.
	GetExistingPolicyNumbers(ctx context.Context, policyNos []string, agencyID string) (map[string]bool, error)
	// ReassignOwner moves every policy owned by fromUserID to toUserID — used by
	// MergeFamilyAccounts — and returns how many records were moved.
	ReassignOwner(ctx context.Context, fromUserID, toUserID bson.ObjectID) (int64, error)
	// AdvanceNextDueDate moves next_due_date from `from` to `to`, but only if it still equals
	// `from` — so a double tap on "mark paid" can never skip two installments.
	AdvanceNextDueDate(ctx context.Context, id bson.ObjectID, from, to time.Time) (*LifeInsurance, error)
	// CountByFamilyMemberID counts records filed against a family member — a member who still has
	// policies or deposits can't be deleted, or those records would point at nobody.
	CountByFamilyMemberID(ctx context.Context, familyMemberID bson.ObjectID) (int64, error)
	// SyncInsuredName refreshes the insured-person name cached on every policy of a family member
	// after that member is renamed.
	SyncInsuredName(ctx context.Context, familyMemberID bson.ObjectID, name string) error
}

// LifeInsuranceService defines business logic operations for life insurance policies.
type LifeInsuranceService interface {
	// MarkPremiumPaid records that the installment currently due was paid, moving the schedule to
	// the next installment according to the payment mode.
	MarkPremiumPaid(ctx context.Context, requesterRole, requesterID, idStr string) (*LifeInsurance, error)
	CreatePolicy(ctx context.Context, requesterRole, requesterID string, dto *CreateLifeInsuranceDTO) (*LifeInsurance, error)
	GetPolicyByID(ctx context.Context, requesterRole, requesterID, idStr string) (*LifeInsurance, error)
	GetMyPolicies(ctx context.Context, requesterID string) (*LifeInsuranceListResponse, error)
	// GetPoliciesByUserIDAdmin lets admin/super_admin view a specific client's full, unpaginated
	// policy list (used by the client-detail "Holdings" view) — a plain admin may only target a
	// client under their own agency.
	GetPoliciesByUserIDAdmin(ctx context.Context, requesterRole, requesterID, targetUserIDStr string) (*LifeInsuranceListResponse, error)
	// GetAllPolicies lists the agency's policies. agencyID is honoured only for a super_admin — one
	// agency's Agency ID, "unassigned" for policies whose owner belongs to no agency, or "" for the
	// whole platform. A plain admin always sees their own agency, whatever they ask for.
	GetAllPolicies(ctx context.Context, requesterRole, requesterID string, page, limit int64, isMapped *bool, licCustomerID, agencyID string) ([]*LifeInsuranceWithCustomer, int64, error)
	UpdatePolicy(ctx context.Context, requesterRole, requesterID, idStr string, dto *UpdateLifeInsuranceDTO) (*LifeInsurance, error)
	DeletePolicy(ctx context.Context, requesterRole, requesterID, idStr string) error
	DeleteAllByUserID(ctx context.Context, userIDStr string) error
}
