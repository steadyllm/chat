package billing

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	appbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/response"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/transport/http/middleware"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const (
	iapRequestMaxBytes      = 64 << 10
	iapMaxTransactionsBatch = 20
)

// IAPHandler serves in-app purchases of the mobile store builds.
type IAPHandler struct {
	service           *appbilling.IAPService
	plans             iapPlanLister
	googleNotifyToken [sha256.Size]byte
	googleNotifySet   bool
	log               *zap.Logger
}

type iapPlanLister interface {
	ListPlans(ctx context.Context) ([]appbilling.BillingPlanView, error)
}

// NewIAPHandler returns nil when in-app purchases are not configured.
// googleNotificationToken authenticates Google Play's Pub/Sub push (?token=...).
func NewIAPHandler(service *appbilling.IAPService, plans iapPlanLister, googleNotificationToken string, log *zap.Logger) *IAPHandler {
	if service == nil {
		return nil
	}
	if log == nil {
		log = zap.NewNop()
	}
	handler := &IAPHandler{service: service, plans: plans, log: log}
	if token := strings.TrimSpace(googleNotificationToken); token != "" {
		handler.googleNotifyToken = sha256.Sum256([]byte(token))
		handler.googleNotifySet = true
	}
	return handler
}

// RegisterRoutes registers the signed-in routes.
func (h *IAPHandler) RegisterRoutes(authRequired *gin.RouterGroup, gate middleware.FeatureGate) {
	gating := authRequired.Group("", gate.Require("billingGating"))
	gating.GET("/billing/iap/catalog", h.Catalog)
	gating.POST("/billing/iap/apple/transactions", h.AppleTransactions)
	gating.POST("/billing/iap/google/purchases", h.GooglePurchases)
}

// RegisterPublicRoutes registers the store server notifications.
func (h *IAPHandler) RegisterPublicRoutes(publicGroup *gin.RouterGroup, gate middleware.FeatureGate) {
	gating := publicGroup.Group("", gate.Require("billingGating"))
	gating.POST("/billing/iap/apple/notifications", h.AppleNotification)
	gating.POST("/billing/iap/google/notifications", h.GoogleNotification)
}

// IAPCatalogProductResponse is one store product and what it grants.
type IAPCatalogProductResponse struct {
	ProductID       string `json:"productId"`
	Kind            string `json:"kind"`
	PlanID          uint   `json:"planId,omitempty"`
	PlanName        string `json:"planName,omitempty"`
	PriceID         uint   `json:"priceId,omitempty"`
	BillingInterval string `json:"billingInterval,omitempty"`
	Cycles          int    `json:"cycles,omitempty"`
	CreditNanousd   int64  `json:"creditNanousd,omitempty"`
}

// IAPCatalogResponse lists the store products and the user's account token.
type IAPCatalogResponse struct {
	Stores       []string                    `json:"stores"`
	AccountToken string                      `json:"accountToken"`
	Products     []IAPCatalogProductResponse `json:"products"`
}

// IAPResultResponse reports one store transaction.
type IAPResultResponse struct {
	Store           string `json:"store"`
	ProductID       string `json:"productId"`
	ExternalOrderNo string `json:"externalOrderNo,omitempty"`
	// Status is fulfilled, skipped (valid, nothing to grant) or failed.
	Status    string `json:"status"`
	ErrorCode string `json:"errorCode,omitempty"`
}

// IAPResultsResponse reports a batch of store transactions.
type IAPResultsResponse struct {
	Results []IAPResultResponse `json:"results"`
}

// AppleTransactionsRequest carries StoreKit 2 signed transactions (jwsRepresentation).
type AppleTransactionsRequest struct {
	SignedTransactions []string `json:"signedTransactions" binding:"required,min=1"`
}

// GooglePurchase is one Google Play purchase.
type GooglePurchase struct {
	ProductID     string `json:"productId" binding:"required"`
	PurchaseToken string `json:"purchaseToken" binding:"required"`
}

// GooglePurchasesRequest carries Google Play purchases.
type GooglePurchasesRequest struct {
	Purchases []GooglePurchase `json:"purchases" binding:"required,min=1"`
}

