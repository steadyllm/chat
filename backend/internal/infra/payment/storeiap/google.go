package storeiap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/ports/storepurchase"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	googleTokenURL         = "https://oauth2.googleapis.com/token"
	googleAndroidPublisher = "https://androidpublisher.googleapis.com/androidpublisher/v3/applications/"
	googlePublisherScope   = "https://www.googleapis.com/auth/androidpublisher"
	googleMaxResponseBytes = 1 << 20
)

// GoogleRequestTimeout bounds one Play Developer API call.
const GoogleRequestTimeout = 15 * time.Second

// Port types, re-exported for callers of this package.
type (
	GoogleSubscription               = storepurchase.GoogleSubscription
	GoogleSubscriptionLineItem       = storepurchase.GoogleSubscriptionLineItem
	GoogleExternalAccountIdentifiers = storepurchase.GoogleExternalAccountIdentifiers
	GoogleProductPurchase            = storepurchase.GoogleProductPurchase
)

// Subscription states that mean the latest period was paid for.
const (
	GoogleSubscriptionActive   = storepurchase.GoogleSubscriptionActive
	GoogleSubscriptionInGrace  = storepurchase.GoogleSubscriptionInGrace
	GoogleSubscriptionCanceled = storepurchase.GoogleSubscriptionCanceled
)

// ErrGoogleNotFound means Google Play does not know the purchase token.
var ErrGoogleNotFound = storepurchase.ErrGoogleNotFound

// GoogleServiceAccount holds the fields of a service account JSON key this client uses.
type GoogleServiceAccount struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// ParseGoogleServiceAccount reads a service account JSON key.
func ParseGoogleServiceAccount(raw []byte) (*GoogleServiceAccount, error) {
	var account GoogleServiceAccount
	if err := json.Unmarshal(raw, &account); err != nil {
		return nil, fmt.Errorf("storeiap: parse Google service account: %w", err)
	}
	if account.ClientEmail == "" || account.PrivateKey == "" {
		return nil, errors.New("storeiap: Google service account needs client_email and private_key")
	}
	if account.TokenURI == "" {
		account.TokenURI = googleTokenURL
	}
	return &account, nil
}

// GoogleClient calls the Google Play Developer API for one app.
type GoogleClient struct {
	packageName string
	account     *GoogleServiceAccount
	httpClient  *http.Client
	baseURL     string
	now         func() time.Time

	mu          sync.Mutex
	accessToken string
	expiresAt   time.Time
}

// NewGoogleClient creates a client for packageName. httpClient must enforce the
// server's outbound policy (shared/security.NewOutboundHTTPClient with
// GoogleRequestTimeout); every request goes to Google's public endpoints.
func NewGoogleClient(packageName string, account *GoogleServiceAccount, httpClient *http.Client) *GoogleClient {
	return &GoogleClient{
		packageName: packageName,
		account:     account,
		httpClient:  httpClient,
		baseURL:     googleAndroidPublisher,
		now:         time.Now,
	}
}

// PackageName is the Android application id this client verifies purchases for.
func (c *GoogleClient) PackageName() string {
	return c.packageName
}

func (c *GoogleClient) token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.accessToken != "" && now.Before(c.expiresAt.Add(-time.Minute)) {
		return c.accessToken, nil
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(c.account.PrivateKey))
	if err != nil {
		return "", fmt.Errorf("storeiap: parse Google service account key: %w", err)
	}
	assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":   c.account.ClientEmail,
		"scope": googlePublisherScope,
		"aud":   c.account.TokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	}).SignedString(key)
	if err != nil {
		return "", fmt.Errorf("storeiap: sign Google token request: %w", err)
	}
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.account.TokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var result struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err = c.do(request, &result); err != nil {
		return "", fmt.Errorf("storeiap: Google token: %w", err)
	}
	if result.AccessToken == "" {
		return "", errors.New("storeiap: Google token response without access_token")
	}
	c.accessToken = result.AccessToken
	c.expiresAt = now.Add(time.Duration(result.ExpiresIn) * time.Second)
	return c.accessToken, nil
}

func (c *GoogleClient) call(ctx context.Context, method string, path string, body any, out any) error {
	token, err := c.token(ctx)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		encoded, encodeErr := json.Marshal(body)
		if encodeErr != nil {
			return encodeErr
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+url.PathEscape(c.packageName)+path, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return c.do(request, out)
}

func (c *GoogleClient) do(request *http.Request, out any) error {
	response, err := c.httpClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, googleMaxResponseBytes))
	if err != nil {
		return err
	}
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
		return ErrGoogleNotFound
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("storeiap: Google Play API status %d", response.StatusCode)
	}
	if out == nil || len(bytes.TrimSpace(payload)) == 0 {
		return nil
	}
	return json.Unmarshal(payload, out)
}

// Subscription reads purchases.subscriptionsv2 for a purchase token.
func (c *GoogleClient) Subscription(ctx context.Context, purchaseToken string) (*GoogleSubscription, error) {
	var result GoogleSubscription
	if err := c.call(ctx, http.MethodGet, "/purchases/subscriptionsv2/tokens/"+url.PathEscape(purchaseToken), nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// AcknowledgeSubscription acknowledges a subscription purchase; Google refunds
// purchases that stay unacknowledged for three days.
func (c *GoogleClient) AcknowledgeSubscription(ctx context.Context, productID string, purchaseToken string) error {
	path := "/purchases/subscriptions/" + url.PathEscape(productID) + "/tokens/" + url.PathEscape(purchaseToken) + ":acknowledge"
	return c.call(ctx, http.MethodPost, path, map[string]string{}, nil)
}

// Product reads purchases.products for a one-time purchase.
func (c *GoogleClient) Product(ctx context.Context, productID string, purchaseToken string) (*GoogleProductPurchase, error) {
	var result GoogleProductPurchase
	path := "/purchases/products/" + url.PathEscape(productID) + "/tokens/" + url.PathEscape(purchaseToken)
	if err := c.call(ctx, http.MethodGet, path, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// ConsumeProduct consumes a one-time purchase so the user can buy it again.
func (c *GoogleClient) ConsumeProduct(ctx context.Context, productID string, purchaseToken string) error {
	path := "/purchases/products/" + url.PathEscape(productID) + "/tokens/" + url.PathEscape(purchaseToken) + ":consume"
	return c.call(ctx, http.MethodPost, path, nil, nil)
}
