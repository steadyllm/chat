package billing

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	domainbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func walletRequest(t *testing.T, userID uint, ref string, credit, requested int64, policy domainbilling.QuotaPolicy) domainbilling.UsageBalanceReservationRequest {
	t.Helper()
	raw, err := policy.Encode()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	start, end := now.Add(-time.Hour), now.Add(time.Hour)
	return domainbilling.UsageBalanceReservationRequest{
		UserID: userID, RefNo: ref, Mode: "period", RequestedNanousd: requested,
		PeriodStartAt: &start, PeriodEndAt: &end, PeriodCreditNanousd: credit, QuotaPolicyJSON: raw,
	}
}

func settleWalletUsage(t *testing.T, repo *Repo, res *domainbilling.UsageBalanceReservation, cost int64) *domainbilling.UsageLedger {
	t.Helper()
	usage := &domainbilling.UsageLedger{UserID: res.UserID, RefNo: res.RefNo, BillingAt: res.CreatedAt, UsageDate: res.CreatedAt, BilledNanousd: cost}
	if err := repo.SettlePeriodUsage(t.Context(), usage, *res.PeriodStartAt, *res.PeriodEndAt, res.PeriodLimitNanousd, res, domainbilling.QuotaPolicy{}); err != nil {
		t.Fatal(err)
	}
	return usage
}

func walletBalance(t *testing.T, repo *Repo, userID uint) int64 {
	t.Helper()
	account, err := repo.GetOrCreateBillingAccount(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return account.BalanceNanousd
}

func setOverdraftLimit(t *testing.T, db *gorm.DB, nanousd int64) {
	t.Helper()
	value := strconv.FormatFloat(float64(nanousd)/1e9, 'f', -1, 64)
	setting := models.SystemSetting{Namespace: "billing", Key: "overdraft_limit_usd"}
	if err := db.Where(&setting).Assign(models.SystemSetting{Value: value}).FirstOrCreate(&setting).Error; err != nil {
		t.Fatal(err)
	}
}

func TestWalletPaysAfterQuotaAndStopsAtOverdraftLimit(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	setOverdraftLimit(t, db, 100)
	repo := NewRepo(db)
	if err := db.Create(&models.BillingAccount{UserID: 3, BalanceNanousd: 500}).Error; err != nil {
		t.Fatal(err)
	}

	// Within quota the wallet is untouched.
	res, err := repo.ReserveUsageBalance(t.Context(), walletRequest(t, 3, "covered", 100, 10, domainbilling.QuotaPolicy{}))
	if err != nil || res.PeriodCreditNanousd != 20 || res.BalanceNanousd != 100 {
		t.Fatalf("reservation %+v, %v", res, err)
	}
	if usage := settleWalletUsage(t, repo, res, 80); usage.BilledNanousd != 80 || usage.BalanceChargedNanousd != 0 || walletBalance(t, repo, 3) != 500 {
		t.Fatalf("credit must be used first: %+v", usage)
	}

	// The call that crosses the limit is split between both.
	res, err = repo.ReserveUsageBalance(t.Context(), walletRequest(t, 3, "crossing", 100, 60, domainbilling.QuotaPolicy{}))
	if err != nil || res.PeriodCreditNanousd != 20 || res.BalanceNanousd != 100 {
		t.Fatalf("split reservation %+v, %v", res, err)
	}
	for range 2 { // a retried settlement must not charge twice
		usage := settleWalletUsage(t, repo, res, 70)
		if usage.BilledNanousd != 70 || usage.BalanceChargedNanousd != 50 || usage.BalanceAfterNanousd == nil || *usage.BalanceAfterNanousd != 450 {
			t.Fatalf("split settlement %+v", usage)
		}
	}

	// A provider reporting far more than reserved takes the wallet to the limit, no further.
	res, err = repo.ReserveUsageBalance(t.Context(), walletRequest(t, 3, "oversized", 100, 10, domainbilling.QuotaPolicy{}))
	if err != nil || res.PeriodCreditNanousd != 0 || res.BalanceNanousd != 90 {
		t.Fatalf("wallet reservation %+v, %v", res, err)
	}
	if usage := settleWalletUsage(t, repo, res, 1_000_000); usage.BilledNanousd != 550 || usage.BalanceChargedNanousd != 550 || usage.OverdraftNanousd != 100 || usage.UncollectedNanousd != 999450 || !strings.Contains(usage.PricingSnapshotJSON, `"period_capped_nanousd":999450`) {
		t.Fatalf("oversized settlement %+v", usage)
	}
	if got := walletBalance(t, repo, 3); got != -100 {
		t.Fatalf("balance %d, want -100", got)
	}
	if _, err = repo.ReserveUsageBalance(t.Context(), walletRequest(t, 3, "empty", 100, 1, domainbilling.QuotaPolicy{})); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("both exhausted: %v", err)
	}
	var entries []models.BalanceTransaction
	if err = db.Where("user_id = ?", 3).Order("id").Find(&entries).Error; err != nil || len(entries) != 2 || entries[0].AmountNanousd != -50 || entries[1].AmountNanousd != -550 || entries[1].BalanceAfterNanousd != -100 {
		t.Fatalf("wallet entries %+v, %v", entries, err)
	}
}

