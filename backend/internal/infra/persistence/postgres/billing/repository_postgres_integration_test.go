package billing

import (
	"context"
	"errors"
	"fmt"
	"os"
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

func TestReserveUsageBalanceSerializesConcurrentPostgresRequests(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DEEIX_TEST_DATABASE_DSN"))
	if dsn == "" {
		t.Skip("set DEEIX_TEST_DATABASE_DSN to run PostgreSQL billing concurrency integration test")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("resolve postgres db: %v", err)
	}
	sqlDB.SetMaxOpenConns(8)
	defer sqlDB.Close()
	if err = db.AutoMigrate(&models.UsageLedger{}, &models.BillingAccount{}, &models.BalanceTransaction{}, &models.UsageReservation{}); err != nil {
		t.Fatalf("migrate billing tables: %v", err)
	}

	userID := uint(time.Now().UnixNano()%1_000_000_000) + 1
	if err = db.Create(&models.BillingAccount{UserID: userID, Currency: "USD", BalanceNanousd: 100, Status: "active"}).Error; err != nil {
		t.Fatalf("create billing account: %v", err)
	}
	defer func() {
		_ = db.Where("user_id = ?", userID).Delete(&models.UsageReservation{}).Error
		_ = db.Where("user_id = ?", userID).Delete(&models.BalanceTransaction{}).Error
		_ = db.Where("user_id = ?", userID).Delete(&models.BillingAccount{}).Error
	}()

	repo := NewRepo(db)
	start := make(chan struct{})
	requestCount := domainbilling.UsageReservationMaxActivePerUser + 1
	results := make(chan error, requestCount)
	var wg sync.WaitGroup
	for index := 0; index < requestCount; index++ {
		refNo := fmt.Sprintf("postgres_run_%d", index)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, reserveErr := repo.ReserveUsageBalance(context.Background(), domainbilling.UsageBalanceReservationRequest{
				UserID:           userID,
				RefNo:            refNo,
				Mode:             "usage",
				RequestedNanousd: 0,
			})
			results <- reserveErr
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	var successCount int
	var limitCount int
	for reserveErr := range results {
		switch {
		case reserveErr == nil:
			successCount++
		case errors.Is(reserveErr, repository.ErrUsageReservationLimitExceeded):
			limitCount++
		default:
			t.Fatalf("concurrent reserve error = %v", reserveErr)
		}
	}
	if successCount != domainbilling.UsageReservationMaxActivePerUser || limitCount != 1 {
		t.Fatalf("concurrent reserve results = success %d, limited %d; want %d/1", successCount, limitCount, domainbilling.UsageReservationMaxActivePerUser)
	}
}

func TestQuotaWindowsSerializeConcurrentPostgresRequests(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DEEIX_TEST_DATABASE_DSN"))
	if dsn == "" {
		t.Skip("set DEEIX_TEST_DATABASE_DSN to run PostgreSQL quota integration test")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(8)
	defer sqlDB.Close()
	if err := db.AutoMigrate(&models.BillingAccount{}, &models.UsageLedger{}, &models.BalanceTransaction{}, &models.UsageReservation{}); err != nil {
		t.Fatal(err)
	}
	repo := NewRepo(db)
	ctx := context.Background()
	for _, tc := range []struct {
		name        string
		policy      domainbilling.QuotaPolicy
		bindingKind string
	}{
		{"weekly", domainbilling.QuotaPolicy{WeeklyLimitNanousd: 100, WeeklyWindowMode: "rolling", HourlyLimitNanousd: 500, WindowHours: 5, HourlyWindowMode: "rolling"}, "week"},
		{"hourly", domainbilling.QuotaPolicy{WeeklyLimitNanousd: 500, WeeklyWindowMode: "rolling", HourlyLimitNanousd: 100, WindowHours: 5, HourlyWindowMode: "rolling"}, "hour"},
		{"first-use", domainbilling.QuotaPolicy{WeeklyLimitNanousd: 500, WeeklyWindowMode: "rolling", HourlyLimitNanousd: 100, WindowHours: 5, HourlyWindowMode: "first_use"}, "hour"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := uint(time.Now().UnixNano()%1_000_000_000) + 1
			if err := db.Create(&models.BillingAccount{UserID: userID, Currency: "USD", BalanceNanousd: 10000, Status: "active"}).Error; err != nil {
				t.Fatal(err)
			}
			defer func() {
				for _, table := range []any{&models.UsageReservation{}, &models.UsageLedger{}, &models.BalanceTransaction{}, &models.BillingAccount{}} {
					if err := db.Unscoped().Where("user_id = ?", userID).Delete(table).Error; err != nil {
						t.Errorf("cleanup: %v", err)
					}
				}
			}()
			policyJSON, err := tc.policy.Encode()
			if err != nil {
				t.Fatal(err)
			}
			// PostgreSQL timestamptz uses microsecond precision.
			now := time.Now().UTC().Truncate(time.Microsecond)
			periodStart, periodEnd := now.Add(-time.Hour), now.Add(time.Hour)
			request := func(ref string, cost int64) domainbilling.UsageBalanceReservationRequest {
				return domainbilling.UsageBalanceReservationRequest{UserID: userID, RefNo: ref, Mode: "period", RequestedNanousd: cost, PeriodStartAt: &periodStart, PeriodEndAt: &periodEnd, PeriodCreditNanousd: 1000, QuotaPolicyJSON: policyJSON}
			}
			type result struct {
				reservation *domainbilling.UsageBalanceReservation
				err         error
			}
			gate := make(chan struct{})
			results := make(chan result, 4)
			var wg sync.WaitGroup
			for i := 0; i < 4; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-gate
					r, err := repo.ReserveUsageBalance(ctx, request(fmt.Sprintf("quota-%d", i), 40))
					results <- result{r, err}
				}(i)
			}
			close(gate)
			wg.Wait()
			close(results)
			var admitted []*domainbilling.UsageBalanceReservation
			rejected := 0
			for r := range results {
				switch {
				case r.err == nil:
					admitted = append(admitted, r.reservation)
				case errors.Is(r.err, repository.ErrQuotaExceeded):
					rejected++
				default:
					t.Fatalf("unexpected admission error: %v", r.err)
				}
			}
			if len(admitted) != 2 || rejected != 2 {
				t.Fatalf("expected 2 reservations and 2 quota rejections; got %d/%d", len(admitted), rejected)
			}
			if err := repo.RaiseUsageBalanceReservation(ctx, userID, admitted[0].RefNo, 61); !errors.Is(err, repository.ErrQuotaExceeded) {
				t.Fatalf("expected quota rejection on raise; got %v", err)
			}
			if err := repo.ReleaseUsageBalanceReservation(ctx, userID, admitted[1].RefNo); err != nil {
				t.Fatal(err)
			}
			if err := repo.RaiseUsageBalanceReservation(ctx, userID, admitted[0].RefNo, 70); err != nil {
				t.Fatal(err)
			}
			billingAt := time.Now().UTC().Truncate(time.Microsecond)
			ledger := &domainbilling.UsageLedger{UserID: userID, RefNo: admitted[0].RefNo, BillingAt: billingAt, UsageDate: billingAt, BilledNanousd: 70}
			if err := repo.AddPeriodUsageAndSettleOverage(ctx, ledger, periodStart, periodEnd, 1000, admitted[0]); err != nil {
				t.Fatal(err)
			}
			if _, err := repo.ReserveUsageBalance(ctx, request("quota-too-large", 31)); !errors.Is(err, repository.ErrQuotaExceeded) {
				t.Fatalf("expected rejection after settlement despite wallet credit; got %v", err)
			}
			windows, err := repo.QuotaUsage(ctx, userID, tc.policy, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, w := range windows {
				if w.Kind == tc.bindingKind {
					found = true
					if w.LimitNanousd != 100 || w.UsedNanousd != 70 || w.ReservedNanousd != 0 || w.NextRestoreAt == nil {
						t.Fatalf("unexpected quota window: %+v", w)
					}
				}
			}
			if !found {
				t.Fatal("missing quota window")
			}
			if _, err := repo.ReserveUsageBalance(ctx, request("quota-exact", 30)); err != nil {
				t.Fatal(err)
			}
			if err := repo.ReleaseUsageBalanceReservation(ctx, userID, "quota-exact"); err != nil {
				t.Fatal(err)
			}
			account, err := repo.GetOrCreateBillingAccount(ctx, userID)
			if err != nil || account.BalanceNanousd != 10000 {
				t.Fatalf("wallet changed: %+v %v", account, err)
			}
		})
	}
}
