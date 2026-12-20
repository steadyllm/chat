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
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/settings"
	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/models"
	billingrepo "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/postgres/billing"
	settingsrepo "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/persistence/postgres/settings"
	billinghttp "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/transport/http/billing"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openBillingIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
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
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&models.User{}, &models.AuthIdentityProvider{}, &models.UserIdentity{}, &models.SystemSetting{}, &models.BillingPlan{}, &models.BillingPrice{}, &models.Subscription{}, &models.BillingAccount{}, &models.BalanceTransaction{}, &models.ExternalBillingOrder{}, &models.UsageLedger{}, &models.UsageReservation{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestIntegrationHandlerSubscriptionPriceContract(t *testing.T) {
	db := openBillingIntegrationDB(t)
	mode := models.SystemSetting{Namespace: "billing", Key: "mode", Value: "period"}
	rate := models.SystemSetting{Namespace: "billing", Key: "usd_to_cny_rate", Value: "7.05"}
	plan := models.BillingPlan{Code: "annual", Name: "Annual", IsActive: true}
	for _, row := range []any{&mode, &rate, &plan} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	price := models.BillingPrice{PlanID: plan.ID, Code: "annual_default", BillingInterval: "year",
		Currency: "CNY", AmountCents: 5000, IsActive: true, IsDefault: true}
	if err := db.Create(&price).Error; err != nil {
		t.Fatal(err)
	}
	repo := billingrepo.NewRepo(db)
	token := strings.Repeat("12", 32)
	handler, err := billinghttp.NewIntegrationHandler(appbilling.NewIntegrationService(appbilling.NewService(repo), repo),
		token, settings.NewService(settingsrepo.NewRepo(db), nil))
	if err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	handler.RegisterRoutes(engine.Group("/integration"))
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/integration"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s %s => %d %s, want %d and no-store", method, path, body, rec.Code, rec.Body.String(), want)
		}
		return rec.Body.Bytes()
	}
	checkCatalog := func(enabled bool, wantRate float64) {
		t.Helper()
		var result struct {
			Data struct {
				Enabled *bool   `json:"subscriptionPriceUpdateEnabled"`
				Rate    float64 `json:"usdToCNYRate"`
			} `json:"data"`
		}
		body := call("GET", "/plans", "", http.StatusOK)
		if err := json.Unmarshal(body, &result); err != nil || result.Data.Enabled == nil ||
			*result.Data.Enabled != enabled || result.Data.Rate != wantRate {
			t.Fatalf("catalog: %s err=%v", body, err)
		}
	}
	path := fmt.Sprintf("/prices/%d", price.ID)
	body := fmt.Sprintf(`{"planID":%d,"billingInterval":"year","currency":"CNY","expectedAmountCents":5000,"amountCents":6000}`, plan.ID)
	checkCatalog(true, 7.05)
	call("PATCH", "/prices/0", body, http.StatusBadRequest)
	for _, invalid := range []string{
		strings.Replace(body, `"expectedAmountCents":5000,`, "", 1),
		strings.Replace(body, "5000", "-1", 1),
		strings.Replace(body, "6000", "0", 1),
		strings.Replace(body, "6000", "1000000000", 1),
		strings.Replace(body, "year", "lifetime", 1),
		strings.Replace(body, "CNY", "EUR", 1),
		strings.Replace(body, "}", `,"isDefault":true}`, 1), body + " {}",
	} {
		call("PATCH", path, invalid, http.StatusBadRequest)
	}
	call("PATCH", path, strings.Replace(body, "year", "month", 1), http.StatusConflict)
	call("PATCH", path, strings.Replace(body, "CNY", "USD", 1), http.StatusConflict)
	call("PATCH", fmt.Sprintf("/prices/%d", price.ID+1), body, http.StatusConflict)
	set := func(row any, column string, value any) {
		t.Helper()
		if err := db.Model(row).Update(column, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	set(&rate, "value", "0")
	for _, value := range []string{"usage", "self"} {
		set(&mode, "value", value)
		checkCatalog(false, 7.2)
		call("PATCH", path, body, http.StatusConflict)
	}
	set(&mode, "value", "period")
	set(&plan, "is_active", false)
	call("PATCH", path, body, http.StatusNotFound)
	set(&plan, "is_active", true)
	set(&plan, "code", "free")
	call("PATCH", path, body, http.StatusNotFound)
	set(&plan, "code", "annual")
	set(&price, "is_default", false)
	call("PATCH", path, body, http.StatusConflict)
	set(&price, "is_default", true)
	set(&price, "is_active", false)
	call("PATCH", path, body, http.StatusConflict)
	set(&price, "is_active", true)
	other := models.BillingPrice{PlanID: plan.ID, Code: "duplicate", IsDefault: true, IsActive: true, AmountCents: 900}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	call("PATCH", path, body, http.StatusConflict)
	set(&other, "is_default", false)
	var stored models.BillingPrice
	if err := db.First(&stored, price.ID).Error; err != nil || stored.AmountCents != 5000 {
		t.Fatalf("rejected update changed price: %+v err=%v", stored, err)
	}
	call("PATCH", path, body, http.StatusOK)
	if err := db.First(&stored, price.ID).Error; err != nil || stored.AmountCents != 6000 {
		t.Fatalf("annual CNY price: %+v err=%v", stored, err)
	}
	if err := db.First(&other, other.ID).Error; err != nil || other.AmountCents != 900 {
		t.Fatalf("non-default price changed: %+v err=%v", other, err)
	}
}

func TestBillingIntegrationEngineLifecycle(t *testing.T) {
	db := openBillingIntegrationDB(t)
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
			CurrentSubscription *struct {
				SubscriptionID uint      `json:"subscriptionID"`
				Tier           string    `json:"tier"`
				ExpiresAt      time.Time `json:"expiresAt"`
			} `json:"currentSubscription"`
			RecentSubscriptions []struct {
				SubscriptionID uint   `json:"subscriptionID"`
				PriceID        uint   `json:"priceID"`
				Status         string `json:"status"`
			} `json:"recentSubscriptions"`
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
	if account.Data.CurrentSubscription == nil || account.Data.CurrentSubscription.Tier != "pro" || !account.Data.CurrentSubscription.ExpiresAt.Equal(renewal.Data.SubscriptionEndAt) || account.Data.Overview.Account.BalanceNanousd != 20000000000 || len(account.Data.Overview.QuotaWindows) != 2 || len(account.Data.Overview.SubscriptionEntitlements) != 1 {
		t.Fatalf("billing response: %+v", account)
	}

	// Repricing an active plan must preserve its existing order and renewal chain.
	current := account.Data.CurrentSubscription
	recent := account.Data.RecentSubscriptions
	if len(recent) != 2 || recent[0].Status != "scheduled" || recent[1].Status != "active" ||
		recent[1].SubscriptionID != current.SubscriptionID || recent[1].PriceID != price.ID {
		t.Fatalf("recent subscriptions: %+v", recent)
	}
	ok("PATCH", pricePath, fmt.Sprintf(`{"planID":%d,"billingInterval":"month","currency":"USD","expectedAmountCents":1600,"amountCents":1800}`, plan.ID))
	if first != string(ok("POST", "/integration/subscriptions", sub)) {
		t.Fatal("repricing changed the original order receipt")
	}
	// Use the caller's JSON keys independently of the domain and HTTP structs.
	const expiryPath = "/integration/subscriptions/expiry"
	expiryBody := func(expected time.Time, fields map[string]any) string {
		t.Helper()
		fields["userID"] = user.ID
		fields["subscriptionID"] = current.SubscriptionID
		fields["identityProvider"] = "steadyllm"
		fields["identitySubject"] = "10086"
		fields["expectedExpiresAt"] = expected
		body, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	checkReceipt := func(body, key string, want any) {
		t.Helper()
		var result struct {
			Data map[string]any `json:"data"`
		}
		raw := ok("POST", expiryPath, body)
		if err := json.Unmarshal(raw, &result); err != nil || len(result.Data) != 2 ||
			result.Data["subscriptionID"] != float64(current.SubscriptionID) || result.Data[key] != want {
			t.Fatalf("expiry receipt: %s err=%v", raw, err)
		}
	}
	newEnd := current.ExpiresAt.UTC().Add(24 * time.Hour).Truncate(time.Microsecond)
	wireEnd := newEnd.Add(789 * time.Nanosecond).In(time.FixedZone("UTC+8", 8*60*60))
	extend := expiryBody(current.ExpiresAt, map[string]any{"expiresAt": wireEnd})
	if rec := call("POST", expiryPath, "invalid", extend); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized adjustment: %d", rec.Code)
	}
	for name, invalid := range map[string]map[string]any{
		"invalid timestamp": {"expiresAt": "not-a-date"},
		"unknown field":     {"expiresAt": wireEnd, "unknown": true},
		"extend and revoke": {"expiresAt": wireEnd, "revoke": true},
		"missing action":    {},
	} {
		t.Run(name, func(t *testing.T) {
			rec := call("POST", expiryPath, integrationToken, expiryBody(current.ExpiresAt, invalid))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"errorCode":"integration.invalid_input"`) {
				t.Fatalf("invalid expiry request: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
	checkReceipt(extend, "expiresAt", newEnd.Format(time.RFC3339Nano))
	checkReceipt(extend, "expiresAt", newEnd.Format(time.RFC3339Nano)) // Retry after a lost response.
	// Older callers also sent a zero expiresAt when revoking.
	stale := expiryBody(current.ExpiresAt, map[string]any{"revoke": true, "expiresAt": time.Time{}})
	if rec := call("POST", expiryPath, integrationToken, stale); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), `"errorCode":"integration.subscription_changed"`) {
		t.Fatalf("stale revocation: %d %s", rec.Code, rec.Body.String())
	}
	checkReceipt(expiryBody(newEnd, map[string]any{"revoke": true}), "revoked", true)
	if err := json.Unmarshal(ok("GET", fmt.Sprintf("/integration/users/%d/billing", user.ID), ""), &account); err != nil {
		t.Fatal(err)
	}
	recent = account.Data.RecentSubscriptions
	if len(recent) != 2 || recent[0].Status != "canceled" || recent[1].Status != "canceled" ||
		account.Data.CurrentSubscription != nil || len(account.Data.Overview.SubscriptionEntitlements) != 0 {
		t.Fatalf("revoked renewal chain: %+v", account)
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
