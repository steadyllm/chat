package billing

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	storeiap "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/ports/storepurchase"
)

type fakeAppleVerifier struct {
	transactions  map[string]*storeiap.AppleTransaction
	notifications map[string]*storeiap.AppleNotification
}

func (f *fakeAppleVerifier) VerifyTransaction(token string) (*storeiap.AppleTransaction, error) {
	if transaction, ok := f.transactions[token]; ok {
		copied := *transaction
		return &copied, nil
	}
	return nil, storeiap.ErrInvalidSignature
}

func (f *fakeAppleVerifier) VerifyNotification(token string) (*storeiap.AppleNotification, error) {
	if notification, ok := f.notifications[token]; ok {
		return notification, nil
	}
	return nil, storeiap.ErrInvalidSignature
}

type fakeGoogle struct {
	subscriptions map[string]*storeiap.GoogleSubscription
	products      map[string]*storeiap.GoogleProductPurchase
	acknowledged  []string
	consumed      []string
}

func (f *fakeGoogle) PackageName() string { return "com.example.app" }

func (f *fakeGoogle) Subscription(_ context.Context, token string) (*storeiap.GoogleSubscription, error) {
	if subscription, ok := f.subscriptions[token]; ok {
		return subscription, nil
	}
	return nil, storeiap.ErrGoogleNotFound
}

func (f *fakeGoogle) AcknowledgeSubscription(_ context.Context, _ string, token string) error {
	f.acknowledged = append(f.acknowledged, token)
	return nil
}

func (f *fakeGoogle) Product(_ context.Context, _ string, token string) (*storeiap.GoogleProductPurchase, error) {
	if purchase, ok := f.products[token]; ok {
		return purchase, nil
	}
	return nil, storeiap.ErrGoogleNotFound
}

func (f *fakeGoogle) ConsumeProduct(_ context.Context, _ string, token string) error {
	f.consumed = append(f.consumed, token)
	return nil
}

type fakeFulfiller struct {
	orders     map[string]domain.ExternalOrderInput
	revoked    []string
	superseded []string
	err        error
}

func (f *fakeFulfiller) RevokeOrder(_ context.Context, orderNo string) (*domain.ExternalOrderRevocation, error) {
	if _, ok := f.orders[orderNo]; !ok {
		return nil, ErrIntegrationNotFound
	}
	f.revoked = append(f.revoked, orderNo)
	return &domain.ExternalOrderRevocation{ExternalOrderNo: orderNo}, nil
}

func (f *fakeFulfiller) SupersedeOrders(_ context.Context, sourceKey string, keepPriceID uint, exceptOrderNo string) ([]domain.ExternalOrderRevocation, error) {
	var result []domain.ExternalOrderRevocation
	for orderNo, order := range f.orders {
		if order.SourceKey == sourceKey && orderNo != exceptOrderNo && order.Kind == domain.ExternalOrderSubscription &&
			(keepPriceID == 0 || order.PriceID != keepPriceID) {
			f.superseded = append(f.superseded, orderNo)
			result = append(result, domain.ExternalOrderRevocation{ExternalOrderNo: orderNo})
		}
	}
	return result, nil
}

func (f *fakeFulfiller) Fulfill(_ context.Context, input domain.ExternalOrderInput) (*domain.ExternalOrderReceipt, error) {
	if f.err != nil {
		return nil, f.err
	}
	if previous, ok := f.orders[input.ExternalOrderNo]; ok && previous != input {
		return nil, ErrIntegrationConflict
	}
	f.orders[input.ExternalOrderNo] = input
	return &domain.ExternalOrderReceipt{}, nil
}

var testIAPNow = time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)

