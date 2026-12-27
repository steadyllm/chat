package erroralert

import (
	"context"
	"fmt"
	"net/mail"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	domainerrorlog "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/errorlog"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
	"go.uber.org/zap"
)

const (
	// tickInterval 决定告警的最快响应速度：周期内首个达到阈值的错误最多延迟这么久发出。
	tickInterval = 10 * time.Second
	// maxGroups 限制单个周期内保留的错误分类数，超出部分只计数，避免异常流量撑大内存。
	maxGroups = 200
	// maxListedGroups 是一条告警里列出的分类数。
	maxListedGroups = 10
	maxCauseRunes   = 300
	sendTimeout     = 30 * time.Second
)

// displayZone 是告警里显示时间用的时区（北京时间，无夏令时）。
var displayZone = time.FixedZone("UTC+8", 8*60*60)

type groupKey struct {
	StatusCode int
	ErrorCode  string
	Method     string
	Route      string
}

type group struct {
	groupKey
	Count           int
	LastAt          time.Time
	SampleRequestID string
	SampleCause     string
}

// Digest 是一次告警的内容。
type Digest struct {
	AppName      string
	From         time.Time
	To           time.Time
	Total        int
	Groups       []group
	HiddenGroups int
	DetailURL    string
	Test         bool
}

// ChannelResult 是一次发送在单个渠道上的结果。
type ChannelResult struct {
	Channel string
	OK      bool
	Error   string
}

type sender interface {
	SendEmail(ctx context.Context, cfg config.Config, recipients []string, subject string, body string) error
	PostWebhook(ctx context.Context, cfg config.Config, rawURL string, digest Digest, text string) error
}

// Service 统计错误日志并按配置发送告警。
type Service struct {
	runtime *config.Runtime
	logger  *zap.Logger
	sender  sender
	now     func() time.Time

	mu          sync.Mutex
	windowStart time.Time
	total       int
	groups      map[groupKey]*group
	overflow    int
	lastSentAt  time.Time
}

// NewService 创建告警服务。
func NewService(runtime *config.Runtime, logger *zap.Logger) *Service {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Service{
		runtime: runtime,
		logger:  logger,
		sender:  defaultSender{},
		now:     time.Now,
		groups:  make(map[groupKey]*group),
	}
}

// Observe 记录一条错误日志。它只做内存计数，可以在请求路径上同步调用。
func (s *Service) Observe(item domainerrorlog.Log) {
	if s == nil {
		return
	}
	cfg := s.runtime.Snapshot()
	if !cfg.ErrorAlertEnabled || isIgnored(cfg.ErrorAlertIgnoredErrorCodes, item.ErrorCode) {
		return
	}
	occurredAt := item.CreatedAt
	if occurredAt.IsZero() {
		occurredAt = s.now()
	}
	key := groupKey{StatusCode: item.StatusCode, ErrorCode: item.ErrorCode, Method: item.Method, Route: item.Route}
	if key.Route == "" {
		key.Route = item.Path
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// 窗口从观察到错误的时刻起算：CreatedAt 是请求开始时间，长请求失败时可能早于一个周期。
	if s.total == 0 {
		s.windowStart = s.now()
	}
	s.total++
	current, ok := s.groups[key]
	if !ok {
		if len(s.groups) >= maxGroups {
			s.overflow++
			return
		}
		current = &group{groupKey: key}
		s.groups[key] = current
	}
	current.Count++
	current.LastAt = occurredAt
	current.SampleRequestID = item.RequestID
	current.SampleCause = truncateRunes(firstLine(item.Cause), maxCauseRunes)
}

// Run 周期性检查是否需要发送告警，直到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx)
		}
	}
}

// tick 决定是否发出当前累积的告警：
//   - 周期内错误数达到阈值，且距上次告警已满一个周期，立即发送并清空；
//   - 达到阈值但仍在冷却中，继续累积，冷却结束后一并发送；
//   - 未达阈值且累积已满一个周期，丢弃重新计数。
func (s *Service) tick(ctx context.Context) {
	cfg := s.runtime.Snapshot()
	now := s.now()
	interval := alertInterval(cfg)

	s.mu.Lock()
	if !cfg.ErrorAlertEnabled {
		s.resetLocked()
		s.mu.Unlock()
		return
	}
	if s.total == 0 {
		s.mu.Unlock()
		return
	}
	if s.total < alertThreshold(cfg) {
		if now.Sub(s.windowStart) >= interval {
			s.resetLocked()
		}
		s.mu.Unlock()
		return
	}
	if !s.lastSentAt.IsZero() && now.Sub(s.lastSentAt) < interval {
		s.mu.Unlock()
		return
	}
	digest := s.digestLocked(cfg, now)
	s.resetLocked()
	s.lastSentAt = now
	s.mu.Unlock()

	sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	results, err := s.send(sendCtx, cfg, digest)
	if err != nil {
		s.logger.Warn("error_alert_not_sent", zap.Int("errors", digest.Total), zap.Error(err))
		return
	}
	for _, result := range results {
		if result.OK {
			s.logger.Info("error_alert_sent", zap.String("channel", result.Channel), zap.Int("errors", digest.Total))
		} else {
			s.logger.Warn("error_alert_send_failed", zap.String("channel", result.Channel), zap.Int("errors", digest.Total), zap.String("error", result.Error))
		}
	}
}

// SendTest 用当前配置向每个渠道发一条测试告警，不影响正在累积的统计。
func (s *Service) SendTest(ctx context.Context) ([]ChannelResult, error) {
	cfg := s.runtime.Snapshot()
	now := s.now()
	digest := Digest{
		AppName:   appName(cfg),
		From:      now,
		To:        now,
		DetailURL: detailURL(cfg),
		Test:      true,
	}
	sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	return s.send(sendCtx, cfg, digest)
}

