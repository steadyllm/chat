package billing

import (
	"context"
	"time"

	domainbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/dberror"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	"gorm.io/gorm"
)

// Wallet holds never consume subscription windows, so count only the credit.
// Conservatively hold in-flight/reconciliation budgets even across boundaries.
func sumActiveQuotaReservations(tx *gorm.DB, userID, excludeID uint, now time.Time) (int64, error) {
	query := tx.Model(&models.UsageReservation{}).
		Select("COALESCE(SUM(period_credit_nanousd), 0)").
		Where("user_id = ? AND ((status = ? AND expires_at > ?) OR status = ?)", userID,
			domainbilling.UsageReservationStatusActive, now, domainbilling.UsageReservationStatusReconciliation)
	if excludeID > 0 {
		query = query.Where("id <> ?", excludeID)
	}
	var total int64
	err := query.Scan(&total).Error
	return total, dberror.Translate(err)
}

func quotaWindows(tx *gorm.DB, account *models.BillingAccount, policy domainbilling.QuotaPolicy, now time.Time, excludeID uint) ([]domainbilling.QuotaWindow, error) {
	windows := policy.Windows(now, account.QuotaHourAnchorAt)
	if len(windows) == 0 {
		return windows, nil
	}
	reserved, err := sumActiveQuotaReservations(tx, account.UserID, excludeID, now)
	if err != nil {
		return nil, err
	}
	for i := range windows {
		w := &windows[i]
		w.ReservedNanousd = reserved
		query := tx.Model(&models.UsageLedger{}).Where("user_id = ? AND is_free_model = ? AND billed_nanousd > balance_charged_nanousd", account.UserID, false)
		if w.Mode == "rolling" {
			query = query.Where("billing_at > ? AND billing_at <= ?", w.StartAt, w.EndAt)
		} else {
			query = query.Where("billing_at >= ? AND billing_at < ?", w.StartAt, w.EndAt)
		}
		if err := query.Session(&gorm.Session{}).Select("COALESCE(SUM(billed_nanousd - balance_charged_nanousd), 0)").Scan(&w.UsedNanousd).Error; err != nil {
			return nil, dberror.Translate(err)
		}
		if w.Mode == "rolling" && w.UsedNanousd > 0 {
			var first models.UsageLedger
			if err := query.Session(&gorm.Session{}).Select("billing_at").Order("billing_at ASC").Limit(1).Find(&first).Error; err != nil {
				return nil, dberror.Translate(err)
			}
			if !first.BillingAt.IsZero() {
				restore := first.BillingAt.Add(time.Duration(w.WindowHours) * time.Hour)
				w.NextRestoreAt = &restore
			}
		} else if w.Mode == "calendar" || (w.Mode == "first_use" && account.QuotaHourAnchorAt != nil && account.QuotaHourAnchorAt.Equal(w.StartAt)) {
			restore := w.EndAt
			w.NextRestoreAt = &restore
		}
	}
	return windows, nil
}

// QuotaUsage returns a consistent snapshot with pending reservations.
func (r *Repo) QuotaUsage(ctx context.Context, userID uint, policy domainbilling.QuotaPolicy, now time.Time) ([]domainbilling.QuotaWindow, error) {
	var windows []domainbilling.QuotaWindow
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		account, err := getOrCreateBillingAccountForUpdate(tx, userID)
		if err != nil {
			return err
		}
		windows, err = quotaWindows(tx, account, policy, now, 0)
		return err
	})
	return windows, err
}

func quotaBudget(windows []domainbilling.QuotaWindow, available int64) int64 {
	for _, w := range windows {
		available = minInt64(available, remainingNonNegativeBudget(w.LimitNanousd, w.UsedNanousd, w.ReservedNanousd))
	}
	return available
}

func persistQuotaAnchor(tx *gorm.DB, account *models.BillingAccount, windows []domainbilling.QuotaWindow) error {
	for _, w := range windows {
		if w.Kind == "hour" && w.Mode == "first_use" && (account.QuotaHourAnchorAt == nil || !account.QuotaHourAnchorAt.Equal(w.StartAt)) {
			return dberror.Translate(tx.Model(account).Update("quota_hour_anchor_at", w.StartAt).Error)
		}
	}
	return nil
}

// A late ledger must fit every window containing its billing timestamp.
// Checking just the start and end misses a peak when another request settles
// before an older charge rolls off. Only scan the timeline on such a reset.
func budgetAtBillingTime(tx *gorm.DB, account *models.BillingAccount, policy domainbilling.QuotaPolicy, at, now time.Time, excludeID uint, held, ceiling int64) (int64, []domainbilling.QuotaWindow, error) {
	windows, err := quotaWindows(tx, account, policy, at, excludeID)
	if err != nil {
		return 0, nil, err
	}
	for i := range windows {
		w := &windows[i]
		if w.Mode == "first_use" && account.QuotaHourAnchorAt != nil && account.QuotaHourAnchorAt.After(at) {
			// A new anchor has replaced this request's window. Never increase
			// its charge beyond the amount secured under the old anchor.
			ceiling = min(ceiling, held)
		}
		if w.Mode != "rolling" || w.NextRestoreAt == nil || w.NextRestoreAt.After(now) {
			continue
		}
		duration := time.Duration(w.WindowHours) * time.Hour
		end := at.Add(duration)
		if now.Before(end) {
			end = now
		}
		var rows []struct {
			BillingAt     time.Time
			BilledNanousd int64
		}
		err = tx.Model(&models.UsageLedger{}).Select("billing_at, billed_nanousd - balance_charged_nanousd AS billed_nanousd").
			Where("user_id = ? AND is_free_model = ? AND billed_nanousd > balance_charged_nanousd", account.UserID, false).
			Where("billing_at > ? AND billing_at <= ?", w.StartAt, end).
			Order("billing_at ASC").Find(&rows).Error
		if err != nil {
			return 0, nil, dberror.Translate(err)
		}
		var total int64
		left := 0
		for _, row := range rows {
			if !row.BillingAt.Before(at.Add(duration)) {
				break
			}
			for !rows[left].BillingAt.After(row.BillingAt.Add(-duration)) {
				total -= rows[left].BilledNanousd
				left++
			}
			total = addNonNegativeInt64(total, row.BilledNanousd)
			w.UsedNanousd = max(w.UsedNanousd, total)
		}
	}
	return quotaBudget(windows, ceiling), windows, nil
}