func newTestIAP(t *testing.T) (*IAPService, *fakeAppleVerifier, *fakeGoogle, *fakeFulfiller) {
	t.Helper()
	products, err := ParseIAPProducts(`[
		{"productId":"pro.month","kind":"subscription","priceId":5},
		{"productId":"pro.year","kind":"subscription","priceId":6},
		{"productId":"credit.10","kind":"topup","creditNanousd":10000000000}
	]`)
	if err != nil {
		t.Fatal(err)
	}
	apple := &fakeAppleVerifier{transactions: map[string]*storeiap.AppleTransaction{}, notifications: map[string]*storeiap.AppleNotification{}}
	google := &fakeGoogle{subscriptions: map[string]*storeiap.GoogleSubscription{}, products: map[string]*storeiap.GoogleProductPurchase{}}
	fulfiller := &fakeFulfiller{orders: map[string]domain.ExternalOrderInput{}}
	service := NewIAPService(IAPConfig{
		Products:           products,
		AccountTokenSecret: []byte("0123456789abcdef0123456789abcdef"),
		AppleBundleID:      "com.example.app",
		Apple:              apple,
		AllowAppleSandbox:  true,
		Google:             google,
		AllowGoogleTest:    true,
		Now:                func() time.Time { return testIAPNow },
	}, fulfiller)
	return service, apple, google, fulfiller
}

func (s *IAPService) testAppleTransaction(userID uint, overrides func(*storeiap.AppleTransaction)) *storeiap.AppleTransaction {
	transaction := &storeiap.AppleTransaction{
		TransactionID:      "2000000001",
		BundleID:           "com.example.app",
		ProductID:          "pro.month",
		Type:               storeiap.AppleTypeAutoRenewable,
		AppAccountToken:    s.AccountToken(userID),
		Quantity:           1,
		ExpiresDate:        testIAPNow.Add(30 * 24 * time.Hour).UnixMilli(),
		Environment:        "Production",
		InAppOwnershipType: "PURCHASED",
	}
	if overrides != nil {
		overrides(transaction)
	}
	return transaction
}

