package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	domainuser "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/user"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/pkg/secretbox"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
)

const portalTestDataKey = "portal-test-data-key"

type fakeIdentityTokenStore struct {
	mu     sync.Mutex
	values map[uint]string
	writes int
}

func (s *fakeIdentityTokenStore) GetUserIdentityOAuthRefreshToken(ctx context.Context, identityID uint) (string, error) {
	// Like a real database call, a cancelled context fails the operation.
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[identityID]
	if !ok {
		return "", repository.ErrNotFound
	}
	return value, nil
}

func (s *fakeIdentityTokenStore) ReplaceUserIdentityOAuthRefreshToken(ctx context.Context, identityID uint, previous string, next string) (bool, error) {
	// Like a real database call, a cancelled context fails the operation.
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, ok := s.values[identityID]; !ok || current != previous {
		return false, nil
	}
	s.values[identityID] = next
	s.writes++
	return true, nil
}

func (s *fakeIdentityTokenStore) SetUserIdentityOAuthRefreshToken(ctx context.Context, identityID uint, ciphertext string) error {
	// Like a real database call, a cancelled context fails the operation.
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.values[identityID]; !ok {
		return repository.ErrNotFound
	}
	s.values[identityID] = ciphertext
	s.writes++
	return nil
}

// fakeCore imitates Core's token and portal-handoff endpoints, including replay detection.
type fakeCore struct {
	t            *testing.T
	mu           sync.Mutex
	server       *httptest.Server
	live         map[string]bool // refresh tokens that may still be used
	consumed     map[string]bool
	access       map[string]bool
	counter      int
	refreshCalls int
	replays      int
	targets      []string
	refreshCode  int
	handoffURL   string
	// onRotated runs after Core has consumed the old refresh token, before it answers.
	onRotated func()
}

func newFakeCore(t *testing.T, initialRefresh string) *fakeCore {
	core := &fakeCore{
		t:        t,
		live:     map[string]bool{initialRefresh: true},
		consumed: map[string]bool{},
		access:   map[string]bool{},
	}
	core.server = httptest.NewServer(http.HandlerFunc(core.serve))
	t.Cleanup(core.server.Close)
	return core
}

func (c *fakeCore) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if err := r.ParseForm(); err != nil {
		c.t.Errorf("parse form: %v", err)
	}
	if r.PostForm.Get("client_id") != "deeix" || r.PostForm.Get("client_secret") != "client-secret" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
		return
	}
	switch r.URL.Path {
	case "/oauth/token":
		c.refreshCalls++
		if r.PostForm.Get("grant_type") != "refresh_token" {
			c.t.Errorf("unexpected grant type %q", r.PostForm.Get("grant_type"))
		}
		if c.refreshCode != 0 {
			w.WriteHeader(c.refreshCode)
			_, _ = w.Write([]byte(`{"error":"server_error"}`))
			return
		}
		token := r.PostForm.Get("refresh_token")
		if c.consumed[token] {
			c.replays++
			c.live = map[string]bool{}
		}
		if !c.live[token] {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		delete(c.live, token)
		c.consumed[token] = true
		c.counter++
		next := "refresh-" + string(rune('a'+c.counter))
		access := "access-" + string(rune('a'+c.counter))
		c.live[next] = true
		c.access[access] = true
		if c.onRotated != nil {
			c.onRotated()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": access, "refresh_token": next, "token_type": "Bearer", "expires_in": 900,
		})
	case "/oauth/portal-handoff":
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !c.access[bearer] {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
			return
		}
		target := r.PostForm.Get("target")
		c.targets = append(c.targets, target)
		link := c.handoffURL
		if link == "" {
			link = "https://my.example.test/#/login?redirect=" + target + "&verify=one-time-code"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"url": link, "expires_in": 60})
	default:
		http.NotFound(w, r)
	}
}

type portalFixture struct {
	service  *Service
	store    *fakeIdentityTokenStore
	core     *fakeCore
	repo     *providerLoginRepo
	provider *domainuser.IdentityProvider
}

