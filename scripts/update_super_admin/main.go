package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	var (
		newAdminID  string
		newPassword string
		email       string
	)
	// No defaults. A default password on this flag is a password committed to the repository.
	flag.StringVar(&newAdminID, "admin-id", "", "Target Super Admin ID (required)")
	flag.StringVar(&newPassword, "password", "", "New Super Admin password (required, min 12 chars)")
	flag.StringVar(&email, "email", "", "Optional Super Admin email filter (defaults to single super_admin in DB)")
	flag.Parse()

	if err := godotenv.Load(".env"); err != nil {
		if err := godotenv.Load("../.env"); err != nil {
			_ = godotenv.Load("../../.env")
		}
	}

	mongoURI := os.Getenv("MONGODB_URI")
	if mongoURI == "" {
		mongoURI = os.Getenv("DATABASE_URL")
	}
	if mongoURI == "" {
		log.Fatal("MONGODB_URI is required")
	}
	dbName := os.Getenv("DB_NAME")
	if dbName == "" {
		dbName = "smart_invest_solutions"
	}

	newAdminID = strings.ToUpper(strings.TrimSpace(newAdminID))
	if newAdminID == "" {
		log.Fatal("admin-id cannot be empty")
	}
	// This account can reach every client's money, so it does not get the client password floor.
	if len(newPassword) < 12 {
		log.Fatal("-password is required and must be at least 12 characters")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := mongo.Connect(options.Client().ApplyURI(mongoURI).SetServerSelectionTimeout(15 * time.Second))
	if err != nil {
		log.Fatalf("connect failed: %v", err)
	}
	defer func() { _ = client.Disconnect(ctx) }()

	db := client.Database(dbName)
	users := db.Collection("users")

	filter := bson.M{"role": domain.RoleSuperAdmin}
	if strings.TrimSpace(email) != "" {
		filter["email"] = strings.ToLower(strings.TrimSpace(email))
	}

	var current domain.User
	if err := users.FindOne(ctx, filter).Decode(&current); err != nil {
		log.Fatalf("super_admin account not found: %v", err)
	}

	// Guard against colliding with a different user's admin_id
	var collision domain.User
	err = users.FindOne(ctx, bson.M{
		"admin_id": newAdminID,
		"_id":      bson.M{"$ne": current.ID},
	}).Decode(&collision)
	if err == nil {
		log.Fatalf("admin_id %s is already assigned to another user (%s)", newAdminID, collision.Email)
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		log.Fatalf("failed to hash password: %v", err)
	}

	now := time.Now().UTC()
	update := bson.M{
		"$set": bson.M{
			"admin_id":              newAdminID,
			"password":              string(hashedPassword),
			"is_active":             true,
			"failed_login_attempts": 0,
			"updated_at":            now,
		},
		"$inc": bson.M{
			"token_version": 1,
		},
		"$unset": bson.M{
			"locked_until": "",
		},
	}

	if _, err := users.UpdateOne(ctx, bson.M{"_id": current.ID}, update); err != nil {
		log.Fatalf("failed to update super_admin: %v", err)
	}

	// Cascade-update any records referencing the previous super_admin admin_id so nothing is orphaned
	oldAdminID := strings.TrimSpace(current.AdminID)
	if oldAdminID != "" && oldAdminID != newAdminID {
		cascades := [][2]string{
			{"users", "agency_id"},
			{"access_requests", "applied_agency_id"},
			{"imported_policies", "agency_id"},
			{"imported_deposits", "agency_id"},
			{"referrals", "agency_id"},
			{"policy_requests", "agency_id"},
		}
		for _, target := range cascades {
			res, cErr := db.Collection(target[0]).UpdateMany(
				ctx,
				bson.M{target[1]: oldAdminID},
				bson.M{"$set": bson.M{target[1]: newAdminID, "updated_at": now}},
			)
			if cErr != nil {
				log.Printf("warning: cascade update on %s.%s failed: %v", target[0], target[1], cErr)
			} else if res.ModifiedCount > 0 {
				fmt.Printf("  Updated %d record(s) in %s.%s (%s -> %s)\n",
					res.ModifiedCount, target[0], target[1], oldAdminID, newAdminID)
			}
		}
	}

	// Verify persisted record
	var updated domain.User
	if err := users.FindOne(ctx, bson.M{"_id": current.ID}).Decode(&updated); err != nil {
		log.Fatalf("verification read failed: %v", err)
	}
	if updated.AdminID != newAdminID {
		log.Fatalf("verification failed: admin_id=%q, want %q", updated.AdminID, newAdminID)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(updated.Password), []byte(newPassword)); err != nil {
		log.Fatalf("verification failed: password hash mismatch: %v", err)
	}

	fmt.Printf("Super Admin updated & verified in DB [%s]:\n", dbName)
	fmt.Printf("  Email         : %s\n", updated.Email)
	fmt.Printf("  Admin ID      : %s -> %s\n", oldAdminID, updated.AdminID)
	fmt.Printf("  Password      : updated & bcrypt-verified\n")
	fmt.Printf("  Token Version : %d (previous sessions invalidated)\n", updated.TokenVersion)
}
