package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// adminAccessRequestService is the queue of people asking to join as an advisor or an admin.
//
// Its defining property is what it does *not* do: nothing on this path ever creates an account,
// issues an Admin ID, generates a password or a PIN, or emails credentials. A super admin reads the
// application and then creates the account by hand from Manage Admins, choosing the ID, the PIN and
// the validity period themselves. Letting a public form originate staff access — even behind an
// approval — would make the most privileged accounts on a financial platform reachable through an
// unauthenticated endpoint, so the queue is kept to what it is: a message board.
type adminAccessRequestService struct {
	repo     domain.AdminAccessRequestRepository
	userRepo domain.UserRepository
}

// NewAdminAccessRequestService creates a new AdminAccessRequestService.
func NewAdminAccessRequestService(
	repo domain.AdminAccessRequestRepository,
	userRepo domain.UserRepository,
) domain.AdminAccessRequestService {
	return &adminAccessRequestService{repo: repo, userRepo: userRepo}
}

// errNotSuperAdmin is what every read and every decision on this queue answers to anyone else.
//
// A plain admin has no business learning that somebody has applied to become their peer, let alone
// acting on it. The routes are gated too; this is the check that holds if a route is ever moved.
var errNotSuperAdmin = errors.New("only a super admin can see advisor and admin applications")

func requireSuperAdmin(requesterRole string) error {
	if requesterRole != domain.RoleSuperAdmin {
		return errNotSuperAdmin
	}
	return nil
}

// adminAccessPageDefaults clamps paging the same way the other list endpoints do.
func adminAccessPageDefaults(query domain.AdminAccessRequestQuery) domain.AdminAccessRequestQuery {
	if query.Page < 1 {
		query.Page = 1
	}
	if query.Limit < 1 || query.Limit > 100 {
		query.Limit = 20
	}
	query.Status = domain.NormalizeAdminAccessStatus(query.Status)
	query.Search = strings.TrimSpace(query.Search)
	return query
}

// Submit files a public application to join as an advisor or an admin.
func (s *adminAccessRequestService) Submit(ctx context.Context, dto *domain.CreateAdminAccessRequestDTO) (*domain.AdminAccessRequest, error) {
	name := strings.TrimSpace(dto.Name)
	if name == "" {
		return nil, errors.New("your full name is required")
	}
	emailClean := strings.ToLower(strings.TrimSpace(dto.Email))
	if emailClean == "" {
		return nil, errors.New("email address is required")
	}
	phone := strings.TrimSpace(dto.Phone)
	if phone == "" {
		return nil, errors.New("phone number is required")
	}

	desiredRole, ok := domain.NormalizeAdminAccessRole(dto.DesiredRole)
	if !ok {
		return nil, errors.New("choose whether you are applying as an advisor or an admin")
	}

	// Somebody who already holds staff access has nothing to apply for. A client account, on the
	// other hand, is no obstacle: an existing client may well be the person an agency wants to take
	// on, and the super admin decides that by hand either way.
	existingUser, err := s.userRepo.FindByEmail(ctx, emailClean)
	if err != nil && !errors.Is(err, domain.ErrUserNotFound) {
		return nil, err
	}
	if existingUser != nil &&
		(existingUser.Role == domain.RoleAdmin || existingUser.Role == domain.RoleSuperAdmin) {
		return nil, fmt.Errorf("%s already has a staff account — sign in with your Admin ID instead", dto.Email)
	}

	existing, err := s.repo.FindByEmail(ctx, emailClean)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		switch existing.Status {
		case domain.AdminAccessStatusPending:
			return nil, fmt.Errorf("an application for %s is already waiting to be reviewed", dto.Email)
		case domain.AdminAccessStatusReviewed:
			return nil, fmt.Errorf("an application for %s has already been reviewed — please contact the office", dto.Email)
		default:
			// Previously turned down. The application is rewritten in place rather than inserted
			// again, which the unique email index would refuse anyway.
			return s.repo.Resubmit(ctx, existing.ID, name, phone, strings.TrimSpace(dto.Notes), desiredRole)
		}
	}

	return s.repo.Create(ctx, &domain.AdminAccessRequest{
		Name:        name,
		Email:       emailClean,
		Phone:       phone,
		Notes:       strings.TrimSpace(dto.Notes),
		DesiredRole: desiredRole,
		Status:      domain.AdminAccessStatusPending,
	})
}

func (s *adminAccessRequestService) List(ctx context.Context, requesterRole string, query domain.AdminAccessRequestQuery) ([]*domain.AdminAccessRequest, int64, error) {
	if err := requireSuperAdmin(requesterRole); err != nil {
		return nil, 0, err
	}
	return s.repo.FindAll(ctx, adminAccessPageDefaults(query))
}

func (s *adminAccessRequestService) GetCounts(ctx context.Context, requesterRole string) (*domain.AdminAccessRequestCounts, error) {
	if err := requireSuperAdmin(requesterRole); err != nil {
		return nil, err
	}
	return s.repo.Counts(ctx)
}

func (s *adminAccessRequestService) GetByID(ctx context.Context, requesterRole, idStr string) (*domain.AdminAccessRequest, error) {
	if err := requireSuperAdmin(requesterRole); err != nil {
		return nil, err
	}
	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return nil, errors.New("invalid application ID format")
	}
	return s.repo.FindByID(ctx, id)
}

// decide is the shared body of MarkReviewed and Reject: both are a super admin recording that they
// have dealt with a pending application, and differ only in the status they leave behind.
func (s *adminAccessRequestService) decide(ctx context.Context, requesterRole, requesterID, idStr, status, notes string) (*domain.AdminAccessRequest, error) {
	if err := requireSuperAdmin(requesterRole); err != nil {
		return nil, err
	}

	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return nil, errors.New("invalid application ID format")
	}
	reviewerID, err := bson.ObjectIDFromHex(requesterID)
	if err != nil {
		return nil, fmt.Errorf("invalid user ID format: %w", err)
	}

	// Read first so a missing application says so, rather than being reported as "already decided"
	// by the conditional update below.
	if _, err := s.repo.FindByID(ctx, id); err != nil {
		return nil, err
	}

	return s.repo.ClaimDecision(ctx, id, status, strings.TrimSpace(notes), reviewerID)
}

// MarkReviewed records that the super admin has dealt with an application. It creates nothing: if
// the applicant is being taken on, the account is made separately from Manage Admins.
func (s *adminAccessRequestService) MarkReviewed(ctx context.Context, requesterRole, requesterID, idStr string, dto *domain.ReviewAdminAccessRequestDTO) (*domain.AdminAccessRequest, error) {
	notes := ""
	if dto != nil {
		notes = dto.Notes
	}
	return s.decide(ctx, requesterRole, requesterID, idStr, domain.AdminAccessStatusReviewed, notes)
}

func (s *adminAccessRequestService) Reject(ctx context.Context, requesterRole, requesterID, idStr string, dto *domain.RejectAdminAccessRequestDTO) (*domain.AdminAccessRequest, error) {
	reason := ""
	if dto != nil {
		reason = dto.Reason
	}
	return s.decide(ctx, requesterRole, requesterID, idStr, domain.AdminAccessStatusRejected, reason)
}

// Delete removes an application outright — for clearing spam, which a public form will attract.
func (s *adminAccessRequestService) Delete(ctx context.Context, requesterRole, idStr string) error {
	if err := requireSuperAdmin(requesterRole); err != nil {
		return err
	}
	id, err := bson.ObjectIDFromHex(idStr)
	if err != nil {
		return errors.New("invalid application ID format")
	}
	return s.repo.Delete(ctx, id)
}
