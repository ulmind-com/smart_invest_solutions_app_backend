package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// resolveCatalogProductForPolicy verifies that a customer creating a policy picks an active,
// visible Super Admin catalog product matching that policy's category. Staff callers may omit
// product_id (manual entry) or attach one optionally.
func resolveCatalogProductForPolicy(
	ctx context.Context,
	productRepo domain.ProductRepository,
	productAccessSvc domain.ClientProductAccessService,
	requesterRole, requesterID, productIDStr, expectedCategory string,
) (*domain.Product, error) {
	trimmed := strings.TrimSpace(productIDStr)
	if productRepo == nil {
		return nil, nil
	}

	if isAgencyStaff(requesterRole) {
		if trimmed == "" {
			return nil, nil
		}
	} else if trimmed == "" {
		return nil, fmt.Errorf("please select a product created by super admin before adding this policy")
	}

	prodID, err := bson.ObjectIDFromHex(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid product ID format")
	}

	product, err := productRepo.FindByID(ctx, prodID)
	if err != nil || product == nil {
		return nil, fmt.Errorf("selected product is not available")
	}

	if product.Category != expectedCategory {
		return nil, fmt.Errorf("selected product belongs to %s, not %s", product.Category, expectedCategory)
	}

	if !isAgencyStaff(requesterRole) {
		if !product.IsActive {
			return nil, fmt.Errorf("selected product is no longer available")
		}
		if productAccessSvc != nil {
			vis, err := productAccessSvc.ResolveVisibility(ctx, requesterRole, requesterID)
			if err != nil {
				return nil, err
			}
			if !vis.Allows(prodID) {
				return nil, fmt.Errorf("selected product is not available for your account")
			}
		}
	}

	return product, nil
}
