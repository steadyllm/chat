package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/ports/storepurchase"
)

// In-app purchases for the store builds of the mobile app (App Store, Google Play).
//
// Apple and Google take the payment; Chat only grants what was paid for, through
// the same idempotent external-order path the user center uses
// (IntegrationService.Fulfill). Every store transaction becomes one external
// order numbered after the store's own id ("apple:<transactionId>",
// "google:<orderId>"), so the device, a restore and the store's server
// notification can all report the same purchase without granting it twice.
//
// Purchases are tied to a Chat user through an account token the server issues
// (StoreKit appAccountToken, Play obfuscatedAccountId). The token carries the
// user id and an HMAC, so renewal notifications that arrive without a signed-in
// device still find their user, and a token cannot be forged for another user.

// IAP stores.
const (
	IAPStoreApple  = "apple"
	IAPStoreGoogle = "google"
)

// IAPProduct maps one store product id to what Chat grants for it.
type IAPProduct struct {
	ProductID string
	// Kind is "subscription" (an auto-renewable subscription, one period per
	// store transaction) or "topup" (a consumable that adds balance).
	Kind          string
	PriceID       uint
	Cycles        int
	CreditNanousd int64
}

// iapProductConfig is one entry of the IAP_PRODUCTS JSON.
type iapProductConfig struct {
	ProductID     string
	Kind          string `json:"kind"`
	PriceID       uint   `json:"priceId"`
	Cycles        int    `json:"cycles"`
	CreditNanousd int64  `json:"creditNanousd"`
}

// ParseIAPProducts reads the product catalog JSON (IAP_PRODUCTS).
func ParseIAPProducts(raw string) ([]IAPProduct, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var entries []iapProductConfig
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, fmt.Errorf("IAP_PRODUCTS: %w", err)
	}
	products := make([]IAPProduct, len(entries))
	for i, entry := range entries {
		products[i] = IAPProduct(entry)
	}
	seen := map[string]bool{}
	for i, product := range products {
		product.ProductID = strings.TrimSpace(product.ProductID)
		if product.ProductID == "" || len(product.ProductID) > 100 || seen[product.ProductID] {
			return nil, fmt.Errorf("IAP_PRODUCTS[%d]: productId must be unique and non-empty", i)
		}
		seen[product.ProductID] = true
		switch product.Kind {
		case domain.ExternalOrderSubscription:
			if product.Cycles == 0 {
				product.Cycles = 1
			}
			if product.PriceID == 0 || product.Cycles < 1 || product.Cycles > 120 || product.CreditNanousd != 0 {
				return nil, fmt.Errorf("IAP_PRODUCTS[%d]: a subscription needs priceId and 1-120 cycles", i)
			}
		case domain.ExternalOrderTopup:
			if product.CreditNanousd <= 0 || product.CreditNanousd > domain.MaxExternalCreditNanousd || product.PriceID != 0 || product.Cycles != 0 {
				return nil, fmt.Errorf("IAP_PRODUCTS[%d]: a topup needs a positive creditNanousd only", i)
			}
		default:
			return nil, fmt.Errorf("IAP_PRODUCTS[%d]: kind must be subscription or topup", i)
		}
		products[i] = product
	}
	return products, nil
}

type appleTransactionVerifier interface {
	VerifyTransaction(token string) (*storepurchase.AppleTransaction, error)
	VerifyNotification(signedPayload string) (*storepurchase.AppleNotification, error)
}

type googlePurchaseClient interface {
	PackageName() string
	Subscription(ctx context.Context, purchaseToken string) (*storepurchase.GoogleSubscription, error)
	AcknowledgeSubscription(ctx context.Context, productID string, purchaseToken string) error
	Product(ctx context.Context, productID string, purchaseToken string) (*storepurchase.GoogleProductPurchase, error)
	ConsumeProduct(ctx context.Context, productID string, purchaseToken string) error
}

type iapFulfiller interface {
	Fulfill(ctx context.Context, input domain.ExternalOrderInput) (*domain.ExternalOrderReceipt, error)
}

