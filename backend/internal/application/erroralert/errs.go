package erroralert

import (
	"errors"

	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/apperr"
)

var (
	// ErrNoChannel 表示没有配置任何告警渠道。
	ErrNoChannel = apperr.New("error_alert.no_channel", "no error alert channel configured")
	// ErrSMTPNotConfigured 表示配置了收件人但 SMTP 不完整。
	ErrSMTPNotConfigured = errors.New("SMTP is not configured; set it in the login settings")
)