func TestParseIAPProductsValidates(t *testing.T) {
	for name, raw := range map[string]string{
		"duplicate":        `[{"productId":"a","kind":"topup","creditNanousd":1},{"productId":"a","kind":"topup","creditNanousd":1}]`,
		"no price":         `[{"productId":"a","kind":"subscription"}]`,
		"topup with price": `[{"productId":"a","kind":"topup","creditNanousd":1,"priceId":2}]`,
		"unknown kind":     `[{"productId":"a","kind":"gift","creditNanousd":1}]`,
		"not json":         `{`,
		"negative top-up":  `[{"productId":"a","kind":"topup","creditNanousd":-5}]`,
		"empty product id": `[{"productId":" ","kind":"topup","creditNanousd":5}]`,
	} {
		if _, err := ParseIAPProducts(raw); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
	products, err := ParseIAPProducts(`[{"productId":"a","kind":"subscription","priceId":1}]`)
	if err != nil || products[0].PriceID != 1 {
		t.Fatalf("subscription: %+v %v", products, err)
	}
}

func TestIAPAccountTokenRoundTripAndForgery(t *testing.T) {
	service, _, _, _ := newTestIAP(t)
	token := service.AccountToken(42)
	if len(token) != 36 || token[14] != '8' {
		t.Fatalf("token %q is not a version 8 UUID", token)
	}
	if got := service.UserFromAccountToken(strings.ToUpper(token)); got != 42 {
		t.Fatalf("round trip gave %d", got)
	}
	// Another user id with the same MAC, or a flipped MAC byte, must not verify.
	forged := "0000002b" + token[8:]
	if got := service.UserFromAccountToken(forged); got != 0 {
		t.Fatalf("forged user id accepted as %d", got)
	}
	flipped := token[:35] + string("0123456789abcdef"[(strings.IndexByte("0123456789abcdef", token[35])+1)%16])
	if got := service.UserFromAccountToken(flipped); got != 0 {
		t.Fatalf("tampered token accepted as %d", got)
	}
	for _, bad := range []string{"", "not-a-uuid", "00000000-0000-8000-8000-000000000000"} {
		if service.UserFromAccountToken(bad) != 0 {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestApplyAppleTransactionGrantsOnceAndChecksAccount(t *testing.T) {
	service, apple, _, fulfiller := newTestIAP(t)
	apple.transactions["jws"] = service.testAppleTransaction(7, nil)

	result, err := service.ApplyAppleTransaction(context.Background(), "jws", 7)
	if err != nil || result.Status != IAPStatusFulfilled || result.ExternalOrderNo != "apple:2000000001" {
		t.Fatalf("grant: %+v %v", result, err)
	}
	order := fulfiller.orders["apple:2000000001"]
	if order.UserID != 7 || order.Kind != domain.ExternalOrderSubscription || order.PriceID != 5 || order.DurationDays != 30 || order.Cycles != 0 {
		t.Fatalf("order %+v", order)
	}
	// Reporting it again (restore, notification) is the same idempotent order.
	if _, err = service.ApplyAppleTransaction(context.Background(), "jws", 7); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if len(fulfiller.orders) != 1 {
		t.Fatalf("orders %v", fulfiller.orders)
	}
	// Another signed-in user cannot claim it.
	if _, err = service.ApplyAppleTransaction(context.Background(), "jws", 8); !errors.Is(err, ErrIAPAccountMismatch) {
		t.Fatalf("other user: %v", err)
	}
	if _, err = service.ApplyAppleTransaction(context.Background(), "forged", 7); !errors.Is(err, ErrIAPInvalidPurchase) {
		t.Fatalf("forged: %v", err)
	}
}

func TestApplyAppleTransactionRefusesOrSkips(t *testing.T) {
	cases := map[string]struct {
		override func(*storeiap.AppleTransaction)
		wantErr  error
		skipped  bool
	}{
		"other bundle":         {override: func(tx *storeiap.AppleTransaction) { tx.BundleID = "com.other" }, wantErr: ErrIAPInvalidPurchase},
		"unknown product":      {override: func(tx *storeiap.AppleTransaction) { tx.ProductID = "nope" }, wantErr: ErrIAPUnknownProduct},
		"wrong type":           {override: func(tx *storeiap.AppleTransaction) { tx.Type = storeiap.AppleTypeConsumable }, wantErr: ErrIAPInvalidPurchase},
		"forged account token": {override: func(tx *storeiap.AppleTransaction) { tx.AppAccountToken = "00000000-0000-8000-8000-000000000000" }, wantErr: ErrIAPAccountMismatch},
		"unknown env":          {override: func(tx *storeiap.AppleTransaction) { tx.Environment = "Xcode" }, wantErr: ErrIAPInvalidPurchase},
		"revoked":              {override: func(tx *storeiap.AppleTransaction) { tx.RevocationDate = testIAPNow.UnixMilli() }, skipped: true},
		"family shared":        {override: func(tx *storeiap.AppleTransaction) { tx.InAppOwnershipType = "FAMILY_SHARED" }, skipped: true},
		"period already over":  {override: func(tx *storeiap.AppleTransaction) { tx.ExpiresDate = testIAPNow.Add(-time.Hour).UnixMilli() }, skipped: true},
	}
	for name, tc := range cases {
		service, apple, _, fulfiller := newTestIAP(t)
		apple.transactions["jws"] = service.testAppleTransaction(7, tc.override)
		result, err := service.ApplyAppleTransaction(context.Background(), "jws", 7)
		if tc.wantErr != nil {
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("%s: got %v, want %v", name, err, tc.wantErr)
			}
		} else if err != nil || result.Status != IAPStatusSkipped {
			t.Fatalf("%s: got %+v %v, want skipped", name, result, err)
		}
		if len(fulfiller.orders) != 0 {
			t.Fatalf("%s: granted %v", name, fulfiller.orders)
		}
	}
}

func TestApplyAppleSandboxAndConsumables(t *testing.T) {
	service, apple, _, fulfiller := newTestIAP(t)
	apple.transactions["sandbox"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) { tx.Environment = "Sandbox" })
	apple.transactions["credit"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) {
		tx.TransactionID, tx.ProductID, tx.Type, tx.Quantity, tx.ExpiresDate = "3000", "credit.10", storeiap.AppleTypeConsumable, 3, 0
	})
	if result, err := service.ApplyAppleTransaction(context.Background(), "sandbox", 7); err != nil || result.ExternalOrderNo != "apple-sandbox:2000000001" {
		t.Fatalf("sandbox: %+v %v", result, err)
	}
	if _, err := service.ApplyAppleTransaction(context.Background(), "credit", 7); err != nil {
		t.Fatalf("credit: %v", err)
	}
	if order := fulfiller.orders["apple:3000"]; order.Kind != domain.ExternalOrderTopup || order.CreditNanousd != 30_000_000_000 {
		t.Fatalf("credit order %+v", order)
	}

	service.cfg.AllowAppleSandbox = false
	apple.transactions["sandbox2"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) {
		tx.Environment, tx.TransactionID = "Sandbox", "2000000002"
	})
	if _, err := service.ApplyAppleTransaction(context.Background(), "sandbox2", 7); !errors.Is(err, ErrIAPInvalidPurchase) {
		t.Fatalf("sandbox refused: %v", err)
	}
}

