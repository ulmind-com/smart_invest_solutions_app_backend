package domain

import (
	"context"
	"time"
)

// SyncResultDTO represents the summary result returned after processing an LIC Premium Due List PDF.
type SyncResultDTO struct {
	// DueMonth / AgentCode / AgentName are read from the PDF header so the admin can confirm at a
	// glance that they uploaded the file they meant to (right agent code, right month).
	DueMonth  string `json:"due_month,omitempty"`
	AgentCode string `json:"agent_code,omitempty"`
	AgentName string `json:"agent_name,omitempty"`

	TotalPoliciesFoundInPDF int `json:"total_policies_found_in_pdf"`
	SuccessfullyUpdatedInDB int `json:"successfully_updated_in_db"`
	FailedToUpdateInDB      int `json:"failed_to_update_in_db"`
	// AlreadyCurrent counts matched policies whose schedule the due list would not move forward —
	// usually a re-upload of the same (or an older) month. They are not failures: without this
	// number a second upload looks like a broken sync, because nothing gets "updated".
	AlreadyCurrent int `json:"already_current"`
	// NewlyImported counts rows that had never been seen in any previous upload — they are now
	// sitting in the agency's policy inbox waiting to be linked to a client account.
	NewlyImported int `json:"newly_imported"`
	// UnclaimedTotal is the agency's *running* count of inbox rows with no client account yet —
	// not just from this upload, so it reflects the real size of the follow-up job.
	UnclaimedTotal int `json:"unclaimed_total"`
	// FailedPolicies names exactly which policy numbers failed to update and why, so an admin
	// isn't left with just a bare failure count and no way to diagnose or target a re-run.
	FailedPolicies []FailedSyncPolicy `json:"failed_policies"`
	// UnparsedPolicyNumbers lists 9-digit numbers the parser located in the PDF but could not read
	// as a complete row — so a row can never silently vanish from the sync with no signal that
	// anything was even there.
	UnparsedPolicyNumbers []string         `json:"unparsed_policy_numbers"`
	UnmappedPolicies      []UnmappedPolicy `json:"unmapped_policies"`
}

// FailedSyncPolicy identifies one policy number whose bulk-update write failed, and the reason
// MongoDB reported for that specific record.
type FailedSyncPolicy struct {
	PolicyNo string `json:"policy_no"`
	Reason   string `json:"reason"`
}

// UnmappedPolicy represents a policy record extracted from the PDF that has no matching policy
// under a client account yet. Every one of these is also persisted in the agency's policy inbox
// (see ImportedPolicy) — this list is just the subset that came from *this* upload.
type UnmappedPolicy struct {
	PolicyNo    string  `json:"policy_no"`
	AssuredName string  `json:"assured_name"`
	DOC         string  `json:"doc"`
	FUP         string  `json:"fup"`
	Mode        string  `json:"mode"`
	Premium     float64 `json:"premium"`
	// CalculatedNextDueDate is what the sync worked out from FUP and mode. It is
	// the point of the whole run, and an admin adding this policy by hand needs
	// it just as much as one whose policy already matched.
	CalculatedNextDueDate time.Time `json:"calculated_next_due_date"`
}

// CommissionParsedRecord represents one line item parsed from an LIC Agency Commission Bill (Annexure-A).
// Columns: S.No | PH Name | PolicyNo | Pln/Tm | DueDt | Risk Date | CBO | Adj.Date | Premium | Commn.
type CommissionParsedRecord struct {
	SerialNo         string    `json:"serial_no"`
	PolicyHolderName string    `json:"policy_holder_name"`
	PolicyNo         string    `json:"policy_no"`
	PlanCode         string    `json:"plan_code"`
	Term             int       `json:"term"`
	DueDate          time.Time `json:"due_date"`  // Date of the installment that was paid (DD/MM/YYYY)
	RiskDate         time.Time `json:"risk_date"` // Date of commencement / DOC
	CBO              string    `json:"cbo"`
	AdjDate          time.Time `json:"adj_date"` // Date the premium was adjusted/collected
	Premium          float64   `json:"premium"`
	Commission       float64   `json:"commission"`
}

// CommissionReportHeader contains the metadata extracted from the top of an LIC Commission Voucher PDF.
type CommissionReportHeader struct {
	AgentCode          string `json:"agent_code"`
	AgentName          string `json:"agent_name"`
	BranchCode         string `json:"branch_code"`
	BatchMonth         string `json:"batch_month"`
	VoucherProcessedOn string `json:"voucher_processed_on"`
}

