package billing

import (
	"context"
	"errors"
	"testing"
	"time"

	domainbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
)

func TestMultiWindowQuotaReservationAndWallet(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	r := NewRepo(db)
	ctx := context.Background()
	now := time.Now()
	start, end := now.Add(-24*time.Hour), now.Add(24*time.Hour)
	if err := db.Create(&models.BillingAccount{UserID: 1, BalanceNanousd: 10000}).Error; err != nil {
		t.Fatal(err)
	}
	policy := domainbilling.QuotaPolicy{WeeklyLimitNanousd: 500, HourlyLimitNanousd: 100, WindowHours: 5, WeeklyWindowMode: "rolling", HourlyWindowMode: "rolling"}
	raw, err := policy.Encode()
	if err != nil {
		t.Fatal(err)
	}
	request := domainbilling.UsageBalanceReservationRequest{UserID: 1, RefNo: "one", Mode: "period", RequestedNanousd: 60, PeriodStartAt: &start, PeriodEndAt: &end, PeriodCreditNanousd: 1000, QuotaPolicyJSON: raw}
	first, err := r.ReserveUsageBalance(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	request.RefNo = "two"
	request.RequestedNanousd = 41
	if _, err := r.ReserveUsageBalance(ctx, request); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("expected quota rejection despite wallet, got %v", err)
	}
	request.RequestedNanousd = 40
	if _, err := r.ReserveUsageBalance(ctx, request); err != nil {
		t.Fatal(err)
	}
	if err := r.RaiseUsageBalanceReservation(ctx, 1, "one", 61); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("expected raise rejection, got %v", err)
	}
	if err := r.ReleaseUsageBalanceReservation(ctx, 1, "two"); err != nil {
		t.Fatal(err)
	}
	if err := r.RaiseUsageBalanceReservation(ctx, 1, "one", 80); err != nil {
		t.Fatal(err)
	}
	ledger := &domainbilling.UsageLedger{UserID: 1, RefNo: "one", BillingAt: now, UsageDate: now, BilledNanousd: 70}
	if err := r.AddPeriodUsageAndSettleOverage(ctx, ledger, start, end, 1000, first); err != nil {
		t.Fatal(err)
	}
	windows, err := r.QuotaUsage(ctx, 1, policy, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 2 || windows[1].UsedNanousd != 70 || windows[1].ReservedNanousd != 0 || windows[1].NextRestoreAt == nil {
		t.Fatalf("unexpected windows: %#v", windows)
	}
	request.RefNo = "three"
	request.RequestedNanousd = 31
	if _, err := r.ReserveUsageBalance(ctx, request); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("expected settled usage to count: %v", err)
	}
	request.RequestedNanousd = 30
	if _, err := r.ReserveUsageBalance(ctx, request); err != nil {
		t.Fatal(err)
	}
	if err := r.ReleaseUsageBalanceReservation(ctx, 1, "three"); err != nil {
		t.Fatal(err)
	}
	windows, err = r.QuotaUsage(ctx, 1, policy, now.Add(6*time.Hour))
	if err != nil || windows[1].UsedNanousd != 0 || windows[0].UsedNanousd != 70 {
		t.Fatalf("rolling recovery: %#v %v", windows, err)
	}
}

func TestFirstUseQuotaPersistsAnchor(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	r := NewRepo(db)
	ctx := context.Background()
	now := time.Now()
	start, end := now.Add(-time.Hour), now.Add(48*time.Hour)
	policy := domainbilling.QuotaPolicy{HourlyLimitNanousd: 100, WindowHours: 5, HourlyWindowMode: "first_use"}
	raw, _ := policy.Encode()
	request := domainbilling.UsageBalanceReservationRequest{UserID: 2, RefNo: "anchor", Mode: "period", RequestedNanousd: 40, PeriodStartAt: &start, PeriodEndAt: &end, PeriodCreditNanousd: 1000, QuotaPolicyJSON: raw}
	if _, err := r.ReserveUsageBalance(ctx, request); err != nil {
		t.Fatal(err)
	}
	var account models.BillingAccount
	if err := db.Where("user_id = ?", 2).First(&account).Error; err != nil || account.QuotaHourAnchorAt == nil {
		t.Fatalf("missing anchor: %v", err)
	}
	anchor := *account.QuotaHourAnchorAt
	if err := r.ReleaseUsageBalanceReservation(ctx, 2, "anchor"); err != nil {
		t.Fatal(err)
	}
	request.RefNo = "again"
	if _, err := r.ReserveUsageBalance(ctx, request); err != nil {
		t.Fatal(err)
	}
	windows, err := r.QuotaUsage(ctx, 2, policy, time.Now())
	if err != nil || len(windows) != 1 || !windows[0].StartAt.Equal(anchor) || windows[0].NextRestoreAt == nil || !windows[0].NextRestoreAt.Equal(anchor.Add(5*time.Hour)) {
		t.Fatalf("anchor changed: %#v %v", windows, err)
	}
}

func TestHardMonthlyQuotaDoesNotChargeWallet(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	r := NewRepo(db)
	ctx := context.Background()
	now := time.Now()
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	if err := db.Create(&models.BillingAccount{UserID: 3, BalanceNanousd: 500}).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := (domainbilling.QuotaPolicy{MonthlyHardLimit: true}).Encode()
	request := domainbilling.UsageBalanceReservationRequest{UserID: 3, RefNo: "month", Mode: "period", RequestedNanousd: 101, PeriodStartAt: &start, PeriodEndAt: &end, PeriodCreditNanousd: 100, QuotaPolicyJSON: raw}
	if _, err := r.ReserveUsageBalance(ctx, request); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("expected month rejection: %v", err)
	}
	request.RequestedNanousd = 100
	res, err := r.ReserveUsageBalance(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate provider usage higher than its estimate: audit all of it, but never silently charge wallet.
	ledger := &domainbilling.UsageLedger{UserID: 3, RefNo: "month", BillingAt: now, UsageDate: now, BilledNanousd: 120}
	if err := r.AddPeriodUsageAndSettleOverage(ctx, ledger, start, end, 100, res); err != nil {
		t.Fatal(err)
	}
	account, err := r.GetOrCreateBillingAccount(ctx, 3)
	if err != nil || account.BalanceNanousd != 500 {
		t.Fatalf("wallet charged: %#v %v", account, err)
	}
	request.RefNo = "later"
	request.RequestedNanousd = 1
	if _, err := r.ReserveUsageBalance(ctx, request); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("expected exhaustion: %v", err)
	}
}
