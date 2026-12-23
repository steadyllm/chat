package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	domainuser "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/user"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
	"go.uber.org/zap"
)

// PortalHandoffTarget 是免登录进入用户中心时可选的落地页。
type PortalHandoffTarget string

const (
	// PortalHandoffTargetSubscription 打开用户中心的 Chat 套餐页。
	PortalHandoffTargetSubscription PortalHandoffTarget = "subscription"
	// PortalHandoffTargetUserCenter 打开用户中心首页。
	PortalHandoffTargetUserCenter PortalHandoffTarget = "user_center"
)

// coreTargets 把 Chat 的落地页映射到 Core 白名单里的目标（BrowserLoginService::OAUTH_PORTAL_TARGETS）。
var coreTargets = map[PortalHandoffTarget]string{
	PortalHandoffTargetSubscription: "plan_chat",
	PortalHandoffTargetUserCenter:   "dashboard",
}

// 免登录跳转失败时返回给前端的原因；前端一律回退到普通链接，原因只用于排查。
const (
	PortalHandoffFallbackDisabled    = "disabled"
	PortalHandoffFallbackNotLinked   = "not_linked"
	PortalHandoffFallbackRevoked     = "revoked"
	PortalHandoffFallbackUnavailable = "unavailable"
)

// PortalHandoffResult 是一次免登录跳转的结果：URL 为空时 FallbackReason 说明原因。
type PortalHandoffResult struct {
	URL            string
	FallbackReason string
}

// portalHandoffRotationTimeout 覆盖一次令牌刷新（身份源客户端自身 10 秒超时）加上读写数据库。
const portalHandoffRotationTimeout = 15 * time.Second

// portalHandoffLocks 串行化同一身份的 refresh token 轮换：并发使用同一个旧令牌会被 Core 判为重放，
// 整条令牌链随即作废。
var portalHandoffLocks sync.Map

// SetIdentityOAuthTokenStore 注入身份源 refresh token 的存储；未注入时免登录跳转一律回退。
func (s *Service) SetIdentityOAuthTokenStore(store repository.IdentityOAuthTokenRepository) {
	s.identityOAuthTokens = store
}

func (s *Service) portalHandoffProviderSlug() string {
	if s == nil || s.cfg == nil || s.identityOAuthTokens == nil {
		return ""
	}
	return s.cfg.Snapshot().BrandPortalHandoffProvider
}

// storeProviderRefreshToken 在身份源登录成功后保存它签发的 refresh token。只保存免登录跳转所用身份源的令牌；
// 失败只记日志，不影响登录。
func (s *Service) storeProviderRefreshToken(ctx context.Context, provider domainuser.IdentityProvider, userID uint, subject string, refreshToken string) {
	slug := s.portalHandoffProviderSlug()
	if slug == "" || provider.Slug != slug || userID == 0 || strings.TrimSpace(subject) == "" {
		return
	}
	identity, err := s.repo.GetUserIdentityByProviderSubject(ctx, provider.ID, subject)
	if err != nil || identity.UserID != userID {
		s.warn("portal handoff: identity not found after provider login", zap.Uint("user_id", userID), zap.Error(err))
		return
	}
	ciphertext := ""
	if refreshToken = strings.TrimSpace(refreshToken); refreshToken != "" {
		ciphertext, err = s.encryptIdentityRefreshToken(identity.ID, userID, refreshToken)
		if err != nil {
			s.warn("portal handoff: encrypt refresh token failed", zap.Uint("user_id", userID), zap.Error(err))
			return
		}
	}
	// 没有返回 refresh token 时清掉旧值：再次授权后 Core 已签发了新的令牌链，旧链不再代表本次登录。
	if err = s.identityOAuthTokens.SetUserIdentityOAuthRefreshToken(ctx, identity.ID, ciphertext); err != nil {
		s.warn("portal handoff: store refresh token failed", zap.Uint("user_id", userID), zap.Error(err))
	}
}

