package billing

import (
	"context"
	"math"
	"strconv"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/dberror"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ repository.ExternalBillingRepository = (*Repo)(nil)

func (r *Repo) GetIntegrationUser(ctx context.Context, userID uint) (*domain.IntegrationUser, error) {
	if userID == 0 {
		return nil, repository.ErrInvalidInput
	}
	var user models.User
	if err := r.db.WithContext(ctx).Select("id", "status").First(&user, userID).Error; err != nil {
		return nil, dberror.Translate(err)
	}
	return &domain.IntegrationUser{UserID: user.ID, Status: user.Status}, nil
}

func (r *Repo) RecentIntegrationSubscriptions(ctx context.Context, userID uint, now time.Time) ([]domain.IntegrationSubscription, error) {
	rows := []domain.IntegrationSubscription{}
	if err := r.db.WithContext(ctx).Model(&models.Subscription{}).
		Select("billing_subscriptions.id AS subscription_id, plan_id, price_id, p.name AS plan_name, status, current_period_start_at AS starts_at, current_period_end_at AS expires_at").
		Joins("JOIN billing_plans p ON p.id = billing_subscriptions.plan_id").
		Where("billing_subscriptions.user_id = ? AND p.code <> ?", userID, "free").
		Order("billing_subscriptions.id DESC").Limit(10).Scan(&rows).Error; err != nil {
		return nil, dberror.Translate(err)
	}
	for i := range rows {
		if rows[i].Status != "active" {
			continue
		}
		if rows[i].ExpiresAt != nil && !rows[i].ExpiresAt.After(now) {
			rows[i].Status = "expired"
		} else if rows[i].StartsAt.After(now) {
			rows[i].Status = "scheduled"
		}
	}
	return rows, nil
}

func (r *Repo) ResolveIntegrationUser(ctx context.Context, provider, subject string) (*domain.IntegrationUser, error) {
	if provider == "" || len(provider) > 64 || subject == "" || len(subject) > 255 {
		return nil, repository.ErrInvalidInput
	}
	var user models.User
	err := r.db.WithContext(ctx).Model(&models.User{}).
		Select("identity_users.id", "identity_users.status").
		Joins("JOIN identity_user_links l ON l.user_id = identity_users.id AND l.deleted_at IS NULL").
		Joins("JOIN identity_providers p ON p.id = l.provider_id AND p.deleted_at IS NULL").
		Where("p.slug = ? AND l.provider_subject = ?", provider, subject).
		First(&user).Error
	if err != nil {
		return nil, dberror.Translate(err)
	}
	return &domain.IntegrationUser{UserID: user.ID, Status: user.Status}, nil
}

func (r *Repo) GetExternalOrder(ctx context.Context, orderNo string) (*domain.ExternalOrderReceipt, error) {
	if !domain.ValidExternalOrderNo(orderNo) {
		return nil, repository.ErrInvalidInput
	}
	var row models.ExternalBillingOrder
	if err := r.db.WithContext(ctx).Where("external_order_no = ?", orderNo).First(&row).Error; err != nil {
		return nil, dberror.Translate(err)
	}
	return externalReceipt(row), nil
}

func externalReceipt(row models.ExternalBillingOrder) *domain.ExternalOrderReceipt {
	return &domain.ExternalOrderReceipt{
		ExternalOrderInput: domain.ExternalOrderInput{
			ExternalOrderNo: row.ExternalOrderNo, Kind: row.Kind, UserID: row.UserID,
			PriceID: row.PriceID, Cycles: row.Cycles, DurationDays: row.DurationDays, CreditNanousd: row.CreditNanousd,
			IdentityProvider: row.IdentityProvider, IdentitySubject: row.IdentitySubject,
			SourceKey: row.SourceKey,
		},
		Status: "fulfilled", PlanID: row.PlanID, SubscriptionID: row.SubscriptionID,
		GrantedDurationSeconds: row.GrantedDurationSeconds,
		SubscriptionStartAt:    row.SubscriptionStartAt, SubscriptionEndAt: row.SubscriptionEndAt,
		BalanceTransactionID: row.BalanceTransactionID, BalanceAfterNanousd: row.BalanceAfterNanousd,
		FulfilledAt: row.FulfilledAt,
	}
}

// FulfillExternalOrder claims the unique external order number and writes its
// entitlement and immutable receipt in one transaction. A failed claim rolls back.
func (r *Repo) FulfillExternalOrder(ctx context.Context, input domain.ExternalOrderInput) (*domain.ExternalOrderReceipt, error) {
	if !input.Valid() {
		return nil, repository.ErrInvalidInput
	}
	var result *domain.ExternalOrderReceipt
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := models.ExternalBillingOrder{
			ExternalOrderNo: input.ExternalOrderNo, Kind: input.Kind, UserID: input.UserID,
			PriceID: input.PriceID, Cycles: input.Cycles, DurationDays: input.DurationDays, CreditNanousd: input.CreditNanousd,
			IdentityProvider: input.IdentityProvider, IdentitySubject: input.IdentitySubject,
			SourceKey:   input.SourceKey,
			FulfilledAt: time.Now().UTC(),
		}
		claim := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "external_order_no"}}, DoNothing: true}).Create(&row)
		if claim.Error != nil {
			return dberror.Translate(claim.Error)
		}
		if claim.RowsAffected == 0 {
			var existing models.ExternalBillingOrder
			if err := tx.Where("external_order_no = ?", input.ExternalOrderNo).First(&existing).Error; err != nil {
				return dberror.Translate(err)
			}
			result = externalReceipt(existing)
			if result.ExternalOrderInput != input {
				return repository.ErrExternalOrderConflict
			}
			return nil
		}

		if err := lockExternalRecipient(tx, input.UserID, input.IdentityProvider, input.IdentitySubject); err != nil {
			return err
		}
		mode, err := NewRepo(tx).GetBillingMode(ctx)
		if err != nil {
			return err
		}
		switch input.Kind {
		case domain.ExternalOrderTopup:
			if mode != "usage" && mode != "period" {
				return repository.ErrExternalBillingMode
			}
			if err := applyExternalTopup(tx, &row); err != nil {
				return err
			}
		case domain.ExternalOrderSubscription:
			if mode != "period" {
				return repository.ErrExternalBillingMode
			}
			if err := applyExternalSubscription(tx, &row); err != nil {
				return err
			}
		}
		if err := tx.Model(&row).Updates(map[string]any{
			"plan_id": row.PlanID, "subscription_id": row.SubscriptionID,
			"granted_duration_seconds": row.GrantedDurationSeconds,
			"subscription_start_at":    row.SubscriptionStartAt, "subscription_end_at": row.SubscriptionEndAt,
			"balance_transaction_id": row.BalanceTransactionID, "balance_after_nanousd": row.BalanceAfterNanousd,
			"fulfilled_at": row.FulfilledAt,
		}).Error; err != nil {
			return dberror.Translate(err)
		}
		// Re-read to normalize database timestamp precision, so replay is identical.
		if err := tx.First(&row, row.ID).Error; err != nil {
			return dberror.Translate(err)
		}
		result = externalReceipt(row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func lockExternalRecipient(tx *gorm.DB, userID uint, provider, subject string) error {
	var user models.User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "status").First(&user, userID).Error; err != nil {
		return dberror.Translate(err)
	}
	if user.Status != models.UserStatusActive {
		return repository.ErrExternalUserInactive
	}
	if provider == "" {
		return nil
	}
	// An unlink cannot commit between this check and the entitlement update.
	var link models.UserIdentity
	err := tx.Table("identity_user_links AS l").Select("l.id").
		Joins("JOIN identity_providers p ON p.id = l.provider_id AND p.deleted_at IS NULL").
		Where("l.user_id = ? AND l.deleted_at IS NULL AND p.slug = ? AND l.provider_subject = ?", userID, provider, subject).
		Clauses(clause.Locking{Strength: "SHARE"}).Take(&link).Error
	if err == gorm.ErrRecordNotFound {
		return repository.ErrExternalIdentityChanged
	}
	return dberror.Translate(err)
}

