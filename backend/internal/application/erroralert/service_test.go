package erroralert

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	domainerrorlog "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/errorlog"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
)

type sentMessage struct {
	channel string
	subject string
	text    string
	digest  Digest
}

type senderStub struct {
	mu       sync.Mutex
	messages []sentMessage
	emailErr error
}

func (s *senderStub) SendEmail(_ context.Context, _ config.Config, _ []string, subject string, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, sentMessage{channel: "email", subject: subject, text: body})
	return s.emailErr
}

func (s *senderStub) PostWebhook(_ context.Context, _ config.Config, _ string, digest Digest, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, sentMessage{channel: "webhook", text: text, digest: digest})
	return nil
}

func (s *senderStub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time          { return c.now }
func (c *clock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func newTestService(t *testing.T, mutate func(cfg *config.Config)) (*Service, *senderStub, *clock) {
	t.Helper()
	cfg := config.Config{
		AppName:                   "Test Chat",
		PublicWebBaseURL:          "https://chat.example.com/",
		ErrorAlertEnabled:         true,
		ErrorAlertIntervalMinutes: 5,
		ErrorAlertThreshold:       1,
		ErrorAlertWebhookURL:      "https://hooks.example.com/alert",
	}
	if mutate != nil {
		mutate(&cfg)
	}
	service := NewService(config.NewRuntime(cfg), nil)
	stub := &senderStub{}
	service.sender = stub
	now := &clock{now: time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)}
	service.now = now.Now
	return service, stub, now
}

func errorLog(requestID string, status int, code string, route string, at time.Time) domainerrorlog.Log {
	return domainerrorlog.Log{
		RequestID:  requestID,
		Method:     "POST",
		Route:      route,
		StatusCode: status,
		ErrorCode:  code,
		Cause:      "upstream failed\nsecond line",
		CreatedAt:  at,
	}
}

func TestAlertSendsDigestOnFirstErrorThenCoolsDown(t *testing.T) {
	service, stub, now := newTestService(t, nil)
	ctx := context.Background()

	service.Observe(errorLog("req-1", 502, "upstream.unavailable", "/api/v1/chat", now.now))
	service.tick(ctx)
	if stub.count() != 1 {
		t.Fatalf("expected one alert right after the first error, got %d", stub.count())
	}
	first := stub.messages[0]
	if first.digest.Total != 1 || len(first.digest.Groups) != 1 {
		t.Fatalf("unexpected digest: %+v", first.digest)
	}
	if !strings.Contains(first.text, "错误 ID：req-1") || !strings.Contains(first.text, "原因：upstream failed\n") {
		t.Fatalf("alert text misses the sample: %q", first.text)
	}
	if strings.Contains(first.text, "second line") {
		t.Fatalf("alert text must keep only the first line of the cause: %q", first.text)
	}
	if !strings.Contains(first.text, "https://chat.example.com/admin/logs?tab=errors") {
		t.Fatalf("alert text misses the detail link: %q", first.text)
	}

	// Errors during the cool-down accumulate and go out together once it ends.
	now.Advance(time.Minute)
	service.Observe(errorLog("req-2", 500, "internal", "/api/v1/a", now.now))
	service.Observe(errorLog("req-3", 500, "internal", "/api/v1/a", now.now))
	service.Observe(errorLog("req-4", 502, "upstream.unavailable", "/api/v1/chat", now.now))
	service.tick(ctx)
	if stub.count() != 1 {
		t.Fatalf("expected no alert during the cool-down, got %d", stub.count())
	}
	now.Advance(4 * time.Minute)
	service.tick(ctx)
	if stub.count() != 2 {
		t.Fatalf("expected the accumulated alert after the cool-down, got %d", stub.count())
	}
	second := stub.messages[1].digest
	if second.Total != 3 || len(second.Groups) != 2 || second.Groups[0].Count != 2 || second.Groups[0].SampleRequestID != "req-3" {
		t.Fatalf("expected groups sorted by count with the latest sample, got %+v", second)
	}
}

func TestAlertBelowThresholdResetsAfterInterval(t *testing.T) {
	service, stub, now := newTestService(t, func(cfg *config.Config) { cfg.ErrorAlertThreshold = 3 })
	ctx := context.Background()

	service.Observe(errorLog("req-1", 500, "internal", "/a", now.now))
	service.Observe(errorLog("req-2", 500, "internal", "/a", now.now))
	service.tick(ctx)
	now.Advance(5 * time.Minute)
	service.tick(ctx)
	// The window expired below the threshold, so this error starts a new count.
	service.Observe(errorLog("req-3", 500, "internal", "/a", now.now))
	service.tick(ctx)
	if stub.count() != 0 {
		t.Fatalf("expected no alert below the threshold, got %d", stub.count())
	}
	service.Observe(errorLog("req-4", 500, "internal", "/a", now.now))
	service.Observe(errorLog("req-5", 500, "internal", "/a", now.now))
	service.tick(ctx)
	if stub.count() != 1 || stub.messages[0].digest.Total != 3 {
		t.Fatalf("expected one alert for three errors in the window, got %+v", stub.messages)
	}
}

func TestAlertIgnoresDisabledAndIgnoredCodes(t *testing.T) {
	service, stub, now := newTestService(t, func(cfg *config.Config) {
		cfg.ErrorAlertIgnoredErrorCodes = "chat.stream_interrupted， Upstream.Timeout"
	})
	service.Observe(errorLog("req-1", 200, "chat.stream_interrupted", "/a", now.now))
	service.Observe(errorLog("req-2", 504, "upstream.timeout", "/a", now.now))
	service.tick(context.Background())
	if stub.count() != 0 {
		t.Fatalf("ignored error codes must not alert, got %d", stub.count())
	}

	disabled, disabledStub, disabledNow := newTestService(t, func(cfg *config.Config) { cfg.ErrorAlertEnabled = false })
	disabled.Observe(errorLog("req-1", 500, "internal", "/a", disabledNow.now))
	disabled.tick(context.Background())
	if disabledStub.count() != 0 {
		t.Fatalf("disabled alerts must not send, got %d", disabledStub.count())
	}
}

func TestAlertSendsToEveryChannelAndReportsResults(t *testing.T) {
	service, stub, _ := newTestService(t, func(cfg *config.Config) {
		cfg.ErrorAlertEmailRecipients = "ops@example.com, oncall@example.com"
	})
	stub.emailErr = ErrSMTPNotConfigured
	results, err := service.SendTest(context.Background())
	if err != nil {
		t.Fatalf("SendTest: %v", err)
	}
	if len(results) != 2 || results[0].Channel != "email" || results[0].OK || results[1].Channel != "webhook" || !results[1].OK {
		t.Fatalf("unexpected results: %+v", results)
	}
	if !strings.Contains(stub.messages[0].subject, "测试") {
		t.Fatalf("expected a test subject, got %q", stub.messages[0].subject)
	}

	none, _, _ := newTestService(t, func(cfg *config.Config) { cfg.ErrorAlertWebhookURL = "" })
	if _, err := none.SendTest(context.Background()); err != ErrNoChannel {
		t.Fatalf("expected ErrNoChannel, got %v", err)
	}
}

func TestAlertGroupLimitCountsOverflow(t *testing.T) {
	service, stub, now := newTestService(t, nil)
	for i := 0; i < maxGroups+5; i++ {
		service.Observe(errorLog("req", 500, "internal", "/route/"+strings.Repeat("x", i), now.now))
	}
	service.tick(context.Background())
	digest := stub.messages[0].digest
	if digest.Total != maxGroups+5 || len(digest.Groups) != maxListedGroups || digest.HiddenGroups != maxGroups-maxListedGroups+1 {
		t.Fatalf("unexpected overflow digest: total=%d groups=%d hidden=%d", digest.Total, len(digest.Groups), digest.HiddenGroups)
	}
}

func TestWebhookPayloadMatchesPlatform(t *testing.T) {
	digest := Digest{AppName: "Chat", Total: 2}
	cases := []struct {
		rawURL string
		check  func(t *testing.T, payload map[string]any)
	}{
		{"https://open.feishu.cn/open-apis/bot/v2/hook/abc", func(t *testing.T, payload map[string]any) {
			if payload["msg_type"] != "text" || payload["content"].(map[string]string)["text"] != "hello" {
				t.Fatalf("feishu payload: %+v", payload)
			}
		}},
		{"https://oapi.dingtalk.com/robot/send?access_token=x", func(t *testing.T, payload map[string]any) {
			if payload["msgtype"] != "text" || payload["text"].(map[string]string)["content"] != "hello" {
				t.Fatalf("dingtalk payload: %+v", payload)
			}
		}},
		{"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=x", func(t *testing.T, payload map[string]any) {
			if payload["msgtype"] != "text" {
				t.Fatalf("wecom payload: %+v", payload)
			}
		}},
		{"https://api.telegram.org/bot123:abc/sendMessage?chat_id=-1001", func(t *testing.T, payload map[string]any) {
			if payload["chat_id"] != "-1001" || payload["text"] != "hello" {
				t.Fatalf("telegram payload: %+v", payload)
			}
		}},
		{"https://hooks.slack.com/services/x", func(t *testing.T, payload map[string]any) {
			if payload["text"] != "hello" {
				t.Fatalf("slack payload: %+v", payload)
			}
		}},
		{"https://discord.com/api/webhooks/x", func(t *testing.T, payload map[string]any) {
			if payload["content"] != "hello" {
				t.Fatalf("discord payload: %+v", payload)
			}
		}},
		{"https://example.com/hook", func(t *testing.T, payload map[string]any) {
			if payload["event"] != "error_alert" || payload["total"] != 2 || payload["text"] != "hello" {
				t.Fatalf("generic payload: %+v", payload)
			}
		}},
	}
	for _, tc := range cases {
		target, _ := url.Parse(tc.rawURL)
		payload, _ := webhookPayload(target, digest, "hello")
		tc.check(t, payload.(map[string]any))
	}
}

func TestPostWebhookReportsPlatformErrorsWithoutLeakingURL(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &received)
		if r.URL.Query().Get("fail") == "1" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"bad token"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	err := defaultSender{}.PostWebhook(context.Background(), config.Config{}, server.URL+"/hook?secret=s3cr3t", Digest{AppName: "Chat", Total: 1}, "hello")
	if err != nil {
		t.Fatalf("PostWebhook: %v", err)
	}
	if received["text"] != "hello" || received["event"] != "error_alert" {
		t.Fatalf("unexpected generic payload: %+v", received)
	}

	err = defaultSender{}.PostWebhook(context.Background(), config.Config{}, server.URL+"/hook?fail=1&secret=s3cr3t", Digest{}, "hello")
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("expected an HTTP 403 error without the URL, got %v", err)
	}

	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL + "/hook?secret=s3cr3t"
	closed.Close()
	err = defaultSender{}.PostWebhook(context.Background(), config.Config{}, closedURL, Digest{}, "hello")
	if err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("expected a connection error without the URL, got %v", err)
	}
}

