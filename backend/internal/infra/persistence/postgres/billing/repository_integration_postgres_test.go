package billing

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The opt-in PostgreSQL test uses its own temporary schema, not the existing
// billing settings or user data of the configured test database.
func TestExternalBillingPostgresConcurrency(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DEEIX_TEST_DATABASE_DSN"))
	if dsn == "" {
		t.Skip("set DEEIX_TEST_DATABASE_DSN to an isolated test database")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	adminSQL, err := admin.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer adminSQL.Close()
	schema := fmt.Sprintf("external_billing_test_%d", time.Now().UnixNano())
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()

	scopedDSN := dsn + " search_path=" + schema
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		query := u.Query()
		query.Set("search_path", schema)
		u.RawQuery = query.Encode()
		scopedDSN = u.String()
	}
	db, err := gorm.Open(postgres.Open(scopedDSN), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(8)
	var currentSchema string
	if err := db.Raw("SELECT current_schema()").Scan(&currentSchema).Error; err != nil || currentSchema != schema {
		t.Fatalf("schema isolation failed: %s %v", currentSchema, err)
	}
	if err := db.AutoMigrate(&models.User{}, &models.AuthIdentityProvider{}, &models.UserIdentity{}, &models.SystemSetting{}, &models.BillingAccount{}, &models.BalanceTransaction{}, &models.BillingPlan{}, &models.BillingPrice{}, &models.Subscription{}, &models.ExternalBillingOrder{}); err != nil {
		t.Fatal(err)
	}
	createExternalFixture(t, db, &models.SystemSetting{Namespace: "billing", Key: "mode", Value: "period"})
	user := externalTestUser(t, db, "pg-integration", models.UserStatusActive)
	repo := NewRepo(db)
	assertExternalTopupConcurrency(t, repo, user.ID, "pg-topup")

	price := externalTestPrice(t, db, "pro", 20)
	const orders = 4
	start := make(chan struct{})
	errs := make(chan error, orders*2)
	var wg sync.WaitGroup
	for i := 0; i < orders; i++ {
		input := domain.ExternalOrderInput{ExternalOrderNo: fmt.Sprintf("pg-sub-%d", i), Kind: domain.ExternalOrderSubscription, UserID: user.ID, PriceID: price.ID, Cycles: 1}
		for j := 0; j < 2; j++ {
			wg.Add(1)
			go func(in domain.ExternalOrderInput) {
				defer wg.Done()
				<-start
				_, err := repo.FulfillExternalOrder(context.Background(), in)
				errs <- err
			}(input)
		}
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, err := repo.ListSubscriptionEntitlementsByUserIDs(context.Background(), []uint{user.ID}, time.Now())
	if err != nil || len(rows) != orders {
		t.Fatalf("subscriptions=%d err=%v", len(rows), err)
	}
	for i := 1; i < len(rows); i++ {
		if rows[i-1].CurrentPeriodEndAt == nil || !rows[i].CurrentPeriodStartAt.Equal(*rows[i-1].CurrentPeriodEndAt) {
			t.Fatalf("overlapping or gapped subscription timeline: %+v", rows)
		}
	}
	t.Run("OAuth unlink and replay", func(t *testing.T) {
		assertExternalOrderRejectsUnlinkedIdentity(t, db)
	})
}