// The default limit applies without any setting, and one small overage is
// recorded as debt that the next top-up repays.
func TestSmallOverageBecomesNegativeBalance(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	repo := NewRepo(db)
	const cent = int64(10_000_000)
	if err := db.Create(&models.BillingAccount{UserID: 8, BalanceNanousd: 3 * cent}).Error; err != nil {
		t.Fatal(err)
	}
	res, err := repo.ReserveUsageBalance(t.Context(), walletRequest(t, 8, "small", 0, cent, domainbilling.QuotaPolicy{}))
	if err != nil {
		t.Fatal(err)
	}
	usage := settleWalletUsage(t, repo, res, 5*cent)
	if usage.BilledNanousd != 5*cent || usage.OverdraftNanousd != 2*cent || usage.UncollectedNanousd != 0 || walletBalance(t, repo, 8) != -2*cent {
		t.Fatalf("settlement %+v", usage)
	}
	if _, err = repo.ReserveUsageBalance(t.Context(), walletRequest(t, 8, "in-debt", 0, 1, domainbilling.QuotaPolicy{})); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("a wallet in debt must not fund new calls: %v", err)
	}
	stats, err := repo.GetUsageStatistics(t.Context(), repository.UsageStatisticsFilter{
		StartDate: time.Now().AddDate(0, 0, -1), EndDateExclusive: time.Now().AddDate(0, 0, 1), Granularity: "day",
	})
	overage := stats.Overage
	if err != nil || overage.CallCount != 1 || overage.OverdraftNanousd != 2*cent || overage.MaxNanousd != 2*cent || overage.UncollectedNanousd != 0 ||
		overage.NegativeBalanceUsers != 1 || overage.NegativeBalanceNanousd != 2*cent ||
		len(overage.Users) != 1 || overage.Users[0].UserID != 8 || overage.Users[0].OverdraftNanousd != 2*cent || overage.Users[0].BalanceNanousd != -2*cent {
		t.Fatalf("overage statistics %+v, %v", overage, err)
	}
	logs, total, err := repo.ListUsageLogs(t.Context(), repository.UsageLogListFilter{BillingMode: "overage"}, 0, 10)
	if err != nil || total != 1 || logs[0].OverdraftNanousd != 2*cent {
		t.Fatalf("overage logs %+v, %d, %v", logs, total, err)
	}
}

