package domain

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// GeneralInsurance represents a vehicle/general insurance policy record associated with a user.
type GeneralInsurance struct {
	ID           bson.ObjectID  `bson:"_id,omitempty" json:"id"`
	UserID       bson.ObjectID  `bson:"user_id" json:"user_id"`
	ProductID    *bson.ObjectID `bson:"product_id,omitempty" json:"product_id,omitempty"`
	ProductName  string         `bson:"product_name,omitempty" json:"product_name,omitempty"`
	VehicleNo    string         `bson:"vehicle_no" json:"vehicle_no" binding:"required"`
	PolicyNo     string         `bson:"policy_no" json:"policy_no" binding:"required"`
	DateOfExpiry string         `bson:"date_of_expiry" json:"date_of_expiry" binding:"required"` // Format: YYYY-MM-DD
	CompanyName  string         `bson:"company_name" json:"company_name" binding:"required"`
	AdvisorName  string         `bson:"advisor_name,omitempty" json:"advisor_name,omitempty"`
	// ManagedBy records who maintains this record — see the ManagedBy constants. Stamped at
	// creation from the caller's role; only agency staff can change it afterwards.
	ManagedBy      string    `bson:"managed_by,omitempty" json:"managed_by,omitempty"`
	AdvisorContact string    `bson:"advisor_contact,omitempty" json:"advisor_contact,omitempty"`
	CreatedAt      time.Time `bson:"created_at" json:"created_at"`
	UpdatedAt      time.Time `bson:"updated_at" json:"updated_at"`
}

// CreateGeneralInsuranceDTO represents the payload for adding a new General Insurance policy.
type CreateGeneralInsuranceDTO struct {
	// UserID files the policy under that client instead of the caller. Agency staff only — a client
	// sending it is ignored, so nobody can write a record into someone else's portfolio.
	UserID         string `json:"user_id,omitempty" example:"64f1a2b3c4d5e6f7a8b9c0d1"`
	ProductID      string `json:"product_id,omitempty"`
	VehicleNo      string `json:"vehicle_no" binding:"required"`
	PolicyNo       string `json:"policy_no" binding:"required"`
	DateOfExpiry   string `json:"date_of_expiry" binding:"required"`
	CompanyName    string `json:"company_name" binding:"required"`
	AdvisorName    string `json:"advisor_name,omitempty"`
	AdvisorContact string `json:"advisor_contact,omitempty"`
}

// UpdateGeneralInsuranceDTO represents the payload for updating an existing General Insurance policy.
type UpdateGeneralInsuranceDTO struct {
	// ManagedBy hands a record over to the agency (or back to the client). Agency staff only.
	ManagedBy      *string `json:"managed_by,omitempty" binding:"omitempty,oneof=client agency"`
	VehicleNo      *string `json:"vehicle_no,omitempty"`
	PolicyNo       *string `json:"policy_no,omitempty"`
	DateOfExpiry   *string `json:"date_of_expiry,omitempty"`
	CompanyName    *string `json:"company_name,omitempty"`
	AdvisorName    *string `json:"advisor_name,omitempty"`
	AdvisorContact *string `json:"advisor_contact,omitempty"`
}

// GeneralInsuranceListResponse represents the paginated / count response for general insurances.
type GeneralInsuranceListResponse struct {
	Total int64               `json:"total"`
	Data  []*GeneralInsurance `json:"data"`
}

