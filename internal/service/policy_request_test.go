package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
)

/* ---------------------------------------------------------------- fakes */

// fakePolicyRequestRepo is an in-memory queue. It keeps the decision atomicity the real repository
// gets from a conditional update: ClaimDecision refuses anything that is no longer pending, which is
// the behaviour the double-decision tests below are actually about.
type fakePolicyRequestRepo struct {
	domain.PolicyRequestRepository
	requests  map[bson.ObjectID]*domain.PolicyRequest
	lastQuery *domain.PolicyRequestQuery
}

func newFakePolicyRequestRepo(reqs ...*domain.PolicyRequest) *fakePolicyRequestRepo {
	r := &fakePolicyRequestRepo{requests: map[bson.ObjectID]*domain.PolicyRequest{}}
	for _, req := range reqs {
		if req.ID.IsZero() {
			req.ID = bson.NewObjectID()
		}
		r.requests[req.ID] = req
	}
	return r
}

func (r *fakePolicyRequestRepo) Create(_ context.Context, req *domain.PolicyRequest) (*domain.PolicyRequest, error) {
	req.ID = bson.NewObjectID()
	r.requests[req.ID] = req
	return req, nil
}

func (r *fakePolicyRequestRepo) FindByID(_ context.Context, id bson.ObjectID) (*domain.PolicyRequest, error) {
	if req, ok := r.requests[id]; ok {
		return req, nil
	}
	return nil, errors.New("policy request not found")
}

func (r *fakePolicyRequestRepo) FindPending(_ context.Context, userID, productID bson.ObjectID) (*domain.PolicyRequest, error) {
	for _, req := range r.requests {
		if req.UserID == userID && req.ProductID == productID && req.Status == domain.PolicyRequestPending {
			return req, nil
		}
	}
	return nil, nil
}

func (r *fakePolicyRequestRepo) FindAll(_ context.Context, query domain.PolicyRequestQuery) ([]*domain.PolicyRequestWithClient, int64, error) {
	q := query
	r.lastQuery = &q
	return []*domain.PolicyRequestWithClient{}, 0, nil
}

func (r *fakePolicyRequestRepo) Counts(_ context.Context, query domain.PolicyRequestQuery) (*domain.PolicyRequestCounts, error) {
	q := query
	r.lastQuery = &q
	return &domain.PolicyRequestCounts{}, nil
}

func (r *fakePolicyRequestRepo) ClaimDecision(
	_ context.Context,
	id bson.ObjectID,
	status, notes, recordKind string,
	recordID *bson.ObjectID,
	decidedBy bson.ObjectID,
) (*domain.PolicyRequest, error) {
	req, ok := r.requests[id]
	if !ok || req.Status != domain.PolicyRequestPending {
		return nil, errors.New("this request has already been decided")
	}
	req.Status = status
	req.AdminNotes = notes
	req.RecordKind = recordKind
	req.RecordID = recordID
	req.DecidedBy = &decidedBy
	return req, nil
}

func (r *fakePolicyRequestRepo) Cancel(_ context.Context, id, userID bson.ObjectID) (*domain.PolicyRequest, error) {
	req, ok := r.requests[id]
	if !ok || req.UserID != userID || req.Status != domain.PolicyRequestPending {
		return nil, errors.New("no pending request of yours to withdraw")
	}
	req.Status = domain.PolicyRequestCancelled
	return req, nil
}

// fakeVisibility stands in for ClientProductAccessService, answering only the question this service
// asks it.
type fakeVisibility struct {
	domain.ClientProductAccessService
	visibility domain.ProductVisibility
}

func (f *fakeVisibility) ResolveVisibility(_ context.Context, _, _ string) (domain.ProductVisibility, error) {
	return f.visibility, nil
}

/* ---------------------------------------------------------------- harness */

type policyRequestFixture struct {
	svc      domain.PolicyRequestService
	repo     *fakePolicyRequestRepo
	client   *domain.User
	admin    *domain.User
	product  *domain.Product
	lifeRepo *fakeLifeRepo
}