func (s *Service) send(ctx context.Context, cfg config.Config, digest Digest) ([]ChannelResult, error) {
	recipients := splitList(cfg.ErrorAlertEmailRecipients)
	webhookURL := strings.TrimSpace(cfg.ErrorAlertWebhookURL)
	if len(recipients) == 0 && webhookURL == "" {
		return nil, ErrNoChannel
	}
	subject := Subject(digest)
	text := Text(digest)
	results := make([]ChannelResult, 0, 2)
	if len(recipients) > 0 {
		results = append(results, channelResult("email", s.sender.SendEmail(ctx, cfg, recipients, subject, text)))
	}
	if webhookURL != "" {
		results = append(results, channelResult("webhook", s.sender.PostWebhook(ctx, cfg, webhookURL, digest, subject+"\n"+text)))
	}
	return results, nil
}

func channelResult(channel string, err error) ChannelResult {
	if err != nil {
		return ChannelResult{Channel: channel, Error: err.Error()}
	}
	return ChannelResult{Channel: channel, OK: true}
}

func (s *Service) digestLocked(cfg config.Config, now time.Time) Digest {
	groups := make([]group, 0, len(s.groups))
	for _, item := range s.groups {
		groups = append(groups, *item)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		return groups[i].LastAt.After(groups[j].LastAt)
	})
	hidden := 0
	if len(groups) > maxListedGroups {
		hidden = len(groups) - maxListedGroups
		groups = groups[:maxListedGroups]
	}
	if s.overflow > 0 {
		hidden++
	}
	return Digest{
		AppName:      appName(cfg),
		From:         s.windowStart,
		To:           now,
		Total:        s.total,
		Groups:       groups,
		HiddenGroups: hidden,
		DetailURL:    detailURL(cfg),
	}
}

func (s *Service) resetLocked() {
	s.total = 0
	s.overflow = 0
	s.windowStart = time.Time{}
	clear(s.groups)
}

// Subject 返回告警标题。
func Subject(digest Digest) string {
	if digest.Test {
		return fmt.Sprintf("[%s] 错误告警测试", digest.AppName)
	}
	return fmt.Sprintf("[%s] 错误告警：%d 个错误", digest.AppName, digest.Total)
}

// Text 返回告警正文（纯文本）。
func Text(digest Digest) string {
	var b strings.Builder
	if digest.Test {
		b.WriteString("这是一条测试告警。收到它说明告警渠道配置正确，之后错误日志达到阈值时会发到这里。\n")
		if digest.DetailURL != "" {
			fmt.Fprintf(&b, "\n错误日志：%s\n", digest.DetailURL)
		}
		return b.String()
	}
	fmt.Fprintf(&b, "%s 至 %s（北京时间）共 %d 个错误：\n",
		digest.From.In(displayZone).Format("01-02 15:04:05"),
		digest.To.In(displayZone).Format("15:04:05"),
		digest.Total,
	)
	for index, item := range digest.Groups {
		code := item.ErrorCode
		if code == "" {
			code = "-"
		}
		fmt.Fprintf(&b, "\n%d. ×%d  %d %s  %s %s\n", index+1, item.Count, item.StatusCode, code, item.Method, item.Route)
		if item.SampleCause != "" {
			fmt.Fprintf(&b, "   原因：%s\n", item.SampleCause)
		}
		if item.SampleRequestID != "" {
			fmt.Fprintf(&b, "   错误 ID：%s\n", item.SampleRequestID)
		}
	}
	if digest.HiddenGroups > 0 {
		fmt.Fprintf(&b, "\n另有 %d 类错误未列出。\n", digest.HiddenGroups)
	}
	if digest.DetailURL != "" {
		fmt.Fprintf(&b, "\n查看详情：%s\n", digest.DetailURL)
	}
	return b.String()
}

func alertInterval(cfg config.Config) time.Duration {
	minutes := cfg.ErrorAlertIntervalMinutes
	if minutes <= 0 {
		minutes = 5
	}
	return time.Duration(minutes) * time.Minute
}

func alertThreshold(cfg config.Config) int {
	if cfg.ErrorAlertThreshold <= 0 {
		return 1
	}
	return cfg.ErrorAlertThreshold
}

func appName(cfg config.Config) string {
	if name := strings.TrimSpace(cfg.AppName); name != "" {
		return name
	}
	return "Chat"
}

func detailURL(cfg config.Config) string {
	base := strings.TrimRight(strings.TrimSpace(cfg.PublicWebBaseURL), "/")
	if base == "" {
		return ""
	}
	return base + "/admin/logs?tab=errors"
}

func isIgnored(ignored string, errorCode string) bool {
	errorCode = strings.TrimSpace(errorCode)
	if errorCode == "" || strings.TrimSpace(ignored) == "" {
		return false
	}
	for _, item := range splitList(ignored) {
		if strings.EqualFold(item, errorCode) {
			return true
		}
	}
	return false
}

func splitList(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
}

func parseRecipients(value []string) ([]string, error) {
	recipients := make([]string, 0, len(value))
	for _, item := range value {
		address, err := mail.ParseAddress(item)
		if err != nil {
			return nil, fmt.Errorf("invalid recipient %q", item)
		}
		recipients = append(recipients, address.Address)
	}
	return recipients, nil
}

func firstLine(value string) string {
	value = strings.TrimSpace(value)
	if index := strings.IndexAny(value, "\r\n"); index >= 0 {
		return strings.TrimSpace(value[:index])
	}
	return value
}

func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit]) + "…"
}