// GeneralInsuranceWithCustomer represents a general insurance policy enriched with the owning
// customer's name and contact number — used for the Admin master list view (all clients' policies
// at a glance) so the Admin doesn't have to look up each client separately.
type GeneralInsuranceWithCustomer struct {
	ID           bson.ObjectID `bson:"_id" json:"id"`
	UserID       bson.ObjectID `bson:"user_id" json:"user_id"`
	CustomerName string        `bson:"customer_name" json:"customer_name"`
	ContactNo    string        `bson:"contact_no" json:"contact_no"`
	// AgencyID is the owning customer's Agency ID — surfaced so a Super Admin can see which admin's
	// agency each policy belongs to. Empty for unassigned clients.
	AgencyID       string    `bson:"agency_id,omitempty" json:"agency_id,omitempty"`
	VehicleNo      string    `bson:"vehicle_no" json:"vehicle_no"`
	PolicyNo       string    `bson:"policy_no" json:"policy_no"`
	DateOfExpiry   string    `bson:"date_of_expiry" json:"date_of_expiry"`
	CompanyName    string    `bson:"company_name" json:"company_name"`
	AdvisorName    string    `bson:"advisor_name,omitempty" json:"advisor_name,omitempty"`
	AdvisorContact string    `bson:"advisor_contact,omitempty" json:"advisor_contact,omitempty"`
	ManagedBy      string    `bson:"managed_by,omitempty" json:"managed_by,omitempty"`
	CreatedAt      time.Time `bson:"created_at" json:"created_at"`
	UpdatedAt      time.Time `bson:"updated_at" json:"updated_at"`
}

// GeneralInsuranceRepository defines database operations for general insurances.
type GeneralInsuranceRepository interface {
	Create(ctx context.Context, policy *GeneralInsurance) (*GeneralInsurance, error)
	FindAllByUserID(ctx context.Context, userID bson.ObjectID) ([]*GeneralInsurance, int64, error)
	FindByID(ctx context.Context, id bson.ObjectID) (*GeneralInsurance, error)
	Update(ctx context.Context, id, userID bson.ObjectID, update *UpdateGeneralInsuranceDTO) (*GeneralInsurance, error)
	Delete(ctx context.Context, id, userID bson.ObjectID) error
	DeleteAllByUserID(ctx context.Context, userID bson.ObjectID) error
	// agencyID, when non-empty, restricts results to policies whose owning customer belongs to
	// that agency. search, when non-empty, narrows to policies matching it on vehicle number,
	// policy number, insurer or owner (name or phone), case-insensitively and taken literally.
	FindAllAdmin(ctx context.Context, page, limit int64, agencyID, search string) ([]*GeneralInsuranceWithCustomer, int64, error)
	// ReassignOwner moves every policy owned by fromUserID to toUserID — used by
	// MergeFamilyAccounts — and returns how many records were moved.
	ReassignOwner(ctx context.Context, fromUserID, toUserID bson.ObjectID) (int64, error)
}

// GeneralInsuranceService defines business logic operations for general insurances.
type GeneralInsuranceService interface {
	// AddInsurance files a motor policy. requesterID is the caller; dto.UserID redirects it to a
	// client of the caller's agency when staff file it on their behalf.
	AddInsurance(ctx context.Context, requesterRole, requesterID string, dto *CreateGeneralInsuranceDTO) (*GeneralInsurance, error)
	GetMyInsurances(ctx context.Context, userIDStr string) (*GeneralInsuranceListResponse, error)
	GetInsuranceByID(ctx context.Context, requesterRole, requesterID, idStr string) (*GeneralInsurance, error)
	UpdateInsurance(ctx context.Context, requesterRole, requesterID, idStr string, dto *UpdateGeneralInsuranceDTO) (*GeneralInsurance, error)
	DeleteInsurance(ctx context.Context, requesterRole, requesterID, idStr string) error
	GetInsurancesByUserIDAdmin(ctx context.Context, requesterRole, requesterID, targetUserIDStr string) (*GeneralInsuranceListResponse, error)
	DeleteAllByUserID(ctx context.Context, userIDStr string) error
	// GetAllInsurancesAdmin lists the agency's motor policies. agencyID is honoured only for a
	// super_admin — see LifeInsuranceService.GetAllPolicies for the exact rule. search narrows the
	// list the way the master screen's search box does; "" returns everything in scope.
	GetAllInsurancesAdmin(ctx context.Context, requesterRole, requesterID string, page, limit int64, agencyID, search string) ([]*GeneralInsuranceWithCustomer, int64, error)
}
