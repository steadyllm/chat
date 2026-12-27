package repository

import (
	"context"
	"time"

	domainerrorlog "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/errorlog"
)

// ErrorLogListFilter 描述错误日志列表查询条件。RequestID 精确匹配，Query 模糊匹配路由、错误码与原因。
type ErrorLogListFilter struct {
	RequestID   string
	Query       string
	ErrorCode   string
	StatusClass string
	UserID      uint
	CreatedFrom *time.Time
	CreatedTo   *time.Time
	Sort        string
	// AfterID 非空时只返回 ID 更大的记录并按 ID 升序排列，供增量轮询；此时忽略 Sort。0 表示从头开始。
	AfterID *uint
}

// ErrorLogRepository 定义错误日志持久化能力。
type ErrorLogRepository interface {
	Create(ctx context.Context, item *domainerrorlog.Log) error
	List(ctx context.Context, offset int, limit int, filter ErrorLogListFilter) ([]domainerrorlog.Log, int64, error)
}
