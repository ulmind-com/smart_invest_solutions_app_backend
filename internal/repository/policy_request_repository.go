package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const policyRequestsCollection = "policy_requests"

type policyRequestRepository struct {
	collection *mongo.Collection
}

// NewPolicyRequestRepository initializes a new PolicyRequestRepository.
func NewPolicyRequestRepository(db *mongo.Database) domain.PolicyRequestRepository {
	return &policyRequestRepository{collection: db.Collection(policyRequestsCollection)}
}

// policyRequestFilter turns a query into the match this collection is read by.
//
// The agency is matched on the request's own agency_id rather than by joining the client: it is
// stamped when the request is filed, so the inbox keeps showing a request to the agency that was
// asked even after the client moves elsewhere.
func policyRequestFilter(query domain.PolicyRequestQuery) (bson.M, error) {
	filter := bson.M{}

	if query.UserID != "" {
		userID, err := bson.ObjectIDFromHex(query.UserID)
		if err != nil {
			return nil, fmt.Errorf("invalid user ID format: %w", err)
		}
		filter["user_id"] = userID
	}

	switch query.AgencyID {
	case "":
		// Platform-wide: every agency, assigned or not.
	case domain.ClientMapAgencyUnassigned:
		filter["$or"] = []bson.M{
			{"agency_id": bson.M{"$exists": false}},
			{"agency_id": nil},
			{"agency_id": ""},
		}
	default:
		filter["agency_id"] = query.AgencyID
	}

	if query.Status != "" {
		filter["status"] = query.Status
	}

	return filter, nil
}

// policyRequestClientLookup attaches who asked. Pending requests are what the inbox is worked
// through, and a row without a name on it cannot be acted on.
func policyRequestClientLookup() mongo.Pipeline {
	return mongo.Pipeline{
		bson.D{{Key: "$lookup", Value: bson.D{
			{Key: "from", Value: usersCollection},
			{Key: "localField", Value: "user_id"},
			{Key: "foreignField", Value: "_id"},
			{Key: "as", Value: "client"},
		}}},
		bson.D{{Key: "$unwind", Value: bson.D{
			{Key: "path", Value: "$client"},
			{Key: "preserveNullAndEmptyArrays", Value: true},
		}}},
		bson.D{{Key: "$addFields", Value: bson.D{
			{Key: "client_name", Value: "$client.name"},
			{Key: "client_phone", Value: "$client.phone"},
			{Key: "client_email", Value: "$client.email"},
		}}},
		bson.D{{Key: "$project", Value: bson.D{{Key: "client", Value: 0}}}},
	}
}

func (r *policyRequestRepository) Create(ctx context.Context, req *domain.PolicyRequest) (*domain.PolicyRequest, error) {
	now := time.Now().UTC()
	req.CreatedAt = now
	req.UpdatedAt = now

	res, err := r.collection.InsertOne(ctx, req)
	if err != nil {
		if mongo.IsDuplicateKeyError(err) {
			// The partial unique index on (user_id, product_id) for pending rows — two taps on
			// "Request" arriving together, which is one request, not two.
			return nil, errors.New("you already have a pending request for this product")
		}
		return nil, fmt.Errorf("failed to create policy request: %w", err)
	}

	id, ok := res.InsertedID.(bson.ObjectID)
	if !ok {
		return nil, errors.New("failed to read the new policy request's ID")
	}
	req.ID = id
	return req, nil
}

func (r *policyRequestRepository) FindByID(ctx context.Context, id bson.ObjectID) (*domain.PolicyRequest, error) {
	var req domain.PolicyRequest
	err := r.collection.FindOne(ctx, bson.M{"_id": id}).Decode(&req)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, errors.New("policy request not found")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read policy request: %w", err)
	}
	return &req, nil
}

func (r *policyRequestRepository) FindPending(ctx context.Context, userID, productID bson.ObjectID) (*domain.PolicyRequest, error) {
	var req domain.PolicyRequest
	err := r.collection.FindOne(ctx, bson.M{
		"user_id":    userID,
		"product_id": productID,
		"status":     domain.PolicyRequestPending,
	}).Decode(&req)
	if errors.Is(err, mongo.ErrNoDocuments) {
		// No open request is the ordinary case, not a failure.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to check for an existing request: %w", err)
	}
	return &req, nil
}

