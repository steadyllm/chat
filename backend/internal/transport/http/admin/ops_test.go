package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appadmin "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/admin"
	apperrorlog "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/errorlog"
	domainerrorlog "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/errorlog"
	domainuser "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/user"
	"github.com/gin-gonic/gin"
)

const testOpsLogToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type opsErrorLogServiceFake struct {
	filters []apperrorlog.ListFilter
}

func (s *opsErrorLogServiceFake) List(_ context.Context, _ int, _ int, filter apperrorlog.ListFilter) ([]domainerrorlog.Log, int64, error) {
	s.filters = append(s.filters, filter)
	return []domainerrorlog.Log{{ID: 7, RequestID: "req-7", UserID: 2, Route: "/api/v1/settings", StatusCode: 500, ErrorCode: "internal.error", Cause: "boom"}}, 1, nil
}

func newOpsTestRouter(t *testing.T) (*gin.Engine, *opsErrorLogServiceFake) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	users := &handlerUserServiceFake{users: map[uint]domainuser.User{2: {ID: 2, Username: "alice", Role: domainuser.RoleUser}}}
	service := appadmin.NewService(users, handlerAuditServiceFake{})
	logs := &opsErrorLogServiceFake{}
	service.SetErrorLogService(logs)
	ops, err := NewOpsLogHandler(NewHandler(service), testOpsLogToken)
	if err != nil {
		t.Fatalf("new ops handler: %v", err)
	}
	router := gin.New()
	ops.RegisterRoutes(router.Group("/api/v1/ops"))
	return router, logs
}

func TestNewOpsLogHandlerIsDisabledWithoutTokenAndRejectsWeakTokens(t *testing.T) {
	handler := NewHandler(appadmin.NewService(&handlerUserServiceFake{}, handlerAuditServiceFake{}))
	if ops, err := NewOpsLogHandler(handler, ""); ops != nil || err != nil {
		t.Fatalf("empty token must disable the routes, got %v %v", ops, err)
	}
	for _, token := range []string{"short", strings.Repeat("z", 64), testOpsLogToken[:62]} {
		if _, err := NewOpsLogHandler(handler, token); err == nil {
			t.Fatalf("token %q must be rejected", token)
		}
	}
	var nilOps *OpsLogHandler
	router := gin.New()
	nilOps.RegisterRoutes(router.Group("/api/v1/ops"))
	if len(router.Routes()) != 0 {
		t.Fatalf("a nil handler must register no routes")
	}
}

func TestOpsErrorLogsRequireTheDedicatedToken(t *testing.T) {
	router, logs := newOpsTestRouter(t)
	for name, headers := range map[string][]string{
		"missing":          nil,
		"wrong token":      {"Bearer " + strings.Repeat("a", 64)},
		"not bearer":       {"Basic " + testOpsLogToken},
		"two headers":      {"Bearer " + testOpsLogToken, "Bearer " + testOpsLogToken},
		"bare token":       {testOpsLogToken},
		"lowercase bearer": {"bearer " + testOpsLogToken},
	} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/ops/error-logs", nil)
		for _, value := range headers {
			request.Header.Add("Authorization", value)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized || !strings.Contains(recorder.Body.String(), "ops.unauthorized") {
			t.Fatalf("%s: expected 401 ops.unauthorized, got %d %s", name, recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected Cache-Control no-store", name)
		}
	}
	if len(logs.filters) != 0 {
		t.Fatalf("unauthorized requests must not reach the service")
	}
	// Only GET is exposed: writes on the same path are not routed.
	request := httptest.NewRequest(http.MethodPost, "/api/v1/ops/error-logs", nil)
	request.Header.Set("Authorization", "Bearer "+testOpsLogToken)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound && recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST must not be routed, got %d", recorder.Code)
	}
}

func TestOpsErrorLogsPassAfterIDAndFilters(t *testing.T) {
	router, logs := newOpsTestRouter(t)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/ops/error-logs?after_id=6&page_size=100&status_class=5xx&error_code=internal.error&sort=id_desc", nil)
	request.Header.Set("Authorization", "Bearer "+testOpsLogToken)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control no-store")
	}
	if len(logs.filters) != 1 {
		t.Fatalf("expected one list call, got %d", len(logs.filters))
	}
	filter := logs.filters[0]
	if filter.AfterID == nil || *filter.AfterID != 6 || filter.StatusClass != "5xx" || filter.ErrorCode != "internal.error" || filter.Sort != "id_desc" {
		t.Fatalf("unexpected filter %+v", filter)
	}
	var body struct {
		Data struct {
			Count   int64              `json:"count"`
			Results []ErrorLogResponse `json:"results"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v body=%s", err, recorder.Body.String())
	}
	if len(body.Data.Results) != 1 || body.Data.Results[0].ID != 7 || body.Data.Results[0].UserUsername != "alice" {
		t.Fatalf("unexpected body %s", recorder.Body.String())
	}
}

func TestOpsErrorLogsRejectInvalidAfterID(t *testing.T) {
	router, logs := newOpsTestRouter(t)
	for _, value := range []string{"-1", "abc", ""} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/ops/error-logs?after_id="+value, nil)
		request.Header.Set("Authorization", "Bearer "+testOpsLogToken)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("after_id=%s: expected 400, got %d", value, recorder.Code)
		}
	}
	if len(logs.filters) != 0 {
		t.Fatalf("invalid cursors must not reach the service")
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/ops/error-logs?after_id=0", nil)
	request.Header.Set("Authorization", "Bearer "+testOpsLogToken)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || len(logs.filters) != 1 || logs.filters[0].AfterID == nil || *logs.filters[0].AfterID != 0 {
		t.Fatalf("after_id=0 must start an incremental read from the beginning, got %d %+v", recorder.Code, logs.filters)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/v1/ops/error-logs", nil)
	request.Header.Set("Authorization", "Bearer "+testOpsLogToken)
	router.ServeHTTP(httptest.NewRecorder(), request)
	if len(logs.filters) != 2 || logs.filters[1].AfterID != nil {
		t.Fatalf("without after_id the list must not be incremental, got %+v", logs.filters)
	}
}
