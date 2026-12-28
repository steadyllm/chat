package billing

import (
	"context"
	"encoding/json"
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
	if _, err := r.RaiseUsageBalanceReservation(ctx, 1, "one", 61, 61); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("expected raise rejection, got %v", err)
	}
	if err := r.ReleaseUsageBalanceReservation(ctx, 1, "two"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RaiseUsageBalanceReservation(ctx, 1, "one", 80, 80); err != nil {
		t.Fatal(err)
	}
	ledger := &domainbilling.UsageLedger{UserID: 1, RefNo: "one", BillingAt: now, UsageDate: now, BilledNanousd: 70}
	if err := r.SettlePeriodUsage(ctx, ledger, start, end, 1000, first, domainbilling.QuotaPolicy{}); err != nil {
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
	if err := r.SettlePeriodUsage(ctx, ledger, start, end, 100, res, domainbilling.QuotaPolicy{}); err != nil {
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

func TestFreeQuotaCapsReportedCostAndPreservesWallet(t *testing.T) {
	for _, tc := range []struct {
		name             string
		week, hour, want int64
	}{
		{"month", 0, 0, 747_643_300},
		{"week", 700_000_000, 900_000_000, 447_643_300},
		{"hour", 800_000_000, 500_000_000, 247_643_300},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := openBillingSQLiteTestDB(t)
			repo := NewRepo(db)
			now := time.Now().Truncate(time.Microsecond)
			start, end := now.Add(-time.Hour), now.Add(time.Hour)
			const wallet = 3_000_000_000
			if err := db.Create(&models.BillingAccount{UserID: 99, BalanceNanousd: wallet}).Error; err != nil {
				t.Fatal(err)
			}
			earlier := now.Add(-time.Minute)
			if err := db.Create(&models.UsageLedger{UserID: 99, BillingAt: earlier, UsageDate: earlier, BilledNanousd: 252_356_700}).Error; err != nil {
				t.Fatal(err)
			}
			policy := domainbilling.QuotaPolicy{WeeklyLimitNanousd: tc.week, HourlyLimitNanousd: tc.hour, WeeklyWindowMode: "rolling", HourlyWindowMode: "rolling"}
			raw, err := policy.Encode()
			if err != nil {
				t.Fatal(err)
			}
			request := domainbilling.UsageBalanceReservationRequest{FreePlan: true, UserID: 99, RefNo: "first", Mode: "period", PeriodStartAt: &start, PeriodEndAt: &end, PeriodCreditNanousd: 1_000_000_000, QuotaPolicyJSON: raw, RequestedNanousd: 1}
			res, err := repo.ReserveUsageBalance(ctx, request)
			if err != nil || res.BalanceNanousd != 0 || res.PeriodCreditNanousd != tc.want {
				t.Fatalf("reservation %+v, %v", res, err)
			}
			request.RefNo = "second"
			if _, err = repo.ReserveUsageBalance(ctx, request); !errors.Is(err, repository.ErrUsageReservationLimitExceeded) {
				t.Fatalf("second in flight: %v", err)
			}
			if _, err = repo.RaiseUsageBalanceReservation(ctx, 99, "first", tc.want+1, tc.want+1); !errors.Is(err, repository.ErrQuotaExceeded) {
				t.Fatalf("raise: %v", err)
			}
			const original = 6_416_056_800
			// Settlement must trust the database row even on a retry with a stale in-memory snapshot.
			res.PeriodCreditNanousd = 1
			for range 2 {
				usage := &domainbilling.UsageLedger{UserID: 99, RefNo: "first", BillingAt: now, UsageDate: now, BilledNanousd: original, InputTokens: 312925, PricingSnapshotJSON: `{"upstream_usage":{"prompt_tokens":317021}}`}
				if err = repo.SettlePeriodUsage(ctx, usage, start, end, 1_000_000_000, res, domainbilling.QuotaPolicy{}); err != nil {
					t.Fatal(err)
				}
				if usage.BilledNanousd != tc.want || usage.BalanceAfterNanousd == nil || *usage.BalanceAfterNanousd != wallet {
					t.Fatalf("incorrect charge: %+v", usage)
				}
				var snapshot struct {
					Original int64 `json:"period_original_charge_nanousd"`
					Capped   int64 `json:"period_capped_nanousd"`
					Upstream struct {
						Prompt int64 `json:"prompt_tokens"`
					} `json:"upstream_usage"`
				}
				if err = json.Unmarshal([]byte(usage.PricingSnapshotJSON), &snapshot); err != nil || snapshot.Original != original || snapshot.Capped != original-tc.want || snapshot.Upstream.Prompt != 317021 {
					t.Fatalf("audit: %+v, %v", snapshot, err)
				}
			}
			if _, err = repo.ReserveUsageBalance(ctx, request); !errors.Is(err, repository.ErrQuotaExceeded) {
				t.Fatalf("after exhaustion: %v", err)
			}
			total, err := repo.SumBillableNanousd(ctx, 99, start, end)
			if err != nil || total != tc.want+252_356_700 {
				t.Fatalf("settled amount %d, %v", total, err)
			}
			var count int64
			if err = db.Model(&models.BalanceTransaction{}).Where("user_id = ?", 99).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("wallet transactions %d, %v", count, err)
			}
		})
	}
}

