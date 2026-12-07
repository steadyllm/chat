package billing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync"
	"testing"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openExternalBillingTestDB(t *testing.T, mode string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&models.User{}, &models.AuthIdentityProvider{}, &models.UserIdentity{}, &models.SystemSetting{}, &models.BillingAccount{}, &models.BalanceTransaction{}, &models.BillingPlan{}, &models.BillingPrice{}, &models.Subscription{}, &models.ExternalBillingOrder{}, &models.UsageLedger{}, &models.UsageReservation{}); err != nil {
		t.Fatal(err)
	}
	createExternalFixture(t, db, &models.SystemSetting{Namespace: "billing", Key: "mode", Value: mode})
	return db
}

func createExternalFixture(t *testing.T, db *gorm.DB, value any) {
	t.Helper()
	if err := db.Create(value).Error; err != nil {
		t.Fatal(err)
	}
}

func externalTestUser(t *testing.T, db *gorm.DB, name string, status string) models.User {
	t.Helper()
	user := models.User{Username: name, PublicID: name, Status: status}
	createExternalFixture(t, db, &user)
	return user
}

func externalTestPrice(t *testing.T, db *gorm.DB, code string, rank int) models.BillingPrice {
	t.Helper()
	plan := models.BillingPlan{Code: code, Name: code, IsActive: true, SortOrder: rank, PeriodCreditNanousd: 10000000000}
	createExternalFixture(t, db, &plan)
	price := models.BillingPrice{PlanID: plan.ID, Code: code + "_month", IsActive: true, IsDefault: true, BillingInterval: "month", Currency: "USD", AmountCents: 1000}
	createExternalFixture(t, db, &price)
	return price
}

func TestExternalTopupExactlyOnceAndImmutableReceipt(t *testing.T) {
	db := openExternalBillingTestDB(t, "usage")
	user := externalTestUser(t, db, "topup-user", models.UserStatusActive)
	repo := NewRepo(db)
	ctx := context.Background()
	input := domain.ExternalOrderInput{ExternalOrderNo: "center-001", Kind: domain.ExternalOrderTopup, UserID: user.ID, CreditNanousd: 200}
	first, err := repo.FulfillExternalOrder(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if first.BalanceAfterNanousd == nil || *first.BalanceAfterNanousd != 200 || first.BalanceTransactionID == 0 {
		t.Fatalf("first: %+v", first)
	}
	// Another order changes the live balance. The first receipt must not change.
	second := input
	second.ExternalOrderNo = "center-002"
	second.CreditNanousd = 50
	if _, err := repo.FulfillExternalOrder(ctx, second); err != nil {
		t.Fatal(err)
	}
	replay, err := repo.FulfillExternalOrder(ctx, input)
	if err != nil || !reflect.DeepEqual(first, replay) {
		t.Fatalf("replay=%+v err=%v first=%+v", replay, err, first)
	}
	stored, err := repo.GetExternalOrder(ctx, input.ExternalOrderNo)
	if err != nil || !reflect.DeepEqual(first, stored) {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}

	conflict := input
	conflict.CreditNanousd++
	if _, err := repo.FulfillExternalOrder(ctx, conflict); !errors.Is(err, repository.ErrExternalOrderConflict) {
		t.Fatalf("changed payload: %v", err)
	}
	conflict = domain.ExternalOrderInput{ExternalOrderNo: input.ExternalOrderNo, Kind: domain.ExternalOrderSubscription, UserID: user.ID, PriceID: 1, Cycles: 1}
	if _, err := repo.FulfillExternalOrder(ctx, conflict); !errors.Is(err, repository.ErrExternalOrderConflict) {
		t.Fatalf("cross-kind conflict: %v", err)
	}
	account, err := repo.GetOrCreateBillingAccount(ctx, user.ID)
	if err != nil || account.BalanceNanousd != 250 {
		t.Fatalf("account=%+v err=%v", account, err)
	}
	var entries []models.BalanceTransaction
	if err := db.Where("user_id = ?", user.ID).Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].RefType != "external_order" {
		t.Fatalf("entries=%+v", entries)
	}
}

