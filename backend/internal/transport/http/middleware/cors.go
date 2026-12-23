package middleware

import (
	"net/http"
	"strings"

	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// nativeWebviewOrigins 是官方客户端 webview 的 Origin：
//   - 桌面端（Tauri）：macOS/Linux 为 tauri://localhost，Windows 为 http://tauri.localhost；
//   - 移动端（Capacitor，apps/mobile）：capacitor.config.ts 的 server.hostname 两个平台都生效，
//     iOS 为 capacitor://capacitor.localhost，Android 为 https://capacitor.localhost；
//     capacitor://localhost 是 Capacitor 默认的 iOS 来源，一并放行。
//
// 它们是客户端内置常量，与部署方的网页域名无关，因此始终放行，避免运营方覆盖
// CORS_ALLOW_ORIGIN 后客户端无法连接远程服务器。浏览器页面无法伪造这些 Origin
// （自定义 scheme / 仅解析到本机回环的 .localhost）。
var nativeWebviewOrigins = []string{
	"tauri://localhost",
	"http://tauri.localhost",
	"capacitor://localhost",
	"capacitor://capacitor.localhost",
	"https://capacitor.localhost",
}

// CORS 处理跨域请求，支持逗号分隔的 Origin allowlist；官方客户端 webview Origin 总是被允许。
func CORS(allowOrigin string) gin.HandlerFunc {
	allowedOrigins := append(parseAllowedOrigins(allowOrigin), nativeWebviewOrigins...)
	return func(c *gin.Context) {
		origin := strings.TrimRight(strings.TrimSpace(c.GetHeader("Origin")), "/")
		allowedOrigin := matchAllowedOrigin(origin, allowedOrigins)
		if origin != "" && allowedOrigin == "" {
			response.ErrorWithCode(c, http.StatusForbidden, "cors.origin_forbidden")
			c.Abort()
			return
		}
		if allowedOrigin != "" {
			c.Header("Access-Control-Allow-Origin", allowedOrigin)
		}

		c.Header("Vary", "Origin")
		c.Header("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
		// X-Client-Platform 由桌面/移动端携带，用于选择 refresh token 的投递方式；
		// 缺少它时预检会拒绝带该头的真实请求。
		c.Header("Access-Control-Allow-Headers", "Authorization,Content-Type,X-Request-ID,X-Client-Platform")
		c.Header("Access-Control-Expose-Headers", "X-Request-ID")
		c.Header("Access-Control-Allow-Credentials", "true")
		c.Header("Access-Control-Max-Age", "86400")

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

func parseAllowedOrigins(raw string) []string {
	parts := strings.Split(raw, ",")
	results := make([]string, 0, len(parts))
	for _, part := range parts {
		value := strings.TrimRight(strings.TrimSpace(part), "/")
		if value == "" {
			continue
		}
		results = append(results, value)
	}
	if len(results) == 0 {
		return []string{"*"}
	}
	return results
}

func matchAllowedOrigin(origin string, allowed []string) string {
	if origin == "" {
		return ""
	}
	for _, item := range allowed {
		if item == "*" {
			return origin
		}
		if strings.EqualFold(origin, item) {
			return item
		}
	}
	return ""
}
