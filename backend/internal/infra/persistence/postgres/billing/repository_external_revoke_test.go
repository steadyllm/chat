package billing

import (
	"context"
	"testing"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	"gorm.io/gorm"
)

func activePlanTime(t *testing.T, db *gorm.DB, userID uint, planID uint) time.Duration {
	t.Helper()
	var rows []models.Subscription
	now := time.Now().UTC()
	if err := db.Where("user_id = ? AND plan_id = ? AND status = ? AND current_period_end_at > ?", userID, planID, "active", now).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	var total time.Duration
	for _, row := range rows {
		start := row.CurrentPeriodStartAt
		if start.Before(now) {
			start = now
		}
		total += row.CurrentPeriodEndAt.Sub(start)
	}
	return total
}

func roughlyDays(d time.Duration, days int) bool {
	diff := d - time.Duration(days)*24*time.Hour
	return diff > -time.Minute && diff < time.Minute
}

func TestRevokeExternalTopupDebitsOnce(t *testing.T) {
	db := openExternalBillingTestDB(t, "usage")
	user := externalTestUser(t, db, "refund-topup", models.UserStatusActive)
	repo := NewRepo(db)
	ctx := context.Background()
	for _, order := range []domain.ExternalOrderInput{
		{ExternalOrderNo: "apple:1", Kind: domain.ExternalOrderTopup, UserID: user.ID, CreditNanousd: 200},
		{ExternalOrderNo: "apple:2", Kind: domain.ExternalOrderTopup, UserID: user.ID, CreditNanousd: 50},
	} {
		if _, err := repo.FulfillExternalOrder(ctx, order); err != nil {
			t.Fatal(err)
		}
	}
	first, err := repo.RevokeExternalOrder(ctx, "apple:1")
	if err != nil || first.RevokedCreditNanousd != 200 || first.AlreadyRevoked {
		t.Fatalf("revoke: %+v %v", first, err)
	}
	again, err := repo.RevokeExternalOrder(ctx, "apple:1")
	if err != nil || !again.AlreadyRevoked || again.RevokedCreditNanousd != 200 {
		t.Fatalf("again: %+v %v", again, err)
	}
	var account models.BillingAccount
	if err := db.Where("user_id = ?", user.ID).First(&account).Error; err != nil || account.BalanceNanousd != 50 {
		t.Fatalf("balance %d %v", account.BalanceNanousd, err)
	}
	var entries int64
	db.Model(&models.BalanceTransaction{}).Where("user_id = ? AND type = ?", user.ID, domain.BalanceTransactionTypeExternalRefund).Count(&entries)
	if entries != 1 {
		t.Fatalf("refund entries %d", entries)
	}
	// Credit already spent leaves the balance owing.
	if err := db.Model(&account).Update("balance_nanousd", 10).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.RevokeExternalOrder(ctx, "apple:2"); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("user_id = ?", user.ID).First(&account).Error; err != nil || account.BalanceNanousd != -40 {
		t.Fatalf("owing balance %d %v", account.BalanceNanousd, err)
	}
	if _, err := repo.RevokeExternalOrder(ctx, "missing"); err == nil {
		t.Fatal("unknown order revoked")
	}
}

func TestRevokeExternalSubscriptionRemovesUnusedTime(t *testing.T) {
	db := openExternalBillingTestDB(t, "period")
	user := externalTestUser(t, db, "refund-sub", models.UserStatusActive)
	pro := externalTestPrice(t, db, "pro", 20)
	basic := externalTestPrice(t, db, "basic", 10)
	repo := NewRepo(db)
	ctx := context.Background()
	orders := []domain.ExternalOrderInput{
		{ExternalOrderNo: "apple:10", Kind: domain.ExternalOrderSubscription, UserID: user.ID, PriceID: pro.ID, DurationDays: 30},
		{ExternalOrderNo: "apple:11", Kind: domain.ExternalOrderSubscription, UserID: user.ID, PriceID: pro.ID, DurationDays: 30},
		{ExternalOrderNo: "center:1", Kind: domain.ExternalOrderSubscription, UserID: user.ID, PriceID: basic.ID, DurationDays: 10},
	}
	for _, order := range orders {
		if _, err := repo.FulfillExternalOrder(ctx, order); err != nil {
			t.Fatal(err)
		}
	}
	if got := activePlanTime(t, db, user.ID, pro.PlanID); !roughlyDays(got, 60) {
		t.Fatalf("pro time before %v", got)
	}
	revoked, err := repo.RevokeExternalOrder(ctx, "apple:10")
	if err != nil || revoked.RevokedDurationSeconds < 29*86400 {
		t.Fatalf("revoke: %+v %v", revoked, err)
	}
	if got := activePlanTime(t, db, user.ID, pro.PlanID); !roughlyDays(got, 30) {
		t.Fatalf("pro time after one refund %v", got)
	}
	if got := activePlanTime(t, db, user.ID, basic.PlanID); !roughlyDays(got, 10) {
		t.Fatalf("basic time changed %v", got)
	}
	if _, err = repo.RevokeExternalOrder(ctx, "apple:11"); err != nil {
		t.Fatal(err)
	}
	if got := activePlanTime(t, db, user.ID, pro.PlanID); got > time.Minute {
		t.Fatalf("pro time after both refunds %v", got)
	}
	if got := activePlanTime(t, db, user.ID, basic.PlanID); !roughlyDays(got, 10) {
		t.Fatalf("basic time after refunds %v", got)
	}
}

func TestSupersedeExternalOrdersOnPlanChange(t *testing.T) {
	db := openExternalBillingTestDB(t, "period")
	user := externalTestUser(t, db, "upgrade", models.UserStatusActive)
	pro := externalTestPrice(t, db, "pro", 20)
	maxPrice := externalTestPrice(t, db, "max", 30)
	repo := NewRepo(db)
	ctx := context.Background()
	for _, order := range []domain.ExternalOrderInput{
		{ExternalOrderNo: "apple:20", Kind: domain.ExternalOrderSubscription, UserID: user.ID, PriceID: pro.ID, DurationDays: 30, SourceKey: "apple-original:20"},
		{ExternalOrderNo: "apple:21", Kind: domain.ExternalOrderSubscription, UserID: user.ID, PriceID: maxPrice.ID, DurationDays: 30, SourceKey: "apple-original:20"},
	} {
		if _, err := repo.FulfillExternalOrder(ctx, order); err != nil {
			t.Fatal(err)
		}
	}
	revocations, err := repo.SupersedeExternalOrders(ctx, "apple-original:20", maxPrice.ID, "apple:21")
	if err != nil || len(revocations) != 1 || revocations[0].ExternalOrderNo != "apple:20" {
		t.Fatalf("supersede: %+v %v", revocations, err)
	}
	if got := activePlanTime(t, db, user.ID, pro.PlanID); got > time.Minute {
		t.Fatalf("old plan kept %v", got)
	}
	if got := activePlanTime(t, db, user.ID, maxPrice.PlanID); !roughlyDays(got, 30) {
		t.Fatalf("new plan %v", got)
	}
	// Nothing left to supersede the second time.
	if again, err := repo.SupersedeExternalOrders(ctx, "apple-original:20", maxPrice.ID, "apple:21"); err != nil || len(again) != 0 {
		t.Fatalf("again: %+v %v", again, err)
	}
}
