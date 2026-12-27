package billing

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	appauth "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/auth"
	appbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/billing"
	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	domainknowledgebase "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/knowledgebase"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/response"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/transport/http/middleware"
	"github.com/gin-gonic/gin"
)

// IntegrationHandler has an independent service credential. It does not create
// a user session, grant an admin role, or accept normal access/refresh tokens.
type IntegrationHandler struct {
	service   *appbilling.IntegrationService
	tokenHash [sha256.Size]byte
	settings  integrationBillingSettings
	accounts  integrationAccountDeleter
}

// integrationAccountDeleter deletes a Chat account whose owner deleted it at the
// identity provider (auth.Service.DeleteAccountForDeletedIdentity).
type integrationAccountDeleter interface {
	DeleteAccountForDeletedIdentity(ctx context.Context, userID uint, requestID string) error
}

// SetAccountDeleter enables POST /users/delete. The auth service is built after
// this handler, so the composition root wires it in afterwards.
func (h *IntegrationHandler) SetAccountDeleter(accounts integrationAccountDeleter) {
	if h != nil {
		h.accounts = accounts
	}
}

type integrationBillingSettings interface {
	RuntimeValuesByNamespace(context.Context, string) (map[string]string, error)
}

// NewIntegrationHandler returns nil when the integration is disabled. A configured
// credential must be 32 random bytes represented as 64 hex characters.
func NewIntegrationHandler(service *appbilling.IntegrationService, token string, settings integrationBillingSettings) (*IntegrationHandler, error) {
	if token == "" {
		return nil, nil
	}
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != 32 || service == nil {
		return nil, errors.New("BILLING_INTEGRATION_TOKEN must be 64 hex characters and integration service must be configured")
	}
	return &IntegrationHandler{service: service, tokenHash: sha256.Sum256([]byte(token)), settings: settings}, nil
}

func (h *IntegrationHandler) authorize(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	headers := c.Request.Header.Values("Authorization")
	if len(headers) != 1 || !strings.HasPrefix(headers[0], "Bearer ") {
		response.ErrorFrom(c, http.StatusUnauthorized, errIntegrationUnauthorized)
		c.Abort()
		return
	}
	candidate := sha256.Sum256([]byte(strings.TrimPrefix(headers[0], "Bearer ")))
	if subtle.ConstantTimeCompare(candidate[:], h.tokenHash[:]) != 1 {
		response.ErrorFrom(c, http.StatusUnauthorized, errIntegrationUnauthorized)
		c.Abort()
		return
	}
	c.Next()
}

func (h *IntegrationHandler) RegisterRoutes(group *gin.RouterGroup) {
	if h == nil {
		return
	}
	group.Use(h.authorize)
	group.GET("/plans", h.plans)
	group.PATCH("/prices/:id", h.updateSubscriptionPrice)
	group.GET("/users/resolve", h.resolveUser)
	group.POST("/users/delete", h.deleteUser)
	group.GET("/users/:id/billing", h.userBilling)
	group.POST("/subscriptions", h.subscription)
	group.POST("/subscriptions/expiry", h.subscriptionExpiry)
	group.POST("/topups", h.topup)
	group.GET("/orders/:order_no", h.order)
}

func integrationError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, appbilling.ErrIntegrationInvalidInput):
		response.ErrorFrom(c, http.StatusBadRequest, appbilling.ErrIntegrationInvalidInput)
	case errors.Is(err, appbilling.ErrIntegrationNotFound):
		response.ErrorFrom(c, http.StatusNotFound, appbilling.ErrIntegrationNotFound)
	case errors.Is(err, appbilling.ErrIntegrationConflict):
		response.ErrorFrom(c, http.StatusConflict, appbilling.ErrIntegrationConflict)
	case errors.Is(err, appbilling.ErrIntegrationMode):
		response.ErrorFrom(c, http.StatusConflict, appbilling.ErrIntegrationMode)
	case errors.Is(err, appbilling.ErrIntegrationInactive):
		response.ErrorFrom(c, http.StatusConflict, appbilling.ErrIntegrationInactive)
	case errors.Is(err, appbilling.ErrIntegrationIdentityChanged):
		response.ErrorFrom(c, http.StatusConflict, appbilling.ErrIntegrationIdentityChanged)
	case errors.Is(err, appbilling.ErrIntegrationOverflow):
		response.ErrorFrom(c, http.StatusConflict, appbilling.ErrIntegrationOverflow)
	case errors.Is(err, appbilling.ErrIntegrationSubscriptionChanged), errors.Is(err, appbilling.ErrIntegrationSubscriptionOverlap):
		response.ErrorFrom(c, http.StatusConflict, err)
	default:
		response.InternalError(c, err)
	}
}

