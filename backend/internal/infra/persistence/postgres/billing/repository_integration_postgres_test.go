package billing

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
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
	t.Run("subscription pricing", func(t *testing.T) {
		assertSubscriptionPriceConcurrency(t, db)
	})
}

// Hold the plan until PostgreSQL confirms both transactions are waiting.
// The relation is private to this test's schema, even with other tests running.
func raceOnPlan(t *testing.T, db *gorm.DB, planID uint, first, second func(context.Context) error) [2]error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	gate := db.WithContext(ctx).Begin()
	if gate.Error != nil {
		t.Fatal(gate.Error)
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	defer gate.Rollback()
	if err := gate.Exec("SELECT id FROM billing_plans WHERE id = ? FOR UPDATE", planID).Error; err != nil {
		t.Fatal(err)
	}
	var results [2]error
	for i, run := range []func(context.Context) error{first, second} {
		wg.Go(func() { results[i] = run(ctx) })
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var waiting int
		err := db.WithContext(ctx).Raw(`
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			  AND pid IN (SELECT pid FROM pg_locks WHERE relation = 'billing_plans'::regclass)`).Scan(&waiting).Error
		if err != nil {
			t.Fatal(err)
		}
		if waiting == 2 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("only %d of 2 sessions blocked on the plan: %v", waiting, ctx.Err())
		case <-tick.C:
		}
	}
	if err := gate.Commit().Error; err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	return results
}

func assertSubscriptionPriceConcurrency(t *testing.T, db *gorm.DB) {
	t.Helper()
	repo := NewRepo(db)
	update := func(price models.BillingPrice, target int64) func(context.Context) error {
		return func(ctx context.Context) error {
			return repo.UpdatePublicSubscriptionPrice(ctx, domain.SubscriptionPriceChange{
				PlanID: price.PlanID, PriceID: price.ID, Interval: price.BillingInterval, Currency: price.Currency,
				ExpectedCents: price.AmountCents, AmountCents: target,
			})
		}
	}
	checkPrice := func(t *testing.T, price models.BillingPrice, want int64) {
		t.Helper()
		var got models.BillingPrice
		if err := db.First(&got, price.ID).Error; err != nil {
			t.Fatal(err)
		}
		if got.AmountCents != want || got.PlanID != price.PlanID || got.Currency != price.Currency ||
			got.BillingInterval != price.BillingInterval || !got.IsDefault || !got.IsActive {
			t.Fatalf("want %d cents on the original default price, got %+v", want, got)
		}
	}
	t.Run("different targets", func(t *testing.T) {
		price := externalTestPrice(t, db, "competing", 20)
		targets := [2]int64{1600, 1700}
		errs := raceOnPlan(t, db, price.PlanID, update(price, targets[0]), update(price, targets[1]))
		for i, err := range errs {
			if err == nil && errors.Is(errs[1-i], repository.ErrExternalOrderConflict) {
				checkPrice(t, price, targets[i])
				return
			}
		}
		t.Fatalf("want one winner and one stale-price conflict, got %v", errs)
	})
	t.Run("same target", func(t *testing.T) {
		price := externalTestPrice(t, db, "retry", 21)
		retry := update(price, 1600)
		if errs := raceOnPlan(t, db, price.PlanID, retry, retry); errs != [2]error{} {
			t.Fatalf("idempotent updates: %v", errs)
		}
		checkPrice(t, price, 1600)
	})
	t.Run("concurrent subscription grant", func(t *testing.T) {
		price := externalTestPrice(t, db, "grant", 22)
		user := externalTestUser(t, db, "price-grant", models.UserStatusActive)
		input := domain.ExternalOrderInput{ExternalOrderNo: "price-grant", Kind: domain.ExternalOrderSubscription,
			UserID: user.ID, PriceID: price.ID, DurationDays: 7}
		grant := func(ctx context.Context) error {
			_, err := repo.FulfillExternalOrder(ctx, input)
			return err
		}
		if errs := raceOnPlan(t, db, price.PlanID, update(price, 1600), grant); errs != [2]error{} {
			t.Fatalf("price and grant: %v", errs)
		}
		checkPrice(t, price, 1600)
		replay, err := repo.FulfillExternalOrder(t.Context(), input)
		if err != nil || replay.PriceID != price.ID || replay.GrantedDurationSeconds != 7*86400 {
			t.Fatalf("grant replay=%+v err=%v", replay, err)
		}
		rows, err := repo.RecentIntegrationSubscriptions(t.Context(), user.ID, time.Now())
		if err != nil || len(rows) != 1 || rows[0].SubscriptionID != replay.SubscriptionID || rows[0].Status != "active" {
			t.Fatalf("subscriptions=%+v err=%v", rows, err)
		}
	})
}
