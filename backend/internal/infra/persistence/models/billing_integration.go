package models

import "time"

// ExternalBillingOrder is an immutable fulfillment receipt. It is intentionally
// separate from native checkout orders and is never soft-deleted or recycled.
type ExternalBillingOrder struct {
	ControlPlaneModel
	ExternalOrderNo        string `gorm:"size:128;not null;uniqueIndex:idx_external_billing_orders_no"`
	Kind                   string `gorm:"size:16;not null"`
	UserID                 uint   `gorm:"not null;index:idx_external_billing_orders_user"`
	PriceID                uint   `gorm:"not null;default:0"`
	Cycles                 int    `gorm:"not null;default:0"`
	DurationDays           int    `gorm:"not null;default:0"`
	CreditNanousd          int64  `gorm:"not null;default:0"`
	IdentityProvider       string `gorm:"size:64;not null;default:''"`
	IdentitySubject        string `gorm:"size:255;not null;default:''"`
	PlanID                 uint   `gorm:"not null;default:0"`
	SubscriptionID         uint   `gorm:"not null;default:0"`
	GrantedDurationSeconds int64  `gorm:"not null;default:0"`
	SubscriptionStartAt    *time.Time
	SubscriptionEndAt      *time.Time
	BalanceTransactionID   uint `gorm:"not null;default:0"`
	BalanceAfterNanousd    *int64
	FulfilledAt            time.Time `gorm:"not null"`
	SourceKey              string    `gorm:"size:128;not null;default:'';index:idx_external_billing_orders_source"`
	RevokedAt              *time.Time
	RevokedDurationSeconds int64 `gorm:"not null;default:0"`
	RevokedCreditNanousd   int64 `gorm:"not null;default:0"`
}

func (ExternalBillingOrder) TableName() string { return "billing_external_orders" }