// Catalog godoc
// @Summary 应用内购买商品目录
// @Description 返回商店版手机 App 可购买的商品、对应的套餐，以及当前用户的购买账号标识（StoreKit appAccountToken / Google Play obfuscatedAccountId）
// @Tags billing
// @Produce json
// @Security BearerAuth
// @Success 200 {object} IAPCatalogResponse
// @Router /billing/iap/catalog [get]
func (h *IAPHandler) Catalog(c *gin.Context) {
	userID := middleware.MustUserID(c)
	plans, err := h.plans.ListPlans(c.Request.Context())
	if err != nil {
		response.InternalError(c, err)
		return
	}
	type priceInfo struct {
		planID   uint
		planName string
		interval string
	}
	prices := map[uint]priceInfo{}
	for _, plan := range plans {
		if !plan.IsActive {
			continue
		}
		for _, price := range plan.Prices {
			prices[price.ID] = priceInfo{planID: plan.ID, planName: plan.Name, interval: price.BillingInterval}
		}
	}
	products := []IAPCatalogProductResponse{}
	for _, product := range h.service.Products() {
		item := IAPCatalogProductResponse{
			ProductID:     product.ProductID,
			Kind:          product.Kind,
			PriceID:       product.PriceID,
			Cycles:        product.Cycles,
			CreditNanousd: product.CreditNanousd,
		}
		if product.PriceID != 0 {
			info, ok := prices[product.PriceID]
			if !ok {
				// The plan or price is disabled: do not offer what cannot be granted.
				continue
			}
			item.PlanID, item.PlanName, item.BillingInterval = info.planID, info.planName, info.interval
		}
		products = append(products, item)
	}
	response.Success(c, IAPCatalogResponse{
		Stores:       h.service.Stores(),
		AccountToken: h.service.AccountToken(userID),
		Products:     products,
	})
}

func bindIAPRequest(c *gin.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, iapRequestMaxBytes)
	if err := c.ShouldBindJSON(target); err != nil {
		response.InvalidRequestBody(c, err)
		return false
	}
	return true
}

func (h *IAPHandler) toResult(store string, productID string, result *appbilling.IAPResult, err error) IAPResultResponse {
	if err == nil && result != nil {
		return IAPResultResponse{Store: result.Store, ProductID: result.ProductID, ExternalOrderNo: result.ExternalOrderNo, Status: result.Status}
	}
	out := IAPResultResponse{Store: store, ProductID: productID, Status: "failed", ErrorCode: "iap.failed"}
	for _, known := range []error{
		appbilling.ErrIAPUnavailable, appbilling.ErrIAPInvalidPurchase, appbilling.ErrIAPUnknownProduct, appbilling.ErrIAPAccountMismatch,
		appbilling.ErrIntegrationInvalidInput, appbilling.ErrIntegrationConflict, appbilling.ErrIntegrationMode,
		appbilling.ErrIntegrationInactive, appbilling.ErrIntegrationNotFound, appbilling.ErrIntegrationOverflow,
	} {
		if errors.Is(err, known) {
			out.ErrorCode = errorCode(known)
			return out
		}
	}
	h.log.Error("in-app purchase failed", zap.String("store", store), zap.String("product_id", productID), zap.Error(err))
	return out
}

func errorCode(err error) string {
	var coded interface{ Code() string }
	if errors.As(err, &coded) {
		return coded.Code()
	}
	return "iap.failed"
}

// AppleTransactions godoc
// @Summary 提交 App Store 交易
// @Description 商店版 iOS App 在购买、恢复购买或启动时提交 StoreKit 2 签名交易，服务器验证后按交易号幂等发放订阅或充值
// @Tags billing
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param body body AppleTransactionsRequest true "签名交易"
// @Success 200 {object} IAPResultsResponse
// @Router /billing/iap/apple/transactions [post]
func (h *IAPHandler) AppleTransactions(c *gin.Context) {
	var req AppleTransactionsRequest
	if !bindIAPRequest(c, &req) {
		return
	}
	if len(req.SignedTransactions) > iapMaxTransactionsBatch {
		response.ErrorFrom(c, http.StatusBadRequest, appbilling.ErrIAPInvalidPurchase)
		return
	}
	userID := middleware.MustUserID(c)
	results := make([]IAPResultResponse, 0, len(req.SignedTransactions))
	for _, signed := range req.SignedTransactions {
		result, err := h.service.ApplyAppleTransaction(c.Request.Context(), signed, userID)
		results = append(results, h.toResult(appbilling.IAPStoreApple, "", result, err))
	}
	response.Success(c, IAPResultsResponse{Results: results})
}

// GooglePurchases godoc
// @Summary 提交 Google Play 购买
// @Description 商店版安卓 App 在购买、恢复购买或启动时提交购买凭证，服务器向 Google Play 核实后按订单号幂等发放订阅或充值，并确认或消耗该购买
// @Tags billing
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param body body GooglePurchasesRequest true "购买凭证"
// @Success 200 {object} IAPResultsResponse
// @Router /billing/iap/google/purchases [post]
func (h *IAPHandler) GooglePurchases(c *gin.Context) {
	var req GooglePurchasesRequest
	if !bindIAPRequest(c, &req) {
		return
	}
	if len(req.Purchases) > iapMaxTransactionsBatch {
		response.ErrorFrom(c, http.StatusBadRequest, appbilling.ErrIAPInvalidPurchase)
		return
	}
	userID := middleware.MustUserID(c)
	results := make([]IAPResultResponse, 0, len(req.Purchases))
	for _, purchase := range req.Purchases {
		result, err := h.service.ApplyGooglePurchase(c.Request.Context(), purchase.ProductID, purchase.PurchaseToken, userID)
		results = append(results, h.toResult(appbilling.IAPStoreGoogle, purchase.ProductID, result, err))
	}
	response.Success(c, IAPResultsResponse{Results: results})
}

