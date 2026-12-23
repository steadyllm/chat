package billing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/billing"
	domain "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
	"github.com/gin-gonic/gin"
)

type integrationRepoStub struct {
	calls int
}

func (s *integrationRepoStub) GetIntegrationUser(context.Context, uint) (*domain.IntegrationUser, error) {
	return nil, repository.ErrNotFound
}
func (s *integrationRepoStub) RecentIntegrationSubscriptions(context.Context, uint, time.Time) ([]domain.IntegrationSubscription, error) {
	return nil, nil
}
func (s *integrationRepoStub) ResolveIntegrationUser(context.Context, string, string) (*domain.IntegrationUser, error) {
	return nil, repository.ErrNotFound
}
func (s *integrationRepoStub) GetExternalOrder(context.Context, string) (*domain.ExternalOrderReceipt, error) {
	return nil, repository.ErrNotFound
}
func (s *integrationRepoStub) UpdateExternalSubscriptionExpiry(context.Context, domain.ExternalSubscriptionExpiryChange) error {
	return repository.ErrNotFound
}
func (s *integrationRepoStub) RevokeExternalOrder(context.Context, string) (*domain.ExternalOrderRevocation, error) {
	return nil, repository.ErrNotFound
}
func (s *integrationRepoStub) SupersedeExternalOrders(context.Context, string, uint, string) ([]domain.ExternalOrderRevocation, error) {
	return nil, nil
}
func (s *integrationRepoStub) FulfillExternalOrder(_ context.Context, input domain.ExternalOrderInput) (*domain.ExternalOrderReceipt, error) {
	s.calls++
	if input.ExternalOrderNo == "conflict" {
		return nil, repository.ErrExternalOrderConflict
	}
	if input.IdentityProvider == "steadyllm" && input.IdentitySubject == "10086" {
		return nil, repository.ErrExternalIdentityChanged
	}
	return &domain.ExternalOrderReceipt{ExternalOrderInput: input, Status: "fulfilled"}, nil
}

func TestIntegrationHandlerRequiresDedicatedTokenAndStrictBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &integrationRepoStub{}
	service := appbilling.NewIntegrationService(nil, stub)
	token := strings.Repeat("ab", 32)
	if h, err := NewIntegrationHandler(service, "", nil); h != nil || err != nil {
		t.Fatalf("empty token: %v %v", h, err)
	}
	if _, err := NewIntegrationHandler(service, "too-short", nil); err == nil {
		t.Fatal("weak token accepted")
	}
	handler, err := NewIntegrationHandler(service, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	handler.RegisterRoutes(engine.Group("/api/v1/integration"))
	body := `{"externalOrderNo":"order-1","userID":128,"creditNanousd":200}`
	request := func(method, path, auth, payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/integration"+path, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	for _, auth := range []string{"", "Bearer user-jwt", "Bearer " + strings.Repeat("cd", 32)} {
		w := request(http.MethodPost, "/topups", auth, body)
		if w.Code != http.StatusUnauthorized || stub.calls != 0 {
			t.Fatalf("auth=%q code=%d calls=%d", auth, w.Code, stub.calls)
		}
	}
	for _, path := range []string{"/plans", "/users/resolve", "/users/1/billing", "/orders/order-1"} {
		if w := request(http.MethodGet, path, "", ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("unprotected %s: %d", path, w.Code)
		}
	}
	auth := "Bearer " + token
	for _, malformed := range []string{
		`{}`, `null`, `{"externalOrderNo":"order-1","userID":128,"creditNanousd":-1}`,
		`{"externalOrderNo":"order-1","userID":128,"creditNanousd":200,"unexpected":1}`,
		body + " {}", body + strings.Repeat(" ", 4096),
		`{"externalOrderNo":"order-1","userID":128,"creditNanousd":2.5}`,
		`{"externalOrderNo":"order-1","userID":128,"creditNanousd":200,"identityProvider":"steadyllm"}`,
	} {
		w := request(http.MethodPost, "/topups", auth, malformed)
		if w.Code != http.StatusBadRequest || stub.calls != 0 {
			t.Fatalf("invalid body=%q status=%d calls=%d", malformed, w.Code, stub.calls)
		}
	}
	w := request(http.MethodPost, "/topups", auth, body)
	if w.Code != http.StatusOK || stub.calls != 1 || !strings.Contains(w.Body.String(), `"status":"fulfilled"`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("topup: %d %s", w.Code, w.Body.String())
	}
	w = request(http.MethodPost, "/subscriptions", auth, `{"externalOrderNo":"sub-1","userID":128,"priceID":5,"cycles":1}`)
	if w.Code != http.StatusOK || stub.calls != 2 {
		t.Fatalf("subscription: %d %s", w.Code, w.Body.String())
	}
	w = request(http.MethodPost, "/topups", auth, `{"externalOrderNo":"conflict","userID":128,"creditNanousd":200}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "integration.order_conflict") {
		t.Fatalf("conflict: %d %s", w.Code, w.Body.String())
	}
	w = request(http.MethodPost, "/topups", auth, `{"externalOrderNo":"guarded","userID":128,"creditNanousd":200,"identityProvider":"steadyllm","identitySubject":"10086"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "integration.identity_changed") {
		t.Fatalf("binding mismatch: %d %s", w.Code, w.Body.String())
	}
	w = request(http.MethodGet, "/orders/missing", auth, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing: %d %s", w.Code, w.Body.String())
	}
}
