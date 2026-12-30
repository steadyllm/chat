// Package smtpmail 封装一次 SMTP 投递：465 端口走隐式 TLS，其余端口在服务端支持时升级 STARTTLS。
package smtpmail

import (
	"crypto/tls"
	"errors"
	"net"
	"net/smtp"
	"time"
)

// ErrAuthUnsupported 表示配置了凭据但服务端未声明 AUTH 扩展。
var ErrAuthUnsupported = errors.New("smtp server does not support AUTH")

// Connection 包含 SMTP 会话设置与信封地址。
// 邮件内容单独传递，避免在 SMTP DATA 边界处将传输配置与不可信的邮件内容混淆。
type Connection struct {
	Addr    string
	Host    string
	Port    int
	Auth    smtp.Auth
	From    string
	To      []string
	Timeout time.Duration
	// Deadline 限定整个 SMTP 会话（握手、认证、投递）；为零时按 Timeout 的 6 倍计算。
	Deadline time.Time
}

// Send 建立连接并投递一封已编码的邮件。
func Send(connection Connection, message []byte) error {
	timeout := connection.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := net.Dialer{Timeout: timeout}
	var conn net.Conn
	var err error
	if connection.Port == 465 {
		conn, err = tls.DialWithDialer(&dialer, "tcp", connection.Addr, &tls.Config{
			ServerName:         connection.Host,
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: false,
		})
	} else {
		conn, err = dialer.Dial("tcp", connection.Addr)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline := connection.Deadline
	if deadline.IsZero() {
		deadline = time.Now().Add(6 * timeout)
	}
	// 服务端接受连接后不再响应时，没有会话期限会让调用方永久阻塞。
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}

	client, err := smtp.NewClient(conn, connection.Host)
	if err != nil {
		return err
	}
	defer client.Close()

	if connection.Port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err = client.StartTLS(&tls.Config{ServerName: connection.Host, MinVersion: tls.VersionTLS12}); err != nil {
				return err
			}
		}
	}
	if connection.Auth != nil {
		if ok, _ := client.Extension("AUTH"); ok {
			if err = client.Auth(connection.Auth); err != nil {
				return err
			}
		} else {
			return ErrAuthUnsupported
		}
	}
	if err = client.Mail(connection.From); err != nil {
		return err
	}
	for _, recipient := range connection.To {
		if err = client.Rcpt(recipient); err != nil {
			return err
		}
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err = writer.Write(message); err != nil {
		_ = writer.Close()
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}