func TestApplyAppleNotification(t *testing.T) {
	service, apple, _, fulfiller := newTestIAP(t)
	apple.transactions["renewal"] = service.testAppleTransaction(9, func(tx *storeiap.AppleTransaction) { tx.TransactionID = "2000000099" })
	renew := &storeiap.AppleNotification{NotificationType: "DID_RENEW"}
	renew.Data.BundleID, renew.Data.SignedTransactionInfo = "com.example.app", "renewal"
	refund := &storeiap.AppleNotification{NotificationType: "REFUND"}
	refund.Data.BundleID, refund.Data.SignedTransactionInfo = "com.example.app", "renewal"
	other := &storeiap.AppleNotification{NotificationType: "DID_RENEW"}
	other.Data.BundleID, other.Data.SignedTransactionInfo = "com.other", "renewal"
	apple.notifications["renew"], apple.notifications["refund"], apple.notifications["other"] = renew, refund, other

	if _, result, err := service.ApplyAppleNotification(context.Background(), "renew"); err != nil || result == nil || fulfiller.orders["apple:2000000099"].UserID != 9 {
		t.Fatalf("renewal: %+v %v %v", result, err, fulfiller.orders)
	}
	if _, result, err := service.ApplyAppleNotification(context.Background(), "refund"); err != nil || result.Status != IAPStatusRevoked || len(fulfiller.revoked) != 1 {
		t.Fatalf("refund should take the renewal back: %+v %v %v", result, err, fulfiller.revoked)
	}
	if _, _, err := service.ApplyAppleNotification(context.Background(), "other"); !errors.Is(err, ErrIAPInvalidPurchase) {
		t.Fatalf("other bundle: %v", err)
	}
	if _, _, err := service.ApplyAppleNotification(context.Background(), "unsigned"); !errors.Is(err, ErrIAPInvalidPurchase) {
		t.Fatalf("unsigned: %v", err)
	}
}

func testGoogleSubscription(service *IAPService, userID uint, state string, expiry time.Time) *storeiap.GoogleSubscription {
	subscription := &storeiap.GoogleSubscription{
		LatestOrderID:        "GPA.1111-2222-3333-44444",
		SubscriptionState:    state,
		AcknowledgementState: "ACKNOWLEDGEMENT_STATE_PENDING",
	}
	subscription.ExternalAccountIdentifiers.ObfuscatedExternalAccountID = service.AccountToken(userID)
	subscription.LineItems = []storeiap.GoogleSubscriptionLineItem{{ProductID: "pro.month", ExpiryTime: expiry.Format(time.RFC3339)}}
	return subscription
}

