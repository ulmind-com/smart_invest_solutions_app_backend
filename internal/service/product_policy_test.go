package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestClientCreatePolicyRequiresAllowedCatalogProduct(t *testing.T) {
	admin := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleAdmin, IsActive: true, AdminID: "ADM-AAAAAA"}
	client := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleClient, IsActive: true, AgencyID: "ADM-AAAAAA"}
	member := &domain.FamilyMember{ID: bson.NewObjectID(), UserID: client.ID, Name: "Self"}

	activeLife := &domain.Product{
		ID:          bson.NewObjectID(),
		Name:        "Jeevan Labh",
		Category:    domain.ProductCategoryLife,
		CompanyName: "LIC of India",
		IsActive:    true,
	}
	restrictedLife := &domain.Product{
		ID:       bson.NewObjectID(),
		Name:     "Secret Plan",
		Category: domain.ProductCategoryLife,
		IsActive: true,
	}
	draftLife := &domain.Product{
		ID:       bson.NewObjectID(),
		Name:     "Draft Plan",
		Category: domain.ProductCategoryLife,
		IsActive: false,
	}
	healthProd := &domain.Product{
		ID:       bson.NewObjectID(),
		Name:     "Star Health Assure",
		Category: domain.ProductCategoryHealth,
		IsActive: true,
	}

	userRepo := newFakeUserRepo(admin, client)
	familyRepo := newFakeFamilyRepo(member)
	productRepo := newFakeProductRepo(activeLife, restrictedLife, draftLife, healthProd)
	accessRepo := &fakeAccessRepo{
		records: map[bson.ObjectID]*domain.ClientProductAccess{
			client.ID: {
				UserID:     client.ID,
				Mode:       domain.ProductAccessSelected,
				ProductIDs: []bson.ObjectID{activeLife.ID, healthProd.ID},
			},
		},
	}
	accessSvc := NewClientProductAccessService(accessRepo, userRepo, productRepo)

	lifeRepo := &fakeLifeRepo{}
	svc := NewLifeInsuranceService(lifeRepo, userRepo, familyRepo)
	svc.(interface {
		SetProductCatalog(domain.ProductRepository, domain.ClientProductAccessService)
	}).SetProductCatalog(productRepo, accessSvc)

	ctx := context.Background()

	// 1. Missing product_id must fail for clients
	missingDTO := lifeDTO(member.ID)
	if _, err := svc.CreatePolicy(ctx, domain.RoleClient, client.ID.Hex(), missingDTO); err == nil {
		t.Fatal("expected error when client omits product_id")
	}

	// 2. Inactive product must fail for clients
	draftDTO := lifeDTO(member.ID)
	draftDTO.ProductID = draftLife.ID.Hex()
	if _, err := svc.CreatePolicy(ctx, domain.RoleClient, client.ID.Hex(), draftDTO); err == nil {
		t.Fatal("expected error for inactive product")
	}

	// 3. Product hidden by admin access rules must fail
	restrictedDTO := lifeDTO(member.ID)
	restrictedDTO.ProductID = restrictedLife.ID.Hex()
	if _, err := svc.CreatePolicy(ctx, domain.RoleClient, client.ID.Hex(), restrictedDTO); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("expected visibility error, got %v", err)
	}

	// 4. Wrong category product must fail
	wrongCatDTO := lifeDTO(member.ID)
	wrongCatDTO.ProductID = healthProd.ID.Hex()
	if _, err := svc.CreatePolicy(ctx, domain.RoleClient, client.ID.Hex(), wrongCatDTO); err == nil {
		t.Fatal("expected error for mismatched category")
	}

	// 5. Valid allowed active product succeeds and stamps PlanName, CompanyName, ProductID, ManagedBy=client
	okDTO := lifeDTO(member.ID)
	okDTO.ProductID = activeLife.ID.Hex()
	okDTO.CompanyName = "Tampered Company"
	okDTO.PolicyDetails.PlanName = "Tampered Plan"
	okDTO.IsMapped = true
	created, err := svc.CreatePolicy(ctx, domain.RoleClient, client.ID.Hex(), okDTO)
	if err != nil {
		t.Fatalf("expected valid product creation to succeed, got %v", err)
	}
	if created.ProductID == nil || *created.ProductID != activeLife.ID {
		t.Fatalf("expected ProductID=%s, got %v", activeLife.ID.Hex(), created.ProductID)
	}
	if created.PolicyDetails.PlanName != "Jeevan Labh" {
		t.Fatalf("expected PlanName overridden by catalog product, got %q", created.PolicyDetails.PlanName)
	}
	if created.CompanyName != "LIC of India" {
		t.Fatalf("expected CompanyName overridden by catalog product, got %q", created.CompanyName)
	}
	if created.ManagedBy != domain.ManagedByClient || created.IsMapped {
		t.Fatalf("expected client-managed & unmapped, got managedBy=%q isMapped=%v", created.ManagedBy, created.IsMapped)
	}

	// 6. Staff can still create manually without product_id
	staffDTO := lifeDTO(member.ID)
	staffDTO.UserID = client.ID.Hex()
	if _, err := svc.CreatePolicy(ctx, domain.RoleAdmin, admin.ID.Hex(), staffDTO); err != nil {
		t.Fatalf("staff manual create should succeed without product_id, got %v", err)
	}
}

