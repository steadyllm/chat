package billing

import (
	"context"
	"errors"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
)

func translateIntegrationError(err error) error {
	switch {
	case errors.Is(err, repository.ErrInvalidInput):
		return ErrIntegrationInvalidInput
	case errors.Is(err, repository.ErrNotFound):
		return ErrIntegrationNotFound
	case errors.Is(err, repository.ErrExternalOrderConflict):
		return ErrIntegrationConflict
	case errors.Is(err, repository.ErrExternalBillingMode):
		return ErrIntegrationMode
	case errors.Is(err, repository.ErrExternalUserInactive):
		return ErrIntegrationInactive
	case errors.Is(err, repository.ErrExternalIdentityChanged):
		return ErrIntegrationIdentityChanged
	case errors.Is(err, repository.ErrExternalBalanceOverflow):
		return ErrIntegrationOverflow
	case errors.Is(err, repository.ErrExternalSubscriptionChanged):
		return ErrIntegrationSubscriptionChanged
	case errors.Is(err, repository.ErrExternalSubscriptionOverlap):
		return ErrIntegrationSubscriptionOverlap
	default:
		return err
	}
}

// IntegrationService exposes the commercial integration surface without exposing
// native payment callbacks, administrator credentials or general user management.
type IntegrationService struct {
	billing *Service
	repo    repository.ExternalBillingRepository
}

type publicSubscriptionPriceWriter interface {
	UpdatePublicSubscriptionPrice(context.Context, domain.SubscriptionPriceChange) error
}

func (s *IntegrationService) UpdateSubscriptionPrice(ctx context.Context, change domain.SubscriptionPriceChange) error {
	if change.PlanID == 0 || change.PriceID == 0 || change.ExpectedCents < 0 ||
		change.AmountCents < 1 || change.AmountCents > 999999999 ||
		(change.Interval != domain.IntervalMonth && change.Interval != domain.IntervalYear) ||
		(change.Currency != "USD" && change.Currency != "CNY") {
		return ErrIntegrationInvalidInput
	}
	mode, err := s.billing.GetBillingMode(ctx)
	if err != nil {
		return translateIntegrationError(err)
	}
	if mode != "period" {
		return ErrIntegrationMode
	}
	writer, ok := s.repo.(publicSubscriptionPriceWriter)
	if !ok {
		return ErrIntegrationMode
	}
	return translateIntegrationError(writer.UpdatePublicSubscriptionPrice(ctx, change))
}

func NewIntegrationService(billing *Service, repo repository.ExternalBillingRepository) *IntegrationService {
	return &IntegrationService{billing: billing, repo: repo}
}

func (s *IntegrationService) ResolveUser(ctx context.Context, provider, subject string) (*domain.IntegrationUser, error) {
	user, err := s.repo.ResolveIntegrationUser(ctx, provider, subject)
	return user, translateIntegrationError(err)
}

// IntegrationBillingView distinguishes the quota accounting month from the
// actual subscription expiration, including contiguous renewals.
type IntegrationBillingView struct {
	User                *domain.IntegrationUser
	Overview            *BillingOverview
	CurrentSubscription *UserSubscriptionSnapshot
	RecentSubscriptions []domain.IntegrationSubscription
}

func (s *IntegrationService) UserBilling(ctx context.Context, userID uint) (*IntegrationBillingView, error) {
	user, err := s.repo.GetIntegrationUser(ctx, userID)
	if err != nil {
		return nil, translateIntegrationError(err)
	}
	now := time.Now()
	overview, err := s.billing.GetBillingOverview(ctx, userID, now)
	if err != nil {
		return nil, translateIntegrationError(err)
	}
	view := &IntegrationBillingView{User: user, Overview: overview}
	if overview.Mode == "period" {
		view.CurrentSubscription, err = s.billing.GetCurrentSubscriptionSnapshot(ctx, userID, now)
		if err != nil {
			return nil, translateIntegrationError(err)
		}
		view.RecentSubscriptions, err = s.repo.RecentIntegrationSubscriptions(ctx, userID, now)
		if err != nil {
			return nil, translateIntegrationError(err)
		}
	}
	return view, nil
}

// Plans only includes finite, non-free prices accepted by the external grant API.
func (s *IntegrationService) Plans(ctx context.Context) (string, []BillingPlanView, error) {
	mode, err := s.billing.GetBillingMode(ctx)
	if err != nil {
		return "", nil, translateIntegrationError(err)
	}
	result := []BillingPlanView{}
	if mode != "period" {
		return mode, result, nil
	}
	plans, err := s.billing.ListPlans(ctx)
	if err != nil {
		return "", nil, translateIntegrationError(err)
	}
	for _, plan := range plans {
		if plan.Code == "free" {
			continue
		}
		prices := []BillingPriceView{}
		for _, price := range plan.Prices {
			if price.BillingInterval == domain.IntervalMonth || price.BillingInterval == domain.IntervalYear {
				prices = append(prices, price)
			}
		}
		if len(prices) != 0 {
			plan.Prices = prices
			result = append(result, plan)
		}
	}
	return mode, result, nil
}

func (s *IntegrationService) Fulfill(ctx context.Context, input domain.ExternalOrderInput) (*domain.ExternalOrderReceipt, error) {
	order, err := s.repo.FulfillExternalOrder(ctx, input)
	return order, translateIntegrationError(err)
}

func (s *IntegrationService) Order(ctx context.Context, orderNo string) (*domain.ExternalOrderReceipt, error) {
	order, err := s.repo.GetExternalOrder(ctx, orderNo)
	return order, translateIntegrationError(err)
}

// RevokeOrder takes back what an external order granted and is still unused.
func (s *IntegrationService) RevokeOrder(ctx context.Context, orderNo string) (*domain.ExternalOrderRevocation, error) {
	revocation, err := s.repo.RevokeExternalOrder(ctx, orderNo)
	return revocation, translateIntegrationError(err)
}

// SupersedeOrders revokes the other subscription orders of one store purchase
// after a plan change (see ExternalBillingRepository.SupersedeExternalOrders).
func (s *IntegrationService) SupersedeOrders(ctx context.Context, sourceKey string, keepPriceID uint, exceptOrderNo string) ([]domain.ExternalOrderRevocation, error) {
	revocations, err := s.repo.SupersedeExternalOrders(ctx, sourceKey, keepPriceID, exceptOrderNo)
	return revocations, translateIntegrationError(err)
}

func (s *IntegrationService) UpdateSubscriptionExpiry(ctx context.Context, input domain.ExternalSubscriptionExpiryChange) error {
	return translateIntegrationError(s.repo.UpdateExternalSubscriptionExpiry(ctx, input))
}