// CreatePortalHandoff 为当前用户生成一次性的用户中心登录链接。
// 任何失败都返回空 URL 和回退原因，由前端打开普通链接，让用户在用户中心手动登录。
func (s *Service) CreatePortalHandoff(ctx context.Context, userID uint, target PortalHandoffTarget) (*PortalHandoffResult, error) {
	coreTarget, ok := coreTargets[target]
	if !ok {
		return nil, ErrPortalHandoffTargetInvalid
	}
	if userID == 0 {
		return nil, ErrUnauthorized
	}
	fallback := func(reason string) (*PortalHandoffResult, error) {
		return &PortalHandoffResult{FallbackReason: reason}, nil
	}
	slug := s.portalHandoffProviderSlug()
	if slug == "" {
		return fallback(PortalHandoffFallbackDisabled)
	}
	provider, err := s.repo.GetIdentityProviderBySlug(ctx, slug)
	if err != nil || !provider.LoginEnabled {
		return fallback(PortalHandoffFallbackDisabled)
	}
	identities, err := s.repo.ListUserIdentitiesByUserID(ctx, userID)
	if err != nil {
		s.warn("portal handoff: list identities failed", zap.Uint("user_id", userID), zap.Error(err))
		return fallback(PortalHandoffFallbackUnavailable)
	}
	var identity *domainuser.UserIdentity
	for index := range identities {
		if identities[index].ProviderID == provider.ID && identities[index].UserID == userID {
			identity = &identities[index]
			break
		}
	}
	if identity == nil {
		return fallback(PortalHandoffFallbackNotLinked)
	}

	lock, _ := portalHandoffLocks.LoadOrStore(identity.ID, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	mutex.Lock()
	defer mutex.Unlock()

	// 从读出旧令牌到写回新令牌用服务端自己的期限，不跟随请求：客户端超时或断开时，Core 可能已经轮换，
	// 新令牌若来不及写回，库里只剩已用过的旧令牌，下次使用会被当成重放，整条令牌链作废。
	rotateCtx, cancelRotate := context.WithTimeout(context.WithoutCancel(ctx), portalHandoffRotationTimeout)
	defer cancelRotate()

	stored, err := s.identityOAuthTokens.GetUserIdentityOAuthRefreshToken(rotateCtx, identity.ID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return fallback(PortalHandoffFallbackNotLinked)
		}
		s.warn("portal handoff: read refresh token failed", zap.Uint("user_id", userID), zap.Error(err))
		return fallback(PortalHandoffFallbackUnavailable)
	}
	if stored == "" {
		return fallback(PortalHandoffFallbackNotLinked)
	}
	refreshToken, err := s.decryptIdentityRefreshToken(identity.ID, userID, stored)
	if err != nil {
		// 密文已无法解密（换过主密钥或被改写）：清掉它，下次登录会重新保存。
		s.warn("portal handoff: decrypt refresh token failed", zap.Uint("user_id", userID), zap.Error(err))
		s.clearIdentityRefreshToken(rotateCtx, identity.ID, stored)
		return fallback(PortalHandoffFallbackRevoked)
	}

	_, tokenURL, _, err := s.resolveProviderEndpoints(rotateCtx, *provider)
	if err != nil {
		return fallback(PortalHandoffFallbackUnavailable)
	}
	handoffURL, ok := portalHandoffEndpoint(tokenURL)
	if !ok {
		return fallback(PortalHandoffFallbackDisabled)
	}
	clientSecret, err := s.decryptProviderClientSecret(*provider)
	if err != nil {
		return fallback(PortalHandoffFallbackUnavailable)
	}

	tokens, rejected, err := s.refreshProviderToken(rotateCtx, *provider, tokenURL, clientSecret, refreshToken)
	if rejected {
		s.clearIdentityRefreshToken(rotateCtx, identity.ID, stored)
		s.warn("portal handoff: refresh token rejected", zap.Uint("user_id", userID))
		return fallback(PortalHandoffFallbackRevoked)
	}
	if err != nil {
		s.warn("portal handoff: refresh failed", zap.Uint("user_id", userID), zap.Error(err))
		return fallback(PortalHandoffFallbackUnavailable)
	}
	// 旧令牌已被 Core 消费，无论接下来是否成功都要写回新令牌。
	next := ""
	if tokens.RefreshToken != "" {
		if next, err = s.encryptIdentityRefreshToken(identity.ID, userID, tokens.RefreshToken); err != nil {
			next = ""
		}
	}
	if replaced, replaceErr := s.identityOAuthTokens.ReplaceUserIdentityOAuthRefreshToken(rotateCtx, identity.ID, stored, next); replaceErr != nil || !replaced {
		s.warn("portal handoff: write back rotated refresh token failed", zap.Uint("user_id", userID), zap.Bool("replaced", replaced), zap.Error(replaceErr))
	}

	link, err := s.requestPortalHandoff(ctx, *provider, handoffURL, clientSecret, tokens.AccessToken, coreTarget)
	if err != nil {
		s.warn("portal handoff: core handoff failed", zap.Uint("user_id", userID), zap.Error(err))
		return fallback(PortalHandoffFallbackUnavailable)
	}
	if !s.isTrustedPortalLink(link) {
		s.warn("portal handoff: core returned a link outside the user center", zap.Uint("user_id", userID))
		return fallback(PortalHandoffFallbackUnavailable)
	}
	return &PortalHandoffResult{URL: link}, nil
}