// An overage must not spend balance that another running call has reserved.
func TestOverdraftLeavesOtherReservationsCollectable(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	setOverdraftLimit(t, db, 10)
	repo := NewRepo(db)
	if err := db.Create(&models.BillingAccount{UserID: 9, BalanceNanousd: 500}).Error; err != nil {
		t.Fatal(err)
	}
	first, err := repo.ReserveUsageBalance(t.Context(), walletRequest(t, 9, "first", 0, 1, domainbilling.QuotaPolicy{}))
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.ReserveUsageBalance(t.Context(), walletRequest(t, 9, "second", 0, 1, domainbilling.QuotaPolicy{}))
	if err != nil {
		t.Fatal(err)
	}
	if usage := settleWalletUsage(t, repo, first, 9000); usage.BilledNanousd != 510-second.BalanceNanousd {
		t.Fatalf("first settlement %+v", usage)
	}
	if usage := settleWalletUsage(t, repo, second, second.BalanceNanousd); usage.UncollectedNanousd != 0 || walletBalance(t, repo, 9) != -10 {
		t.Fatalf("second settlement %+v", usage)
	}
}

func TestWalletUsageDoesNotConsumeQuotaWindows(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	repo := NewRepo(db)
	if err := db.Create(&models.BillingAccount{UserID: 4, BalanceNanousd: 1000}).Error; err != nil {
		t.Fatal(err)
	}
	policy := domainbilling.QuotaPolicy{HourlyLimitNanousd: 100, WindowHours: 5, HourlyWindowMode: "rolling"}
	res, err := repo.ReserveUsageBalance(t.Context(), walletRequest(t, 4, "one", 1000, 100, policy))
	if err != nil {
		t.Fatal(err)
	}
	if usage := settleWalletUsage(t, repo, res, 400); usage.BalanceChargedNanousd != 300 {
		t.Fatalf("settlement %+v", usage)
	}
	// A wallet hold must not show up as reserved subscription credit either.
	if res, err = repo.ReserveUsageBalance(t.Context(), walletRequest(t, 4, "two", 1000, 50, policy)); err != nil || res.PeriodCreditNanousd != 0 || res.BalanceNanousd != 140 {
		t.Fatalf("wallet-only hold %+v, %v", res, err)
	}
	windows, err := repo.QuotaUsage(t.Context(), 4, policy, time.Now())
	if err != nil || len(windows) != 1 || windows[0].UsedNanousd != 100 || windows[0].ReservedNanousd != 0 {
		t.Fatalf("windows %+v, %v", windows, err)
	}
	if used, err := repo.SumBillableNanousd(t.Context(), 4, *res.PeriodStartAt, *res.PeriodEndAt); err != nil || used != 100 {
		t.Fatalf("monthly credit used %d, %v", used, err)
	}
}

func TestRaiseReservationBorrowsOnlyFreeWalletBalance(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	repo := NewRepo(db)
	if err := db.Create(&models.BillingAccount{UserID: 5, BalanceNanousd: 500}).Error; err != nil {
		t.Fatal(err)
	}
	request := walletRequest(t, 5, "", 100, 10, domainbilling.QuotaPolicy{})
	for _, request.RefNo = range []string{"a", "b"} {
		if _, err := repo.ReserveUsageBalance(t.Context(), request); err != nil {
			t.Fatal(err)
		}
	}
	// "b" holds 20 credit + 100 wallet, leaving 80 + 400 for "a".
	if _, _, err := repo.RaiseUsageBalanceReservation(t.Context(), 5, "a", 481, 481); !errors.Is(err, repository.ErrQuotaExceeded) {
		t.Fatalf("raise took another request's hold: %v", err)
	}
	credit, balance, err := repo.RaiseUsageBalanceReservation(t.Context(), 5, "a", 200, 9000)
	if err != nil || credit != 80 || balance != 400 {
		t.Fatalf("raised to %d + %d, %v", credit, balance, err)
	}
}

func TestWalletBelowOverdraftLimitIsNotChargedFurther(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	setOverdraftLimit(t, db, 100)
	repo := NewRepo(db)
	if err := db.Create(&models.BillingAccount{UserID: 6, BalanceNanousd: -500}).Error; err != nil {
		t.Fatal(err)
	}
	res, err := repo.ReserveUsageBalance(t.Context(), walletRequest(t, 6, "debt", 100, 100, domainbilling.QuotaPolicy{}))
	if err != nil {
		t.Fatal(err)
	}
	if usage := settleWalletUsage(t, repo, res, 300); usage.BilledNanousd != 100 || walletBalance(t, repo, 6) != -500 {
		t.Fatalf("settlement %+v", usage)
	}
}