func TestRenewalsFilterByStatusManagedByPaymentModeAndSort(t *testing.T) {
	superAdmin, adminA, _ := renewalStaff()
	repo := &fakeRenewalRepo{
		life: []*domain.LifeInsuranceWithCustomer{
			{
				ID: bson.NewObjectID(), UserID: bson.NewObjectID(), CustomerName: "A-Overdue",
				AgencyID: "ADM-ASHA01", ManagedBy: domain.ManagedByAgency,
				PolicyDetails:  domain.PolicyDetails{PlanName: "Plan A"},
				PremiumDetails: domain.PremiumDetails{InstallmentPremium: 5000, NextDueDate: inDays(-3), PaymentMode: domain.PaymentModeYearly},
			},
			{
				ID: bson.NewObjectID(), UserID: bson.NewObjectID(), CustomerName: "B-Upcoming-High",
				AgencyID: "ADM-ASHA01", ManagedBy: domain.ManagedByClient,
				PolicyDetails:  domain.PolicyDetails{PlanName: "Plan B"},
				PremiumDetails: domain.PremiumDetails{InstallmentPremium: 25000, NextDueDate: inDays(10), PaymentMode: domain.PaymentModeMonthly},
			},
			{
				ID: bson.NewObjectID(), UserID: bson.NewObjectID(), CustomerName: "C-Upcoming-Low",
				AgencyID: "ADM-ASHA01", ManagedBy: domain.ManagedByAgency,
				PolicyDetails:  domain.PolicyDetails{PlanName: "Plan C"},
				PremiumDetails: domain.PremiumDetails{InstallmentPremium: 2000, NextDueDate: inDays(5), PaymentMode: domain.PaymentModeYearly},
			},
		},
	}
	svc := NewRenewalService(repo, newFakeUserRepo(superAdmin, adminA))
	ctx := context.Background()

	// Upcoming only within 30 days should exclude overdue row
	upcoming, err := svc.GetRenewals(ctx, domain.RoleSuperAdmin, superAdmin.ID.Hex(), domain.RenewalQuery{
		Window: domain.RenewalWindow30,
		Status: "upcoming",
		Sort:   "amount_desc",
	})
	if err != nil {
		t.Fatalf("GetRenewals upcoming: %v", err)
	}
	if len(upcoming.Items) != 2 || upcoming.Items[0].ClientName != "B-Upcoming-High" {
		t.Fatalf("unexpected upcoming sorted items: %+v", upcoming.Items)
	}

	// Filter by managed_by=agency and payment_mode=Yearly
	filtered, err := svc.GetRenewals(ctx, domain.RoleSuperAdmin, superAdmin.ID.Hex(), domain.RenewalQuery{
		Window:      domain.RenewalWindow30,
		ManagedBy:   domain.ManagedByAgency,
		PaymentMode: domain.PaymentModeYearly,
	})
	if err != nil {
		t.Fatalf("GetRenewals filtered: %v", err)
	}
	if len(filtered.Items) != 2 {
		t.Fatalf("expected 2 Yearly agency-managed rows, got %d", len(filtered.Items))
	}

	// Check reminder milestone helper
	if m, _, ok := renewalReminderMilestone(&domain.RenewalRow{DaysLeft: 30}); !ok || m != "30d" {
		t.Fatalf("expected 30d milestone, got %q ok=%v", m, ok)
	}
	if m, cd, ok := renewalReminderMilestone(&domain.RenewalRow{IsOverdue: true, DaysLeft: -2}); !ok || m != "overdue" || cd != 7*24*time.Hour {
		t.Fatalf("expected overdue 7d cooldown, got %q cd=%v ok=%v", m, cd, ok)
	}
}
