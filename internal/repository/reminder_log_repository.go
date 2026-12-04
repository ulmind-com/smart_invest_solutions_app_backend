package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type reminderLogRepository struct {
	collection *mongo.Collection
}

// NewReminderLogRepository initializes a Mongo-backed reminder log with a 45-day TTL index.
func NewReminderLogRepository(db *mongo.Database) domain.ReminderLogRepository {
	col := db.Collection("renewal_reminder_logs")

	_, _ = col.Indexes().CreateOne(context.Background(), mongo.IndexModel{
		Keys: bson.D{
			{Key: "record_id", Value: 1},
			{Key: "due_date_key", Value: 1},
			{Key: "milestone", Value: 1},
		},
		Options: options.Index().SetUnique(true),
	})

	_, _ = col.Indexes().CreateOne(context.Background(), mongo.IndexModel{
		Keys:    bson.D{{Key: "sent_at", Value: 1}},
		Options: options.Index().SetExpireAfterSeconds(45 * 24 * 60 * 60),
	})

	return &reminderLogRepository{collection: col}
}

func (r *reminderLogRepository) HasSentWithin(ctx context.Context, recordID, dueDateKey, milestone string, cooldown time.Duration) (bool, error) {
	cutoff := time.Now().UTC().Add(-cooldown)
	filter := bson.M{
		"record_id":    recordID,
		"due_date_key": dueDateKey,
		"milestone":    milestone,
		"sent_at":      bson.M{"$gte": cutoff},
	}
	count, err := r.collection.CountDocuments(ctx, filter, options.Count().SetLimit(1))
	if err != nil {
		return false, fmt.Errorf("failed to check reminder log: %w", err)
	}
	return count > 0, nil
}

func (r *reminderLogRepository) MarkSent(ctx context.Context, recordID, dueDateKey, milestone string) error {
	filter := bson.M{
		"record_id":    recordID,
		"due_date_key": dueDateKey,
		"milestone":    milestone,
	}
	update := bson.M{
		"$set": bson.M{
			"sent_at": time.Now().UTC(),
		},
	}
	opts := options.UpdateOne().SetUpsert(true)
	if _, err := r.collection.UpdateOne(ctx, filter, update, opts); err != nil {
		return fmt.Errorf("failed to record reminder log: %w", err)
	}
	return nil
}
