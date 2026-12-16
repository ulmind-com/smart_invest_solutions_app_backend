package domain

import (
	"context"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Statuses an advisor/admin application moves through.
//
// There is deliberately no "APPROVED". Approving would imply an account, and nothing on this queue
// ever creates one: a super admin reads the application and then issues the account by hand from
// Manage Admins, where the Admin ID, PIN and validity period are their decision and nobody else's.
// So the end states only record whether the application was dealt with, never what it produced.
const (
	AdminAccessStatusPending  = "PENDING"
	AdminAccessStatusReviewed = "REVIEWED"
	AdminAccessStatusRejected = "REJECTED"
)

// Roles an applicant may say they are applying for.
//
// This is the applicant's own words and carries no privilege whatsoever — it exists so the super
// admin knows what is being asked for before they pick up the phone. Note that on this platform
// `advisor` is a client-side role, while the account a super admin creates from Manage Admins is
// always role=admin; which of the two this person should end up with is a human decision made
// after the call, not something this field decides.
const (
	AdminAccessRoleAdvisor = "advisor"
	AdminAccessRoleAdmin   = "admin"
)

// NormalizeAdminAccessRole lowercases a requested role and reports whether it is one we accept.
func NormalizeAdminAccessRole(role string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case AdminAccessRoleAdvisor:
		return AdminAccessRoleAdvisor, true
	case AdminAccessRoleAdmin:
		return AdminAccessRoleAdmin, true
	default:
		return "", false
	}
}

// NormalizeAdminAccessStatus uppercases a status filter, returning "" for anything unrecognised so
// a bad query parameter widens to "every status" instead of silently matching nothing.
func NormalizeAdminAccessStatus(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case AdminAccessStatusPending:
		return AdminAccessStatusPending
	case AdminAccessStatusReviewed:
		return AdminAccessStatusReviewed
	case AdminAccessStatusRejected:
		return AdminAccessStatusRejected
	default:
		return ""
	}
}

// AdminAccessRequest is somebody asking to join the platform as an advisor or an admin.
//
// It is kept apart from AccessRequest (clients) on purpose, in its own collection. A client request
// is agency-scoped and approving it creates an account; this one is visible to the super admin
// alone and creates nothing. Sharing a collection would mean every existing query on
// access_requests — the admin inbox, the dashboard's pending badge, the cascade delete that clears
// a departing account's requests — needed a type filter it currently does not have, and one missed
// filter would put a staff application in a plain admin's inbox.
type AdminAccessRequest struct {
	ID    bson.ObjectID `bson:"_id,omitempty" json:"id"`
	Name  string        `bson:"name" json:"name"`
	Email string        `bson:"email" json:"email"`
	Phone string        `bson:"phone" json:"phone"`
	// Notes is whatever the applicant wrote about themselves — experience, area, current agency.
	Notes string `bson:"notes,omitempty" json:"notes,omitempty"`
	// DesiredRole is what they asked to be, one of the AdminAccessRole constants. Informational.
	DesiredRole string `bson:"desired_role" json:"desired_role"`
	Status      string `bson:"status" json:"status"`
	// ReviewNotes is the super admin's own note, or the reason given when rejecting.
	ReviewNotes string `bson:"review_notes,omitempty" json:"review_notes,omitempty"`
	// ReviewedBy and ReviewedAt record which super admin dealt with it and when. On a financial
	// platform the decision to let somebody manage clients should always be traceable to a person.
	ReviewedBy *bson.ObjectID `bson:"reviewed_by,omitempty" json:"reviewed_by,omitempty"`
	ReviewedAt *time.Time     `bson:"reviewed_at,omitempty" json:"reviewed_at,omitempty"`
	CreatedAt  time.Time      `bson:"created_at" json:"created_at"`
	UpdatedAt  time.Time      `bson:"updated_at" json:"updated_at"`
}

