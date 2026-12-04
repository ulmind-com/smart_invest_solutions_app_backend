package domain

import (
	"context"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Where a policy request has got to.
//
// A request is a client saying "I want this product". It is not a policy: the policy is filed by
// agency staff, who hold the real numbers (policy number, premium, dates). Approving a request is
// the advisor confirming they have filed it — which is why approval carries the record it produced.
const (
	PolicyRequestPending   = "PENDING"
	PolicyRequestApproved  = "APPROVED"
	PolicyRequestRejected  = "REJECTED"
	PolicyRequestCancelled = "CANCELLED"
)

// IsValidPolicyRequestStatus reports whether s is one of the four statuses.
func IsValidPolicyRequestStatus(s string) bool {
	switch s {
	case PolicyRequestPending, PolicyRequestApproved, PolicyRequestRejected, PolicyRequestCancelled:
		return true
	}
	return false
}

// PolicyRequestRecordKindForCategory maps a catalog category to the instrument an approval files it
// as. MutualFund returns "": the platform holds no mutual-fund records, so such a request is an
// enquiry the advisor handles with the client directly and approval carries no record.
func PolicyRequestRecordKindForCategory(category string) string {
	switch category {
	case ProductCategoryLife:
		return RenewalKindLife
	case ProductCategoryHealth:
		return RenewalKindHealth
	case ProductCategoryGeneral:
		return RenewalKindMotor
	case ProductCategoryFD:
		return RenewalKindDeposit
	default:
		return ""
	}
}

// PolicyRequest is one client's request to be put on a catalog product.
//
// The product is stored by ID *and* copied onto the request. The copy is what the client and the
// admin read afterwards: a catalog entry can be renamed, repriced or withdrawn between the request
// and the decision, and a request that silently changed its own subject would be worse than useless
// in a dispute. The ID stays so the live product can still be opened.
type PolicyRequest struct {
	ID     bson.ObjectID `bson:"_id,omitempty" json:"id"`
	UserID bson.ObjectID `bson:"user_id" json:"user_id"`

	ProductID bson.ObjectID `bson:"product_id" json:"product_id"`
	// Snapshot of the catalog entry as it stood when the client asked.
	ProductName     string `bson:"product_name" json:"product_name"`
	ProductCategory string `bson:"product_category" json:"product_category"`
	CompanyName     string `bson:"company_name,omitempty" json:"company_name,omitempty"`
	PlanCode        string `bson:"plan_code,omitempty" json:"plan_code,omitempty"`

	// AgencyID is the client's Agency ID / Admin ID at request time — this is what scopes the
	// admin inbox, so a client later moved between agencies does not move their old requests with
	// them. Empty means the client had no agency, which only a super admin can act on.
	AgencyID string `bson:"agency_id,omitempty" json:"agency_id,omitempty"`

	// ClientNote is what the client wanted to say when asking.
	ClientNote string `bson:"client_note,omitempty" json:"client_note,omitempty"`

	Status     string `bson:"status" json:"status"`
	AdminNotes string `bson:"admin_notes,omitempty" json:"admin_notes,omitempty"`

	// RecordKind and RecordID point at the policy or deposit the approval produced, where there is
	// one — see PolicyRequestRecordKindForCategory for when there is not.
	RecordKind string         `bson:"record_kind,omitempty" json:"record_kind,omitempty"`
	RecordID   *bson.ObjectID `bson:"record_id,omitempty" json:"record_id,omitempty"`

	DecidedBy *bson.ObjectID `bson:"decided_by,omitempty" json:"decided_by,omitempty"`
	DecidedAt *time.Time     `bson:"decided_at,omitempty" json:"decided_at,omitempty"`

	CreatedAt time.Time `bson:"created_at" json:"created_at"`
	UpdatedAt time.Time `bson:"updated_at" json:"updated_at"`
}

// PolicyRequestWithClient is an inbox row: the request plus who asked, since the admin reading it is
// working through other people's requests rather than their own.
type PolicyRequestWithClient struct {
	PolicyRequest `bson:",inline"`
	ClientName    string `bson:"client_name,omitempty" json:"client_name,omitempty"`
	ClientPhone   string `bson:"client_phone,omitempty" json:"client_phone,omitempty"`
	ClientEmail   string `bson:"client_email,omitempty" json:"client_email,omitempty"`
}

// CreatePolicyRequestDTO is a client asking for a product.
//
// Only the product and a note: everything else about the request is decided by the server from the
// caller's own account and the catalog, so a client cannot file a request against another client,
// against a product they cannot see, or with a product name of their own choosing.
type CreatePolicyRequestDTO struct {
	ProductID  string `json:"product_id" binding:"required"`
	ClientNote string `json:"client_note,omitempty"`
}

// ApprovePolicyRequestDTO is the advisor confirming they have filed the policy.
//
// RecordKind/RecordID are optional, and carry the record the approval produced. They are optional
// rather than required because not every category has an instrument on this platform — see
// PolicyRequestRecordKindForCategory — but when they are sent they are verified: the record must
// exist, be of that kind, and belong to the client who asked.
type ApprovePolicyRequestDTO struct {
	RecordKind string `json:"record_kind,omitempty"`
	RecordID   string `json:"record_id,omitempty"`
	AdminNotes string `json:"admin_notes,omitempty"`
}

// RejectPolicyRequestDTO is the advisor declining, with a reason the client reads.
type RejectPolicyRequestDTO struct {
	Reason string `json:"reason,omitempty"`
}

// PolicyRequestQuery is one page of the inbox, or of a client's own list.
type PolicyRequestQuery struct {
	// UserID narrows to one client's own requests. Set by the service for a client caller, and
	// never taken from the request for one.
	UserID string
	// AgencyID narrows to one agency, or to ClientMapAgencyUnassigned for clients with no agency.
	// Honoured only for a super_admin; a plain admin is always pinned to their own.
	AgencyID string
	// Status is one of the status constants, or "" for every status.
	Status string
	Page   int64
	Limit  int64
}

// PolicyRequestCounts is the inbox badge: how much is waiting, in the caller's own scope.
type PolicyRequestCounts struct {
	Pending  int64 `json:"pending"`
	Approved int64 `json:"approved"`
	Rejected int64 `json:"rejected"`
}

// NormalizePolicyRequestStatus trims and upper-cases a status filter, returning "" for anything
// that is not a real status — so a stray query string widens the list rather than emptying it.
func NormalizePolicyRequestStatus(s string) string {
	upper := strings.ToUpper(strings.TrimSpace(s))
	if IsValidPolicyRequestStatus(upper) {
		return upper
	}
	return ""
}

// PolicyRequestRepository stores the requests.
type PolicyRequestRepository interface {
	Create(ctx context.Context, req *PolicyRequest) (*PolicyRequest, error)
	FindByID(ctx context.Context, id bson.ObjectID) (*PolicyRequest, error)
	// FindPending returns this client's open request for this product, or nil. It is what stops the
	// same client queueing the same product twice.
	FindPending(ctx context.Context, userID, productID bson.ObjectID) (*PolicyRequest, error)
	FindAll(ctx context.Context, query PolicyRequestQuery) ([]*PolicyRequestWithClient, int64, error)
	// Counts tallies the statuses across the whole scope rather than the page, so the badge does not
	// move as the reader pages through.
	Counts(ctx context.Context, query PolicyRequestQuery) (*PolicyRequestCounts, error)
	// ClaimDecision moves a request out of PENDING in one conditional update, and so is what makes
	// two concurrent decisions safe: only one caller's update can match, and the other is told the
	// request was already decided rather than overwriting it.
	ClaimDecision(ctx context.Context, id bson.ObjectID, status string, notes string, recordKind string, recordID *bson.ObjectID, decidedBy bson.ObjectID) (*PolicyRequest, error)
	// Cancel withdraws a request, and only ever one that is still pending and the caller's own.
	Cancel(ctx context.Context, id, userID bson.ObjectID) (*PolicyRequest, error)
}

// PolicyRequestService is the approval queue between the catalog and the policy book.
type PolicyRequestService interface {
	// Submit files a client's request. The product must be active and visible to this client.
	Submit(ctx context.Context, requesterRole, requesterID string, dto *CreatePolicyRequestDTO) (*PolicyRequest, error)
	// List returns the caller's own requests for a client, or the agency inbox for staff.
	List(ctx context.Context, requesterRole, requesterID string, query PolicyRequestQuery) ([]*PolicyRequestWithClient, int64, error)
	// GetCounts returns the status tallies for the caller's scope.
	GetCounts(ctx context.Context, requesterRole, requesterID string, query PolicyRequestQuery) (*PolicyRequestCounts, error)
	// Approve records that the advisor has taken the request on, with the record it produced.
	Approve(ctx context.Context, requesterRole, requesterID, idStr string, dto *ApprovePolicyRequestDTO) (*PolicyRequest, error)
	// Reject declines it, with a reason the client reads.
	Reject(ctx context.Context, requesterRole, requesterID, idStr string, dto *RejectPolicyRequestDTO) (*PolicyRequest, error)
	// Cancel is the client withdrawing their own pending request.
	Cancel(ctx context.Context, requesterRole, requesterID, idStr string) (*PolicyRequest, error)
}
