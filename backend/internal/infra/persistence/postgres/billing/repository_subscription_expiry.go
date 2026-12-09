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

func (r *Repo) UpdateExternalSubscriptionExpiry(ctx context.Context, input domain.ExternalSubscriptionExpiryChange) error {
	if input.UserID == 0 || input.SubscriptionID == 0 || input.ExpectedExpiresAt.IsZero() ||
		input.Revoke != input.ExpiresAt.IsZero() ||
		input.IdentityProvider == "" || len(input.IdentityProvider) > 64 || input.IdentitySubject == "" || len(input.IdentitySubject) > 255 {
		return repository.ErrInvalidInput
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockExternalRecipient(tx, input.UserID, input.IdentityProvider, input.IdentitySubject); err != nil {
			return err
		}
		mode, err := NewRepo(tx).GetBillingMode(ctx)
		if err != nil {
			return err
		}
		if mode != "period" {
			return repository.ErrExternalBillingMode
		}
		if err := lockSubscriptionTimeline(tx, input.UserID); err != nil {
			return err
		}
		return updateSubscriptionExpiry(tx, input, time.Now().UTC())
	})
}

func updateSubscriptionExpiry(tx *gorm.DB, input domain.ExternalSubscriptionExpiryChange, now time.Time) error {
	newEnd := input.ExpiresAt.UTC().Truncate(time.Microsecond)
	if !input.Revoke && !newEnd.After(now) {
		return repository.ErrInvalidInput
	}
	var subscriptions []models.Subscription
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND status = ? AND current_period_end_at > ?", input.UserID, "active", now).
		Order("current_period_start_at, id").Find(&subscriptions).Error; err != nil {
		return dberror.Translate(err)
	}
	var current *models.Subscription
	for i := range subscriptions {
		item := &subscriptions[i]
		if item.ID == input.SubscriptionID && !item.CurrentPeriodStartAt.After(now) {
			current = item
			break
		}
	}
	if current == nil {
		return repository.ErrExternalSubscriptionChanged
	}
	var plan models.BillingPlan
	if err := tx.Select("id", "code", "is_active").First(&plan, current.PlanID).Error; err != nil {
		return dberror.Translate(err)
	}
	if !plan.IsActive || plan.Code == "free" {
		return repository.ErrExternalSubscriptionChanged
	}

	// Match the continuous expiry shown in the user overview, including prepaid renewals.
	chain := make(map[uint]bool)
	last := current
	for i := range subscriptions {
		item := &subscriptions[i]
		if item.CurrentPeriodStartAt.After(*last.CurrentPeriodEndAt) {
			break
		}
		if item.PlanID == current.PlanID {
			chain[item.ID] = true
			if item.CurrentPeriodEndAt.After(*last.CurrentPeriodEndAt) {
				last = item
			}
		}
	}
	oldEnd := *last.CurrentPeriodEndAt
	if input.Revoke {
		if !oldEnd.Equal(input.ExpectedExpiresAt) {
			return repository.ErrExternalSubscriptionChanged
		}
		for _, item := range subscriptions {
			if chain[item.ID] {
				if err := endSubscriptionForTimeline(tx, item, now, "canceled", &now); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if oldEnd.Equal(newEnd) {
		return nil
	}
	if !oldEnd.Equal(input.ExpectedExpiresAt) {
		return repository.ErrExternalSubscriptionChanged
	}
	if newEnd.After(oldEnd) {
		for _, item := range subscriptions {
			if chain[item.ID] || !item.CurrentPeriodEndAt.After(oldEnd) {
				continue
			}
			if item.CurrentPeriodStartAt.Before(newEnd) || (item.PlanID == current.PlanID && item.CurrentPeriodStartAt.Equal(newEnd)) {
				return repository.ErrExternalSubscriptionOverlap
			}
		}
		return dberror.Translate(tx.Model(last).Update("current_period_end_at", newEnd).Error)
	}
	for _, item := range subscriptions {
		if !chain[item.ID] || !item.CurrentPeriodEndAt.After(newEnd) {
			continue
		}
		if !item.CurrentPeriodStartAt.Before(newEnd) {
			if err := expireSubscriptionForTimeline(tx, item, now); err != nil {
				return err
			}
		} else if err := tx.Model(&item).Update("current_period_end_at", newEnd).Error; err != nil {
			return dberror.Translate(err)
		}
	}
	return nil
}