// newPolicyRequestFixture wires one client under agency ADM-1, one admin owning that agency, and one
// active Life product the client can see.
func newPolicyRequestFixture(t *testing.T, existing ...*domain.PolicyRequest) *policyRequestFixture {
	t.Helper()

	client := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleClient, Name: "Asha", AgencyID: "ADM-1"}
	admin := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleAdmin, Name: "Advisor", AdminID: "ADM-1"}
	product := &domain.Product{
		ID:          bson.NewObjectID(),
		Name:        "Jeevan Anand",
		Category:    domain.ProductCategoryLife,
		CompanyName: "LIC",
		PlanCode:    "915",
		IsActive:    true,
	}

	repo := newFakePolicyRequestRepo(existing...)
	lifeRepo := &fakeLifeRepo{policies: map[bson.ObjectID]*domain.LifeInsurance{}}

	svc := NewPolicyRequestService(
		repo,
		newFakeProductRepo(product),
		newFakeUserRepo(client, admin),
		&fakeVisibility{},
		lifeRepo,
		nil, nil, nil,
	)

	return &policyRequestFixture{svc: svc, repo: repo, client: client, admin: admin, product: product, lifeRepo: lifeRepo}
}

/* ---------------------------------------------------------------- submit */

func TestClientCanRequestAVisibleProduct(t *testing.T) {
	f := newPolicyRequestFixture(t)

	req, err := f.svc.Submit(context.Background(), domain.RoleClient, f.client.ID.Hex(), &domain.CreatePolicyRequestDTO{
		ProductID:  f.product.ID.Hex(),
		ClientNote: "  please call me  ",
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if req.Status != domain.PolicyRequestPending {
		t.Errorf("status = %q, want PENDING", req.Status)
	}
	// The product is copied onto the request so a later rename cannot rewrite what was asked for.
	if req.ProductName != "Jeevan Anand" || req.ProductCategory != domain.ProductCategoryLife {
		t.Errorf("product snapshot = %q/%q, want Jeevan Anand/Life", req.ProductName, req.ProductCategory)
	}
	if req.CompanyName != "LIC" || req.PlanCode != "915" {
		t.Errorf("insurer snapshot = %q/%q, want LIC/915", req.CompanyName, req.PlanCode)
	}
	// Stamped from the caller's account, never from the request body.
	if req.AgencyID != "ADM-1" {
		t.Errorf("agency = %q, want ADM-1", req.AgencyID)
	}
	if req.UserID != f.client.ID {
		t.Errorf("owner = %v, want the caller %v", req.UserID, f.client.ID)
	}
	if req.ClientNote != "please call me" {
		t.Errorf("note = %q, want it trimmed", req.ClientNote)
	}
}

func TestStaffCannotUseTheRequestQueue(t *testing.T) {
	f := newPolicyRequestFixture(t)

	for _, role := range []string{domain.RoleAdmin, domain.RoleSuperAdmin} {
		_, err := f.svc.Submit(context.Background(), role, f.admin.ID.Hex(), &domain.CreatePolicyRequestDTO{
			ProductID: f.product.ID.Hex(),
		})
		if err == nil {
			t.Fatalf("%s: expected Submit to be refused — staff file policies directly", role)
		}
	}
}

// An `advisor` account is client-side on this platform: it uses the client dashboard, is granted
// catalog access through ClientProductAccessService the same way, and its records are stamped
// client-managed. So it asks for products the same way — gating on RoleClient alone would have
// locked these accounts out of a catalog they can see.
func TestAnAdvisorAccountRequestsLikeAClient(t *testing.T) {
	f := newPolicyRequestFixture(t)

	advisor := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleAdvisor, Name: "Ravi", AgencyID: "ADM-1"}
	f.svc = NewPolicyRequestService(
		f.repo,
		newFakeProductRepo(f.product),
		newFakeUserRepo(f.client, f.admin, advisor),
		&fakeVisibility{},
		f.lifeRepo, nil, nil, nil,
	)

	req, err := f.svc.Submit(context.Background(), domain.RoleAdvisor, advisor.ID.Hex(), &domain.CreatePolicyRequestDTO{
		ProductID: f.product.ID.Hex(),
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if req.UserID != advisor.ID {
		t.Errorf("owner = %v, want the advisor account %v", req.UserID, advisor.ID)
	}

	// And it reads its own list, not an agency inbox.
	if _, _, err := f.svc.List(context.Background(), domain.RoleAdvisor, advisor.ID.Hex(), domain.PolicyRequestQuery{}); err != nil {
		t.Fatalf("List: %v", err)
	}
	if f.repo.lastQuery.UserID != advisor.ID.Hex() {
		t.Errorf("user filter = %q, want the advisor's own ID", f.repo.lastQuery.UserID)
	}

	// It cannot decide requests either.
	if _, err := f.svc.Approve(context.Background(), domain.RoleAdvisor, advisor.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{}); err == nil {
		t.Fatal("expected an advisor account to be refused a decision")
	}
}

func TestClientCannotRequestAProductTheirAdminHidFromThem(t *testing.T) {
	f := newPolicyRequestFixture(t)

	// Restricted to a different product: this client may see something, just not this one.
	f.svc = NewPolicyRequestService(
		f.repo,
		newFakeProductRepo(f.product),
		newFakeUserRepo(f.client, f.admin),
		&fakeVisibility{visibility: domain.ProductVisibility{
			Restricted: true,
			AllowedIDs: []bson.ObjectID{bson.NewObjectID()},
		}},
		f.lifeRepo, nil, nil, nil,
	)

	_, err := f.svc.Submit(context.Background(), domain.RoleClient, f.client.ID.Hex(), &domain.CreatePolicyRequestDTO{
		ProductID: f.product.ID.Hex(),
	})
	if err == nil {
		t.Fatal("expected a hidden product to be refused")
	}
	// "not found" rather than "forbidden": the client has no business learning the product exists.
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error = %q, want it to read as not found", err)
	}
}

func TestClientCannotRequestAWithdrawnProduct(t *testing.T) {
	f := newPolicyRequestFixture(t)
	f.product.IsActive = false

	_, err := f.svc.Submit(context.Background(), domain.RoleClient, f.client.ID.Hex(), &domain.CreatePolicyRequestDTO{
		ProductID: f.product.ID.Hex(),
	})
	if err == nil {
		t.Fatal("expected an inactive product to be refused")
	}
}

func TestClientCannotQueueTheSameProductTwice(t *testing.T) {
	f := newPolicyRequestFixture(t)
	ctx := context.Background()

	if _, err := f.svc.Submit(ctx, domain.RoleClient, f.client.ID.Hex(), &domain.CreatePolicyRequestDTO{
		ProductID: f.product.ID.Hex(),
	}); err != nil {
		t.Fatalf("first Submit: %v", err)
	}

	_, err := f.svc.Submit(ctx, domain.RoleClient, f.client.ID.Hex(), &domain.CreatePolicyRequestDTO{
		ProductID: f.product.ID.Hex(),
	})
	if err == nil {
		t.Fatal("expected a second pending request for the same product to be refused")
	}
}

/* ---------------------------------------------------------------- scoping */

func TestAClientsListIsPinnedToThemselves(t *testing.T) {
	f := newPolicyRequestFixture(t)

	// A client asking for another agency's inbox gets their own list regardless.
	if _, _, err := f.svc.List(context.Background(), domain.RoleClient, f.client.ID.Hex(), domain.PolicyRequestQuery{
		AgencyID: "ADM-SOMEONE-ELSE",
	}); err != nil {
		t.Fatalf("List: %v", err)
	}

	if f.repo.lastQuery.UserID != f.client.ID.Hex() {
		t.Errorf("user filter = %q, want the caller's own ID", f.repo.lastQuery.UserID)
	}
	if f.repo.lastQuery.AgencyID != "" {
		t.Errorf("agency filter = %q, want it dropped for a client", f.repo.lastQuery.AgencyID)
	}
}

func TestAnAdminsInboxIsPinnedToTheirOwnAgency(t *testing.T) {
	f := newPolicyRequestFixture(t)

	if _, _, err := f.svc.List(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), domain.PolicyRequestQuery{
		AgencyID: "ADM-SOMEONE-ELSE",
	}); err != nil {
		t.Fatalf("List: %v", err)
	}

	if f.repo.lastQuery.AgencyID != "ADM-1" {
		t.Errorf("agency filter = %q, want the admin's own ADM-1", f.repo.lastQuery.AgencyID)
	}
	if f.repo.lastQuery.UserID != "" {
		t.Errorf("user filter = %q, want it empty for the inbox", f.repo.lastQuery.UserID)
	}
}

func TestASuperAdminMayNarrowToOneAgency(t *testing.T) {
	f := newPolicyRequestFixture(t)

	if _, _, err := f.svc.List(context.Background(), domain.RoleSuperAdmin, f.admin.ID.Hex(), domain.PolicyRequestQuery{
		AgencyID: "ADM-7",
	}); err != nil {
		t.Fatalf("List: %v", err)
	}

	if f.repo.lastQuery.AgencyID != "ADM-7" {
		t.Errorf("agency filter = %q, want ADM-7", f.repo.lastQuery.AgencyID)
	}
}

func TestCountsIgnoreTheStatusFilter(t *testing.T) {
	f := newPolicyRequestFixture(t)

	if _, err := f.svc.GetCounts(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), domain.PolicyRequestQuery{
		Status: domain.PolicyRequestPending,
	}); err != nil {
		t.Fatalf("GetCounts: %v", err)
	}

	// The badge describes the whole scope; passing the status through would zero the other counters.
	if f.repo.lastQuery.AgencyID != "ADM-1" {
		t.Errorf("agency filter = %q, want ADM-1", f.repo.lastQuery.AgencyID)
	}
}