// A small, strict JSON contract prevents unknown fields and trailing values from
// silently changing the meaning of a paid external order.
func decodeIntegrationRequest(c *gin.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		response.ErrorFrom(c, http.StatusBadRequest, appbilling.ErrIntegrationInvalidInput)
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		response.ErrorFrom(c, http.StatusBadRequest, appbilling.ErrIntegrationInvalidInput)
		return false
	}
	return true
}

func (h *IntegrationHandler) plans(c *gin.Context) {
	mode, plans, err := h.service.Plans(c.Request.Context())
	if err != nil {
		integrationError(c, err)
		return
	}
	var settings map[string]string
	if h.settings != nil {
		settings, err = h.settings.RuntimeValuesByNamespace(c.Request.Context(), "billing")
		if err != nil {
			integrationError(c, err)
			return
		}
	}
	response.Success(c, gin.H{
		"mode": mode, "topupEnabled": mode == "period" || mode == "usage", "plans": toPlanListResponse(plans),
		"usdToCNYRate":                   parsePositiveFloat(settings["usd_to_cny_rate"], 7.2),
		"subscriptionPriceUpdateEnabled": mode == "period",
	})
}

func (h *IntegrationHandler) updateSubscriptionPrice(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, strconv.IntSize)
	if err != nil || id == 0 {
		integrationError(c, appbilling.ErrIntegrationInvalidInput)
		return
	}
	var req struct {
		PlanID        uint   `json:"planID"`
		Interval      string `json:"billingInterval"`
		Currency      string `json:"currency"`
		ExpectedCents *int64 `json:"expectedAmountCents"`
		AmountCents   int64  `json:"amountCents"`
	}
	if !decodeIntegrationRequest(c, &req) {
		return
	}
	if req.ExpectedCents == nil {
		integrationError(c, appbilling.ErrIntegrationInvalidInput)
		return
	}
	if err := h.service.UpdateSubscriptionPrice(c.Request.Context(), domain.SubscriptionPriceChange{
		PlanID: req.PlanID, PriceID: uint(id), Interval: req.Interval, Currency: req.Currency,
		ExpectedCents: *req.ExpectedCents, AmountCents: req.AmountCents,
	}); err != nil {
		integrationError(c, err)
		return
	}
	response.Success(c, gin.H{"priceID": id, "amountCents": req.AmountCents})
}

func (h *IntegrationHandler) resolveUser(c *gin.Context) {
	user, err := h.service.ResolveUser(c.Request.Context(), c.Query("provider"), c.Query("subject"))
	if err != nil {
		integrationError(c, err)
		return
	}
	response.Success(c, toIntegrationUser(user))
}

type integrationDeleteUserRequest struct {
	Provider string `json:"provider"`
	Subject  string `json:"subject"`
}