// CommissionSyncResultDTO summarises the processing of an LIC Commission Bill (Annexure-A).
type CommissionSyncResultDTO struct {
	AgentCode               string `json:"agent_code,omitempty"`
	AgentName               string `json:"agent_name,omitempty"`
	BranchCode              string `json:"branch_code,omitempty"`
	BatchMonth              string `json:"batch_month,omitempty"`
	VoucherProcessedOn      string `json:"voucher_processed_on,omitempty"`
	TotalEntriesInPDF       int    `json:"total_entries_in_pdf"`
	DistinctPoliciesInPDF   int    `json:"distinct_policies_in_pdf"`
	SuccessfullyUpdatedInDB int    `json:"successfully_updated_in_db"`
	AlreadyCurrent          int    `json:"already_current"`
	UnmappedPoliciesCount   int    `json:"unmapped_policies_count"`
	// NewPoliciesAddedToInbox counts policy numbers this voucher introduced that the agency had
	// never seen — neither under a client nor in the inbox — and which are now waiting to be linked.
	NewPoliciesAddedToInbox int                       `json:"new_policies_added_to_inbox"`
	FailedToUpdateInDB      int                       `json:"failed_to_update_in_db"`
	UpdatedPolicies         []CommissionUpdatedPolicy `json:"updated_policies"`
	FailedPolicies          []FailedSyncPolicy        `json:"failed_policies"`
}

// CommissionUpdatedPolicy records one policy whose next due date was moved forward by the commission sync.
type CommissionUpdatedPolicy struct {
	PolicyNo         string     `json:"policy_no"`
	ClientName       string     `json:"client_name"`
	InstallmentsPaid int        `json:"installments_paid"`
	TotalPaidAmount  float64    `json:"total_paid_amount"`
	PreviousDueDate  *time.Time `json:"previous_due_date,omitempty"`
	NewNextDueDate   time.Time  `json:"new_next_due_date"`
	PaymentMode      string     `json:"payment_mode"`
}

// LinkClientRecordsDTO defines the payload for reverse linking unlinked policies and deposits
// to a client from their profile page.
type LinkClientRecordsDTO struct {
	ImportedPolicyIDs  []string `json:"imported_policy_ids"`
	ImportedDepositIDs []string `json:"imported_deposit_ids"`
	FamilyMemberID     string   `json:"family_member_id"`
	NomineeName        string   `json:"nominee_name,omitempty"`
	SumAssured         float64  `json:"sum_assured,omitempty"`
}

// LinkClientRecordsResultDTO reports the outcome of a reverse linking operation.
type LinkClientRecordsResultDTO struct {
	LinkedPoliciesCount int      `json:"linked_policies_count"`
	LinkedDepositsCount int      `json:"linked_deposits_count"`
	Errors              []string `json:"errors,omitempty"`
}

// LICParsedRecord is one fully-read row of an LIC Premium Due List, mirroring the PDF's columns:
// PolicyNo | Name of Assured | D.o.C | Pln/Tm | Mod | FUP | Flg | InstPrem | Due | GST | TotPrem | EstCom
type LICParsedRecord struct {
	PolicyNo    string `bson:"policy_no" json:"policy_no"`
	AssuredName string `bson:"assured_name" json:"assured_name"`
	DOC         string `bson:"doc" json:"doc"`
	// PlanCode and Term are the two halves of the "Pln/Tm" column (e.g. "714/18").
	PlanCode              string    `bson:"plan_code" json:"plan_code"`
	Term                  int       `bson:"term" json:"term"`
	FUP                   string    `bson:"fup" json:"fup"`
	Mode                  string    `bson:"mode" json:"mode"`
	Flag                  string    `bson:"flag" json:"flag"`
	Premium               float64   `bson:"premium" json:"premium"`
	DueCount              int       `bson:"due_count" json:"due_count"`
	TotalPremium          float64   `bson:"total_premium" json:"total_premium"`
	EstimatedCommission   float64   `bson:"estimated_commission" json:"estimated_commission"`
	CalculatedNextDueDate time.Time `bson:"calculated_next_due_date" json:"calculated_next_due_date"`
}

// LICDueListHeader holds the identifying fields printed at the top of a Premium Due List.
type LICDueListHeader struct {
	AgentCode  string
	AgentName  string
	BranchCode string
	DueMonth   string
}