func TestFreeAccountWithWalletGetsPaidConcurrency(t *testing.T) {
	db := openBillingSQLiteTestDB(t)
	repo := NewRepo(db)
	if err := db.Create(&models.BillingAccount{UserID: 7, BalanceNanousd: 500}).Error; err != nil {
		t.Fatal(err)
	}
	for i := range domainbilling.UsageReservationMaxActivePerUser + 1 {
		request := walletRequest(t, 7, fmt.Sprint(i), 100, 10, domainbilling.QuotaPolicy{})
		request.FreePlan = true
		_, err := repo.ReserveUsageBalance(t.Context(), request)
		if limited := errors.Is(err, repository.ErrUsageReservationLimitExceeded); limited != (i == domainbilling.UsageReservationMaxActivePerUser) || (err != nil && !limited) {
			t.Fatalf("request %d: %v", i, err)
		}
	}
}

// Every admitted call reports far more than its hold at the same moment. This
// is how balances went negative before, so it must run on real row locks.
func TestWalletOverflowStopsAtLimitOnPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DEEIX_TEST_DATABASE_DSN"))
	if dsn == "" {
		t.Skip("set DEEIX_TEST_DATABASE_DSN to run PostgreSQL wallet integration test")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(8)
	defer sqlDB.Close()
	if err = db.AutoMigrate(&models.BillingAccount{}, &models.UsageLedger{}, &models.BalanceTransaction{}, &models.UsageReservation{}, &models.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	setOverdraftLimit(t, db, 700)
	repo := NewRepo(db)
	const credit, wallet, limit = 1_000, 5_000, 700
	for round := range 10 {
		id := uint(time.Now().UnixNano()%1_000_000_000) + 1
		if err = db.Create(&models.BillingAccount{UserID: id, BalanceNanousd: wallet}).Error; err != nil {
			t.Fatal(err)
		}
		base := walletRequest(t, id, "", credit, 10, domainbilling.QuotaPolicy{HourlyLimitNanousd: 600})
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				request := base
				request.RefNo = fmt.Sprintf("wallet-%d-%d", round, i)
				res, reserveErr := repo.ReserveUsageBalance(t.Context(), request)
				if errors.Is(reserveErr, repository.ErrUsageReservationLimitExceeded) || errors.Is(reserveErr, repository.ErrQuotaExceeded) {
					return
				}
				if reserveErr != nil {
					t.Error(reserveErr)
					return
				}
				for range 2 {
					usage := &domainbilling.UsageLedger{UserID: id, RefNo: res.RefNo, BillingAt: res.CreatedAt, UsageDate: res.CreatedAt, BilledNanousd: 1_000_000}
					if settleErr := repo.SettlePeriodUsage(t.Context(), usage, *res.PeriodStartAt, *res.PeriodEndAt, credit, res, domainbilling.QuotaPolicy{}); settleErr != nil {
						t.Error(settleErr)
						return
					}
					if usage.BalanceAfterNanousd == nil || *usage.BalanceAfterNanousd < -limit {
						t.Errorf("balance below the limit: %+v", usage)
					}
				}
			})
		}
		wg.Wait()
		var charged int64
		if err = db.Model(&models.BalanceTransaction{}).Where("user_id = ?", id).Select("COALESCE(SUM(-amount_nanousd), 0)").Scan(&charged).Error; err != nil {
			t.Fatal(err)
		}
		left := walletBalance(t, repo, id)
		used, sumErr := repo.SumBillableNanousd(t.Context(), id, *base.PeriodStartAt, *base.PeriodEndAt)
		if sumErr != nil || left != -limit || charged != wallet+limit || used != 600 {
			t.Fatalf("round %d: balance %d, charged %d, credit %d, %v", round, left, charged, used, sumErr)
		}
		for _, table := range []any{&models.UsageReservation{}, &models.UsageLedger{}, &models.BalanceTransaction{}, &models.BillingAccount{}} {
			if err = db.Unscoped().Where("user_id = ?", id).Delete(table).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
}