func TestApplyGoogleSubscriptionAcknowledgesAfterGrant(t *testing.T) {
	service, _, google, fulfiller := newTestIAP(t)
	google.subscriptions["tok"] = testGoogleSubscription(service, 7, storeiap.GoogleSubscriptionActive, testIAPNow.Add(24*time.Hour))

	result, err := service.ApplyGooglePurchase(context.Background(), "pro.month", "tok", 7)
	if err != nil || result.ExternalOrderNo != "google:GPA.1111-2222-3333-44444" {
		t.Fatalf("grant: %+v %v", result, err)
	}
	if order := fulfiller.orders[result.ExternalOrderNo]; order.UserID != 7 || order.PriceID != 5 {
		t.Fatalf("order %+v", order)
	}
	if len(google.acknowledged) != 1 {
		t.Fatalf("acknowledged %v", google.acknowledged)
	}
	if _, err = service.ApplyGooglePurchase(context.Background(), "pro.month", "tok", 8); !errors.Is(err, ErrIAPAccountMismatch) {
		t.Fatalf("other user: %v", err)
	}

	// A failed grant must leave the purchase unacknowledged, so Google refunds it.
	failing, _, failingGoogle, failingFulfiller := newTestIAP(t)
	failingFulfiller.err = ErrIntegrationInactive
	failingGoogle.subscriptions["tok"] = testGoogleSubscription(failing, 7, storeiap.GoogleSubscriptionActive, testIAPNow.Add(24*time.Hour))
	if _, err = failing.ApplyGooglePurchase(context.Background(), "pro.month", "tok", 7); !errors.Is(err, ErrIntegrationInactive) {
		t.Fatalf("inactive: %v", err)
	}
	if len(failingGoogle.acknowledged) != 0 {
		t.Fatal("acknowledged a purchase that was not granted")
	}
}

func TestApplyGoogleSubscriptionSkipsUnpaidStates(t *testing.T) {
	for name, subscriptionFor := range map[string]func(*IAPService) *storeiap.GoogleSubscription{
		"on hold": func(s *IAPService) *storeiap.GoogleSubscription {
			return testGoogleSubscription(s, 7, "SUBSCRIPTION_STATE_ON_HOLD", testIAPNow.Add(time.Hour))
		},
		"expired": func(s *IAPService) *storeiap.GoogleSubscription {
			return testGoogleSubscription(s, 7, storeiap.GoogleSubscriptionCanceled, testIAPNow.Add(-time.Hour))
		},
	} {
		service, _, google, fulfiller := newTestIAP(t)
		google.subscriptions["tok"] = subscriptionFor(service)
		result, err := service.ApplyGooglePurchase(context.Background(), "pro.month", "tok", 7)
		if err != nil || result.Status != IAPStatusSkipped || len(fulfiller.orders) != 0 {
			t.Fatalf("%s: %+v %v %v", name, result, err, fulfiller.orders)
		}
	}
	service, _, _, _ := newTestIAP(t)
	if _, err := service.ApplyGooglePurchase(context.Background(), "pro.month", "missing", 7); !errors.Is(err, ErrIAPInvalidPurchase) {
		t.Fatalf("unknown token: %v", err)
	}
	if _, err := service.ApplyGooglePurchase(context.Background(), "nope", "tok", 7); !errors.Is(err, ErrIAPUnknownProduct) {
		t.Fatalf("unknown product: %v", err)
	}
}

func TestApplyGoogleProductGrantsAndConsumes(t *testing.T) {
	service, _, google, fulfiller := newTestIAP(t)
	google.products["tok"] = &storeiap.GoogleProductPurchase{OrderID: "GPA.5", PurchaseState: 0, Quantity: 2, ObfuscatedExternalAccountID: service.AccountToken(7)}
	google.products["pending"] = &storeiap.GoogleProductPurchase{OrderID: "GPA.6", PurchaseState: 2, Quantity: 1, ObfuscatedExternalAccountID: service.AccountToken(7)}

	if _, err := service.ApplyGooglePurchase(context.Background(), "credit.10", "tok", 7); err != nil {
		t.Fatal(err)
	}
	if order := fulfiller.orders["google:GPA.5"]; order.CreditNanousd != 20_000_000_000 {
		t.Fatalf("order %+v", order)
	}
	if len(google.consumed) != 1 {
		t.Fatalf("consumed %v", google.consumed)
	}
	if result, err := service.ApplyGooglePurchase(context.Background(), "credit.10", "pending", 7); err != nil || result.Status != IAPStatusSkipped {
		t.Fatalf("pending: %+v %v", result, err)
	}
}

