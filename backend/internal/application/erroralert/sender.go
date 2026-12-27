package erroralert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/pkg/smtpmail"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/security"
)

const (
	webhookTimeout = 10 * time.Second
	emailTimeout   = 20 * time.Second
	// maxWeComTextBytes 留出余量，企业微信文本消息上限为 2048 字节。
	maxWeComTextBytes   = 2000
	maxWebhookRespBytes = 64 << 10
	maxWebhookTextRunes = 3500
)

type defaultSender struct{}

// SendEmail 复用登录设置里的 SMTP 配置发送纯文本告警邮件。
func (defaultSender) SendEmail(ctx context.Context, cfg config.Config, recipients []string, subject string, body string) error {
	host := strings.TrimSpace(cfg.SMTPHost)
	from := strings.TrimSpace(cfg.SMTPFrom)
	if from == "" {
		from = strings.TrimSpace(cfg.SMTPUsername)
	}
	if host == "" || from == "" || cfg.SMTPPort <= 0 {
		return ErrSMTPNotConfigured
	}
	parsedFrom, err := mail.ParseAddress(from)
	if err != nil {
		return fmt.Errorf("invalid SMTP sender: %w", err)
	}
	to, err := parseRecipients(recipients)
	if err != nil {
		return err
	}
	var auth smtp.Auth
	username := strings.TrimSpace(cfg.SMTPUsername)
	password := strings.TrimSpace(cfg.SMTPPassword)
	if username != "" || password != "" {
		auth = smtp.PlainAuth("", username, password, host)
	}
	deadline := time.Now().Add(emailTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	return smtpmail.Send(smtpmail.Connection{
		Addr:     net.JoinHostPort(host, fmt.Sprintf("%d", cfg.SMTPPort)),
		Host:     host,
		Port:     cfg.SMTPPort,
		Auth:     auth,
		From:     parsedFrom.Address,
		To:       to,
		Timeout:  webhookTimeout,
		Deadline: deadline,
	}, buildEmail(parsedFrom.String(), to, subject, body))
}

func buildEmail(from string, to []string, subject string, body string) []byte {
	headers := []string{
		"From: " + from,
		"To: " + strings.Join(to, ", "),
		"Subject: " + mime.QEncoding.Encode("utf-8", subject),
		"Date: " + time.Now().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: 8bit",
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
	return []byte(strings.Join(headers, "\r\n") + "\r\n\r\n" + normalized)
}

// PostWebhook 按 Webhook 地址识别平台并发送对应格式的消息。
func (defaultSender) PostWebhook(ctx context.Context, cfg config.Config, rawURL string, digest Digest, text string) error {
	target, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return errors.New("invalid webhook URL")
	}
	payload, check := webhookPayload(target, digest, truncateRunes(text, maxWebhookTextRunes))
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid webhook URL")
	}
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	// Webhook 地址由管理员配置但指向第三方平台，按全局 SSRF 策略出站，不跟随重定向。
	client := security.NewOutboundHTTPClient(cfg.TrustedOutboundPolicy(), webhookTimeout)
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	response, err := client.Do(request)
	if err != nil {
		// url.Error 会带上完整地址，而 Webhook 地址本身就是凭据，只保留底层原因。
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return fmt.Errorf("webhook request failed: %w", urlErr.Err)
		}
		return fmt.Errorf("webhook request failed: %w", err)
	}
	defer response.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(response.Body, maxWebhookRespBytes))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d: %s", response.StatusCode, truncateRunes(strings.TrimSpace(string(respBody)), 200))
	}
	if check != nil {
		return check(respBody)
	}
	return nil
}

type responseCheck func(body []byte) error

// webhookPayload 按主机名识别飞书、钉钉、企业微信、Telegram、Slack、Discord，其余地址发送通用 JSON。
func webhookPayload(target *url.URL, digest Digest, text string) (any, responseCheck) {
	host := strings.ToLower(target.Hostname())
	switch {
	case host == "open.feishu.cn" || host == "open.larksuite.com":
		return map[string]any{"msg_type": "text", "content": map[string]string{"text": text}}, checkCodeField("code", "msg")
	case host == "oapi.dingtalk.com":
		return map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}, checkCodeField("errcode", "errmsg")
	case host == "qyapi.weixin.qq.com":
		return map[string]any{"msgtype": "text", "text": map[string]string{"content": truncateBytes(text, maxWeComTextBytes)}}, checkCodeField("errcode", "errmsg")
	case host == "api.telegram.org":
		payload := map[string]any{"text": text, "disable_web_page_preview": true}
		if chatID := target.Query().Get("chat_id"); chatID != "" {
			payload["chat_id"] = chatID
		}
		return payload, nil
	case host == "hooks.slack.com":
		return map[string]any{"text": text}, nil
	case host == "discord.com" || host == "discordapp.com":
		return map[string]any{"content": truncateRunes(text, 1900)}, nil
	default:
		return genericPayload(digest, text), nil
	}
}

type genericGroup struct {
	Count           int    `json:"count"`
	StatusCode      int    `json:"statusCode"`
	ErrorCode       string `json:"errorCode"`
	Method          string `json:"method"`
	Route           string `json:"route"`
	SampleRequestID string `json:"sampleRequestID"`
	SampleCause     string `json:"sampleCause"`
}

func genericPayload(digest Digest, text string) map[string]any {
	groups := make([]genericGroup, 0, len(digest.Groups))
	for _, item := range digest.Groups {
		groups = append(groups, genericGroup{
			Count:           item.Count,
			StatusCode:      item.StatusCode,
			ErrorCode:       item.ErrorCode,
			Method:          item.Method,
			Route:           item.Route,
			SampleRequestID: item.SampleRequestID,
			SampleCause:     item.SampleCause,
		})
	}
	return map[string]any{
		"event":        "error_alert",
		"test":         digest.Test,
		"app":          digest.AppName,
		"title":        Subject(digest),
		"text":         text,
		"total":        digest.Total,
		"from":         digest.From.UTC().Format(time.RFC3339),
		"to":           digest.To.UTC().Format(time.RFC3339),
		"groups":       groups,
		"hiddenGroups": digest.HiddenGroups,
		"detailURL":    digest.DetailURL,
	}
}

// checkCodeField 处理以 HTTP 200 返回业务错误码的平台（飞书、钉钉、企业微信）。
func checkCodeField(codeField string, messageField string) responseCheck {
	return func(body []byte) error {
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			return nil
		}
		code, ok := decoded[codeField].(float64)
		if !ok || code == 0 {
			return nil
		}
		message, _ := decoded[messageField].(string)
		return fmt.Errorf("webhook rejected the message: %s=%v %s", codeField, code, truncateRunes(message, 200))
	}
}

// truncateBytes 按 UTF-8 字节数截断，不切开多字节字符。
func truncateBytes(value string, limit int) string {
	const ellipsis = "…"
	if len(value) <= limit {
		return value
	}
	cut := limit - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + ellipsis
}