func newPortalFixture(t *testing.T, mutate func(*config.Config)) *portalFixture {
	t.Helper()
	clientSecret, err := sealForTest(t, portalTestDataKey, "client-secret")
	if err != nil {
		t.Fatalf("seal client secret: %v", err)
	}
	core := newFakeCore(t, "refresh-initial")
	provider := &domainuser.IdentityProvider{
		ID:           3,
		Type:         domainuser.IdentityProviderTypeOAuth2,
		Name:         "SteadyLLM",
		Slug:         "steadyllm",
		LoginEnabled: true,
		ClientID:     "deeix",
		ClientSecret: clientSecret,
		AuthURL:      core.server.URL + "/oauth/authorize",
		TokenURL:     core.server.URL + "/oauth/token",
		UserInfoURL:  core.server.URL + "/oauth/userinfo",
		SubjectField: "sub",
		EmailField:   "email",
	}
	repo := &providerLoginRepo{
		providersBySlug: map[string]*domainuser.IdentityProvider{"steadyllm": provider},
		identities: []domainuser.UserIdentity{
			{ID: 11, UserID: 42, ProviderID: provider.ID, ProviderSubject: "core-7"},
		},
	}
	cfg := config.Config{
		Env:                        "prod",
		SSRFProtectionEnabled:      true,
		CORSAllowOrigin:            "http://localhost",
		JWTSecret:                  "test-secret",
		DataEncryptionKey:          portalTestDataKey,
		ThirdPartyLoginEnabled:     true,
		BrandUserCenterURL:         "https://my.example.test/",
		BrandPortalHandoffProvider: "steadyllm",
	}
	if mutate != nil {
		mutate(&cfg)
	}
	service := newTestService(cfg, repo, nil)
	store := &fakeIdentityTokenStore{values: map[uint]string{11: ""}}
	service.SetIdentityOAuthTokenStore(store)
	return &portalFixture{service: service, store: store, core: core, repo: repo, provider: provider}
}

func (f *portalFixture) storeInitialToken(t *testing.T) {
	t.Helper()
	f.service.storeProviderRefreshToken(context.Background(), *f.provider, 42, "core-7", "refresh-initial")
	if f.store.values[11] == "" {
		t.Fatalf("expected refresh token to be stored")
	}
}

func (f *portalFixture) storedToken(t *testing.T) string {
	t.Helper()
	ciphertext := f.store.values[11]
	if ciphertext == "" {
		return ""
	}
	keyring, err := secretbox.NewKeyring(portalTestDataKey)
	if err != nil {
		t.Fatalf("keyring: %v", err)
	}
	plaintext, err := keyring.DecryptStringBound(ciphertext, domainuser.IdentityOAuthRefreshTokenBinding(11, 42))
	if err != nil {
		t.Fatalf("decrypt stored token: %v", err)
	}
	return plaintext
}

func TestStoreProviderRefreshTokenEncryptsAndBindsToTheIdentity(t *testing.T) {
	fixture := newPortalFixture(t, nil)
	fixture.storeInitialToken(t)

	ciphertext := fixture.store.values[11]
	if strings.Contains(ciphertext, "refresh-initial") {
		t.Fatalf("refresh token stored in plaintext")
	}
	if got := fixture.storedToken(t); got != "refresh-initial" {
		t.Fatalf("expected stored token to decrypt to the original, got %q", got)
	}
	keyring, _ := secretbox.NewKeyring(portalTestDataKey)
	for _, binding := range []string{
		domainuser.IdentityOAuthRefreshTokenBinding(12, 42),
		domainuser.IdentityOAuthRefreshTokenBinding(11, 43),
	} {
		if _, err := keyring.DecryptStringBound(ciphertext, binding); err == nil {
			t.Fatalf("ciphertext must not decrypt under binding %q", binding)
		}
	}
	if _, err := keyring.DecryptString(ciphertext); err == nil {
		t.Fatalf("ciphertext must not decrypt without its binding")
	}
}

func TestStoreProviderRefreshTokenOnlyForTheHandoffProvider(t *testing.T) {
	fixture := newPortalFixture(t, nil)
	other := *fixture.provider
	other.Slug = "github"
	fixture.service.storeProviderRefreshToken(context.Background(), other, 42, "core-7", "refresh-initial")
	if fixture.store.writes != 0 {
		t.Fatalf("expected no write for another provider")
	}
	// A different user cannot claim the identity.
	fixture.service.storeProviderRefreshToken(context.Background(), *fixture.provider, 99, "core-7", "refresh-initial")
	if fixture.store.writes != 0 {
		t.Fatalf("expected no write for a mismatched user")
	}
	// A login without a refresh token clears the previous one.
	fixture.storeInitialToken(t)
	fixture.service.storeProviderRefreshToken(context.Background(), *fixture.provider, 42, "core-7", "")
	if fixture.store.values[11] != "" {
		t.Fatalf("expected stored token to be cleared")
	}
}