// CreateAdminAccessRequestDTO is the public submission payload.
//
// There is no Agency ID here, unlike the client form: an advisor or admin is not managed by an
// agency, they are the agency. Nor is there any field that could name a role, an ID or a validity
// period on the account — those are the super admin's to choose, by hand, later.
type CreateAdminAccessRequestDTO struct {
	Name  string `json:"name" binding:"required"`
	Email string `json:"email" binding:"required,email"`
	Phone string `json:"phone" binding:"required"`
	Notes string `json:"notes,omitempty"`
	// DesiredRole must be "advisor" or "admin".
	DesiredRole string `json:"desired_role" binding:"required" example:"advisor"`
}

// ReviewAdminAccessRequestDTO marks an application as dealt with, with an optional note.
type ReviewAdminAccessRequestDTO struct {
	Notes string `json:"notes,omitempty"`
}

// RejectAdminAccessRequestDTO turns an application down, with an optional reason.
type RejectAdminAccessRequestDTO struct {
	Reason string `json:"reason,omitempty"`
}

// AdminAccessRequestQuery is one request for a page of the queue.
type AdminAccessRequestQuery struct {
	// Status is one of the AdminAccessStatus constants, or "" for every status.
	Status string
	// Search matches the applicant's name, email or phone, case-insensitively and literally.
	Search string
	Page   int64
	Limit  int64
}

// AdminAccessRequestCounts tallies the whole queue regardless of the status being viewed, so the
// badge holds still while the reader switches tabs.
type AdminAccessRequestCounts struct {
	Pending  int64 `json:"pending"`
	Reviewed int64 `json:"reviewed"`
	Rejected int64 `json:"rejected"`
	Total    int64 `json:"total"`
}

// AdminAccessRequestRepository reads and writes the advisor/admin application queue.
type AdminAccessRequestRepository interface {
	Create(ctx context.Context, req *AdminAccessRequest) (*AdminAccessRequest, error)
	FindByID(ctx context.Context, id bson.ObjectID) (*AdminAccessRequest, error)
	FindByEmail(ctx context.Context, email string) (*AdminAccessRequest, error)
	FindAll(ctx context.Context, query AdminAccessRequestQuery) ([]*AdminAccessRequest, int64, error)
	Counts(ctx context.Context) (*AdminAccessRequestCounts, error)
	// Resubmit rewrites a previously rejected application in place and puts it back to PENDING,
	// rather than inserting a second document that the unique email index would refuse.
	Resubmit(ctx context.Context, id bson.ObjectID, name, phone, notes, desiredRole string) (*AdminAccessRequest, error)
	// ClaimDecision moves a request out of PENDING in one conditional update, so two super admins
	// deciding the same application at the same moment cannot both succeed.
	ClaimDecision(ctx context.Context, id bson.ObjectID, status, notes string, reviewerID bson.ObjectID) (*AdminAccessRequest, error)
	Delete(ctx context.Context, id bson.ObjectID) error
}

// AdminAccessRequestService is the advisor/admin application queue.
//
// Every method except Submit is super-admin only, checked here as well as on the route: a plain
// admin must not learn that somebody has applied to become their peer, and must never be able to
// act on it.
type AdminAccessRequestService interface {
	Submit(ctx context.Context, dto *CreateAdminAccessRequestDTO) (*AdminAccessRequest, error)
	List(ctx context.Context, requesterRole string, query AdminAccessRequestQuery) ([]*AdminAccessRequest, int64, error)
	GetCounts(ctx context.Context, requesterRole string) (*AdminAccessRequestCounts, error)
	GetByID(ctx context.Context, requesterRole, id string) (*AdminAccessRequest, error)
	MarkReviewed(ctx context.Context, requesterRole, requesterID, id string, dto *ReviewAdminAccessRequestDTO) (*AdminAccessRequest, error)
	Reject(ctx context.Context, requesterRole, requesterID, id string, dto *RejectAdminAccessRequestDTO) (*AdminAccessRequest, error)
	Delete(ctx context.Context, requesterRole, id string) error
}