func TestApplyGoogleNotification(t *testing.T) {
	service, _, google, fulfiller := newTestIAP(t)
	google.subscriptions["tok"] = testGoogleSubscription(service, 7, storeiap.GoogleSubscriptionActive, testIAPNow.Add(24*time.Hour))
	renewed := GoogleNotification{PackageName: "com.example.app"}
	renewed.SubscriptionNotification = &storeiap.GoogleSubscriptionNotification{NotificationType: 2, PurchaseToken: "tok", SubscriptionID: "pro.month"}
	if _, err := service.ApplyGoogleNotification(context.Background(), renewed); err != nil || len(fulfiller.orders) != 1 {
		t.Fatalf("renewed: %v %v", err, fulfiller.orders)
	}
	canceled := renewed
	canceled.SubscriptionNotification = &storeiap.GoogleSubscriptionNotification{NotificationType: 3, PurchaseToken: "tok", SubscriptionID: "pro.month"}
	if result, err := service.ApplyGoogleNotification(context.Background(), canceled); err != nil || result != nil {
		t.Fatalf("canceled: %+v %v", result, err)
	}
	other := renewed
	other.PackageName = "com.other"
	if _, err := service.ApplyGoogleNotification(context.Background(), other); !errors.Is(err, ErrIAPInvalidPurchase) {
		t.Fatalf("other package: %v", err)
	}
}

func TestApplyAppleGrantsOnlyThePaidPeriod(t *testing.T) {
	service, apple, _, fulfiller := newTestIAP(t)
	// A 7-day free trial grants 7 days; the first paid month then adds a month.
	apple.transactions["trial"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) {
		tx.TransactionID = "trial"
		tx.PurchaseDate = testIAPNow.UnixMilli()
		tx.ExpiresDate = testIAPNow.Add(7 * 24 * time.Hour).UnixMilli()
	})
	// A sandbox renewal lasts minutes and grants a single day.
	apple.transactions["short"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) {
		tx.TransactionID, tx.Environment = "short", "Sandbox"
		tx.PurchaseDate = testIAPNow.UnixMilli()
		tx.ExpiresDate = testIAPNow.Add(5 * time.Minute).UnixMilli()
	})
	// Reported late: only what is left of the period counts.
	apple.transactions["late"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) {
		tx.TransactionID = "late"
		tx.PurchaseDate = testIAPNow.Add(-20 * 24 * time.Hour).UnixMilli()
		tx.ExpiresDate = testIAPNow.Add(10 * 24 * time.Hour).UnixMilli()
	})
	for token, want := range map[string]int{"trial": 7, "short": 1, "late": 10} {
		result, err := service.ApplyAppleTransaction(context.Background(), token, 7)
		if err != nil {
			t.Fatalf("%s: %v", token, err)
		}
		if got := fulfiller.orders[result.ExternalOrderNo].DurationDays; got != want {
			t.Fatalf("%s: granted %d days, want %d", token, got, want)
		}
	}
}

func TestSandboxPurchasesOnlyForTestUsers(t *testing.T) {
	service, apple, google, fulfiller := newTestIAP(t)
	service.cfg.AllowAppleSandbox, service.cfg.AllowGoogleTest = false, false
	service.cfg.TestUserIDs = map[uint]bool{9: true}
	apple.transactions["user7"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) { tx.Environment, tx.TransactionID = "Sandbox", "s7" })
	apple.transactions["user9"] = service.testAppleTransaction(9, func(tx *storeiap.AppleTransaction) { tx.Environment, tx.TransactionID = "Sandbox", "s9" })
	if _, err := service.ApplyAppleTransaction(context.Background(), "user7", 7); !errors.Is(err, ErrIAPInvalidPurchase) {
		t.Fatalf("sandbox for a regular user: %v", err)
	}
	if _, err := service.ApplyAppleTransaction(context.Background(), "user9", 9); err != nil {
		t.Fatalf("sandbox for a test user: %v", err)
	}
	test := testGoogleSubscription(service, 7, storeiap.GoogleSubscriptionActive, testIAPNow.Add(time.Hour))
	test.TestPurchase = &struct{}{}
	google.subscriptions["test"] = test
	if _, err := service.ApplyGooglePurchase(context.Background(), "pro.month", "test", 7); !errors.Is(err, ErrIAPInvalidPurchase) {
		t.Fatalf("license-test purchase for a regular user: %v", err)
	}
	if len(fulfiller.orders) != 1 {
		t.Fatalf("orders %v", fulfiller.orders)
	}
}

