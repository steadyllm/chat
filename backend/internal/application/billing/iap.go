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
	// Kind is "subscription" (an auto-renewable subscription; each paid store
	// period grants the plan for that period's own length, so a free trial or a
	// short sandbox period grants only its days) or "topup" (a consumable that
	// adds balance).
	Kind          string
	PriceID       uint
	CreditNanousd int64
}

// iapProductConfig is one entry of the IAP_PRODUCTS JSON.
type iapProductConfig struct {
	ProductID     string
	Kind          string `json:"kind"`
	PriceID       uint   `json:"priceId"`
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
			if product.PriceID == 0 || product.CreditNanousd != 0 {
				return nil, fmt.Errorf("IAP_PRODUCTS[%d]: a subscription needs priceId only", i)
			}
		case domain.ExternalOrderTopup:
			if product.CreditNanousd <= 0 || product.CreditNanousd > domain.MaxExternalCreditNanousd || product.PriceID != 0 {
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
	RevokeOrder(ctx context.Context, orderNo string) (*domain.ExternalOrderRevocation, error)
	SupersedeOrders(ctx context.Context, sourceKey string, keepPriceID uint, exceptOrderNo string) ([]domain.ExternalOrderRevocation, error)
}

// IAPConfig configures IAPService.
type IAPConfig struct {
	Products []IAPProduct
	// AccountTokenSecret signs account tokens; derive it from a server secret.
	AccountTokenSecret []byte
	AppleBundleID      string
	Apple              appleTransactionVerifier
	// AllowAppleSandbox grants sandbox transactions (TestFlight, App Review) to
	// every user. Off in production: sandbox purchases are free and renew every
	// few minutes. TestUserIDs grants them to listed accounts only.
	AllowAppleSandbox bool
	Google            googlePurchaseClient
	// AllowGoogleTest grants license-tester purchases to every user; off in
	// production for the same reason. TestUserIDs works here too.
	AllowGoogleTest bool
	// TestUserIDs may receive sandbox and test purchases even when the two
	// flags above are off: the App Review demo account, internal testers.
	TestUserIDs map[uint]bool
	Now         func() time.Time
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
	// IAPStatusRevoked: a store notification reported a refund or revocation and
	// what the purchase still had left was taken back (notifications only).
	IAPStatusRevoked = "revoked"
)

// allowsTestPurchase reports whether a sandbox or test purchase may be granted to userID.
func (s *IAPService) allowsTestPurchase(allowEveryone bool, userID uint) bool {
	return allowEveryone || s.cfg.TestUserIDs[userID]
}

// periodDays is the number of plan days a paid store period grants: from the
// later of its start and now until it ends, rounded up. Counting from now keeps
// a period reported late from reaching past what the store charged for.
func (s *IAPService) periodDays(start time.Time, end time.Time) int {
	if now := s.cfg.Now(); start.Before(now) {
		start = now
	}
	days := int((end.Sub(start) + 24*time.Hour - 1) / (24 * time.Hour))
	if days < 1 {
		days = 1
	}
	if days > domain.MaxExternalSubscriptionDays {
		days = domain.MaxExternalSubscriptionDays
	}
	return days
}

// grant records one store transaction as an external order. periodDays is the
// subscription length to grant (ignored for top-ups); quantity multiplies a top-up.
func (s *IAPService) grant(ctx context.Context, store string, orderNo string, sourceKey string, userID uint, product IAPProduct, periodDays int, quantity int) (*IAPResult, error) {
	input := domain.ExternalOrderInput{ExternalOrderNo: orderNo, Kind: product.Kind, UserID: userID, SourceKey: sourceKey}
	if product.Kind == domain.ExternalOrderSubscription {
		input.PriceID = product.PriceID
		input.DurationDays = periodDays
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

// revoke takes back what orderNo still has left. An order that was never
// granted (refunded before it reached Chat, family sharing) is not an error.
func (s *IAPService) revoke(ctx context.Context, store string, productID string, orderNo string) (*IAPResult, error) {
	if _, err := s.fulfiller.RevokeOrder(ctx, orderNo); err != nil && !errors.Is(err, ErrIntegrationNotFound) {
		return nil, err
	}
	return &IAPResult{Store: store, ProductID: productID, ExternalOrderNo: orderNo, Status: IAPStatusRevoked}, nil
}

func appleOrderNo(transaction *storepurchase.AppleTransaction) string {
	if transaction.Environment == "Sandbox" {
		return "apple-sandbox:" + transaction.TransactionID
	}
	return "apple:" + transaction.TransactionID
}

// appleSourceKey groups every transaction of one App Store subscription,
// renewals and plan changes within its subscription group alike.
func appleSourceKey(transaction *storepurchase.AppleTransaction) string {
	original := transaction.OriginalTransactionID
	if original == "" {
		original = transaction.TransactionID
	}
	if transaction.Environment == "Sandbox" {
		return "apple-sandbox-original:" + original
	}
	return "apple-original:" + original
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
	if transaction.Environment != "Production" && transaction.Environment != "Sandbox" {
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
	userID, err := s.purchaseUser(transaction.AppAccountToken, expectedUserID)
	if err != nil {
		return nil, err
	}
	if transaction.Environment == "Sandbox" && !s.allowsTestPurchase(s.cfg.AllowAppleSandbox, userID) {
		return nil, ErrIAPInvalidPurchase
	}
	orderNo := appleOrderNo(transaction)
	skipped := &IAPResult{Store: IAPStoreApple, ProductID: product.ProductID, ExternalOrderNo: orderNo, Status: IAPStatusSkipped}
	if transaction.InAppOwnershipType == "FAMILY_SHARED" {
		return skipped, nil
	}
	if transaction.RevocationDate > 0 {
		// Refunded or revoked: take back what it still has, if it was ever granted.
		if _, err := s.revoke(ctx, IAPStoreApple, product.ProductID, orderNo); err != nil {
			return nil, err
		}
		return skipped, nil
	}
	days := 0
	if product.Kind == domain.ExternalOrderSubscription {
		if transaction.ExpiresDate <= 0 || !time.UnixMilli(transaction.ExpiresDate).After(s.cfg.Now()) {
			// A period that already ended was either granted when it started or went
			// unused; granting it now would start a fresh period nobody paid for.
			return skipped, nil
		}
		days = s.periodDays(time.UnixMilli(transaction.PurchaseDate), time.UnixMilli(transaction.ExpiresDate))
	}
	result, err := s.grant(ctx, IAPStoreApple, orderNo, appleSourceKey(transaction), userID, product, days, transaction.Quantity)
	if err != nil || product.Kind != domain.ExternalOrderSubscription {
		return result, err
	}
	// A plan change within the subscription group: Apple refunds (upgrade) or
	// has used up (downgrade, crossgrade at renewal) the old plan's time, so the
	// old plan's orders give back what they have left.
	if _, err = s.fulfiller.SupersedeOrders(ctx, appleSourceKey(transaction), product.PriceID, orderNo); err != nil {
		return nil, err
	}
	return result, nil
}

// App Store Server Notification types that report a paid period or purchase.
// DID_CHANGE_RENEWAL_PREF reports one only with subtype UPGRADE, which starts
// the new plan at once (see appleGrantsNotification).
var appleGrantingNotifications = map[string]bool{
	"SUBSCRIBED":      true,
	"DID_RENEW":       true,
	"ONE_TIME_CHARGE": true,
}

// App Store Server Notification types that take a purchase back.
var appleRevokingNotifications = map[string]bool{
	"REFUND": true,
	"REVOKE": true,
}

func appleGrantsNotification(notification *storepurchase.AppleNotification) bool {
	return appleGrantingNotifications[notification.NotificationType] ||
		(notification.NotificationType == "DID_CHANGE_RENEWAL_PREF" && notification.Subtype == "UPGRADE")
}

// ApplyAppleNotification handles an App Store Server Notification V2. Payments
// are granted, refunds and revocations take back what the purchase has left,
// and other types (expirations, preference changes) are acknowledged only.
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
	grants, revokes := appleGrantsNotification(notification), appleRevokingNotifications[notification.NotificationType]
	if (!grants && !revokes) || notification.Data.SignedTransactionInfo == "" {
		return notification, nil, nil
	}
	transaction, err := s.cfg.Apple.VerifyTransaction(notification.Data.SignedTransactionInfo)
	if err != nil {
		return notification, nil, ErrIAPInvalidPurchase
	}
	if revokes {
		if transaction.BundleID != s.cfg.AppleBundleID {
			return notification, nil, ErrIAPInvalidPurchase
		}
		result, revokeErr := s.revoke(ctx, IAPStoreApple, transaction.ProductID, appleOrderNo(transaction))
		return notification, result, revokeErr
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

// purchaseUser finds the Chat user a purchase belongs to. Purchases made in the
// app carry the account token. Purchases made outside it (App Store offer codes,
// purchases started in the store) carry none: the signed-in user who reports
// them from a device holding the store account claims them, and the first claim
// of a transaction is final (its external order records the user). Server
// notifications cannot claim a purchase without a token.
func (s *IAPService) purchaseUser(accountToken string, expectedUserID uint) (uint, error) {
	if strings.TrimSpace(accountToken) == "" {
		if expectedUserID == 0 {
			return 0, ErrIAPAccountMismatch
		}
		return expectedUserID, nil
	}
	userID := s.UserFromAccountToken(accountToken)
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
	userID, err := s.purchaseUser(subscription.ExternalAccountIdentifiers.ObfuscatedExternalAccountID, expectedUserID)
	if err != nil {
		return nil, err
	}
	if subscription.TestPurchase != nil && !s.allowsTestPurchase(s.cfg.AllowGoogleTest, userID) {
		return nil, ErrIAPInvalidPurchase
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
	// The period's start is not reported per order; counting from now grants
	// what is left of the paid period, which is all of it for a fresh charge.
	result, err := s.grant(ctx, IAPStoreGoogle, orderNo, googleSourceKey(purchaseToken), userID, product, s.periodDays(s.cfg.Now(), expiry), 1)
	if err != nil {
		return nil, err
	}
	// A plan change (or resubscribe) replaces the linked purchase: Google
	// credits its unused time to this one, so its orders give that time back.
	if subscription.LinkedPurchaseToken != "" {
		if _, err = s.fulfiller.SupersedeOrders(ctx, googleSourceKey(subscription.LinkedPurchaseToken), 0, ""); err != nil {
			return nil, err
		}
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
	userID, err := s.purchaseUser(purchase.ObfuscatedExternalAccountID, expectedUserID)
	if err != nil {
		return nil, err
	}
	if purchase.PurchaseType != nil && *purchase.PurchaseType == 0 && !s.allowsTestPurchase(s.cfg.AllowGoogleTest, userID) {
		return nil, ErrIAPInvalidPurchase
	}
	orderNo := "google:" + purchase.OrderID
	if purchase.OrderID == "" {
		orderNo = "google-token:" + shortHash(purchaseToken)
	}
	// purchaseState 0 is purchased; 1 canceled; 2 pending (not paid yet).
	if purchase.PurchaseState != 0 {
		return &IAPResult{Store: IAPStoreGoogle, ProductID: product.ProductID, ExternalOrderNo: orderNo, Status: IAPStatusSkipped}, nil
	}
	result, err := s.grant(ctx, IAPStoreGoogle, orderNo, googleSourceKey(purchaseToken), userID, product, 0, purchase.Quantity)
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

// googleSourceKey groups the orders of one Google Play purchase token.
func googleSourceKey(purchaseToken string) string {
	return "google-purchase:" + shortHash(purchaseToken)
}

// googleSubscriptionRevoked is SUBSCRIPTION_REVOKED: refunded and ended at once.
const googleSubscriptionRevoked = 12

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
	case notification.VoidedPurchaseNotification != nil:
		// Refunded, charged back or canceled: the order id names the charge.
		event := notification.VoidedPurchaseNotification
		orderNo := "google-token:" + shortHash(event.PurchaseToken)
		if strings.TrimSpace(event.OrderID) != "" {
			orderNo = "google:" + strings.TrimSpace(event.OrderID)
		}
		if !domain.ValidExternalOrderNo(orderNo) {
			return nil, ErrIAPInvalidPurchase
		}
		return s.revoke(ctx, IAPStoreGoogle, "", orderNo)
	case notification.SubscriptionNotification != nil:
		event := notification.SubscriptionNotification
		if event.NotificationType == googleSubscriptionRevoked {
			return s.revokeGoogleSubscription(ctx, event.SubscriptionID, event.PurchaseToken)
		}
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

// revokeGoogleSubscription takes back the latest period of a revoked
// subscription. Its state is read back from Google, as for grants.
func (s *IAPService) revokeGoogleSubscription(ctx context.Context, productID string, purchaseToken string) (*IAPResult, error) {
	subscription, err := s.cfg.Google.Subscription(ctx, strings.TrimSpace(purchaseToken))
	if err != nil {
		if errors.Is(err, storepurchase.ErrGoogleNotFound) {
			return nil, ErrIAPInvalidPurchase
		}
		return nil, err
	}
	orderNo := "google-token:" + shortHash(purchaseToken)
	if subscription.LatestOrderID != "" {
		orderNo = "google:" + subscription.LatestOrderID
	}
	return s.revoke(ctx, IAPStoreGoogle, productID, orderNo)
}
