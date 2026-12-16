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

// fakeAdminAccessRepo is an in-memory application queue. It keeps the two properties the real
// repository gets from the database: one application per email address, and a decision that can only
// be taken once, from PENDING.
type fakeAdminAccessRepo struct {
	domain.AdminAccessRequestRepository
	requests  map[bson.ObjectID]*domain.AdminAccessRequest
	lastQuery *domain.AdminAccessRequestQuery
	creates   int
	resubmits int
}

func newFakeAdminAccessRepo(reqs ...*domain.AdminAccessRequest) *fakeAdminAccessRepo {
	r := &fakeAdminAccessRepo{requests: map[bson.ObjectID]*domain.AdminAccessRequest{}}
	for _, req := range reqs {
		if req.ID.IsZero() {
			req.ID = bson.NewObjectID()
		}
		r.requests[req.ID] = req
	}
	return r
}

func (r *fakeAdminAccessRepo) Create(_ context.Context, req *domain.AdminAccessRequest) (*domain.AdminAccessRequest, error) {
	for _, existing := range r.requests {
		if strings.EqualFold(existing.Email, req.Email) {
			return nil, errors.New("an application for this email address already exists")
		}
	}
	r.creates++
	req.ID = bson.NewObjectID()
	r.requests[req.ID] = req
	return req, nil
}

func (r *fakeAdminAccessRepo) FindByID(_ context.Context, id bson.ObjectID) (*domain.AdminAccessRequest, error) {
	if req, ok := r.requests[id]; ok {
		return req, nil
	}
	return nil, errors.New("application not found")
}

func (r *fakeAdminAccessRepo) FindByEmail(_ context.Context, email string) (*domain.AdminAccessRequest, error) {
	for _, req := range r.requests {
		if strings.EqualFold(req.Email, strings.TrimSpace(email)) {
			return req, nil
		}
	}
	return nil, nil
}

func (r *fakeAdminAccessRepo) FindAll(_ context.Context, query domain.AdminAccessRequestQuery) ([]*domain.AdminAccessRequest, int64, error) {
	q := query
	r.lastQuery = &q
	return []*domain.AdminAccessRequest{}, 0, nil
}

func (r *fakeAdminAccessRepo) Counts(_ context.Context) (*domain.AdminAccessRequestCounts, error) {
	return &domain.AdminAccessRequestCounts{Pending: int64(len(r.requests))}, nil
}

func (r *fakeAdminAccessRepo) Resubmit(_ context.Context, id bson.ObjectID, name, phone, notes, desiredRole string) (*domain.AdminAccessRequest, error) {
	req, ok := r.requests[id]
	if !ok {
		return nil, errors.New("application not found")
	}
	r.resubmits++
	req.Name = name
	req.Phone = phone
	req.Notes = notes
	req.DesiredRole = desiredRole
	req.Status = domain.AdminAccessStatusPending
	req.ReviewNotes = ""
	req.ReviewedBy = nil
	req.ReviewedAt = nil
	return req, nil
}

func (r *fakeAdminAccessRepo) ClaimDecision(_ context.Context, id bson.ObjectID, status, notes string, reviewerID bson.ObjectID) (*domain.AdminAccessRequest, error) {
	req, ok := r.requests[id]
	if !ok || req.Status != domain.AdminAccessStatusPending {
		return nil, errors.New("this application has already been decided")
	}
	req.Status = status
	req.ReviewNotes = notes
	req.ReviewedBy = &reviewerID
	return req, nil
}

func (r *fakeAdminAccessRepo) Delete(_ context.Context, id bson.ObjectID) error {
	if _, ok := r.requests[id]; !ok {
		return errors.New("application not found")
	}
	delete(r.requests, id)
	return nil
}

// countingUserRepo fails the test the moment the queue tries to create an account. That is the whole
// point of this feature: a public form must never originate staff access.
type countingUserRepo struct {
	*fakeUserRepo
	created int
}

func (r *countingUserRepo) Create(_ context.Context, u *domain.User) (*domain.User, error) {
	r.created++
	u.ID = bson.NewObjectID()
	return u, nil
}