func applyExternalTopup(tx *gorm.DB, row *models.ExternalBillingOrder) error {
	account, err := getOrCreateBillingAccountForUpdate(tx, row.UserID)
	if err != nil {
		return err
	}
	if account.Status != "active" {
		return repository.ErrExternalUserInactive
	}
	if account.BalanceNanousd > math.MaxInt64-row.CreditNanousd {
		return repository.ErrExternalBalanceOverflow
	}
	next := account.BalanceNanousd + row.CreditNanousd
	if err := tx.Model(account).Update("balance_nanousd", next).Error; err != nil {
		return dberror.Translate(err)
	}
	entry := models.BalanceTransaction{
		AccountID: account.ID, UserID: row.UserID, Type: domain.BalanceTransactionTypeTopUp,
		AmountNanousd: row.CreditNanousd, BalanceAfterNanousd: next,
		RefType: "external_order", RefID: row.ID, RefNo: row.ExternalOrderNo, Description: "外部订单充值",
	}
	if err := tx.Create(&entry).Error; err != nil {
		return dberror.Translate(err)
	}
	row.BalanceAfterNanousd = &next
	row.BalanceTransactionID = entry.ID
	row.FulfilledAt = time.Now().UTC()
	return nil
}

func applyExternalSubscription(tx *gorm.DB, row *models.ExternalBillingOrder) error {
	if err := lockSubscriptionTimeline(tx, row.UserID); err != nil {
		return err
	}
	var price models.BillingPrice
	if err := tx.Where("id = ? AND is_active = ?", row.PriceID, true).First(&price).Error; err != nil {
		return dberror.Translate(err)
	}
	var plan models.BillingPlan
	// Match UpdatePlanWithDefaultPrice's plan-before-price lock order.
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ? AND is_active = ?", price.PlanID, true).First(&plan).Error; err != nil {
		return dberror.Translate(err)
	}
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ? AND plan_id = ? AND is_active = ?", row.PriceID, plan.ID, true).First(&price).Error; err != nil {
		return dberror.Translate(err)
	}
	if plan.Code == "free" {
		return repository.ErrInvalidInput
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if price.BillingInterval != models.BillingIntervalMonth && price.BillingInterval != models.BillingIntervalYear {
		return repository.ErrInvalidInput
	}
	var duration time.Duration
	switch {
	case row.DurationDays > 0:
		duration = time.Duration(row.DurationDays) * 24 * time.Hour
	case price.BillingInterval == models.BillingIntervalMonth:
		duration = now.AddDate(0, row.Cycles, 0).Sub(now)
	default:
		duration = now.AddDate(row.Cycles, 0, 0).Sub(now)
	}
	granted, err := grantSubscriptionOnTimeline(tx, subscriptionTimelineGrantRequest{
		UserID: row.UserID, Plan: plan, Price: price, StartAt: now, Duration: duration, NewGrant: true,
	})
	if err != nil {
		return err
	}
	row.PlanID = plan.ID
	row.SubscriptionID = granted.ID
	row.SubscriptionStartAt = &granted.CurrentPeriodStartAt
	row.SubscriptionEndAt = granted.CurrentPeriodEndAt
	row.GrantedDurationSeconds = int64(duration / time.Second)
	row.FulfilledAt = now
	return nil
}

// Lock the timeline even when there are no existing subscription rows. Native
// payments, redemption and replacement must use the same transaction lock.
func lockSubscriptionTimeline(tx *gorm.DB, userID uint) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	} // SQLite serializes writers.
	return dberror.Translate(tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "billing.subscription:"+strconv.FormatUint(uint64(userID), 10)).Error)
}