// IAPConfig configures IAPService.
type IAPConfig struct {
	Products []IAPProduct
	// AccountTokenSecret signs account tokens; derive it from a server secret.
	AccountTokenSecret []byte
	AppleBundleID      string
	Apple              appleTransactionVerifier
	// AllowAppleSandbox accepts sandbox transactions (TestFlight, App Review).
	AllowAppleSandbox bool
	Google            googlePurchaseClient
	// AllowGoogleTest accepts license-tester purchases (internal testing, review).
	AllowGoogleTest bool
	Now             func() time.Time
}

// IAPService verifies store purchases and grants them.
type IAPService struct {
	cfg       IAPConfig
	products  map[string]IAPProduct
	fulfiller iapFulfiller
}

// NewIAPService returns nil when no product is configured.
func NewIAPService(cfg IAPConfig, fulfiller iapFulfiller) *IAPService {
	if len(cfg.Products) == 0 || fulfiller == nil || len(cfg.AccountTokenSecret) == 0 {
		return nil
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	products := make(map[string]IAPProduct, len(cfg.Products))
	for _, product := range cfg.Products {
		products[product.ProductID] = product
	}
	return &IAPService{cfg: cfg, products: products, fulfiller: fulfiller}
}

// Stores lists the stores this server can verify purchases for.
func (s *IAPService) Stores() []string {
	stores := []string{}
	if s == nil {
		return stores
	}
	if s.cfg.Apple != nil && s.cfg.AppleBundleID != "" {
		stores = append(stores, IAPStoreApple)
	}
	if s.cfg.Google != nil {
		stores = append(stores, IAPStoreGoogle)
	}
	return stores
}

// Products lists the configured store products.
func (s *IAPService) Products() []IAPProduct {
	if s == nil {
		return nil
	}
	return append([]IAPProduct(nil), s.cfg.Products...)
}

// AccountToken is the user's UUID for StoreKit appAccountToken and Play obfuscatedAccountId:
// the user id in the first four bytes, an HMAC of it in the rest, version 8 (custom).
func (s *IAPService) AccountToken(userID uint) string {
	if s == nil || userID == 0 || uint64(userID) > 0xffffffff {
		return ""
	}
	return formatUUID(s.accountTokenBytes(uint32(userID)))
}

func (s *IAPService) accountTokenBytes(userID uint32) [16]byte {
	var raw [16]byte
	binary.BigEndian.PutUint32(raw[:4], userID)
	mac := hmac.New(sha256.New, s.cfg.AccountTokenSecret)
	mac.Write([]byte("steadyllm-iap-account:"))
	mac.Write(raw[:4])
	copy(raw[4:], mac.Sum(nil)[:12])
	raw[6] = (raw[6] & 0x0f) | 0x80
	raw[8] = (raw[8] & 0x3f) | 0x80
	return raw
}

// UserFromAccountToken returns the user an account token was issued to, or 0.
func (s *IAPService) UserFromAccountToken(token string) uint {
	raw, ok := parseUUID(token)
	if !ok {
		return 0
	}
	userID := binary.BigEndian.Uint32(raw[:4])
	if userID == 0 {
		return 0
	}
	expected := s.accountTokenBytes(userID)
	if !hmac.Equal(expected[:], raw[:]) {
		return 0
	}
	return uint(userID)
}

func formatUUID(raw [16]byte) string {
	encoded := hex.EncodeToString(raw[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

func parseUUID(value string) ([16]byte, bool) {
	var raw [16]byte
	compact := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(value)), "-", "")
	if len(compact) != 32 {
		return raw, false
	}
	decoded, err := hex.DecodeString(compact)
	if err != nil {
		return raw, false
	}
	copy(raw[:], decoded)
	return raw, true
}

// IAPResult reports what one store transaction did.
type IAPResult struct {
	Store           string
	ProductID       string
	ExternalOrderNo string
	Status          string
	Receipt         *domain.ExternalOrderReceipt
}

// IAP result statuses.
const (
	// IAPStatusFulfilled: granted now or earlier (the receipt is the same either way).
	IAPStatusFulfilled = "fulfilled"
	// IAPStatusSkipped: valid but nothing to grant (expired period, refunded, pending, family sharing).
	IAPStatusSkipped = "skipped"
)

func (s *IAPService) grant(ctx context.Context, store string, orderNo string, userID uint, product IAPProduct, quantity int) (*IAPResult, error) {
	input := domain.ExternalOrderInput{ExternalOrderNo: orderNo, Kind: product.Kind, UserID: userID}
	if product.Kind == domain.ExternalOrderSubscription {
		input.PriceID = product.PriceID
		input.Cycles = product.Cycles
	} else {
		if quantity < 1 {
			quantity = 1
		}
		if product.CreditNanousd > domain.MaxExternalCreditNanousd/int64(quantity) {
			return nil, ErrIAPInvalidPurchase
		}
		input.CreditNanousd = product.CreditNanousd * int64(quantity)
	}
	if !input.Valid() {
		return nil, ErrIAPInvalidPurchase
	}
	receipt, err := s.fulfiller.Fulfill(ctx, input)
	if err != nil {
		return nil, err
	}
	return &IAPResult{Store: store, ProductID: product.ProductID, ExternalOrderNo: orderNo, Status: IAPStatusFulfilled, Receipt: receipt}, nil
}

// ApplyAppleTransaction verifies a StoreKit 2 signed transaction and grants it.
// expectedUserID is the signed-in user reporting it from a device, or 0 for a
// server notification. A purchase made for another account is refused.
func (s *IAPService) ApplyAppleTransaction(ctx context.Context, signedTransaction string, expectedUserID uint) (*IAPResult, error) {
	if s == nil || s.cfg.Apple == nil || s.cfg.AppleBundleID == "" {
		return nil, ErrIAPUnavailable
	}
	transaction, err := s.cfg.Apple.VerifyTransaction(signedTransaction)
	if err != nil {
		return nil, ErrIAPInvalidPurchase
	}
	return s.applyApple(ctx, transaction, expectedUserID)
}

func (s *IAPService) applyApple(ctx context.Context, transaction *storepurchase.AppleTransaction, expectedUserID uint) (*IAPResult, error) {
	if transaction.BundleID != s.cfg.AppleBundleID {
		return nil, ErrIAPInvalidPurchase
	}
	if transaction.Environment != "Production" && !(transaction.Environment == "Sandbox" && s.cfg.AllowAppleSandbox) {
		return nil, ErrIAPInvalidPurchase
	}
	product, ok := s.products[transaction.ProductID]
	if !ok {
		return nil, ErrIAPUnknownProduct
	}
	wantType := storepurchase.AppleTypeConsumable
	if product.Kind == domain.ExternalOrderSubscription {
		wantType = storepurchase.AppleTypeAutoRenewable
	}
	if transaction.Type != wantType {
		return nil, ErrIAPInvalidPurchase
	}
	userID := s.UserFromAccountToken(transaction.AppAccountToken)
	if userID == 0 {
		return nil, ErrIAPAccountMismatch
	}
	if expectedUserID != 0 && userID != expectedUserID {
		return nil, ErrIAPAccountMismatch
	}
	orderNo := "apple:" + transaction.TransactionID
	if transaction.Environment == "Sandbox" {
		orderNo = "apple-sandbox:" + transaction.TransactionID
	}
	skipped := &IAPResult{Store: IAPStoreApple, ProductID: product.ProductID, ExternalOrderNo: orderNo, Status: IAPStatusSkipped}
	if transaction.RevocationDate > 0 || transaction.InAppOwnershipType == "FAMILY_SHARED" {
		return skipped, nil
	}
	if product.Kind == domain.ExternalOrderSubscription && transaction.ExpiresDate > 0 &&
		time.UnixMilli(transaction.ExpiresDate).Before(s.cfg.Now()) {
		// A period that already ended was either granted when it started or went
		// unused; granting it now would start a fresh period nobody paid for.
		return skipped, nil
	}
	return s.grant(ctx, IAPStoreApple, orderNo, userID, product, transaction.Quantity)
}

// App Store Server Notification types that report a paid period or purchase.
var appleGrantingNotifications = map[string]bool{
	"SUBSCRIBED":      true,
	"DID_RENEW":       true,
	"ONE_TIME_CHARGE": true,
}

// ApplyAppleNotification handles an App Store Server Notification V2. Types that
// do not report a payment (refunds, expirations, preference changes) are
// acknowledged without a grant; Chat has no automatic revocation.
func (s *IAPService) ApplyAppleNotification(ctx context.Context, signedPayload string) (*storepurchase.AppleNotification, *IAPResult, error) {
	if s == nil || s.cfg.Apple == nil || s.cfg.AppleBundleID == "" {
		return nil, nil, ErrIAPUnavailable
	}
	notification, err := s.cfg.Apple.VerifyNotification(signedPayload)
	if err != nil {
		return nil, nil, ErrIAPInvalidPurchase
	}
	if notification.Data.BundleID != s.cfg.AppleBundleID {
		return notification, nil, ErrIAPInvalidPurchase
	}
	if !appleGrantingNotifications[notification.NotificationType] || notification.Data.SignedTransactionInfo == "" {
		return notification, nil, nil
	}
	transaction, err := s.cfg.Apple.VerifyTransaction(notification.Data.SignedTransactionInfo)
	if err != nil {
		return notification, nil, ErrIAPInvalidPurchase
	}
	result, err := s.applyApple(ctx, transaction, 0)
	return notification, result, err
}

// ApplyGooglePurchase verifies a Google Play purchase token with the Play
// Developer API and grants it. expectedUserID works as for Apple.
func (s *IAPService) ApplyGooglePurchase(ctx context.Context, productID string, purchaseToken string, expectedUserID uint) (*IAPResult, error) {
	if s == nil || s.cfg.Google == nil {
		return nil, ErrIAPUnavailable
	}
	productID = strings.TrimSpace(productID)
	purchaseToken = strings.TrimSpace(purchaseToken)
	if purchaseToken == "" || len(purchaseToken) > 4096 {
		return nil, ErrIAPInvalidPurchase
	}
	product, ok := s.products[productID]
	if !ok {
		return nil, ErrIAPUnknownProduct
	}
	if product.Kind == domain.ExternalOrderSubscription {
		return s.applyGoogleSubscription(ctx, product, purchaseToken, expectedUserID)
	}
	return s.applyGoogleProduct(ctx, product, purchaseToken, expectedUserID)
}

func (s *IAPService) checkGoogleUser(accountID string, expectedUserID uint) (uint, error) {
	userID := s.UserFromAccountToken(accountID)
	if userID == 0 || (expectedUserID != 0 && userID != expectedUserID) {
		return 0, ErrIAPAccountMismatch
	}
	return userID, nil
}

func (s *IAPService) applyGoogleSubscription(ctx context.Context, product IAPProduct, purchaseToken string, expectedUserID uint) (*IAPResult, error) {
	subscription, err := s.cfg.Google.Subscription(ctx, purchaseToken)
	if err != nil {
		if errors.Is(err, storepurchase.ErrGoogleNotFound) {
			return nil, ErrIAPInvalidPurchase
		}
		return nil, err
	}
	if subscription.TestPurchase != nil && !s.cfg.AllowGoogleTest {
		return nil, ErrIAPInvalidPurchase
	}
	var expiry time.Time
	found := false
	for _, item := range subscription.LineItems {
		if item.ProductID != product.ProductID {
			continue
		}
		found = true
		if parsed, parseErr := time.Parse(time.RFC3339Nano, item.ExpiryTime); parseErr == nil {
			expiry = parsed
		}
	}
	if !found {
		return nil, ErrIAPInvalidPurchase
	}
	userID, err := s.checkGoogleUser(subscription.ExternalAccountIdentifiers.ObfuscatedExternalAccountID, expectedUserID)
	if err != nil {
		return nil, err
	}
	orderNo := "google:" + subscription.LatestOrderID
	if subscription.LatestOrderID == "" {
		orderNo = "google-token:" + shortHash(purchaseToken)
	}
	skipped := &IAPResult{Store: IAPStoreGoogle, ProductID: product.ProductID, ExternalOrderNo: orderNo, Status: IAPStatusSkipped}
	switch subscription.SubscriptionState {
	case storepurchase.GoogleSubscriptionActive, storepurchase.GoogleSubscriptionInGrace, storepurchase.GoogleSubscriptionCanceled:
		// Canceled still means the current period was paid for, until it expires.
	default:
		return skipped, nil
	}
	if expiry.IsZero() || expiry.Before(s.cfg.Now()) {
		return skipped, nil
	}
	result, err := s.grant(ctx, IAPStoreGoogle, orderNo, userID, product, 1)
	if err != nil {
		return nil, err
	}
	// Acknowledge only after the grant: an unacknowledged purchase is refunded
	// by Google after three days, which is the right outcome if granting failed.
	if subscription.NeedsAcknowledgement() {
		if err = s.cfg.Google.AcknowledgeSubscription(ctx, product.ProductID, purchaseToken); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (s *IAPService) applyGoogleProduct(ctx context.Context, product IAPProduct, purchaseToken string, expectedUserID uint) (*IAPResult, error) {
	purchase, err := s.cfg.Google.Product(ctx, product.ProductID, purchaseToken)
	if err != nil {
		if errors.Is(err, storepurchase.ErrGoogleNotFound) {
			return nil, ErrIAPInvalidPurchase
		}
		return nil, err
	}
	if purchase.PurchaseType != nil && *purchase.PurchaseType == 0 && !s.cfg.AllowGoogleTest {
		return nil, ErrIAPInvalidPurchase
	}
	userID, err := s.checkGoogleUser(purchase.ObfuscatedExternalAccountID, expectedUserID)
	if err != nil {
		return nil, err
	}
	orderNo := "google:" + purchase.OrderID
	if purchase.OrderID == "" {
		orderNo = "google-token:" + shortHash(purchaseToken)
	}
	// purchaseState 0 is purchased; 1 canceled; 2 pending (not paid yet).
	if purchase.PurchaseState != 0 {
		return &IAPResult{Store: IAPStoreGoogle, ProductID: product.ProductID, ExternalOrderNo: orderNo, Status: IAPStatusSkipped}, nil
	}
	result, err := s.grant(ctx, IAPStoreGoogle, orderNo, userID, product, purchase.Quantity)
	if err != nil {
		return nil, err
	}
	// Consuming lets the user buy the same top-up again. A repeat report of a
	// consumed purchase replays the same receipt above, so this is idempotent.
	if purchase.ConsumptionState == 0 {
		if err = s.cfg.Google.ConsumeProduct(ctx, product.ProductID, purchaseToken); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// Google Play real-time developer notification types for subscriptions that
// report a paid period (RECOVERED, RENEWED, PURCHASED, RESTARTED).
var googleGrantingSubscriptionNotifications = map[int]bool{1: true, 2: true, 4: true, 7: true}

// GoogleNotification is a decoded Real-time Developer Notification.
type GoogleNotification = storepurchase.GoogleNotification

// ApplyGoogleNotification handles a real-time developer notification. The
// notification only names the purchase; its state is always read back from the
// Play Developer API, so a forged notification cannot grant anything.
func (s *IAPService) ApplyGoogleNotification(ctx context.Context, notification GoogleNotification) (*IAPResult, error) {
	if s == nil || s.cfg.Google == nil {
		return nil, ErrIAPUnavailable
	}
	if notification.PackageName != s.cfg.Google.PackageName() {
		return nil, ErrIAPInvalidPurchase
	}
	switch {
	case notification.SubscriptionNotification != nil:
		event := notification.SubscriptionNotification
		if !googleGrantingSubscriptionNotifications[event.NotificationType] {
			return nil, nil
		}
		return s.ApplyGooglePurchase(ctx, event.SubscriptionID, event.PurchaseToken, 0)
	case notification.OneTimeProductNotification != nil:
		event := notification.OneTimeProductNotification
		// 1 is ONE_TIME_PRODUCT_PURCHASED.
		if event.NotificationType != 1 {
			return nil, nil
		}
		return s.ApplyGooglePurchase(ctx, event.SKU, event.PurchaseToken, 0)
	default:
		return nil, nil
	}
}

func shortHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:16])
}