func newAdminAccessService(repo *fakeAdminAccessRepo, users *countingUserRepo) domain.AdminAccessRequestService {
	return NewAdminAccessRequestService(repo, users)
}

func superAdminID() string { return bson.NewObjectID().Hex() }

/* ---------------------------------------------------------------- submitting */

func TestAnAdvisorApplicationIsFiledAsPendingAndCreatesNothing(t *testing.T) {
	users := &countingUserRepo{fakeUserRepo: newFakeUserRepo()}
	repo := newFakeAdminAccessRepo()
	svc := newAdminAccessService(repo, users)

	req, err := svc.Submit(context.Background(), &domain.CreateAdminAccessRequestDTO{
		Name: "Asha Verma", Email: "Asha@Example.com ", Phone: "9876543210",
		Notes: "12 years with LIC", DesiredRole: "Advisor",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}

	if req.Status != domain.AdminAccessStatusPending {
		t.Errorf("status = %q, want PENDING", req.Status)
	}
	if req.DesiredRole != domain.AdminAccessRoleAdvisor {
		t.Errorf("desired role = %q, want advisor", req.DesiredRole)
	}
	if req.Email != "asha@example.com" {
		t.Errorf("email = %q, want it normalized to lowercase and trimmed", req.Email)
	}
	if users.created != 0 {
		t.Errorf("submitting created %d accounts — a public form must never originate staff access", users.created)
	}
	if req.ReviewedBy != nil || req.ReviewedAt != nil {
		t.Error("a fresh application must carry no decision")
	}
}

func TestAnApplicationMustNameAKnownRole(t *testing.T) {
	svc := newAdminAccessService(newFakeAdminAccessRepo(), &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	for _, role := range []string{"", "super_admin", "client", "owner"} {
		_, err := svc.Submit(context.Background(), &domain.CreateAdminAccessRequestDTO{
			Name: "X", Email: "x@example.com", Phone: "1", DesiredRole: role,
		})
		if err == nil {
			t.Errorf("desired_role %q was accepted", role)
		}
	}
}

// Asking for "super_admin" must not become a super admin application by another name.
func TestSuperAdminIsNotAnApplicableRole(t *testing.T) {
	if _, ok := domain.NormalizeAdminAccessRole("super_admin"); ok {
		t.Error("super_admin is applicable — the most privileged role must never be requestable")
	}
}

func TestAnEmailThatAlreadyHoldsStaffAccessCannotApply(t *testing.T) {
	for _, role := range []string{domain.RoleAdmin, domain.RoleSuperAdmin} {
		users := &countingUserRepo{fakeUserRepo: newFakeUserRepo(&domain.User{
			Name: "Existing", Email: "staff@example.com", Role: role,
		})}
		svc := newAdminAccessService(newFakeAdminAccessRepo(), users)

		_, err := svc.Submit(context.Background(), &domain.CreateAdminAccessRequestDTO{
			Name: "Existing", Email: "staff@example.com", Phone: "1", DesiredRole: "admin",
		})
		if err == nil {
			t.Errorf("a %s account was allowed to apply again", role)
			continue
		}
		if !strings.Contains(err.Error(), "already has a staff account") {
			t.Errorf("%s: unexpected error %v", role, err)
		}
	}
}

// A client wanting to come on board as an advisor is an ordinary thing to happen, and the super
// admin decides it by hand either way — so an existing client account is no obstacle.
func TestAnExistingClientMayApplyToBecomeAnAdvisor(t *testing.T) {
	users := &countingUserRepo{fakeUserRepo: newFakeUserRepo(&domain.User{
		Name: "Ravi", Email: "ravi@example.com", Role: domain.RoleClient,
	})}
	svc := newAdminAccessService(newFakeAdminAccessRepo(), users)

	if _, err := svc.Submit(context.Background(), &domain.CreateAdminAccessRequestDTO{
		Name: "Ravi", Email: "ravi@example.com", Phone: "1", DesiredRole: "advisor",
	}); err != nil {
		t.Fatalf("an existing client could not apply: %v", err)
	}
	if users.created != 0 {
		t.Error("applying touched the account")
	}
}

func TestASecondApplicationWhileOneIsPendingIsRefused(t *testing.T) {
	repo := newFakeAdminAccessRepo(&domain.AdminAccessRequest{
		Name: "Asha", Email: "asha@example.com", Phone: "1",
		DesiredRole: domain.AdminAccessRoleAdvisor, Status: domain.AdminAccessStatusPending,
	})
	svc := newAdminAccessService(repo, &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	_, err := svc.Submit(context.Background(), &domain.CreateAdminAccessRequestDTO{
		Name: "Asha", Email: "asha@example.com", Phone: "1", DesiredRole: "advisor",
	})
	if err == nil || !strings.Contains(err.Error(), "already waiting") {
		t.Fatalf("want an 'already waiting' refusal, got %v", err)
	}
	if repo.creates != 0 {
		t.Error("a duplicate application was filed")
	}
}

func TestAnApplicationAlreadyReviewedIsNotReopenedByTheApplicant(t *testing.T) {
	repo := newFakeAdminAccessRepo(&domain.AdminAccessRequest{
		Name: "Asha", Email: "asha@example.com", Phone: "1",
		DesiredRole: domain.AdminAccessRoleAdvisor, Status: domain.AdminAccessStatusReviewed,
	})
	svc := newAdminAccessService(repo, &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	_, err := svc.Submit(context.Background(), &domain.CreateAdminAccessRequestDTO{
		Name: "Asha", Email: "asha@example.com", Phone: "1", DesiredRole: "advisor",
	})
	if err == nil || !strings.Contains(err.Error(), "already been reviewed") {
		t.Fatalf("want an 'already reviewed' refusal, got %v", err)
	}
	if repo.resubmits != 0 {
		t.Error("the applicant put a reviewed application back in the queue")
	}
}

// A rejected application is rewritten in place — a second document would hit the unique email index —
// and the old decision goes with it, or the fresh attempt would look pre-rejected.
func TestARejectedApplicationIsRewrittenInPlaceWithItsDecisionCleared(t *testing.T) {
	reviewer := bson.NewObjectID()
	existing := &domain.AdminAccessRequest{
		Name: "Asha", Email: "asha@example.com", Phone: "1", Notes: "old",
		DesiredRole: domain.AdminAccessRoleAdvisor,
		Status:      domain.AdminAccessStatusRejected,
		ReviewNotes: "not this year", ReviewedBy: &reviewer,
	}
	repo := newFakeAdminAccessRepo(existing)
	svc := newAdminAccessService(repo, &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	req, err := svc.Submit(context.Background(), &domain.CreateAdminAccessRequestDTO{
		Name: "Asha Verma", Email: "asha@example.com", Phone: "9876543210",
		Notes: "now with an IRDA licence", DesiredRole: "admin",
	})
	if err != nil {
		t.Fatalf("resubmit: %v", err)
	}

	if repo.creates != 0 {
		t.Error("a second document was inserted for an email that already had one")
	}
	if len(repo.requests) != 1 {
		t.Errorf("queue holds %d applications, want 1", len(repo.requests))
	}
	if req.Status != domain.AdminAccessStatusPending {
		t.Errorf("status = %q, want PENDING", req.Status)
	}
	if req.ReviewNotes != "" || req.ReviewedBy != nil {
		t.Error("the previous decision survived the resubmission")
	}
	if req.DesiredRole != domain.AdminAccessRoleAdmin || req.Notes != "now with an IRDA licence" {
		t.Error("the resubmitted details were not taken")
	}
}

/* ---------------------------------------------------------------- who may look */

// The queue says who wants to manage clients. A plain admin must not read it and must not act on it.
func TestOnlyASuperAdminCanReachTheQueue(t *testing.T) {
	pending := &domain.AdminAccessRequest{
		Name: "Asha", Email: "asha@example.com", Phone: "1",
		DesiredRole: domain.AdminAccessRoleAdvisor, Status: domain.AdminAccessStatusPending,
	}
	id := pending.ID

	for _, role := range []string{domain.RoleAdmin, domain.RoleAdvisor, domain.RoleClient, ""} {
		repo := newFakeAdminAccessRepo(pending)
		id = pending.ID
		svc := newAdminAccessService(repo, &countingUserRepo{fakeUserRepo: newFakeUserRepo()})
		caller := superAdminID()

		if _, _, err := svc.List(context.Background(), role, domain.AdminAccessRequestQuery{}); err == nil {
			t.Errorf("%s could list applications", role)
		}
		if _, err := svc.GetCounts(context.Background(), role); err == nil {
			t.Errorf("%s could count applications", role)
		}
		if _, err := svc.GetByID(context.Background(), role, id.Hex()); err == nil {
			t.Errorf("%s could read an application", role)
		}
		if _, err := svc.MarkReviewed(context.Background(), role, caller, id.Hex(), nil); err == nil {
			t.Errorf("%s could mark an application reviewed", role)
		}
		if _, err := svc.Reject(context.Background(), role, caller, id.Hex(), nil); err == nil {
			t.Errorf("%s could reject an application", role)
		}
		if err := svc.Delete(context.Background(), role, id.Hex()); err == nil {
			t.Errorf("%s could delete an application", role)
		}
		if repo.requests[id].Status != domain.AdminAccessStatusPending {
			t.Errorf("%s changed the application's status", role)
		}
	}
}

func TestASuperAdminSeesTheQueue(t *testing.T) {
	repo := newFakeAdminAccessRepo()
	svc := newAdminAccessService(repo, &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	if _, _, err := svc.List(context.Background(), domain.RoleSuperAdmin, domain.AdminAccessRequestQuery{}); err != nil {
		t.Fatalf("list: %v", err)
	}
	if _, err := svc.GetCounts(context.Background(), domain.RoleSuperAdmin); err != nil {
		t.Fatalf("counts: %v", err)
	}
}

func TestPagingIsClampedAndABadStatusWidensRatherThanMatchingNothing(t *testing.T) {
	repo := newFakeAdminAccessRepo()
	svc := newAdminAccessService(repo, &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	if _, _, err := svc.List(context.Background(), domain.RoleSuperAdmin, domain.AdminAccessRequestQuery{
		Page: -3, Limit: 5000, Status: "nonsense",
	}); err != nil {
		t.Fatalf("list: %v", err)
	}

	q := repo.lastQuery
	if q == nil {
		t.Fatal("the query never reached the repository")
	}
	if q.Page != 1 {
		t.Errorf("page = %d, want 1", q.Page)
	}
	if q.Limit != 20 {
		t.Errorf("limit = %d, want the default 20", q.Limit)
	}
	if q.Status != "" {
		t.Errorf("status = %q, want an unrecognised status to widen to every status", q.Status)
	}
}

/* ---------------------------------------------------------------- deciding */

func TestMarkingReviewedRecordsTheReviewerAndStillCreatesNothing(t *testing.T) {
	users := &countingUserRepo{fakeUserRepo: newFakeUserRepo()}
	pending := &domain.AdminAccessRequest{
		Name: "Asha", Email: "asha@example.com", Phone: "1",
		DesiredRole: domain.AdminAccessRoleAdvisor, Status: domain.AdminAccessStatusPending,
	}
	repo := newFakeAdminAccessRepo(pending)
	svc := newAdminAccessService(repo, users)
	caller := superAdminID()

	got, err := svc.MarkReviewed(context.Background(), domain.RoleSuperAdmin, caller, pending.ID.Hex(),
		&domain.ReviewAdminAccessRequestDTO{Notes: "called, creating the account by hand"})
	if err != nil {
		t.Fatalf("review: %v", err)
	}

	if got.Status != domain.AdminAccessStatusReviewed {
		t.Errorf("status = %q, want REVIEWED", got.Status)
	}
	if got.ReviewedBy == nil || got.ReviewedBy.Hex() != caller {
		t.Error("the deciding super admin was not recorded")
	}
	if got.ReviewNotes != "called, creating the account by hand" {
		t.Errorf("notes = %q", got.ReviewNotes)
	}
	if users.created != 0 {
		t.Errorf("reviewing created %d accounts — the decision must never issue credentials", users.created)
	}
}

// Two super admins reaching for the same application must not both succeed.
func TestAnApplicationIsOnlyDecidedOnce(t *testing.T) {
	pending := &domain.AdminAccessRequest{
		Name: "Asha", Email: "asha@example.com", Phone: "1",
		DesiredRole: domain.AdminAccessRoleAdvisor, Status: domain.AdminAccessStatusPending,
	}
	repo := newFakeAdminAccessRepo(pending)
	svc := newAdminAccessService(repo, &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	if _, err := svc.MarkReviewed(context.Background(), domain.RoleSuperAdmin, superAdminID(), pending.ID.Hex(), nil); err != nil {
		t.Fatalf("first decision: %v", err)
	}

	_, err := svc.Reject(context.Background(), domain.RoleSuperAdmin, superAdminID(), pending.ID.Hex(), nil)
	if err == nil || !strings.Contains(err.Error(), "already been decided") {
		t.Fatalf("want an 'already decided' refusal on the second decision, got %v", err)
	}
	if repo.requests[pending.ID].Status != domain.AdminAccessStatusReviewed {
		t.Error("the second decision overwrote the first")
	}
}

// A missing application must say so, not be reported as one somebody else already dealt with.
func TestDecidingAMissingApplicationSaysNotFound(t *testing.T) {
	svc := newAdminAccessService(newFakeAdminAccessRepo(), &countingUserRepo{fakeUserRepo: newFakeUserRepo()})
	gone := bson.NewObjectID().Hex()

	_, err := svc.MarkReviewed(context.Background(), domain.RoleSuperAdmin, superAdminID(), gone, nil)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("want 'not found', got %v", err)
	}
}

func TestRejectingRecordsTheReason(t *testing.T) {
	pending := &domain.AdminAccessRequest{
		Name: "Asha", Email: "asha@example.com", Phone: "1",
		DesiredRole: domain.AdminAccessRoleAdmin, Status: domain.AdminAccessStatusPending,
	}
	repo := newFakeAdminAccessRepo(pending)
	svc := newAdminAccessService(repo, &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	got, err := svc.Reject(context.Background(), domain.RoleSuperAdmin, superAdminID(), pending.ID.Hex(),
		&domain.RejectAdminAccessRequestDTO{Reason: "no IRDA licence yet"})
	if err != nil {
		t.Fatalf("reject: %v", err)
	}
	if got.Status != domain.AdminAccessStatusRejected {
		t.Errorf("status = %q, want REJECTED", got.Status)
	}
	if got.ReviewNotes != "no IRDA licence yet" {
		t.Errorf("reason = %q", got.ReviewNotes)
	}
}

func TestAMalformedApplicationIDIsRefusedBeforeAnyLookup(t *testing.T) {
	svc := newAdminAccessService(newFakeAdminAccessRepo(), &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	if _, err := svc.GetByID(context.Background(), domain.RoleSuperAdmin, "not-an-id"); err == nil {
		t.Error("a malformed ID was accepted")
	}
	if _, err := svc.MarkReviewed(context.Background(), domain.RoleSuperAdmin, superAdminID(), "not-an-id", nil); err == nil {
		t.Error("a malformed ID was accepted by review")
	}
	if err := svc.Delete(context.Background(), domain.RoleSuperAdmin, "not-an-id"); err == nil {
		t.Error("a malformed ID was accepted by delete")
	}
}

func TestDeletingAnApplicationFreesTheEmailToApplyAgain(t *testing.T) {
	spam := &domain.AdminAccessRequest{
		Name: "Spam", Email: "spam@example.com", Phone: "1",
		DesiredRole: domain.AdminAccessRoleAdvisor, Status: domain.AdminAccessStatusPending,
	}
	repo := newFakeAdminAccessRepo(spam)
	svc := newAdminAccessService(repo, &countingUserRepo{fakeUserRepo: newFakeUserRepo()})

	if err := svc.Delete(context.Background(), domain.RoleSuperAdmin, spam.ID.Hex()); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.Submit(context.Background(), &domain.CreateAdminAccessRequestDTO{
		Name: "Someone Else", Email: "spam@example.com", Phone: "2", DesiredRole: "advisor",
	}); err != nil {
		t.Fatalf("the email stayed blocked after deletion: %v", err)
	}
}