func TestCheckCodeFieldRejectsBusinessErrors(t *testing.T) {
	check := checkCodeField("code", "msg")
	if err := check([]byte(`{"code":0,"msg":"success"}`)); err != nil {
		t.Fatalf("code 0 must pass: %v", err)
	}
	if err := check([]byte(`{"code":19021,"msg":"sign match fail"}`)); err == nil || !strings.Contains(err.Error(), "sign match fail") {
		t.Fatalf("expected the platform error, got %v", err)
	}
}

func TestBuildEmailEncodesSubjectAndUsesCRLF(t *testing.T) {
	message := string(buildEmail("Chat <noreply@example.com>", []string{"ops@example.com"}, "[Chat] 错误告警：1 个错误", "line1\nline2"))
	if !strings.Contains(message, "Subject: =?utf-8?q?") || !strings.Contains(message, "\r\n\r\nline1\r\nline2") {
		t.Fatalf("unexpected email: %q", message)
	}
}

func TestAlertWindowStartsWhenTheErrorIsObserved(t *testing.T) {
	service, stub, now := newTestService(t, func(cfg *config.Config) { cfg.ErrorAlertThreshold = 2 })
	// A long stream that started ten minutes ago fails now; its request time must not expire the window.
	service.Observe(errorLog("req-1", 200, "chat.stream_failed", "/a", now.now.Add(-10*time.Minute)))
	service.tick(context.Background())
	now.Advance(20 * time.Second)
	service.Observe(errorLog("req-2", 200, "chat.stream_failed", "/a", now.now.Add(-10*time.Minute)))
	service.tick(context.Background())
	if stub.count() != 1 || stub.messages[0].digest.Total != 2 {
		t.Fatalf("expected both long-running failures in one alert, got %+v", stub.messages)
	}
}

func TestWeComPayloadFitsTheByteLimit(t *testing.T) {
	target, _ := url.Parse("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=x")
	payload, _ := webhookPayload(target, Digest{}, strings.Repeat("错误", 2000))
	content := payload.(map[string]any)["text"].(map[string]string)["content"]
	if len(content) > maxWeComTextBytes || !utf8.ValidString(content) {
		t.Fatalf("WeCom content must be valid UTF-8 within %d bytes, got %d", maxWeComTextBytes, len(content))
	}
}

func TestSendEmailGivesUpOnAStalledServer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		time.Sleep(5 * time.Second) // accept but never greet
	}()
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	portNumber, _ := strconv.Atoi(port)
	cfg := config.Config{SMTPHost: host, SMTPPort: portNumber, SMTPFrom: "alerts@example.com"}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	err = defaultSender{}.SendEmail(ctx, cfg, []string{"ops@example.com"}, "subject", "body")
	if err == nil || time.Since(started) > 3*time.Second {
		t.Fatalf("expected a timeout soon after the context deadline, got %v after %s", err, time.Since(started))
	}
}