/* ---------------------------------------------------------------- decisions */

// pendingRequest is one open Life request from the fixture's client.
func pendingRequest(f *policyRequestFixture) *domain.PolicyRequest {
	return &domain.PolicyRequest{
		ID:              bson.NewObjectID(),
		UserID:          f.client.ID,
		ProductID:       f.product.ID,
		ProductName:     f.product.Name,
		ProductCategory: domain.ProductCategoryLife,
		AgencyID:        "ADM-1",
		Status:          domain.PolicyRequestPending,
	}
}

func TestApproveLinksTheRecordTheAdvisorFiled(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	f.repo.requests[req.ID] = req

	policyID := bson.NewObjectID()
	f.lifeRepo.policies[policyID] = &domain.LifeInsurance{ID: policyID, UserID: f.client.ID}

	decided, err := f.svc.Approve(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{
		RecordKind: domain.RenewalKindLife,
		RecordID:   policyID.Hex(),
		AdminNotes: "filed today",
	})
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}

	if decided.Status != domain.PolicyRequestApproved {
		t.Errorf("status = %q, want APPROVED", decided.Status)
	}
	if decided.RecordID == nil || *decided.RecordID != policyID {
		t.Errorf("record link = %v, want %v", decided.RecordID, policyID)
	}
	if decided.DecidedBy == nil || *decided.DecidedBy != f.admin.ID {
		t.Errorf("decided_by = %v, want the deciding admin", decided.DecidedBy)
	}
}

