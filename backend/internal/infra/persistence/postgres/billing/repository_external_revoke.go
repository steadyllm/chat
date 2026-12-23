package billing

import (
	"context"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/dberror"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RevokeExternalOrder takes back what an external order granted and is still
// unused. A top-up debits its credit (the balance may go negative when the
// credit was already spent: the user then owes it). A subscription removes the
// part of its granted time that has not elapsed yet, taken from the end of the
// user's remaining time on the same plan, so later queued periods of other
// plans keep their dates. The order is marked revoked; revoking again returns
// the first result.
func (r *Repo) RevokeExternalOrder(ctx context.Context, orderNo string) (*domain.ExternalOrderRevocation, error) {
	if !domain.ValidExternalOrderNo(orderNo) {
		return nil, repository.ErrInvalidInput
	}
	var result *domain.ExternalOrderRevocation
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row models.ExternalBillingOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("external_order_no = ?", orderNo).First(&row).Error; err != nil {
			return dberror.Translate(err)
		}
		revocation, err := revokeExternalOrderRow(tx, &row, time.Now().UTC().Truncate(time.Microsecond))
		result = revocation
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// SupersedeExternalOrders revokes the not-yet-revoked subscription orders of
// sourceKey whose price is not keepPriceID (all of them when keepPriceID is 0),
// except exceptOrderNo. It is used when a store purchase changes plan: the
// store refunds or credits the old plan's unused time, so Chat takes it back.
func (r *Repo) SupersedeExternalOrders(ctx context.Context, sourceKey string, keepPriceID uint, exceptOrderNo string) ([]domain.ExternalOrderRevocation, error) {
	if sourceKey == "" || len(sourceKey) > 128 {
		return nil, repository.ErrInvalidInput
	}
	var result []domain.ExternalOrderRevocation
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("source_key = ? AND kind = ? AND revoked_at IS NULL AND external_order_no <> ?", sourceKey, domain.ExternalOrderSubscription, exceptOrderNo)
		if keepPriceID != 0 {
			query = query.Where("price_id <> ?", keepPriceID)
		}
		var rows []models.ExternalBillingOrder
		if err := query.Order("id").Find(&rows).Error; err != nil {
			return dberror.Translate(err)
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		for i := range rows {
			revocation, err := revokeExternalOrderRow(tx, &rows[i], now)
			if err != nil {
				return err
			}
			result = append(result, *revocation)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func revokeExternalOrderRow(tx *gorm.DB, row *models.ExternalBillingOrder, now time.Time) (*domain.ExternalOrderRevocation, error) {
	if row.RevokedAt != nil {
		return &domain.ExternalOrderRevocation{
			ExternalOrderNo: row.ExternalOrderNo, UserID: row.UserID, RevokedAt: *row.RevokedAt,
			RevokedDurationSeconds: row.RevokedDurationSeconds, RevokedCreditNanousd: row.RevokedCreditNanousd,
			AlreadyRevoked: true,
		}, nil
	}
	revocation := &domain.ExternalOrderRevocation{ExternalOrderNo: row.ExternalOrderNo, UserID: row.UserID, RevokedAt: now}
	switch row.Kind {
	case domain.ExternalOrderTopup:
		if err := debitExternalTopup(tx, row); err != nil {
			return nil, err
		}
		revocation.RevokedCreditNanousd = row.CreditNanousd
	case domain.ExternalOrderSubscription:
		removed, err := removeExternalSubscriptionTime(tx, row, now)
		if err != nil {
			return nil, err
		}
		revocation.RevokedDurationSeconds = int64(removed / time.Second)
	default:
		return nil, repository.ErrInvalidInput
	}
	if err := tx.Model(row).Updates(map[string]any{
		"revoked_at":               now,
		"revoked_duration_seconds": revocation.RevokedDurationSeconds,
		"revoked_credit_nanousd":   revocation.RevokedCreditNanousd,
	}).Error; err != nil {
		return nil, dberror.Translate(err)
	}
	return revocation, nil
}

func debitExternalTopup(tx *gorm.DB, row *models.ExternalBillingOrder) error {
	account, err := getOrCreateBillingAccountForUpdate(tx, row.UserID)
	if err != nil {
		return err
	}
	next := account.BalanceNanousd - row.CreditNanousd
	if err := tx.Model(account).Update("balance_nanousd", next).Error; err != nil {
		return dberror.Translate(err)
	}
	entry := models.BalanceTransaction{
		AccountID: account.ID, UserID: row.UserID, Type: domain.BalanceTransactionTypeExternalRefund,
		AmountNanousd: -row.CreditNanousd, BalanceAfterNanousd: next,
		RefType: "external_order", RefID: row.ID, RefNo: row.ExternalOrderNo, Description: "外部订单退款收回充值",
	}
	return dberror.Translate(tx.Create(&entry).Error)
}

// removeExternalSubscriptionTime removes the unelapsed part of the order's
// grant from the end of the user's remaining time on the order's plan.
func removeExternalSubscriptionTime(tx *gorm.DB, row *models.ExternalBillingOrder, now time.Time) (time.Duration, error) {
	if row.SubscriptionEndAt == nil || row.PlanID == 0 {
		return 0, nil
	}
	cut := row.SubscriptionEndAt.Sub(now)
	if granted := time.Duration(row.GrantedDurationSeconds) * time.Second; cut > granted {
		cut = granted
	}
	if cut <= 0 {
		return 0, nil
	}
	if err := lockSubscriptionTimeline(tx, row.UserID); err != nil {
		return 0, err
	}
	var segments []models.Subscription
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND plan_id = ? AND status = ? AND current_period_end_at IS NOT NULL AND current_period_end_at > ?", row.UserID, row.PlanID, "active", now).
		Order("current_period_end_at DESC, id DESC").Find(&segments).Error; err != nil {
		return 0, dberror.Translate(err)
	}
	var removed time.Duration
	for _, item := range segments {
		if removed >= cut {
			break
		}
		startAt := item.CurrentPeriodStartAt
		if startAt.Before(now) {
			startAt = now
		}
		available := item.CurrentPeriodEndAt.Sub(startAt)
		if available <= 0 {
			continue
		}
		take := cut - removed
		if take >= available {
			// The whole remaining segment goes: a running one ends now, a queued one never starts.
			status, canceledAt := "expired", item.CanceledAt
			if !item.CurrentPeriodStartAt.After(now) {
				status, canceledAt = "canceled", &now
			}
			if err := endSubscriptionForTimeline(tx, item, now, status, canceledAt); err != nil {
				return 0, err
			}
			removed += available
			continue
		}
		if err := tx.Model(&item).Update("current_period_end_at", item.CurrentPeriodEndAt.Add(-take)).Error; err != nil {
			return 0, dberror.Translate(err)
		}
		removed += take
	}
	return removed, nil
}