// deleteUser deletes the Chat account bound to an identity whose owner deleted
// their account at the provider. Idempotent: an identity with no account
// answers deleted=false.
func (h *IntegrationHandler) deleteUser(c *gin.Context) {
	if h.accounts == nil {
		response.ErrorFrom(c, http.StatusNotFound, appbilling.ErrIntegrationNotFound)
		return
	}
	var req integrationDeleteUserRequest
	if !decodeIntegrationRequest(c, &req) {
		return
	}
	if strings.TrimSpace(req.Provider) == "" || strings.TrimSpace(req.Subject) == "" {
		response.ErrorFrom(c, http.StatusBadRequest, appbilling.ErrIntegrationInvalidInput)
		return
	}
	user, err := h.service.ResolveUser(c.Request.Context(), req.Provider, req.Subject)
	if errors.Is(err, appbilling.ErrIntegrationNotFound) {
		response.Success(c, gin.H{"deleted": false})
		return
	}
	if err != nil {
		integrationError(c, err)
		return
	}
	if err = h.accounts.DeleteAccountForDeletedIdentity(c.Request.Context(), user.UserID, middleware.MustRequestID(c)); err != nil {
		// Permanent refusals answer like the self-service deletion does, so the
		// caller stops retrying instead of treating them as server failures.
		switch {
		case errors.Is(err, appauth.ErrDeleteSuperAdminNotAllowed):
			response.ErrorFrom(c, http.StatusForbidden, err)
		case errors.Is(err, domainknowledgebase.ErrBuiltinFileOwnerDeleteBlocked):
			response.ErrorWithCode(c, http.StatusConflict, "knowledge_base.owner_file_reference")
		default:
			integrationError(c, err)
		}
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

func (h *IntegrationHandler) userBilling(c *gin.Context) {
	userID, err := strconv.ParseUint(c.Param("id"), 10, strconv.IntSize)
	if err != nil || userID == 0 {
		integrationError(c, appbilling.ErrIntegrationInvalidInput)
		return
	}
	view, err := h.service.UserBilling(c.Request.Context(), uint(userID))
	if err != nil {
		integrationError(c, err)
		return
	}
	recent := make([]integrationSubscriptionResponse, 0, len(view.RecentSubscriptions))
	for _, row := range view.RecentSubscriptions {
		planID := row.PlanID
		startsAt := row.StartsAt
		recent = append(recent, integrationSubscriptionResponse{
			SubscriptionID: row.SubscriptionID, PlanID: &planID, PriceID: row.PriceID,
			PlanName: row.PlanName, Status: row.Status, StartsAt: &startsAt, ExpiresAt: row.ExpiresAt,
		})
	}
	response.Success(c, gin.H{
		"user":                toIntegrationUser(view.User),
		"overview":            toBillingOverviewResponse(view.Overview),
		"currentSubscription": toIntegrationSubscription(view.CurrentSubscription),
		"recentSubscriptions": recent,
	})
}

type integrationTopupRequest struct {
	ExternalOrderNo  string `json:"externalOrderNo"`
	UserID           uint   `json:"userID"`
	CreditNanousd    int64  `json:"creditNanousd"`
	IdentityProvider string `json:"identityProvider"`
	IdentitySubject  string `json:"identitySubject"`
}

type integrationSubscriptionRequest struct {
	ExternalOrderNo  string `json:"externalOrderNo"`
	UserID           uint   `json:"userID"`
	PriceID          uint   `json:"priceID"`
	Cycles           int    `json:"cycles"`
	DurationDays     int    `json:"durationDays"`
	IdentityProvider string `json:"identityProvider"`
	IdentitySubject  string `json:"identitySubject"`
}

type integrationSubscriptionExpiryRequest struct {
	UserID            uint      `json:"userID"`
	SubscriptionID    uint      `json:"subscriptionID"`
	ExpectedExpiresAt time.Time `json:"expectedExpiresAt"`
	ExpiresAt         time.Time `json:"expiresAt"`
	Revoke            bool      `json:"revoke,omitempty"`
	IdentityProvider  string    `json:"identityProvider"`
	IdentitySubject   string    `json:"identitySubject"`
}

func (h *IntegrationHandler) topup(c *gin.Context) {
	var req integrationTopupRequest
	if !decodeIntegrationRequest(c, &req) {
		return
	}
	h.fulfill(c, domain.ExternalOrderInput{
		ExternalOrderNo: req.ExternalOrderNo, Kind: domain.ExternalOrderTopup, UserID: req.UserID, CreditNanousd: req.CreditNanousd,
		IdentityProvider: req.IdentityProvider, IdentitySubject: req.IdentitySubject,
	})
}

func (h *IntegrationHandler) subscription(c *gin.Context) {
	var req integrationSubscriptionRequest
	if !decodeIntegrationRequest(c, &req) {
		return
	}
	h.fulfill(c, domain.ExternalOrderInput{
		ExternalOrderNo: req.ExternalOrderNo, Kind: domain.ExternalOrderSubscription, UserID: req.UserID,
		PriceID: req.PriceID, Cycles: req.Cycles, DurationDays: req.DurationDays,
		IdentityProvider: req.IdentityProvider, IdentitySubject: req.IdentitySubject,
	})
}

func (h *IntegrationHandler) subscriptionExpiry(c *gin.Context) {
	var req integrationSubscriptionExpiryRequest
	if !decodeIntegrationRequest(c, &req) {
		return
	}
	expiresAt := req.ExpiresAt.UTC().Truncate(time.Microsecond)
	if err := h.service.UpdateSubscriptionExpiry(c.Request.Context(), domain.ExternalSubscriptionExpiryChange{
		UserID: req.UserID, SubscriptionID: req.SubscriptionID,
		ExpectedExpiresAt: req.ExpectedExpiresAt, ExpiresAt: expiresAt, Revoke: req.Revoke,
		IdentityProvider: req.IdentityProvider, IdentitySubject: req.IdentitySubject,
	}); err != nil {
		integrationError(c, err)
		return
	}
	if req.Revoke {
		response.Success(c, gin.H{"subscriptionID": req.SubscriptionID, "revoked": true})
		return
	}
	response.Success(c, gin.H{"subscriptionID": req.SubscriptionID, "expiresAt": expiresAt})
}

func (h *IntegrationHandler) fulfill(c *gin.Context, input domain.ExternalOrderInput) {
	if !input.Valid() {
		integrationError(c, appbilling.ErrIntegrationInvalidInput)
		return
	}
	order, err := h.service.Fulfill(c.Request.Context(), input)
	if err != nil {
		integrationError(c, err)
		return
	}
	response.Success(c, toIntegrationReceipt(order))
}

func (h *IntegrationHandler) order(c *gin.Context) {
	order, err := h.service.Order(c.Request.Context(), c.Param("order_no"))
	if err != nil {
		integrationError(c, err)
		return
	}
	response.Success(c, toIntegrationReceipt(order))
}

type integrationSubscriptionResponse struct {
	SubscriptionID uint       `json:"subscriptionID,omitempty"`
	PriceID        uint       `json:"priceID,omitempty"`
	PlanID         *uint      `json:"planID"`
	PlanName       string     `json:"planName"`
	Tier           string     `json:"tier"`
	Status         string     `json:"status"`
	StartsAt       *time.Time `json:"startsAt,omitempty"`
	ExpiresAt      *time.Time `json:"expiresAt"`
}

func toIntegrationSubscription(item *appbilling.UserSubscriptionSnapshot) *integrationSubscriptionResponse {
	if item == nil {
		return nil
	}
	return &integrationSubscriptionResponse{
		SubscriptionID: item.SubscriptionID, PriceID: item.PriceID, PlanID: item.PlanID,
		PlanName: item.PlanName, Tier: item.Tier, Status: item.Status, ExpiresAt: item.ExpiresAt,
	}
}

type integrationUserResponse struct {
	UserID uint   `json:"userID"`
	Status string `json:"status"`
}

func toIntegrationUser(user *domain.IntegrationUser) integrationUserResponse {
	return integrationUserResponse{UserID: user.UserID, Status: user.Status}
}

type integrationReceiptResponse struct {
	ExternalOrderNo        string     `json:"externalOrderNo"`
	Kind                   string     `json:"kind"`
	UserID                 uint       `json:"userID"`
	PriceID                uint       `json:"priceID,omitempty"`
	Cycles                 int        `json:"cycles,omitempty"`
	DurationDays           int        `json:"durationDays,omitempty"`
	CreditNanousd          int64      `json:"creditNanousd,omitempty"`
	Status                 string     `json:"status"`
	PlanID                 uint       `json:"planID,omitempty"`
	SubscriptionID         uint       `json:"subscriptionID,omitempty"`
	GrantedDurationSeconds int64      `json:"grantedDurationSeconds,omitempty"`
	SubscriptionStartAt    *time.Time `json:"subscriptionStartAt,omitempty"`
	SubscriptionEndAt      *time.Time `json:"subscriptionEndAt,omitempty"`
	BalanceTransactionID   uint       `json:"balanceTransactionID,omitempty"`
	BalanceAfterNanousd    *int64     `json:"balanceAfterNanousd,omitempty"`
	FulfilledAt            time.Time  `json:"fulfilledAt"`
}

func toIntegrationReceipt(order *domain.ExternalOrderReceipt) integrationReceiptResponse {
	return integrationReceiptResponse{
		ExternalOrderNo: order.ExternalOrderNo, Kind: order.Kind, UserID: order.UserID,
		PriceID: order.PriceID, Cycles: order.Cycles, DurationDays: order.DurationDays, CreditNanousd: order.CreditNanousd,
		Status: order.Status, PlanID: order.PlanID, SubscriptionID: order.SubscriptionID, GrantedDurationSeconds: order.GrantedDurationSeconds,
		SubscriptionStartAt: order.SubscriptionStartAt, SubscriptionEndAt: order.SubscriptionEndAt,
		BalanceTransactionID: order.BalanceTransactionID, BalanceAfterNanousd: order.BalanceAfterNanousd, FulfilledAt: order.FulfilledAt,
	}
}
