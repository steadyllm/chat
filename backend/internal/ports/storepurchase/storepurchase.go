// Package storepurchase 定义应用商店内购（App Store、Google Play）端口的数据契约：
// infra/payment/storeiap 校验并解码商店凭证，application/billing 据此发放订阅和充值。
package storepurchase

import "errors"

var (
	// ErrInvalidSignature means an App Store signed payload failed verification.
	ErrInvalidSignature = errors.New("storepurchase: invalid App Store signature")
	// ErrMalformedPayload means a verified App Store payload could not be decoded.
	ErrMalformedPayload = errors.New("storepurchase: malformed App Store payload")
	// ErrGoogleNotFound means Google Play does not know the purchase token.
	ErrGoogleNotFound = errors.New("storepurchase: Google Play purchase not found")
)

// AppleTransaction is the decoded JWSTransactionDecodedPayload fields this app uses.
type AppleTransaction struct {
	TransactionID         string `json:"transactionId"`
	OriginalTransactionID string `json:"originalTransactionId"`
	BundleID              string `json:"bundleId"`
	ProductID             string `json:"productId"`
	Type                  string `json:"type"`
	AppAccountToken       string `json:"appAccountToken"`
	Quantity              int    `json:"quantity"`
	PurchaseDate          int64  `json:"purchaseDate"`
	ExpiresDate           int64  `json:"expiresDate"`
	RevocationDate        int64  `json:"revocationDate"`
	Environment           string `json:"environment"`
	InAppOwnershipType    string `json:"inAppOwnershipType"`
}

// Apple transaction types (JWSTransactionDecodedPayload.type).
const (
	AppleTypeAutoRenewable = "Auto-Renewable Subscription"
	AppleTypeConsumable    = "Consumable"
)

// AppleNotification is the decoded App Store Server Notification V2 fields this app uses.
type AppleNotification struct {
	NotificationType string                `json:"notificationType"`
	Subtype          string                `json:"subtype"`
	NotificationUUID string                `json:"notificationUUID"`
	Data             AppleNotificationData `json:"data"`
}

// AppleNotificationData is the data object of an App Store Server Notification V2.
type AppleNotificationData struct {
	BundleID              string `json:"bundleId"`
	Environment           string `json:"environment"`
	SignedTransactionInfo string `json:"signedTransactionInfo"`
}

// GoogleSubscription is the SubscriptionPurchaseV2 fields this app uses.
type GoogleSubscription struct {
	LatestOrderID              string                           `json:"latestOrderId"`
	SubscriptionState          string                           `json:"subscriptionState"`
	AcknowledgementState       string                           `json:"acknowledgementState"`
	LinkedPurchaseToken        string                           `json:"linkedPurchaseToken"`
	TestPurchase               *struct{}                        `json:"testPurchase"`
	ExternalAccountIdentifiers GoogleExternalAccountIdentifiers `json:"externalAccountIdentifiers"`
	LineItems                  []GoogleSubscriptionLineItem     `json:"lineItems"`
}

// GoogleExternalAccountIdentifiers carries the account token set at purchase time.
type GoogleExternalAccountIdentifiers struct {
	ObfuscatedExternalAccountID string `json:"obfuscatedExternalAccountId"`
}

// GoogleSubscriptionLineItem is one product of a subscription purchase.
type GoogleSubscriptionLineItem struct {
	ProductID  string `json:"productId"`
	ExpiryTime string `json:"expiryTime"`
}

// Subscription states (SubscriptionPurchaseV2.subscriptionState) that mean the
// latest period was paid for.
const (
	GoogleSubscriptionActive     = "SUBSCRIPTION_STATE_ACTIVE"
	GoogleSubscriptionInGrace    = "SUBSCRIPTION_STATE_IN_GRACE_PERIOD"
	GoogleSubscriptionCanceled   = "SUBSCRIPTION_STATE_CANCELED"
	googleAcknowledgementPending = "ACKNOWLEDGEMENT_STATE_PENDING"
)

// NeedsAcknowledgement reports whether the purchase still has to be acknowledged.
func (s *GoogleSubscription) NeedsAcknowledgement() bool {
	return s.AcknowledgementState == googleAcknowledgementPending
}

// GoogleProductPurchase is the ProductPurchase fields this app uses.
type GoogleProductPurchase struct {
	OrderID                     string `json:"orderId"`
	PurchaseState               int    `json:"purchaseState"`
	ConsumptionState            int    `json:"consumptionState"`
	Quantity                    int    `json:"quantity"`
	ObfuscatedExternalAccountID string `json:"obfuscatedExternalAccountId"`
	PurchaseType                *int   `json:"purchaseType"`
}

// GoogleNotification is the decoded Real-time Developer Notification fields this app uses.
type GoogleNotification struct {
	PackageName                string                            `json:"packageName"`
	SubscriptionNotification   *GoogleSubscriptionNotification   `json:"subscriptionNotification"`
	OneTimeProductNotification *GoogleOneTimeProductNotification `json:"oneTimeProductNotification"`
	VoidedPurchaseNotification *GoogleVoidedPurchaseNotification `json:"voidedPurchaseNotification"`
}

// GoogleVoidedPurchaseNotification reports a refunded, charged-back or canceled purchase.
type GoogleVoidedPurchaseNotification struct {
	PurchaseToken string `json:"purchaseToken"`
	OrderID       string `json:"orderId"`
	// ProductType is 1 for a subscription, 2 for a one-time product.
	ProductType int `json:"productType"`
	// RefundType is 1 for a full refund, 2 for a partial (quantity) refund.
	RefundType int `json:"refundType"`
}

// GoogleSubscriptionNotification names a subscription purchase that changed.
type GoogleSubscriptionNotification struct {
	NotificationType int    `json:"notificationType"`
	PurchaseToken    string `json:"purchaseToken"`
	SubscriptionID   string `json:"subscriptionId"`
}

// GoogleOneTimeProductNotification names a one-time purchase that changed.
type GoogleOneTimeProductNotification struct {
	NotificationType int    `json:"notificationType"`
	PurchaseToken    string `json:"purchaseToken"`
	SKU              string `json:"sku"`
}