// AgencySyncService defines business logic operations for agency PDF sync engines.
//
// Every method takes an agencyID: the agency being acted for. A plain admin's own agency always wins,
// whatever they pass — they have exactly one book. A super_admin has no book of their own, so they
// name the agency they are working on behalf of, and the upload, the inbox and every link land in that
// agency's book rather than nowhere.
type AgencySyncService interface {
	ProcessLICDueList(ctx context.Context, requesterRole, requesterID, agencyID string, fileBytes []byte) (*SyncResultDTO, error)
	// ProcessCommissionReport reads an LIC Agency Commission Bill / Adjustment Report PDF (Annexure-A),
	// identifies paid installments, advances the next due date by the policy's payment mode,
	// and idempotently updates database records without duplicates.
	ProcessCommissionReport(ctx context.Context, requesterRole, requesterID, agencyID string, fileBytes []byte) (*CommissionSyncResultDTO, error)
	// ListImportedPolicies returns the calling admin's policy inbox — every row ever read from
	// their due lists, with live link status.
	ListImportedPolicies(ctx context.Context, requesterRole, requesterID, agencyID, status, search string, page, limit int64) ([]*ImportedPolicyView, int64, error)
	// LinkImportedPolicy attaches an unclaimed inbox row to a real client account, creating the
	// Life Insurance policy record from the PDF data plus the sum assured/nominee the admin supplies.
	LinkImportedPolicy(ctx context.Context, requesterRole, requesterID, agencyID, idStr string, dto *LinkImportedPolicyDTO) (*LifeInsurance, error)
	// LinkRecordsToClient attaches multiple unclaimed policies and/or deposits to a real client account
	// in a single reverse-linking operation from the client's profile.
	LinkRecordsToClient(ctx context.Context, requesterRole, requesterID, agencyID, clientID string, dto *LinkClientRecordsDTO) (*LinkClientRecordsResultDTO, error)
	// DeleteImportedPolicy removes an inbox row (e.g. the wrong file was uploaded). Only rows that
	// are not linked to a client policy can be removed.
	DeleteImportedPolicy(ctx context.Context, requesterRole, requesterID, agencyID, idStr string) error

	// ProcessPostalReport reads a Post Office report: every account lands in the agency's deposit
	// inbox, and accounts a client of this agency already holds are refreshed in place.
	ProcessPostalReport(ctx context.Context, requesterRole, requesterID, agencyID, reportName string, fileBytes []byte) (*DepositSyncResultDTO, error)
	// ListImportedDeposits returns the calling admin's deposit inbox with live link status.
	ListImportedDeposits(ctx context.Context, requesterRole, requesterID, agencyID, status, search string, page, limit int64) ([]*ImportedDepositView, int64, error)
	// LinkImportedDeposit attaches an unclaimed deposit to a client account, creating the Fixed
	// Deposit record from the report plus the holder the admin picks.
	LinkImportedDeposit(ctx context.Context, requesterRole, requesterID, agencyID, idStr string, dto *LinkImportedDepositDTO) (*FixedDeposit, error)
	// DeleteImportedDeposit removes an inbox row that is not linked to a client deposit.
	DeleteImportedDeposit(ctx context.Context, requesterRole, requesterID, agencyID, idStr string) error
}

// DepositSyncResultDTO summarises a Post Office report upload. It mirrors SyncResultDTO so the app
// can present both kinds of sync the same way: what was read, what was refreshed, what is waiting
// for a client.
type DepositSyncResultDTO struct {
	// ReportName is the uploaded file's own name — the only header these reports carry.
	ReportName              string `json:"report_name,omitempty"`
	TotalAccountsFoundInPDF int    `json:"total_accounts_found_in_pdf"`
	SuccessfullyUpdatedInDB int    `json:"successfully_updated_in_db"`
	// AlreadyCurrent counts matched deposits the report carried nothing newer for — a re-upload is
	// not a failure, and without this number it would read as one.
	AlreadyCurrent     int `json:"already_current"`
	FailedToUpdateInDB int `json:"failed_to_update_in_db"`
	// NewlyImported counts accounts never seen in a previous upload — now in the deposit inbox.
	NewlyImported int `json:"newly_imported"`
	// UnclaimedTotal is the agency's running count of inbox rows with no client account yet.
	UnclaimedTotal int `json:"unclaimed_total"`
	// DuplicateAccountNumbers are accounts the report itself listed more than once; the first
	// occurrence is kept.
	DuplicateAccountNumbers []string `json:"duplicate_account_numbers"`
	// UnreadableAccountNumbers are rows where an account number was visible but the rest of the
	// row could not be read — reported so nothing disappears silently.
	UnreadableAccountNumbers []string            `json:"unreadable_account_numbers"`
	FailedDeposits           []FailedSyncDeposit `json:"failed_deposits"`
	UnmappedDeposits         []UnmappedDeposit   `json:"unmapped_deposits"`
}

// FailedSyncDeposit names an account that matched a client's deposit but could not be written.
type FailedSyncDeposit struct {
	AccountNo string `json:"account_no"`
	Reason    string `json:"reason"`
}

// UnmappedDeposit is an account from the report that no client of this agency holds yet. It sits in
// the inbox until an admin attaches it to an account.
type UnmappedDeposit struct {
	AccountNo       string    `json:"account_no"`
	HolderName      string    `json:"holder_name"`
	JointHolderName string    `json:"joint_holder_name,omitempty"`
	Scheme          string    `json:"scheme"`
	DepositAmount   float64   `json:"deposit_amount"`
	MaturityAmount  float64   `json:"maturity_amount,omitempty"`
	MonthlyIncome   float64   `json:"monthly_income,omitempty"`
	IssueDate       time.Time `json:"issue_date"`
	MaturityDate    time.Time `json:"maturity_date,omitempty"`
}

// AgencySyncKind names the report an admin is uploading. The app asks for it up front so a health
// or motor statement is never silently fed to the LIC parser and reported as "nothing found".
const (
	AgencySyncKindLife       = "life"
	AgencySyncKindDeposits   = "deposits"
	AgencySyncKindCommission = "commission"
)