func (r *policyRequestRepository) FindAll(ctx context.Context, query domain.PolicyRequestQuery) ([]*domain.PolicyRequestWithClient, int64, error) {
	filter, err := policyRequestFilter(query)
	if err != nil {
		return nil, 0, err
	}

	total, err := r.collection.CountDocuments(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count policy requests: %w", err)
	}

	skip := (query.Page - 1) * query.Limit
	pipeline := mongo.Pipeline{
		bson.D{{Key: "$match", Value: filter}},
		// Oldest pending first would bury what just came in; newest first matches how the inbox is
		// actually read, and the status filter is what narrows it to what still needs doing.
		bson.D{{Key: "$sort", Value: bson.D{{Key: "created_at", Value: -1}}}},
		bson.D{{Key: "$skip", Value: skip}},
		bson.D{{Key: "$limit", Value: query.Limit}},
	}
	pipeline = append(pipeline, policyRequestClientLookup()...)

	cursor, err := r.collection.Aggregate(ctx, pipeline)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query policy requests: %w", err)
	}
	defer cursor.Close(ctx)

	rows := []*domain.PolicyRequestWithClient{}
	if err := cursor.All(ctx, &rows); err != nil {
		return nil, 0, fmt.Errorf("failed to decode policy requests: %w", err)
	}
	return rows, total, nil
}

func (r *policyRequestRepository) Counts(ctx context.Context, query domain.PolicyRequestQuery) (*domain.PolicyRequestCounts, error) {
	// The tallies describe the whole scope, so the status filter is deliberately dropped here —
	// otherwise selecting "Pending" would zero the other two counters the reader is switching between.
	scope := query
	scope.Status = ""

	filter, err := policyRequestFilter(scope)
	if err != nil {
		return nil, err
	}

	cursor, err := r.collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{Key: "$match", Value: filter}},
		bson.D{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$status"},
			{Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}},
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to count policy requests by status: %w", err)
	}
	defer cursor.Close(ctx)

	var grouped []struct {
		Status string `bson:"_id"`
		Count  int64  `bson:"count"`
	}
	if err := cursor.All(ctx, &grouped); err != nil {
		return nil, fmt.Errorf("failed to decode policy request counts: %w", err)
	}

	counts := &domain.PolicyRequestCounts{}
	for _, row := range grouped {
		switch row.Status {
		case domain.PolicyRequestPending:
			counts.Pending = row.Count
		case domain.PolicyRequestApproved:
			counts.Approved = row.Count
		case domain.PolicyRequestRejected:
			counts.Rejected = row.Count
		}
	}
	return counts, nil
}

func (r *policyRequestRepository) ClaimDecision(
	ctx context.Context,
	id bson.ObjectID,
	status string,
	notes string,
	recordKind string,
	recordID *bson.ObjectID,
	decidedBy bson.ObjectID,
) (*domain.PolicyRequest, error) {
	now := time.Now().UTC()
	set := bson.M{
		"status":     status,
		"decided_by": decidedBy,
		"decided_at": now,
		"updated_at": now,
	}
	if notes != "" {
		set["admin_notes"] = notes
	}
	if recordKind != "" && recordID != nil {
		set["record_kind"] = recordKind
		set["record_id"] = *recordID
	}

	var updated domain.PolicyRequest
	err := r.collection.FindOneAndUpdate(ctx,
		// Only a request still pending can be decided. This is the whole guard against two admins
		// (or one admin's double tap) deciding the same request differently.
		bson.M{"_id": id, "status": domain.PolicyRequestPending},
		bson.M{"$set": set},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)

	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, errors.New("this request has already been decided")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to decide policy request: %w", err)
	}
	return &updated, nil
}

func (r *policyRequestRepository) Cancel(ctx context.Context, id, userID bson.ObjectID) (*domain.PolicyRequest, error) {
	now := time.Now().UTC()

	var updated domain.PolicyRequest
	err := r.collection.FindOneAndUpdate(ctx,
		// Scoped to the owner in the filter rather than checked beforehand: a client can only ever
		// withdraw their own request, and only while it is still open.
		bson.M{"_id": id, "user_id": userID, "status": domain.PolicyRequestPending},
		bson.M{"$set": bson.M{
			"status":     domain.PolicyRequestCancelled,
			"updated_at": now,
		}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)

	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, errors.New("no pending request of yours to withdraw")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to withdraw policy request: %w", err)
	}
	return &updated, nil
}
