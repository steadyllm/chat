package httpx

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/billing"
	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	billingrepo "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/postgres/billing"
	billinghttp "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/transport/http/billing"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestBillingIntegrationEngineLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	if err := db.AutoMigrate(&models.User{}, &models.AuthIdentityProvider{}, &models.UserIdentity{}, &models.SystemSetting{}, &models.BillingPlan{}, &models.BillingPrice{}, &models.Subscription{}, &models.BillingAccount{}, &models.BalanceTransaction{}, &models.ExternalBillingOrder{}, &models.UsageLedger{}, &models.UsageReservation{}); err != nil {
		t.Fatal(err)
	}
	create := func(item any) {
		t.Helper()
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	create(&models.SystemSetting{Namespace: "billing", Key: "mode", Value: "period"})
	user := models.User{Username: "integration-e2e", PublicID: "integration-e2e", Status: models.UserStatusActive}
	create(&user)
	provider := models.AuthIdentityProvider{PublicID: "integration-provider", Slug: "steadyllm", Type: "oauth2"}
	create(&provider)
	create(&models.UserIdentity{UserID: user.ID, ProviderID: provider.ID, ProviderSubject: "10086", ProviderType: "oauth2", LinkedAt: time.Now()})
	policy, err := (domain.QuotaPolicy{WeeklyLimitNanousd: 5000000000, HourlyLimitNanousd: 1000000000, WindowHours: 5}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	plan := models.BillingPlan{Code: "pro", Name: "Pro", IsActive: true, PeriodCreditNanousd: 10000000000, QuotaPolicyJSON: policy, SortOrder: 20}
	create(&plan)
	price := models.BillingPrice{PlanID: plan.ID, Code: "pro_month", IsActive: true, IsDefault: true, BillingInterval: "month", Currency: "USD", AmountCents: 1000}
	create(&price)
	free := models.BillingPlan{Code: "free", Name: "Free", IsActive: true}
	create(&free)
	create(&models.BillingPrice{PlanID: free.ID, Code: "free_forever", IsActive: true, IsDefault: true, BillingInterval: "lifetime"})

	repo := billingrepo.NewRepo(db)
	service := appbilling.NewService(repo)
	integrationToken := strings.Repeat("12", 32)
	integration, err := billinghttp.NewIntegrationHandler(appbilling.NewIntegrationService(service, repo), integrationToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{AppName: "integration-test", JWTSecret: gateTestSecret}
	modules := Modules{BillingIntegration: integration, Billing: billinghttp.NewModule(billinghttp.NewHandler(service, nil, nil, nil, nil))}
	engine, err := NewEngine(config.NewRuntime(cfg), nil, modules, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, auth, body string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+auth)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, request)
		return rec
	}
	ok := func(method, path, body string) []byte {
		t.Helper()
		rec := call(method, path, integrationToken, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s => %d %s", method, path, rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}

	// Dedicated credentials cannot be used against normal user/admin routes.
	if rec := call("GET", "/billing/plans", integrationToken, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("service token accepted on user route: %d", rec.Code)
	}
	jwtReq := adminRequest(t, "GET", "/integration/plans")
	jwtResp := httptest.NewRecorder()
	engine.ServeHTTP(jwtResp, jwtReq)
	if jwtResp.Code != http.StatusUnauthorized {
		t.Fatalf("admin JWT accepted on integration route: %d", jwtResp.Code)
	}

	plans := string(ok("GET", "/integration/plans", ""))
	if !strings.Contains(plans, `"code":"pro"`) || strings.Contains(plans, `"code":"free"`) || !strings.Contains(plans, `"windowHours":5`) {
		t.Fatalf("plans: %s", plans)
	}
	pricePath := fmt.Sprintf("/integration/prices/%d", price.ID)
	updatePrice := fmt.Sprintf(`{"planID":%d,"billingInterval":"month","currency":"USD","expectedAmountCents":1000,"amountCents":1600}`, plan.ID)
	if rec := call("PATCH", pricePath, "invalid", updatePrice); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated price update: %d", rec.Code)
	}
	stalePrice := strings.Replace(updatePrice, `"expectedAmountCents":1000`, `"expectedAmountCents":1234`, 1)
	if rec := call("PATCH", pricePath, integrationToken, stalePrice); rec.Code != http.StatusConflict {
		t.Fatalf("stale price update: %d %s", rec.Code, rec.Body.String())
	}
	ok("PATCH", pricePath, updatePrice)
	ok("PATCH", pricePath, updatePrice)
	if plans := string(ok("GET", "/integration/plans", "")); !strings.Contains(plans, `"amountCents":1600`) {
		t.Fatalf("plans after price update: %s", plans)
	}
	resolved := string(ok("GET", "/integration/users/resolve?provider=steadyllm&subject=10086", ""))
	if !strings.Contains(resolved, fmt.Sprintf(`"userID":%d`, user.ID)) {
		t.Fatalf("resolve: %s", resolved)
	}
	sub := fmt.Sprintf(`{"externalOrderNo":"e2e-sub","userID":%d,"priceID":%d,"cycles":1}`, user.ID, price.ID)
	first := string(ok("POST", "/integration/subscriptions", sub))
	if first != string(ok("POST", "/integration/subscriptions", sub)) {
		t.Fatal("subscription replay receipt changed")
	}
	renew := strings.Replace(sub, "e2e-sub", "e2e-renew", 1)
	var renewal struct {
		Data struct {
			SubscriptionEndAt time.Time `json:"subscriptionEndAt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(ok("POST", "/integration/subscriptions", renew), &renewal); err != nil {
		t.Fatal(err)
	}
	topup := fmt.Sprintf(`{"externalOrderNo":"e2e-topup","userID":%d,"creditNanousd":20000000000}`, user.ID)
	topReceipt := string(ok("POST", "/integration/topups", topup))
	if topReceipt != string(ok("GET", "/integration/orders/e2e-topup", "")) {
		t.Fatal("stored receipt differs")
	}

	var account struct {
		Data struct {
			CurrentSubscription struct {
				Tier      string    `json:"tier"`
				ExpiresAt time.Time `json:"expiresAt"`
			} `json:"currentSubscription"`
			Overview struct {
				Account struct {
					BalanceNanousd int64 `json:"balanceNanousd"`
				} `json:"account"`
				QuotaWindows []struct {
					WindowHours int `json:"windowHours"`
				} `json:"quotaWindows"`
				SubscriptionEntitlements []json.RawMessage `json:"subscriptionEntitlements"`
			} `json:"overview"`
		} `json:"data"`
	}
	if err := json.Unmarshal(ok("GET", fmt.Sprintf("/integration/users/%d/billing", user.ID), ""), &account); err != nil {
		t.Fatal(err)
	}
	if account.Data.CurrentSubscription.Tier != "pro" || !account.Data.CurrentSubscription.ExpiresAt.Equal(renewal.Data.SubscriptionEndAt) || account.Data.Overview.Account.BalanceNanousd != 20000000000 || len(account.Data.Overview.QuotaWindows) != 2 || len(account.Data.Overview.SubscriptionEntitlements) != 1 {
		t.Fatalf("billing response: %+v", account)
	}

	// The production route tree must never mount this API in local mode or
	// when there is no configured integration token.
	for _, tc := range []struct {
		local   bool
		handler *billinghttp.IntegrationHandler
	}{
		{true, integration}, {false, nil},
	} {
		c := cfg
		c.LocalMode = tc.local
		m := modules
		m.BillingIntegration = tc.handler
		e, err := NewEngine(config.NewRuntime(c), nil, m, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, route := range e.Routes() {
			if strings.HasPrefix(route.Path, "/api/v1/integration/") {
				t.Fatalf("disabled integration route exposed: %s", route.Path)
			}
		}
	}
}
