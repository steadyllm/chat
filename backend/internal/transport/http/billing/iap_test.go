package billing

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/payment/storeiap"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/transport/http/middleware"
	"github.com/gin-gonic/gin"
)

type iapPlansStub []appbilling.BillingPlanView

func (s iapPlansStub) ListPlans(context.Context) ([]appbilling.BillingPlanView, error) { return s, nil }

type iapGoogleStub struct {
	subscription *storeiap.GoogleSubscription
}

func (s *iapGoogleStub) PackageName() string { return "com.example.app" }
func (s *iapGoogleStub) Subscription(context.Context, string) (*storeiap.GoogleSubscription, error) {
	if s.subscription == nil {
		return nil, storeiap.ErrGoogleNotFound
	}
	return s.subscription, nil
}
func (s *iapGoogleStub) AcknowledgeSubscription(context.Context, string, string) error { return nil }
func (s *iapGoogleStub) Product(context.Context, string, string) (*storeiap.GoogleProductPurchase, error) {
	return nil, storeiap.ErrGoogleNotFound
}
func (s *iapGoogleStub) ConsumeProduct(context.Context, string, string) error { return nil }

func newTestIAPRouter(t *testing.T) (*gin.Engine, *appbilling.IAPService, *iapGoogleStub, *integrationRepoStub) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	products, err := appbilling.ParseIAPProducts(`[
		{"productId":"pro.month","kind":"subscription","priceId":5},
		{"productId":"retired.month","kind":"subscription","priceId":9},
		{"productId":"credit.10","kind":"topup","creditNanousd":10000000000}
	]`)
	if err != nil {
		t.Fatal(err)
	}
	repo := &integrationRepoStub{}
	google := &iapGoogleStub{}
	service := appbilling.NewIAPService(appbilling.IAPConfig{
		Products:           products,
		AccountTokenSecret: []byte("0123456789abcdef0123456789abcdef"),
		Google:             google,
		AllowGoogleTest:    true,
	}, appbilling.NewIntegrationService(nil, repo))
	plans := iapPlansStub{
		{ID: 2, Name: "Pro", IsActive: true, Prices: []appbilling.BillingPriceView{{ID: 5, PlanID: 2, BillingInterval: "month"}}},
		{ID: 3, Name: "Retired", IsActive: false, Prices: []appbilling.BillingPriceView{{ID: 9, PlanID: 3, BillingInterval: "month"}}},
	}
	handler := NewIAPHandler(service, plans, "push-secret", nil)
	router := gin.New()
	authed := router.Group("", func(c *gin.Context) { c.Set(middleware.ContextKeyUserID, uint(7)) })
	authed.GET("/catalog", handler.Catalog)
	authed.POST("/google/purchases", handler.GooglePurchases)
	router.POST("/google/notifications", handler.GoogleNotification)
	return router, service, google, repo
}

func TestIAPCatalogListsGrantableProducts(t *testing.T) {
	router, service, _, _ := newTestIAPRouter(t)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/catalog", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d: %s", recorder.Code, recorder.Body)
	}
	var body struct {
		Data IAPCatalogResponse `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	catalog := body.Data
	if catalog.AccountToken != service.AccountToken(7) || len(catalog.Stores) != 1 || catalog.Stores[0] != appbilling.IAPStoreGoogle {
		t.Fatalf("catalog %+v", catalog)
	}
	if len(catalog.Products) != 2 || catalog.Products[0].ProductID != "pro.month" || catalog.Products[0].PlanName != "Pro" ||
		catalog.Products[1].ProductID != "credit.10" {
		t.Fatalf("products %+v", catalog.Products)
	}
}

func TestIAPGooglePurchasesGrantForSignedInUser(t *testing.T) {
	router, service, google, repo := newTestIAPRouter(t)
	subscription := &storeiap.GoogleSubscription{LatestOrderID: "GPA.1", SubscriptionState: storeiap.GoogleSubscriptionActive}
	subscription.ExternalAccountIdentifiers.ObfuscatedExternalAccountID = service.AccountToken(7)
	subscription.LineItems = []storeiap.GoogleSubscriptionLineItem{{ProductID: "pro.month", ExpiryTime: time.Now().Add(time.Hour).Format(time.RFC3339)}}
	google.subscription = subscription

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/google/purchases",
		strings.NewReader(`{"purchases":[{"productId":"pro.month","purchaseToken":"tok"},{"productId":"unknown","purchaseToken":"tok"}]}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)
	var body struct {
		Data IAPResultsResponse `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	results := body.Data.Results
	if recorder.Code != http.StatusOK || len(results) != 2 {
		t.Fatalf("status %d: %s", recorder.Code, recorder.Body)
	}
	if results[0].Status != appbilling.IAPStatusFulfilled || results[0].ExternalOrderNo != "google:GPA.1" || repo.calls != 1 {
		t.Fatalf("first %+v calls=%d", results[0], repo.calls)
	}
	if results[1].Status != "failed" || results[1].ErrorCode != "iap.unknown_product" {
		t.Fatalf("second %+v", results[1])
	}
}

func TestIAPGoogleNotificationRequiresToken(t *testing.T) {
	router, _, _, repo := newTestIAPRouter(t)
	data := base64.StdEncoding.EncodeToString([]byte(`{"packageName":"com.example.app","testNotification":{"version":"1.0"}}`))
	payload := `{"message":{"data":"` + data + `","messageId":"m1"}}`
	for target, want := range map[string]int{
		"/google/notifications":                   http.StatusUnauthorized,
		"/google/notifications?token=wrong":       http.StatusUnauthorized,
		"/google/notifications?token=push-secret": http.StatusOK,
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, target, strings.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		if recorder.Code != want {
			t.Fatalf("%s: status %d, want %d", target, recorder.Code, want)
		}
	}
	if repo.calls != 0 {
		t.Fatal("a test notification must not grant anything")
	}
}
