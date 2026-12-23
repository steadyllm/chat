package storeiap

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func newTestGoogleClient(t *testing.T, handler http.HandlerFunc) (*GoogleClient, *int32) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	var tokenCalls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			atomic.AddInt32(&tokenCalls, 1)
			_ = r.ParseForm()
			assertion, parseErr := jwt.Parse(r.Form.Get("assertion"), func(*jwt.Token) (any, error) { return &key.PublicKey, nil })
			if parseErr != nil || !assertion.Valid {
				http.Error(w, "bad assertion", http.StatusBadRequest)
				return
			}
			claims, _ := assertion.Claims.(jwt.MapClaims)
			if claims["scope"] != googlePublisherScope || claims["iss"] != "iap@example.iam.gserviceaccount.com" {
				http.Error(w, "bad claims", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-1", "expires_in": 3600})
			return
		}
		if r.Header.Get("Authorization") != "Bearer access-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	account := &GoogleServiceAccount{ClientEmail: "iap@example.iam.gserviceaccount.com", PrivateKey: string(keyPEM), TokenURI: server.URL + "/token"}
	client := NewGoogleClient("com.example.app", account, server.Client())
	client.baseURL = server.URL + "/apps/"
	return client, &tokenCalls
}

func TestGoogleSubscriptionAndAcknowledge(t *testing.T) {
	var acknowledged bool
	client, tokenCalls := newTestGoogleClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps/com.example.app/purchases/subscriptionsv2/tokens/tok-1":
			_, _ = w.Write([]byte(`{"latestOrderId":"GPA.1-2-3","subscriptionState":"SUBSCRIPTION_STATE_ACTIVE",
				"acknowledgementState":"ACKNOWLEDGEMENT_STATE_PENDING",
				"externalAccountIdentifiers":{"obfuscatedExternalAccountId":"acct"},
				"lineItems":[{"productId":"pro.month","expiryTime":"2030-01-01T00:00:00Z"}]}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/purchases/subscriptions/pro.month/tokens/tok-1:acknowledge"):
			acknowledged = true
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()
	subscription, err := client.Subscription(ctx, "tok-1")
	if err != nil {
		t.Fatal(err)
	}
	if subscription.LatestOrderID != "GPA.1-2-3" || !subscription.NeedsAcknowledgement() ||
		subscription.ExternalAccountIdentifiers.ObfuscatedExternalAccountID != "acct" || len(subscription.LineItems) != 1 {
		t.Fatalf("decoded %+v", subscription)
	}
	if err = client.AcknowledgeSubscription(ctx, "pro.month", "tok-1"); err != nil || !acknowledged {
		t.Fatalf("acknowledge: %v %v", err, acknowledged)
	}
	if _, err = client.Subscription(ctx, "missing"); !errors.Is(err, ErrGoogleNotFound) {
		t.Fatalf("missing token: %v", err)
	}
	if got := atomic.LoadInt32(tokenCalls); got != 1 {
		t.Fatalf("access token should be cached, fetched %d times", got)
	}
}

func TestGoogleProductAndConsume(t *testing.T) {
	var consumed bool
	client, _ := newTestGoogleClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/apps/com.example.app/purchases/products/credit.10/tokens/tok-2":
			_, _ = w.Write([]byte(`{"orderId":"GPA.9","purchaseState":0,"consumptionState":0,"quantity":2,"obfuscatedExternalAccountId":"acct"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/purchases/products/credit.10/tokens/tok-2:consume"):
			consumed = true
		default:
			http.NotFound(w, r)
		}
	})
	purchase, err := client.Product(context.Background(), "credit.10", "tok-2")
	if err != nil {
		t.Fatal(err)
	}
	if purchase.OrderID != "GPA.9" || purchase.Quantity != 2 || purchase.ObfuscatedExternalAccountID != "acct" {
		t.Fatalf("decoded %+v", purchase)
	}
	if err = client.ConsumeProduct(context.Background(), "credit.10", "tok-2"); err != nil || !consumed {
		t.Fatalf("consume: %v %v", err, consumed)
	}
}

func TestParseGoogleServiceAccount(t *testing.T) {
	if _, err := ParseGoogleServiceAccount([]byte(`{"client_email":"a@b"}`)); err == nil {
		t.Fatal("expected a key without private_key to be refused")
	}
	account, err := ParseGoogleServiceAccount([]byte(`{"client_email":"a@b","private_key":"k"}`))
	if err != nil || account.TokenURI != googleTokenURL {
		t.Fatalf("parsed %+v %v", account, err)
	}
}