func TestExternalOrderRollbackAndModeValidation(t *testing.T) {
	db := openExternalBillingTestDB(t, "self")
	user := externalTestUser(t, db, "rollback-user", models.UserStatusActive)
	repo := NewRepo(db)
	ctx := context.Background()
	input := domain.ExternalOrderInput{ExternalOrderNo: "rollback-001", Kind: domain.ExternalOrderTopup, UserID: user.ID, CreditNanousd: 100}
	if _, err := repo.FulfillExternalOrder(ctx, input); !errors.Is(err, repository.ErrExternalBillingMode) {
		t.Fatalf("self: %v", err)
	}
	if _, err := repo.GetExternalOrder(ctx, input.ExternalOrderNo); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("failed order should not exist: %v", err)
	}
	if err := db.Model(&models.SystemSetting{}).Where("namespace = ? AND key = ?", "billing", "mode").Update("value", "usage").Error; err != nil {
		t.Fatal(err)
	}

	unknown := input
	unknown.UserID += 1000
	if _, err := repo.FulfillExternalOrder(ctx, unknown); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	if err := db.Model(&user).Update("status", models.UserStatusSuspended).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FulfillExternalOrder(ctx, input); !errors.Is(err, repository.ErrExternalUserInactive) {
		t.Fatalf("suspended: %v", err)
	}
	if err := db.Model(&user).Update("status", models.UserStatusActive).Error; err != nil {
		t.Fatal(err)
	}
	createExternalFixture(t, db, &models.BillingAccount{UserID: user.ID, Currency: "USD", Status: "active", BalanceNanousd: math.MaxInt64 - 1})
	if _, err := repo.FulfillExternalOrder(ctx, input); !errors.Is(err, repository.ErrExternalBalanceOverflow) {
		t.Fatalf("overflow: %v", err)
	}
	if err := db.Model(&models.BillingAccount{}).Where("user_id = ?", user.ID).Update("balance_nanousd", 0).Error; err != nil {
		t.Fatal(err)
	}

	// The same order number can be retried after every rolled-back failure.
	receipt, err := repo.FulfillExternalOrder(ctx, input)
	if err != nil || receipt.BalanceAfterNanousd == nil || *receipt.BalanceAfterNanousd != 100 {
		t.Fatalf("receipt=%+v err=%v", receipt, err)
	}
	if err := db.Model(&user).Update("status", models.UserStatusSuspended).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&models.SystemSetting{}).Where("namespace = ? AND key = ?", "billing", "mode").Update("value", "self").Error; err != nil {
		t.Fatal(err)
	}
	// A committed order is still readable/replayable after state changes.
	if _, err := repo.FulfillExternalOrder(ctx, input); err != nil {
		t.Fatalf("replay after disable: %v", err)
	}
}

