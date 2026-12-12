package router

import (
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/smart-invest-solutions/backend/internal/config"
	"github.com/smart-invest-solutions/backend/internal/database"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// routerForEnv builds the full router for one ENV against an unreachable database, the same way
// TestSetupRegistersRoutesWithoutConflicts does.
func routerForEnv(t *testing.T, env string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	client, err := mongo.Connect(options.Client().
		ApplyURI("mongodb://127.0.0.1:1").
		SetServerSelectionTimeout(200 * time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	db := &database.MongoDB{Client: client, Database: client.Database("router_swagger_test")}

	return Setup(db, &config.Config{Env: env, JWTSecret: "test", JWTExpiryHours: "1"})
}

func hasSwaggerRoute(r *gin.Engine) bool {
	for _, route := range r.Routes() {
		if strings.HasPrefix(route.Path, "/swagger") {
			return true
		}
	}
	return false
}

// The spec maps every route, parameter and role requirement on a platform holding clients'
// policies and premiums, so production must not serve it at all.
func TestSwaggerIsNotRegisteredInProduction(t *testing.T) {
	if hasSwaggerRoute(routerForEnv(t, "production")) {
		t.Error("production registered a /swagger route — the API spec is publicly reachable")
	}
}

// It stays available where it is actually useful, so gating it does not cost the team the docs.
func TestSwaggerIsStillServedInDevelopment(t *testing.T) {
	if !hasSwaggerRoute(routerForEnv(t, "development")) {
		t.Error("development lost its /swagger route")
	}
}