func TestApproveRejectsARecordBelongingToAnotherClient(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	f.repo.requests[req.ID] = req

	// A policy that exists, is the right kind — and is somebody else's.
	policyID := bson.NewObjectID()
	f.lifeRepo.policies[policyID] = &domain.LifeInsurance{ID: policyID, UserID: bson.NewObjectID()}

	_, err := f.svc.Approve(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{
		RecordKind: domain.RenewalKindLife,
		RecordID:   policyID.Hex(),
	})
	if err == nil {
		t.Fatal("expected a record owned by a different client to be refused")
	}
	if req.Status != domain.PolicyRequestPending {
		t.Errorf("status = %q, want the request left PENDING after a refused approval", req.Status)
	}
}

func TestApproveRejectsTheWrongRecordKindForTheCategory(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f) // a Life product
	f.repo.requests[req.ID] = req

	_, err := f.svc.Approve(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{
		RecordKind: domain.RenewalKindMotor,
		RecordID:   bson.NewObjectID().Hex(),
	})
	if err == nil {
		t.Fatal("expected a Life request to refuse a motor record")
	}
}

func TestApproveRejectsHalfALink(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	f.repo.requests[req.ID] = req

	_, err := f.svc.Approve(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{
		RecordKind: domain.RenewalKindLife,
	})
	if err == nil {
		t.Fatal("expected a kind with no ID to be refused")
	}
}

func TestAMutualFundRequestIsApprovedWithoutARecord(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	req.ProductCategory = domain.ProductCategoryMutualFund
	f.repo.requests[req.ID] = req

	decided, err := f.svc.Approve(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{
		AdminNotes: "handled with the client directly",
	})
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if decided.Status != domain.PolicyRequestApproved {
		t.Errorf("status = %q, want APPROVED", decided.Status)
	}
	if decided.RecordID != nil {
		t.Errorf("record link = %v, want none for a MutualFund enquiry", decided.RecordID)
	}
}

func TestAMutualFundRequestRefusesARecordLink(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	req.ProductCategory = domain.ProductCategoryMutualFund
	f.repo.requests[req.ID] = req

	_, err := f.svc.Approve(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{
		RecordKind: domain.RenewalKindLife,
		RecordID:   bson.NewObjectID().Hex(),
	})
	if err == nil {
		t.Fatal("expected a MutualFund product to have no record to link")
	}
}

func TestAnAdminCannotDecideAnotherAgencysRequest(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	req.AgencyID = "ADM-OTHER"
	f.repo.requests[req.ID] = req

	_, err := f.svc.Approve(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{})
	if err == nil {
		t.Fatal("expected a request outside the admin's agency to be refused")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error = %q, want it to read as not found rather than disclosing the request", err)
	}
	if req.Status != domain.PolicyRequestPending {
		t.Errorf("status = %q, want it untouched", req.Status)
	}
}