func TestExternalSubscriptionQueuesRenewalAndPreservesEntitlements(t *testing.T) {
	db := openExternalBillingTestDB(t, "period")
	user := externalTestUser(t, db, "sub-user", models.UserStatusActive)
	price := externalTestPrice(t, db, "pro", 20)
	repo := NewRepo(db)
	ctx := context.Background()
	input := domain.ExternalOrderInput{ExternalOrderNo: "sub-001", Kind: domain.ExternalOrderSubscription, UserID: user.ID, PriceID: price.ID, Cycles: 1}
	first, err := repo.FulfillExternalOrder(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if first.SubscriptionID == 0 || first.SubscriptionEndAt == nil || first.GrantedDurationSeconds <= 0 {
		t.Fatalf("first=%+v", first)
	}
	replay, err := repo.FulfillExternalOrder(ctx, input)
	if err != nil || !reflect.DeepEqual(first, replay) {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}

	input.ExternalOrderNo = "sub-002"
	second, err := repo.FulfillExternalOrder(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if second.SubscriptionStartAt == nil || !second.SubscriptionStartAt.Equal(*first.SubscriptionEndAt) {
		t.Fatalf("renewal not queued: first=%+v second=%+v", first, second)
	}
	rows, err := repo.ListSubscriptionEntitlementsByUserIDs(ctx, []uint{user.ID}, time.Now())
	if err != nil || len(rows) != 2 || rows[0].AutoRenew || rows[1].AutoRenew {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	if rows[0].ID != first.SubscriptionID || rows[1].ID != second.SubscriptionID {
		t.Fatalf("subscription IDs: %+v", rows)
	}
	priceLow := externalTestPrice(t, db, "basic", 10)
	input.ExternalOrderNo, input.PriceID = "sub-003", priceLow.ID
	third, err := repo.FulfillExternalOrder(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if third.SubscriptionStartAt == nil || third.SubscriptionStartAt.Before(*second.SubscriptionEndAt) {
		t.Fatalf("lower tier replaced paid subscription: %+v", third)
	}
}

func TestExternalUserResolveUsesVerifiedIdentityLink(t *testing.T) {
	db := openExternalBillingTestDB(t, "period")
	user := externalTestUser(t, db, "sso-user", models.UserStatusActive)
	provider := models.AuthIdentityProvider{PublicID: "steady-provider", Slug: "steadyllm", Type: "oauth2"}
	createExternalFixture(t, db, &provider)
	link := models.UserIdentity{UserID: user.ID, ProviderID: provider.ID, ProviderSubject: "10086", ProviderType: "oauth2", LinkedAt: time.Now()}
	createExternalFixture(t, db, &link)
	repo := NewRepo(db)
	ctx := context.Background()
	result, err := repo.ResolveIntegrationUser(ctx, "steadyllm", "10086")
	if err != nil || result.UserID != user.ID {
		t.Fatalf("resolve=%+v err=%v", result, err)
	}
	if _, err := repo.ResolveIntegrationUser(ctx, "other", "10086"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("wrong provider: %v", err)
	}
	if err := db.Delete(&link).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ResolveIntegrationUser(ctx, "steadyllm", "10086"); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("removed link: %v", err)
	}
}

func TestExternalTopupConcurrentSQLiteOrders(t *testing.T) {
	db := openExternalBillingTestDB(t, "usage")
	user := externalTestUser(t, db, "concurrent-user", models.UserStatusActive)
	assertExternalTopupConcurrency(t, NewRepo(db), user.ID, "sqlite-concurrent")
}

func TestExternalOrderRejectsUnlinkedIdentity(t *testing.T) {
	assertExternalOrderRejectsUnlinkedIdentity(t, openExternalBillingTestDB(t, "period"))
}

func assertExternalOrderRejectsUnlinkedIdentity(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	repo := NewRepo(db)
	owner := externalTestUser(t, db, "binding-owner", models.UserStatusActive)
	other := externalTestUser(t, db, "binding-replacement", models.UserStatusActive)
	provider := models.AuthIdentityProvider{PublicID: "guarded-provider", Slug: "guarded-provider"}
	createExternalFixture(t, db, &provider)
	link := models.UserIdentity{UserID: owner.ID, ProviderID: provider.ID, ProviderSubject: "10086", LinkedAt: time.Now()}
	createExternalFixture(t, db, &link)
	paid := domain.ExternalOrderInput{
		ExternalOrderNo: "guarded-paid", Kind: domain.ExternalOrderTopup, UserID: owner.ID, CreditNanousd: 100,
		IdentityProvider: provider.Slug, IdentitySubject: link.ProviderSubject,
	}
	fulfillment := db.Begin()
	if fulfillment.Error != nil {
		t.Fatal(fulfillment.Error)
	}
	defer fulfillment.Rollback()
	first, err := NewRepo(fulfillment).FulfillExternalOrder(ctx, paid)
	if err != nil {
		t.Fatal(err)
	}
	if db.Dialector.Name() == "postgres" {
		// An unlink needs an exclusive lock. Check it from a second connection
		// without depending on goroutine scheduling or a fixed sleep.
		err := db.Exec("SELECT id FROM identity_user_links WHERE id = ? FOR UPDATE NOWAIT", link.ID).Error
		var lockErr *pgconn.PgError
		if !errors.As(err, &lockErr) || lockErr.Code != "55P03" {
			t.Fatalf("the fulfillment transaction must block unlink until commit: %v", err)
		}
	}
	if err := fulfillment.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Unscoped().Delete(&link).Error; err != nil {
		t.Fatal(err)
	}
	price := externalTestPrice(t, db, "guarded-plan", 10)
	unlinked := paid
	unlinked.ExternalOrderNo = "guarded-unlinked-topup"
	unlinkedSubscription := domain.ExternalOrderInput{
		ExternalOrderNo: "guarded-rebound-sub", Kind: domain.ExternalOrderSubscription, UserID: owner.ID,
		PriceID: price.ID, Cycles: 1, IdentityProvider: provider.Slug, IdentitySubject: link.ProviderSubject,
	}
	if _, err := repo.FulfillExternalOrder(ctx, unlinked); !errors.Is(err, repository.ErrExternalIdentityChanged) {
		t.Fatalf("unlinked topup: %v", err)
	}
	createExternalFixture(t, db, &models.UserIdentity{
		UserID: other.ID, ProviderID: provider.ID, ProviderSubject: link.ProviderSubject, LinkedAt: time.Now(),
	})
	if _, err := repo.FulfillExternalOrder(ctx, unlinkedSubscription); !errors.Is(err, repository.ErrExternalIdentityChanged) {
		t.Fatalf("rebound subscription: %v", err)
	}
	for _, rejected := range []domain.ExternalOrderInput{unlinked, unlinkedSubscription} {
		if _, err := repo.GetExternalOrder(ctx, rejected.ExternalOrderNo); !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("rejected order has a receipt: %v", err)
		}
	}
	replayed, err := repo.FulfillExternalOrder(ctx, paid)
	if err != nil || !reflect.DeepEqual(first, replayed) {
		t.Fatalf("existing receipt must replay after unlink: %+v %v", replayed, err)
	}
}

func assertExternalTopupConcurrency(t *testing.T, repo *Repo, userID uint, prefix string) {
	t.Helper()
	const orders = 8
	ctx := context.Background()
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, orders*2)
	for i := 0; i < orders; i++ {
		input := domain.ExternalOrderInput{ExternalOrderNo: fmt.Sprintf("%s-%d", prefix, i), Kind: domain.ExternalOrderTopup, UserID: userID, CreditNanousd: 100}
		for j := 0; j < 2; j++ {
			wg.Add(1)
			go func(in domain.ExternalOrderInput) {
				defer wg.Done()
				<-start
				_, err := repo.FulfillExternalOrder(ctx, in)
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
	account, err := repo.GetOrCreateBillingAccount(ctx, userID)
	if err != nil || account.BalanceNanousd != orders*100 {
		t.Fatalf("account=%+v err=%v", account, err)
	}
	var count int64
	if err := repo.db.Model(&models.BalanceTransaction{}).Where("user_id = ? AND ref_type = ?", userID, "external_order").Count(&count).Error; err != nil || count != orders {
		t.Fatalf("ledger count=%d err=%v", count, err)
	}
}