func TestParseOAuthTokenResponseKeepsRefreshToken(t *testing.T) {
	parsed, err := parseOAuthTokenResponse([]byte(`{"access_token":"a","refresh_token":"r"}`))
	if err != nil || parsed.RefreshToken != "r" {
		t.Fatalf("expected refresh token to be parsed, got %#v %v", parsed, err)
	}
}

func TestCreatePortalHandoffRotatesTheTokenAndReturnsTheCoreLink(t *testing.T) {
	fixture := newPortalFixture(t, nil)
	fixture.storeInitialToken(t)

	result, err := fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetSubscription)
	if err != nil {
		t.Fatalf("handoff: %v", err)
	}
	if result.URL != "https://my.example.test/#/login?redirect=plan_chat&verify=one-time-code" || result.FallbackReason != "" {
		t.Fatalf("unexpected result %#v", result)
	}
	if got := fixture.storedToken(t); got != "refresh-b" {
		t.Fatalf("expected rotated token to be written back, got %q", got)
	}

	result, err = fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetUserCenter)
	if err != nil || result.URL == "" {
		t.Fatalf("second handoff: %#v %v", result, err)
	}
	if strings.Join(fixture.core.targets, ",") != "plan_chat,dashboard" {
		t.Fatalf("unexpected core targets %v", fixture.core.targets)
	}
}

func TestCreatePortalHandoffKeepsTheRotatedTokenWhenTheRequestIsCancelled(t *testing.T) {
	fixture := newPortalFixture(t, nil)
	fixture.storeInitialToken(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The browser gives up (8 s timeout or closed tab) after Core has already rotated the token.
	fixture.core.onRotated = cancel

	result, err := fixture.service.CreatePortalHandoff(ctx, 42, PortalHandoffTargetSubscription)
	if err != nil {
		t.Fatalf("handoff: %v", err)
	}
	if result.URL != "" || result.FallbackReason != PortalHandoffFallbackUnavailable {
		t.Fatalf("expected the cancelled request to fall back, got %#v", result)
	}
	if got := fixture.storedToken(t); got != "refresh-b" {
		t.Fatalf("expected the rotated token to be written back despite the cancellation, got %q", got)
	}

	// The next request uses the rotated token and Core sees no replay.
	fixture.core.onRotated = nil
	result, err = fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetSubscription)
	if err != nil || result.URL == "" || fixture.core.replays != 0 {
		t.Fatalf("follow-up handoff: %#v %v replays=%d", result, err, fixture.core.replays)
	}
}

func TestCreatePortalHandoffSerializesRotationPerIdentity(t *testing.T) {
	fixture := newPortalFixture(t, nil)
	fixture.storeInitialToken(t)

	var wg sync.WaitGroup
	results := make([]*PortalHandoffResult, 5)
	for index := range results {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index], _ = fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetSubscription)
		}(index)
	}
	wg.Wait()
	if fixture.core.replays != 0 {
		t.Fatalf("concurrent handoffs replayed a refresh token %d times", fixture.core.replays)
	}
	for index, result := range results {
		if result == nil || result.URL == "" {
			t.Fatalf("handoff %d fell back: %#v", index, result)
		}
	}
}

func TestCreatePortalHandoffClearsARejectedToken(t *testing.T) {
	fixture := newPortalFixture(t, nil)
	fixture.service.storeProviderRefreshToken(context.Background(), *fixture.provider, 42, "core-7", "refresh-revoked")

	result, err := fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetSubscription)
	if err != nil {
		t.Fatalf("handoff: %v", err)
	}
	if result.URL != "" || result.FallbackReason != PortalHandoffFallbackRevoked {
		t.Fatalf("expected revoked fallback, got %#v", result)
	}
	if fixture.store.values[11] != "" {
		t.Fatalf("expected rejected token to be cleared")
	}
}

