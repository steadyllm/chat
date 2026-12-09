package repository

import (
	"context"
	"errors"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
)

var (
	ErrExternalOrderConflict       = errors.New("external order number already used with different payload")
	ErrExternalBillingMode         = errors.New("billing mode does not support this fulfillment")
	ErrExternalUserInactive        = errors.New("target user or billing account is inactive")
	ErrExternalIdentityChanged     = errors.New("target OAuth identity no longer belongs to the user")
	ErrExternalBalanceOverflow     = errors.New("balance would overflow")
	ErrExternalSubscriptionChanged = errors.New("subscription changed before its expiry was updated")
	ErrExternalSubscriptionOverlap = errors.New("requested expiry overlaps a scheduled subscription")
)

// ExternalBillingRepository is kept separate from BillingRepository so the
// integration API has a narrow contract and cannot modify native checkout orders.
type ExternalBillingRepository interface {
	GetIntegrationUser(ctx context.Context, userID uint) (*domain.IntegrationUser, error)
	RecentIntegrationSubscriptions(ctx context.Context, userID uint, now time.Time) ([]domain.IntegrationSubscription, error)
	ResolveIntegrationUser(ctx context.Context, provider, subject string) (*domain.IntegrationUser, error)
	FulfillExternalOrder(ctx context.Context, input domain.ExternalOrderInput) (*domain.ExternalOrderReceipt, error)
	GetExternalOrder(ctx context.Context, orderNo string) (*domain.ExternalOrderReceipt, error)
	UpdateExternalSubscriptionExpiry(ctx context.Context, input domain.ExternalSubscriptionExpiryChange) error
}
