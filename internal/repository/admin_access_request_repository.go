package repository

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const adminAccessRequestsCollection = "admin_access_requests"

type adminAccessRequestRepository struct {
	collection *mongo.Collection
}

// NewAdminAccessRequestRepository initializes a new AdminAccessRequestRepository.
func NewAdminAccessRequestRepository(db *mongo.Database) domain.AdminAccessRequestRepository {
	return &adminAccessRequestRepository{collection: db.Collection(adminAccessRequestsCollection)}
}

// adminAccessRequestFilter turns a query into the match this collection is read by.
//
// The search term is escaped before it reaches $regex, so somebody typing "." or "(" searches for
// that character instead of injecting a pattern — a lone "(" would otherwise be an invalid
// expression and fail the whole query, and ".*" would match every applicant.
func adminAccessRequestFilter(query domain.AdminAccessRequestQuery) bson.M {
	filter := bson.M{}

	if status := domain.NormalizeAdminAccessStatus(query.Status); status != "" {
		filter["status"] = status
	}

	if search := strings.TrimSpace(query.Search); search != "" {
		like := bson.M{"$regex": regexp.QuoteMeta(search), "$options": "i"}
		filter["$or"] = []bson.M{
			{"name": like},
			{"email": like},
			{"phone": like},
		}
	}

	return filter
}

func (r *adminAccessRequestRepository) Create(ctx context.Context, req *domain.AdminAccessRequest) (*domain.AdminAccessRequest, error) {
	now := time.Now().UTC()
	req.CreatedAt = now
	req.UpdatedAt = now

	res, err := r.collection.InsertOne(ctx, req)
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			// The unique email index is what stops one applicant filling the queue; the caller
			// checks for an existing request first, so reaching here means two submissions raced.
			return nil, errors.New("an application for this email address already exists")
		}
		return nil, fmt.Errorf("failed to file the application: %w", err)
	}

	req.ID = res.InsertedID.(bson.ObjectID)
	return req, nil
}

func (r *adminAccessRequestRepository) FindByID(ctx context.Context, id bson.ObjectID) (*domain.AdminAccessRequest, error) {
	var req domain.AdminAccessRequest
	err := r.collection.FindOne(ctx, bson.M{"_id": id}).Decode(&req)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, errors.New("application not found")
		}
		return nil, fmt.Errorf("failed to read the application: %w", err)
	}
	return &req, nil
}

// FindByEmail returns the one application filed for an email, or nil when there is none. A missing
// application is not an error: the submit path asks this question of every new applicant.
func (r *adminAccessRequestRepository) FindByEmail(ctx context.Context, email string) (*domain.AdminAccessRequest, error) {
	var req domain.AdminAccessRequest
	err := r.collection.FindOne(ctx, bson.M{"email": strings.ToLower(strings.TrimSpace(email))}).Decode(&req)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to look up the application: %w", err)
	}
	return &req, nil
}

func (r *adminAccessRequestRepository) FindAll(ctx context.Context, query domain.AdminAccessRequestQuery) ([]*domain.AdminAccessRequest, int64, error) {
	filter := adminAccessRequestFilter(query)

	total, err := r.collection.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count applications: %w", err)
	}

	opts := options.Find().
		// Newest first, with _id breaking ties so a page boundary never shows the same row twice
		// when several applications share a timestamp.
		SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}).
		SetSkip((query.Page - 1) * query.Limit).
		SetLimit(query.Limit)

	cursor, err := r.collection.Find(ctx, filter, opts)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list applications: %w", err)
	}
	defer cursor.Close(ctx)

	items := []*domain.AdminAccessRequest{}
	if err := cursor.All(ctx, &items); err != nil {
		return nil, 0, fmt.Errorf("failed to decode applications: %w", err)
	}

	return items, total, nil
}

// Counts tallies every status in one pass. It deliberately ignores the status being viewed, so the
// tab counts stay put while the reader moves between them.
func (r *adminAccessRequestRepository) Counts(ctx context.Context) (*domain.AdminAccessRequestCounts, error) {
	cursor, err := r.collection.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$status"},
			{Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}},
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to count applications: %w", err)
	}
	defer cursor.Close(ctx)

	var rows []struct {
		Status string `bson:"_id"`
		Count  int64  `bson:"count"`
	}
	if err := cursor.All(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to decode application counts: %w", err)
	}

	counts := &domain.AdminAccessRequestCounts{}
	for _, row := range rows {
		switch row.Status {
		case domain.AdminAccessStatusPending:
			counts.Pending = row.Count
		case domain.AdminAccessStatusReviewed:
			counts.Reviewed = row.Count
		case domain.AdminAccessStatusRejected:
			counts.Rejected = row.Count
		}
		counts.Total += row.Count
	}
	return counts, nil
}

// Resubmit rewrites a rejected application in place. The decision fields are cleared with it:
// leaving the previous reviewer and reason attached would make the fresh application look as if it
// had already been turned down.
func (r *adminAccessRequestRepository) Resubmit(ctx context.Context, id bson.ObjectID, name, phone, notes, desiredRole string) (*domain.AdminAccessRequest, error) {
	var updated domain.AdminAccessRequest
	err := r.collection.FindOneAndUpdate(ctx,
		bson.M{"_id": id},
		bson.M{
			"$set": bson.M{
				"name":         name,
				"phone":        phone,
				"notes":        notes,
				"desired_role": desiredRole,
				"status":       domain.AdminAccessStatusPending,
				"updated_at":   time.Now().UTC(),
			},
			"$unset": bson.M{
				"review_notes": "",
				"reviewed_by":  "",
				"reviewed_at":  "",
			},
		},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, errors.New("application not found")
		}
		return nil, fmt.Errorf("failed to resubmit the application: %w", err)
	}
	return &updated, nil
}

// ClaimDecision moves an application out of PENDING, and only out of PENDING.
//
// The status is part of the filter rather than checked beforehand, so two super admins deciding the
// same application at the same moment cannot both win: the second update matches nothing and is
// told the application has already been dealt with.
func (r *adminAccessRequestRepository) ClaimDecision(ctx context.Context, id bson.ObjectID, status, notes string, reviewerID bson.ObjectID) (*domain.AdminAccessRequest, error) {
	now := time.Now().UTC()
	set := bson.M{
		"status":      status,
		"reviewed_by": reviewerID,
		"reviewed_at": now,
		"updated_at":  now,
	}
	if notes != "" {
		set["review_notes"] = notes
	}

	var updated domain.AdminAccessRequest
	err := r.collection.FindOneAndUpdate(ctx,
		bson.M{"_id": id, "status": domain.AdminAccessStatusPending},
		bson.M{"$set": set},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			// Either it is gone or somebody else got there first. Both read the same from here, and
			// the caller has already confirmed it existed.
			return nil, errors.New("this application has already been decided")
		}
		return nil, fmt.Errorf("failed to record the decision: %w", err)
	}
	return &updated, nil
}

func (r *adminAccessRequestRepository) Delete(ctx context.Context, id bson.ObjectID) error {
	res, err := r.collection.DeleteOne(ctx, bson.M{"_id": id})
	if err != nil {
		return fmt.Errorf("failed to delete the application: %w", err)
	}
	if res.DeletedCount == 0 {
		return errors.New("application not found")
	}
	return nil
}