func TestCreatePortalHandoffKeepsTheTokenWhenCoreIsDown(t *testing.T) {
	fixture := newPortalFixture(t, nil)
	fixture.storeInitialToken(t)
	fixture.core.refreshCode = http.StatusServiceUnavailable

	result, err := fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetSubscription)
	if err != nil {
		t.Fatalf("handoff: %v", err)
	}
	if result.URL != "" || result.FallbackReason != PortalHandoffFallbackUnavailable {
		t.Fatalf("expected unavailable fallback, got %#v", result)
	}
	if got := fixture.storedToken(t); got != "refresh-initial" {
		t.Fatalf("expected token to be kept, got %q", got)
	}
}

func TestCreatePortalHandoffRejectsLinksOutsideTheUserCenter(t *testing.T) {
	for _, link := range []string{
		"https://evil.example.test/#/login?verify=x",
		"http://my.example.test/#/login?verify=x",
		"https://user:pass@my.example.test/#/login",
		"javascript:alert(1)",
	} {
		fixture := newPortalFixture(t, nil)
		fixture.storeInitialToken(t)
		fixture.core.handoffURL = link

		result, err := fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetSubscription)
		if err != nil {
			t.Fatalf("handoff: %v", err)
		}
		if result.URL != "" || result.FallbackReason != PortalHandoffFallbackUnavailable {
			t.Fatalf("expected %q to be refused, got %#v", link, result)
		}
		// The old token was consumed by Core, so the rotated one must still be kept.
		if got := fixture.storedToken(t); got != "refresh-b" {
			t.Fatalf("expected rotated token to be kept, got %q", got)
		}
	}
}

func TestCreatePortalHandoffFallsBackWithoutAStoredGrant(t *testing.T) {
	fixture := newPortalFixture(t, nil)
	result, err := fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetUserCenter)
	if err != nil || result.FallbackReason != PortalHandoffFallbackNotLinked {
		t.Fatalf("expected not_linked without a stored token, got %#v %v", result, err)
	}
	result, err = fixture.service.CreatePortalHandoff(context.Background(), 77, PortalHandoffTargetUserCenter)
	if err != nil || result.FallbackReason != PortalHandoffFallbackNotLinked {
		t.Fatalf("expected not_linked for a user without the identity, got %#v %v", result, err)
	}
	if fixture.core.refreshCalls != 0 {
		t.Fatalf("expected no call to Core")
	}
}

func TestCreatePortalHandoffCanBeDisabled(t *testing.T) {
	fixture := newPortalFixture(t, func(cfg *config.Config) { cfg.BrandPortalHandoffProvider = "" })
	result, err := fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetUserCenter)
	if err != nil || result.FallbackReason != PortalHandoffFallbackDisabled {
		t.Fatalf("expected disabled fallback, got %#v %v", result, err)
	}

	fixture = newPortalFixture(t, nil)
	fixture.storeInitialToken(t)
	fixture.provider.LoginEnabled = false
	result, err = fixture.service.CreatePortalHandoff(context.Background(), 42, PortalHandoffTargetUserCenter)
	if err != nil || result.FallbackReason != PortalHandoffFallbackDisabled {
		t.Fatalf("expected disabled fallback for a disabled provider, got %#v %v", result, err)
	}
}

func TestCreatePortalHandoffValidatesInput(t *testing.T) {
	fixture := newPortalFixture(t, nil)
	if _, err := fixture.service.CreatePortalHandoff(context.Background(), 42, "admin"); !errors.Is(err, ErrPortalHandoffTargetInvalid) {
		t.Fatalf("expected invalid target error, got %v", err)
	}
	if _, err := fixture.service.CreatePortalHandoff(context.Background(), 0, PortalHandoffTargetUserCenter); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected unauthorized, got %v", err)
	}
}

func TestPortalHandoffEndpointIsDerivedFromTheTokenEndpoint(t *testing.T) {
	cases := map[string]string{
		"https://ai.steadyllm.com/oauth/token":        "https://ai.steadyllm.com/oauth/portal-handoff",
		"https://core.example.test/base/oauth/token?": "https://core.example.test/base/oauth/portal-handoff",
		"https://core.example.test/token":             "",
		"not a url":                                   "",
	}
	for tokenURL, want := range cases {
		got, ok := portalHandoffEndpoint(tokenURL)
		if (want == "") == ok || got != want {
			t.Fatalf("portalHandoffEndpoint(%q) = %q, %v; want %q", tokenURL, got, ok, want)
		}
	}
}