func TestPeriodZeroCreditAndUnreservedSettlement(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	repo := NewRepo(db)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	if err := db.Create(&models.BillingAccount{UserID: 2, BalanceNanousd: 500}).Error; err != nil {
		t.Fatal(err)
	}
	policy := domainbilling.QuotaPolicy{HourlyLimitNanousd: 100, HourlyWindowMode: "first_use"}
	raw, err := policy.Encode()
	if err != nil {
		t.Fatal(err)
	}
	req := domainbilling.UsageBalanceReservationRequest{UserID: 2, RefNo: "blocked", Mode: "period", PeriodStartAt: &start, PeriodEndAt: &end, QuotaPolicyJSON: raw}
	if _, err = repo.ReserveUsageBalance(ctx, req); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("zero limit: %v", err)
	}
	usage := &domainbilling.UsageLedger{UserID: 2, RefNo: "service", BillingAt: now, UsageDate: now, BilledNanousd: 900}
	if err = repo.SettlePeriodUsage(ctx, usage, start, end, 1000, nil, policy); err != nil {
		t.Fatal(err)
	}
	if usage.BilledNanousd != 100 || usage.BalanceAfterNanousd == nil || *usage.BalanceAfterNanousd != 500 {
		t.Fatalf("unexpected unreserved charge: %+v", usage)
	}
	req.PeriodCreditNanousd = 1000
	if _, err = repo.ReserveUsageBalance(ctx, req); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("unreserved usage failed to start the first-use window: %v", err)
	}
}

func TestPaidLateSettlementRespectsIntermediateRollingPeak(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	repo := NewRepo(db)
	ctx := t.Context()
	now := time.Now().Truncate(time.Microsecond)
	start, end := now.Add(-24*time.Hour), now.Add(time.Hour)
	// Within the original one-hour window: 70 before authorization, 15
	// after it. Only the latter is still in the live window at settlement.
	at := now.Add(-30 * time.Minute)
	if err := db.Create(&models.BillingAccount{UserID: 2, BalanceNanousd: -500}).Error; err != nil {
		t.Fatal(err)
	}
	for i, amount := range []int64{70, 15} {
		when := now.Add([]time.Duration{-70 * time.Minute, -20 * time.Minute}[i])
		if err := db.Create(&models.UsageLedger{UserID: 2, BillingAt: when, UsageDate: when, BilledNanousd: amount}).Error; err != nil {
			t.Fatal(err)
		}
	}
	row := models.UsageReservation{
		BaseModel: models.BaseModel{CreatedAt: at}, UserID: 2, RefNo: "long", Mode: "period",
		PeriodCreditNanousd: 6, PeriodLimitNanousd: 1000, PeriodStartAt: &start, PeriodEndAt: &end,
		QuotaPolicyJSON: `{"MonthlyHardLimit":false,"HourlyLimitNanousd":100,"WindowHours":1}`,
		Status:          domainbilling.UsageReservationStatusActive, ExpiresAt: end,
	}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.RaiseUsageBalanceReservation(ctx, 2, row.RefNo, 16, 16); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("raise toward credit released after admission: %v", err)
	}
	res := toDomainUsageReservation(row)
	usage := &domainbilling.UsageLedger{UserID: 2, RefNo: row.RefNo, BillingAt: at, UsageDate: at, BilledNanousd: 900}
	if err := repo.SettlePeriodUsage(ctx, usage, start, end, 1000, &res, domainbilling.QuotaPolicy{}); err != nil {
		t.Fatal(err)
	}
	if usage.BilledNanousd != 15 || usage.BalanceAfterNanousd == nil || *usage.BalanceAfterNanousd != -500 {
		t.Fatalf("unexpected settlement: %+v", usage)
	}
	// The historical debt remains untouched and cannot consume subscription credit.
	req := domainbilling.UsageBalanceReservationRequest{UserID: 2, RefNo: "next", Mode: "period", PeriodStartAt: &start, PeriodEndAt: &end, PeriodCreditNanousd: 1000, QuotaPolicyJSON: row.QuotaPolicyJSON}
	next, err := repo.ReserveUsageBalance(ctx, req)
	if err != nil || next.PeriodCreditNanousd != 14 || next.BalanceNanousd != 0 {
		t.Fatalf("fresh budget %+v, %v", next, err)
	}
}
