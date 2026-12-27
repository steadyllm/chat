package admin

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// OpsLogHandler 用独立的服务间凭据（OPS_LOG_TOKEN）只读开放错误日志，供用户中心后台查询与告警。
// 它不建立用户会话、不授予管理员角色，也不接受普通访问令牌；计费集成令牌同样不能使用这里的接口。
type OpsLogHandler struct {
	handler   *Handler
	tokenHash [sha256.Size]byte
}

// NewOpsLogHandler 在 token 为空时返回 nil（不注册路由）。配置的凭据必须是 32 字节随机数的 64 位十六进制表示。
func NewOpsLogHandler(handler *Handler, token string) (*OpsLogHandler, error) {
	if token == "" {
		return nil, nil
	}
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != 32 || handler == nil {
		return nil, errors.New("OPS_LOG_TOKEN must be 64 hex characters and the admin handler must be configured")
	}
	return &OpsLogHandler{handler: handler, tokenHash: sha256.Sum256([]byte(token))}, nil
}

func (h *OpsLogHandler) authorize(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	headers := c.Request.Header.Values("Authorization")
	if len(headers) != 1 || !strings.HasPrefix(headers[0], "Bearer ") {
		response.ErrorFrom(c, http.StatusUnauthorized, errOpsUnauthorized)
		c.Abort()
		return
	}
	candidate := sha256.Sum256([]byte(strings.TrimPrefix(headers[0], "Bearer ")))
	if subtle.ConstantTimeCompare(candidate[:], h.tokenHash[:]) != 1 {
		response.ErrorFrom(c, http.StatusUnauthorized, errOpsUnauthorized)
		c.Abort()
		return
	}
	c.Next()
}

// RegisterRoutes 注册运维只读路由；h 为 nil 时不注册。
func (h *OpsLogHandler) RegisterRoutes(group *gin.RouterGroup) {
	if h == nil {
		return
	}
	group.Use(h.authorize)
	group.GET("/error-logs", h.ListErrorLogs)
}

// ListErrorLogs godoc
// @Summary 运维凭据查询错误日志
// @Description 供用户中心后台使用 OPS_LOG_TOKEN 只读查询失败请求；筛选参数与返回字段同管理员错误日志接口。传 after_id 时只返回 ID 更大的记录并按 ID 升序排列（忽略 sort），用于增量轮询；不要用时间做游标，created_at 是请求开始时间。
// @Tags ops
// @Produce json
// @Security BearerAuth
// @Param page query int false "页码（从 1 开始，默认 1）"
// @Param page_size query int false "每页数量（1-1000，默认 20）"
// @Param after_id query int false "增量游标：只返回 ID 大于该值的记录，按 ID 升序；0 表示从头开始"
// @Param request_id query string false "错误 ID（请求 ID），精确匹配"
// @Param query query string false "搜索关键词：错误 ID / 追踪 ID 精确匹配，路由、路径、错误码、原因模糊匹配"
// @Param error_code query string false "对外错误码"
// @Param status_class query string false "状态分类" Enums(5xx, stream)
// @Param user_id query int false "用户ID"
// @Param created_from query string false "创建时间起点(RFC3339)"
// @Param created_to query string false "创建时间终点(RFC3339)"
// @Param sort query string false "排序方式；id_desc 配合 page_size=1 可取得当前最新 ID 作为初始游标" Enums(created_desc, created_asc, id_desc)
// @Success 200 {object} ErrorLogListResponseDoc
// @Failure 400 {object} ErrorDoc
// @Failure 401 {object} ErrorDoc
// @Failure 500 {object} ErrorDoc
// @Router /ops/error-logs [get]
// ListErrorLogs 以运维凭据查询错误日志。
func (h *OpsLogHandler) ListErrorLogs(c *gin.Context) {
	var afterID *uint
	if raw, present := c.GetQuery("after_id"); present {
		parsed, err := strconv.ParseUint(raw, 10, strconv.IntSize)
		if err != nil {
			response.InvalidQueryParam(c, "after_id")
			return
		}
		value := uint(parsed)
		afterID = &value
	}
	h.handler.listErrorLogs(c, afterID)
}