func TestPurchasesWithoutAccountTokenAreClaimedFromTheDevice(t *testing.T) {
	service, apple, google, fulfiller := newTestIAP(t)
	apple.transactions["code"] = service.testAppleTransaction(0, func(tx *storeiap.AppleTransaction) { tx.AppAccountToken, tx.TransactionID = "", "offer" })
	notification := &storeiap.AppleNotification{NotificationType: "SUBSCRIBED"}
	notification.Data.BundleID, notification.Data.SignedTransactionInfo = "com.example.app", "code"
	apple.notifications["code"] = notification
	if _, _, err := service.ApplyAppleNotification(context.Background(), "code"); !errors.Is(err, ErrIAPAccountMismatch) {
		t.Fatalf("a notification cannot pick the user: %v", err)
	}
	if result, err := service.ApplyAppleTransaction(context.Background(), "code", 7); err != nil || fulfiller.orders[result.ExternalOrderNo].UserID != 7 {
		t.Fatalf("device claim: %+v %v", result, err)
	}
	// The first claim is final.
	if _, err := service.ApplyAppleTransaction(context.Background(), "code", 8); !errors.Is(err, ErrIntegrationConflict) {
		t.Fatalf("second claim: %v", err)
	}
	promo := testGoogleSubscription(service, 7, storeiap.GoogleSubscriptionActive, testIAPNow.Add(24*time.Hour))
	promo.ExternalAccountIdentifiers.ObfuscatedExternalAccountID = ""
	promo.LatestOrderID = "GPA.promo"
	google.subscriptions["promo"] = promo
	if result, err := service.ApplyGooglePurchase(context.Background(), "pro.month", "promo", 8); err != nil || fulfiller.orders[result.ExternalOrderNo].UserID != 8 {
		t.Fatalf("google claim: %+v %v", result, err)
	}
}

func TestAppleRefundsAndUpgradesTakeTimeBack(t *testing.T) {
	service, apple, _, fulfiller := newTestIAP(t)
	apple.transactions["pro"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) {
		tx.TransactionID, tx.OriginalTransactionID = "100", "100"
	})
	apple.transactions["max"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) {
		tx.TransactionID, tx.OriginalTransactionID, tx.ProductID = "101", "100", "pro.year"
	})
	if _, err := service.ApplyAppleTransaction(context.Background(), "pro", 7); err != nil {
		t.Fatal(err)
	}
	if fulfiller.orders["apple:100"].SourceKey != "apple-original:100" || len(fulfiller.superseded) != 0 {
		t.Fatalf("first grant: %+v %v", fulfiller.orders, fulfiller.superseded)
	}
	// Upgrading within the group, reported by DID_CHANGE_RENEWAL_PREF/UPGRADE.
	upgrade := &storeiap.AppleNotification{NotificationType: "DID_CHANGE_RENEWAL_PREF", Subtype: "UPGRADE"}
	upgrade.Data.BundleID, upgrade.Data.SignedTransactionInfo = "com.example.app", "max"
	apple.notifications["upgrade"] = upgrade
	if _, result, err := service.ApplyAppleNotification(context.Background(), "upgrade"); err != nil || result == nil || result.Status != IAPStatusFulfilled {
		t.Fatalf("upgrade: %+v %v", result, err)
	}
	if len(fulfiller.superseded) != 1 || fulfiller.superseded[0] != "apple:100" {
		t.Fatalf("superseded %v", fulfiller.superseded)
	}
	// A downgrade preference change grants nothing yet.
	downgrade := &storeiap.AppleNotification{NotificationType: "DID_CHANGE_RENEWAL_PREF", Subtype: "DOWNGRADE"}
	downgrade.Data.BundleID, downgrade.Data.SignedTransactionInfo = "com.example.app", "pro"
	apple.notifications["downgrade"] = downgrade
	if _, result, err := service.ApplyAppleNotification(context.Background(), "downgrade"); err != nil || result != nil {
		t.Fatalf("downgrade: %+v %v", result, err)
	}
	// A refund takes the refunded transaction back.
	refund := &storeiap.AppleNotification{NotificationType: "REFUND"}
	refund.Data.BundleID, refund.Data.SignedTransactionInfo = "com.example.app", "max"
	apple.notifications["refund"] = refund
	if _, result, err := service.ApplyAppleNotification(context.Background(), "refund"); err != nil || result.Status != IAPStatusRevoked {
		t.Fatalf("refund: %+v %v", result, err)
	}
	if len(fulfiller.revoked) != 1 || fulfiller.revoked[0] != "apple:101" {
		t.Fatalf("revoked %v", fulfiller.revoked)
	}
	// A refund of something never granted is acknowledged.
	apple.transactions["unknown"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) { tx.TransactionID = "999" })
	refund.Data.SignedTransactionInfo = "unknown"
	if _, _, err := service.ApplyAppleNotification(context.Background(), "refund"); err != nil {
		t.Fatalf("refund of an unknown purchase: %v", err)
	}
	// A device reporting a revoked transaction takes it back too, and is told to finish it.
	apple.transactions["revoked"] = service.testAppleTransaction(7, func(tx *storeiap.AppleTransaction) {
		tx.TransactionID, tx.RevocationDate = "100", testIAPNow.UnixMilli()
	})
	if result, err := service.ApplyAppleTransaction(context.Background(), "revoked", 7); err != nil || result.Status != IAPStatusSkipped {
		t.Fatalf("revoked on device: %+v %v", result, err)
	}
	if len(fulfiller.revoked) != 2 || fulfiller.revoked[1] != "apple:100" {
		t.Fatalf("revoked %v", fulfiller.revoked)
	}
}