func (s *Service) encryptIdentityRefreshToken(identityID uint, userID uint, token string) (string, error) {
	keyring, err := s.cfg.Snapshot().Keyring()
	if err != nil {
		return "", err
	}
	return keyring.EncryptStringBound(token, domainuser.IdentityOAuthRefreshTokenBinding(identityID, userID))
}

func (s *Service) decryptIdentityRefreshToken(identityID uint, userID uint, ciphertext string) (string, error) {
	keyring, err := s.cfg.Snapshot().Keyring()
	if err != nil {
		return "", err
	}
	return keyring.DecryptStringBound(ciphertext, domainuser.IdentityOAuthRefreshTokenBinding(identityID, userID))
}

func (s *Service) decryptProviderClientSecret(provider domainuser.IdentityProvider) (string, error) {
	keyring, err := s.cfg.Snapshot().Keyring()
	if err != nil {
		return "", err
	}
	return keyring.DecryptString(provider.ClientSecret)
}

func (s *Service) clearIdentityRefreshToken(ctx context.Context, identityID uint, previous string) {
	if _, err := s.identityOAuthTokens.ReplaceUserIdentityOAuthRefreshToken(ctx, identityID, previous, ""); err != nil {
		s.warn("portal handoff: clear refresh token failed", zap.Error(err))
	}
}

type providerRefreshResult struct {
	AccessToken  string
	RefreshToken string
}

// refreshProviderToken 用 refresh token 换取新的 access token；rejected 为 true 表示身份源明确拒绝了令牌（已吊销、过期或重放）。
func (s *Service) refreshProviderToken(
	ctx context.Context,
	provider domainuser.IdentityProvider,
	tokenURL string,
	clientSecret string,
	refreshToken string,
) (*providerRefreshResult, bool, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", provider.ClientID)
	form.Set("client_secret", clientSecret)
	response, err := s.providerHTTPClient.PostForm(ctx, tokenURL, providerTrustedEndpoints(provider), form, map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, false, err
	}
	// 400 invalid_grant：令牌已吊销、过期或被重放。
	if response.StatusCode == 400 {
		var payload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(response.Body, &payload) == nil && payload.Error == "invalid_grant" {
			return nil, true, nil
		}
	}
	if !response.Successful() {
		return nil, false, errors.New("provider refresh failed: " + response.Status)
	}
	var payload struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err = json.Unmarshal(response.Body, &payload); err != nil || strings.TrimSpace(payload.AccessToken) == "" {
		return nil, false, errors.New("provider refresh response is invalid")
	}
	return &providerRefreshResult{
		AccessToken:  strings.TrimSpace(payload.AccessToken),
		RefreshToken: strings.TrimSpace(payload.RefreshToken),
	}, false, nil
}

func (s *Service) requestPortalHandoff(
	ctx context.Context,
	provider domainuser.IdentityProvider,
	handoffURL string,
	clientSecret string,
	accessToken string,
	coreTarget string,
) (string, error) {
	form := url.Values{}
	form.Set("client_id", provider.ClientID)
	form.Set("client_secret", clientSecret)
	form.Set("target", coreTarget)
	response, err := s.providerHTTPClient.PostForm(ctx, handoffURL, providerTrustedEndpoints(provider), form, map[string]string{
		"Accept":        "application/json",
		"Authorization": "Bearer " + accessToken,
	})
	if err != nil {
		return "", err
	}
	if !response.Successful() {
		return "", errors.New("portal handoff failed: " + response.Status)
	}
	var payload struct {
		URL string `json:"url"`
	}
	if err = json.Unmarshal(response.Body, &payload); err != nil || strings.TrimSpace(payload.URL) == "" {
		return "", errors.New("portal handoff response is invalid")
	}
	return strings.TrimSpace(payload.URL), nil
}

// portalHandoffEndpoint 由令牌端点推出同源的 Core 交接端点：…/oauth/token → …/oauth/portal-handoff。
func portalHandoffEndpoint(tokenURL string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(tokenURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || !strings.HasSuffix(parsed.Path, "/oauth/token") {
		return "", false
	}
	parsed.Path = strings.TrimSuffix(parsed.Path, "/oauth/token") + "/oauth/portal-handoff"
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return parsed.String(), true
}

// isTrustedPortalLink 只接受指向已配置用户中心同源、且不带凭据的链接，防止被引到其他站点。
func (s *Service) isTrustedPortalLink(link string) bool {
	parsed, err := url.Parse(link)
	if err != nil || parsed.User != nil || parsed.Host == "" {
		return false
	}
	center, err := url.Parse(s.cfg.Snapshot().BrandUserCenterURL)
	if err != nil || center.Host == "" {
		return false
	}
	if parsed.Scheme != center.Scheme || !strings.EqualFold(parsed.Host, center.Host) {
		return false
	}
	return parsed.Scheme == "https" || isLoopbackHost(parsed.Hostname())
}
