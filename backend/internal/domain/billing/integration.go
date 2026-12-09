package billing

import (
	"regexp"
	"time"
)

const (
	ExternalOrderTopup                = "topup"
	ExternalOrderSubscription         = "subscription"
	MaxExternalCreditNanousd    int64 = 1_000_000_000_000_000_000
	MaxExternalSubscriptionDays       = 3650
)

var externalOrderNumber = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

func ValidExternalOrderNo(value string) bool { return externalOrderNumber.MatchString(value) }

// ExternalOrderInput is the canonical, immutable idempotency payload.
type ExternalOrderInput struct {
	ExternalOrderNo  string
	Kind             string
	UserID           uint
	PriceID          uint
	Cycles           int
	DurationDays     int
	CreditNanousd    int64
	IdentityProvider string
	IdentitySubject  string
}

func (i ExternalOrderInput) Valid() bool {
	if !ValidExternalOrderNo(i.ExternalOrderNo) || i.UserID == 0 {
		return false
	}
	if (i.IdentityProvider == "") != (i.IdentitySubject == "") || len(i.IdentityProvider) > 64 || len(i.IdentitySubject) > 255 {
		return false
	}
	switch i.Kind {
	case ExternalOrderTopup:
		return i.PriceID == 0 && i.Cycles == 0 && i.DurationDays == 0 && i.CreditNanousd > 0 && i.CreditNanousd <= MaxExternalCreditNanousd
	case ExternalOrderSubscription:
		byCycles := i.Cycles >= 1 && i.Cycles <= 120 && i.DurationDays == 0
		byDays := i.DurationDays >= 1 && i.DurationDays <= MaxExternalSubscriptionDays && i.Cycles == 0
		return i.PriceID > 0 && i.CreditNanousd == 0 && (byCycles || byDays)
	default:
		return false
	}
}

// ExternalOrderReceipt records the committed result, not live balance or live subscription dates.
type ExternalOrderReceipt struct {
	ExternalOrderInput
	Status                 string
	PlanID                 uint
	SubscriptionID         uint
	GrantedDurationSeconds int64
	SubscriptionStartAt    *time.Time
	SubscriptionEndAt      *time.Time
	BalanceTransactionID   uint
	BalanceAfterNanousd    *int64
	FulfilledAt            time.Time
}

// IntegrationUser exposes only the identity information needed for fulfillment.
type IntegrationUser struct {
	UserID uint
	Status string
}

type ExternalSubscriptionExpiryChange struct {
	UserID            uint      `json:"userID"`
	SubscriptionID    uint      `json:"subscriptionID"`
	ExpectedExpiresAt time.Time `json:"expectedExpiresAt"`
	ExpiresAt         time.Time `json:"expiresAt"`
	Revoke            bool      `json:"revoke,omitempty"`
	IdentityProvider  string    `json:"identityProvider"`
	IdentitySubject   string    `json:"identitySubject"`
}

type IntegrationSubscription struct {
	SubscriptionID uint
	PlanID         uint
	PriceID        uint
	PlanName       string
	Status         string
	StartsAt       time.Time
	ExpiresAt      *time.Time
}