func TestGoogleRefundsAndPlanChangesTakeTimeBack(t *testing.T) {
	service, _, google, fulfiller := newTestIAP(t)
	google.subscriptions["old"] = testGoogleSubscription(service, 7, storeiap.GoogleSubscriptionActive, testIAPNow.Add(20*24*time.Hour))
	if _, err := service.ApplyGooglePurchase(context.Background(), "pro.month", "old", 7); err != nil {
		t.Fatal(err)
	}
	changed := testGoogleSubscription(service, 7, storeiap.GoogleSubscriptionActive, testIAPNow.Add(40*24*time.Hour))
	changed.LatestOrderID, changed.LinkedPurchaseToken = "GPA.new", "old"
	changed.LineItems[0].ProductID = "pro.year"
	google.subscriptions["new"] = changed
	if _, err := service.ApplyGooglePurchase(context.Background(), "pro.year", "new", 7); err != nil {
		t.Fatal(err)
	}
	if len(fulfiller.superseded) != 1 || fulfiller.superseded[0] != "google:GPA.1111-2222-3333-44444" {
		t.Fatalf("superseded %v", fulfiller.superseded)
	}
	voided := GoogleNotification{PackageName: "com.example.app", VoidedPurchaseNotification: &storeiap.GoogleVoidedPurchaseNotification{PurchaseToken: "new", OrderID: "GPA.new", ProductType: 1, RefundType: 1}}
	if result, err := service.ApplyGoogleNotification(context.Background(), voided); err != nil || result.Status != IAPStatusRevoked {
		t.Fatalf("voided: %+v %v", result, err)
	}
	revokedSub := GoogleNotification{PackageName: "com.example.app", SubscriptionNotification: &storeiap.GoogleSubscriptionNotification{NotificationType: 12, PurchaseToken: "old", SubscriptionID: "pro.month"}}
	if result, err := service.ApplyGoogleNotification(context.Background(), revokedSub); err != nil || result.Status != IAPStatusRevoked {
		t.Fatalf("revoked: %+v %v", result, err)
	}
	if len(fulfiller.revoked) != 2 || fulfiller.revoked[0] != "google:GPA.new" || fulfiller.revoked[1] != "google:GPA.1111-2222-3333-44444" {
		t.Fatalf("revoked %v", fulfiller.revoked)
	}
}