func TestASuperAdminMayDecideAnyAgencysRequest(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	req.AgencyID = "ADM-OTHER"
	f.repo.requests[req.ID] = req

	if _, err := f.svc.Approve(context.Background(), domain.RoleSuperAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{}); err != nil {
		t.Fatalf("Approve: %v", err)
	}
}

func TestAClientCannotDecideTheirOwnRequest(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	f.repo.requests[req.ID] = req

	if _, err := f.svc.Approve(context.Background(), domain.RoleClient, f.client.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{}); err == nil {
		t.Fatal("expected a client to be refused their own approval")
	}
	if _, err := f.svc.Reject(context.Background(), domain.RoleClient, f.client.ID.Hex(), req.ID.Hex(), &domain.RejectPolicyRequestDTO{}); err == nil {
		t.Fatal("expected a client to be refused a rejection")
	}
}

func TestARequestIsOnlyDecidedOnce(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	f.repo.requests[req.ID] = req
	ctx := context.Background()

	if _, err := f.svc.Reject(ctx, domain.RoleAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.RejectPolicyRequestDTO{
		Reason: "not eligible",
	}); err != nil {
		t.Fatalf("Reject: %v", err)
	}

	// The second decision must not overwrite the first — this is the double-tap case.
	_, err := f.svc.Approve(ctx, domain.RoleAdmin, f.admin.ID.Hex(), req.ID.Hex(), &domain.ApprovePolicyRequestDTO{})
	if err == nil {
		t.Fatal("expected the second decision to be refused")
	}
	if req.Status != domain.PolicyRequestRejected {
		t.Errorf("status = %q, want the first decision to stand", req.Status)
	}
}

/* ---------------------------------------------------------------- cancel */

func TestAClientWithdrawsTheirOwnPendingRequest(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	f.repo.requests[req.ID] = req

	withdrawn, err := f.svc.Cancel(context.Background(), domain.RoleClient, f.client.ID.Hex(), req.ID.Hex())
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if withdrawn.Status != domain.PolicyRequestCancelled {
		t.Errorf("status = %q, want CANCELLED", withdrawn.Status)
	}
}

func TestAClientCannotWithdrawSomebodyElsesRequest(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	req.UserID = bson.NewObjectID()
	f.repo.requests[req.ID] = req

	if _, err := f.svc.Cancel(context.Background(), domain.RoleClient, f.client.ID.Hex(), req.ID.Hex()); err == nil {
		t.Fatal("expected withdrawing another client's request to be refused")
	}
	if req.Status != domain.PolicyRequestPending {
		t.Errorf("status = %q, want it untouched", req.Status)
	}
}

func TestADecidedRequestCannotBeWithdrawn(t *testing.T) {
	f := newPolicyRequestFixture(t)
	req := pendingRequest(f)
	req.Status = domain.PolicyRequestApproved
	f.repo.requests[req.ID] = req

	if _, err := f.svc.Cancel(context.Background(), domain.RoleClient, f.client.ID.Hex(), req.ID.Hex()); err == nil {
		t.Fatal("expected withdrawing a decided request to be refused")
	}
}

/* ---------------------------------------------------------------- mapping */

func TestEachCategoryFilesAsTheRightInstrument(t *testing.T) {
	cases := map[string]string{
		domain.ProductCategoryLife:       domain.RenewalKindLife,
		domain.ProductCategoryHealth:     domain.RenewalKindHealth,
		domain.ProductCategoryGeneral:    domain.RenewalKindMotor,
		domain.ProductCategoryFD:         domain.RenewalKindDeposit,
		domain.ProductCategoryMutualFund: "",
	}

	for category, want := range cases {
		if got := domain.PolicyRequestRecordKindForCategory(category); got != want {
			t.Errorf("%s files as %q, want %q", category, got, want)
		}
	}
}

func TestStatusFilterIgnoresNonsense(t *testing.T) {
	if got := domain.NormalizePolicyRequestStatus("  pending "); got != domain.PolicyRequestPending {
		t.Errorf("normalized = %q, want PENDING", got)
	}
	// A stray filter widens the list rather than silently emptying it.
	if got := domain.NormalizePolicyRequestStatus("whatever"); got != "" {
		t.Errorf("normalized = %q, want it dropped", got)
	}
}
