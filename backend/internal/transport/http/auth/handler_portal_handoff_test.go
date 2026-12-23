package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appauth "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/auth"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/response"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/transport/http/middleware"

	"github.com/gin-gonic/gin"
)

func portalHandoffRequest(t *testing.T, userID uint, body string) (*httptest.ResponseRecorder, response.Envelope) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	// Portal handoff turned off: every valid request falls back without touching storage or Core.
	service := appauth.NewServiceWithRuntime(config.NewRuntime(config.Config{}), nil, nil, nil)
	handler := NewHandler(service)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodPost, "/api/v1/me/portal-handoff", strings.NewReader(body))
	context.Request.Header.Set("Content-Type", "application/json")
	if userID != 0 {
		context.Set(middleware.ContextKeyUserID, userID)
	}
	handler.CreatePortalHandoff(context)
	var payload response.Envelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v (%s)", err, recorder.Body.String())
	}
	return recorder, payload
}

func TestCreatePortalHandoffRequiresALoggedInUser(t *testing.T) {
	recorder, payload := portalHandoffRequest(t, 0, `{"target":"subscription"}`)
	if recorder.Code != http.StatusUnauthorized || payload.ErrorCode != "auth.unauthorized" {
		t.Fatalf("status = %d, code = %q", recorder.Code, payload.ErrorCode)
	}
}

func TestCreatePortalHandoffRejectsUnknownTargets(t *testing.T) {
	for _, body := range []string{`{}`, `{"target":"admin"}`, `{"target":"https://evil.example.com"}`, `not json`} {
		recorder, payload := portalHandoffRequest(t, 42, body)
		if recorder.Code != http.StatusBadRequest || payload.ErrorCode != "auth.portal_handoff_target_invalid" {
			t.Fatalf("%s: status = %d, code = %q", body, recorder.Code, payload.ErrorCode)
		}
	}
}

func TestCreatePortalHandoffFallsBackWhenDisabled(t *testing.T) {
	recorder, payload := portalHandoffRequest(t, 42, `{"target":"user_center"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected no-store")
	}
	data, _ := json.Marshal(payload.Data)
	if string(data) != `{"fallback":true,"reason":"disabled","url":""}` {
		t.Fatalf("unexpected data %s", data)
	}
}