// AppleNotificationRequest is an App Store Server Notification V2.
type AppleNotificationRequest struct {
	SignedPayload string `json:"signedPayload" binding:"required"`
}

// AppleNotification godoc
// @Summary App Store 服务器通知
// @Description App Store Server Notifications V2 回调。续费和购买通知按交易号幂等发放；退款等通知只记录
// @Tags billing
// @Accept json
// @Produce json
// @Param body body AppleNotificationRequest true "签名通知"
// @Success 200 {object} PaymentWebhookOKResponse
// @Router /billing/iap/apple/notifications [post]
func (h *IAPHandler) AppleNotification(c *gin.Context) {
	var req AppleNotificationRequest
	if !bindIAPRequest(c, &req) {
		return
	}
	notification, result, err := h.service.ApplyAppleNotification(c.Request.Context(), req.SignedPayload)
	fields := []zap.Field{}
	if notification != nil {
		fields = append(fields, zap.String("type", notification.NotificationType), zap.String("subtype", notification.Subtype),
			zap.String("uuid", notification.NotificationUUID))
	}
	if result != nil {
		fields = append(fields, zap.String("order_no", result.ExternalOrderNo), zap.String("status", result.Status))
	}
	if err != nil {
		h.log.Warn("app store notification rejected", append(fields, zap.Error(err))...)
		// Apple retries non-2xx answers; only a transient failure should be retried.
		if errors.Is(err, appbilling.ErrIAPInvalidPurchase) || errors.Is(err, appbilling.ErrIAPUnknownProduct) ||
			errors.Is(err, appbilling.ErrIAPAccountMismatch) || errors.Is(err, appbilling.ErrIntegrationInactive) {
			response.ErrorFrom(c, http.StatusBadRequest, appbilling.ErrIAPInvalidPurchase)
			return
		}
		response.InternalError(c, err)
		return
	}
	h.log.Info("app store notification", fields...)
	response.Success(c, PaymentWebhookOKResponse{OK: true})
}

type pubSubPush struct {
	Message struct {
		Data      string `json:"data"`
		MessageID string `json:"messageId"`
	} `json:"message"`
}

// GoogleNotification godoc
// @Summary Google Play 实时开发者通知
// @Description Pub/Sub 推送订阅回调，地址需带 ?token=<IAP_GOOGLE_NOTIFICATION_TOKEN>。通知只用于定位购买，状态总是向 Google Play 重新查询
// @Tags billing
// @Accept json
// @Produce json
// @Param token query string true "推送令牌"
// @Success 200 {object} PaymentWebhookOKResponse
// @Router /billing/iap/google/notifications [post]
func (h *IAPHandler) GoogleNotification(c *gin.Context) {
	candidate := sha256.Sum256([]byte(c.Query("token")))
	if !h.googleNotifySet || subtle.ConstantTimeCompare(candidate[:], h.googleNotifyToken[:]) != 1 {
		response.ErrorFrom(c, http.StatusUnauthorized, appbilling.ErrIAPUnavailable)
		return
	}
	var push pubSubPush
	if !bindIAPRequest(c, &push) {
		return
	}
	data, err := base64.StdEncoding.DecodeString(push.Message.Data)
	if err != nil {
		response.ErrorFrom(c, http.StatusBadRequest, appbilling.ErrIAPInvalidPurchase)
		return
	}
	var notification appbilling.GoogleNotification
	if err = json.Unmarshal(data, &notification); err != nil {
		response.ErrorFrom(c, http.StatusBadRequest, appbilling.ErrIAPInvalidPurchase)
		return
	}
	result, err := h.service.ApplyGoogleNotification(c.Request.Context(), notification)
	fields := []zap.Field{zap.String("message_id", push.Message.MessageID)}
	if result != nil {
		fields = append(fields, zap.String("order_no", result.ExternalOrderNo), zap.String("status", result.Status))
	}
	if err != nil {
		h.log.Warn("google play notification rejected", append(fields, zap.Error(err))...)
		// Pub/Sub redelivers non-2xx answers; acknowledge what can never succeed.
		if errors.Is(err, appbilling.ErrIAPInvalidPurchase) || errors.Is(err, appbilling.ErrIAPUnknownProduct) ||
			errors.Is(err, appbilling.ErrIAPAccountMismatch) || errors.Is(err, appbilling.ErrIntegrationInactive) {
			response.Success(c, PaymentWebhookOKResponse{OK: true})
			return
		}
		response.InternalError(c, err)
		return
	}
	h.log.Info("google play notification", fields...)
	response.Success(c, PaymentWebhookOKResponse{OK: true})
}
