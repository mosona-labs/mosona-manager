package email

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"mosona-manager/internal/config"
)

func TestEmailTemplatesReplaceAllPlaceholders(t *testing.T) {
	activateBody, err := GetActivateTemplate("alice", "ACT-123456")
	if err != nil {
		t.Fatalf("GetActivateTemplate: %v", err)
	}
	if !strings.Contains(activateBody, "alice") || !strings.Contains(activateBody, "ACT-123456") {
		t.Fatalf("activate template missing substituted values")
	}
	if strings.Contains(activateBody, "{{USER_NAME}}") || strings.Contains(activateBody, "{{CODE}}") {
		t.Fatalf("activate template left unreplaced placeholders")
	}

	twoFABody, err := GetTwoFATemplate("bob", "987654")
	if err != nil {
		t.Fatalf("GetTwoFATemplate: %v", err)
	}
	if !strings.Contains(twoFABody, "bob") || !strings.Contains(twoFABody, "987654") {
		t.Fatalf("2fa template missing substituted values")
	}
	if strings.Contains(twoFABody, "{{USER_NAME}}") || strings.Contains(twoFABody, "{{CODE}}") {
		t.Fatalf("2fa template left unreplaced placeholders")
	}

	notifBody, err := GetNotificationTemplate("prod-node-1", "High CPU", "CPU > 90%", "https://panel.example.com/server/1")
	if err != nil {
		t.Fatalf("GetNotificationTemplate: %v", err)
	}
	for _, want := range []string{"prod-node-1", "High CPU", "CPU > 90%", "https://panel.example.com/server/1"} {
		if !strings.Contains(notifBody, want) {
			t.Fatalf("notification template missing %q", want)
		}
	}
	for _, placeholder := range []string{"{{SERVER_NAME}}", "{{TITLE}}", "{{DESCRIPTION}}", "{{LINK}}"} {
		if strings.Contains(notifBody, placeholder) {
			t.Fatalf("notification template left placeholder %s", placeholder)
		}
	}
}

func TestVerifyEmailProviderAndSendDispatch(t *testing.T) {
	orig := config.ReadDynamicConf()
	t.Cleanup(func() { config.ReplaceDynamicConf(orig) })

	config.ReplaceDynamicConf(config.DynamicConfigType{EmailProvider: ""})
	if err := VerifyEmailProvider(); !errors.Is(err, ErrNoEmailProvider) {
		t.Fatalf("VerifyEmailProvider() = %v, want ErrNoEmailProvider", err)
	}
	if err := Send("user@example.com", "sub", "body"); !errors.Is(err, ErrNoEmailProvider) {
		t.Fatalf("Send() = %v, want ErrNoEmailProvider", err)
	}

	config.ReplaceDynamicConf(config.DynamicConfigType{
		EmailProvider: "smtp",
		SMTPHost:      "smtp.example.com",
		SMTPPort:      0,
		SMTPUsername:  "mailer@example.com",
		SMTPPassword:  "secret",
	})
	if err := VerifyEmailProvider(); !errors.Is(err, ErrEmailProviderNotInit) {
		t.Fatalf("VerifyEmailProvider() with port=0 = %v, want ErrEmailProviderNotInit", err)
	}
	if err := Send("user@example.com", "sub", "body"); !errors.Is(err, ErrEmailProviderNotInit) {
		t.Fatalf("Send() with port=0 = %v, want ErrEmailProviderNotInit", err)
	}

	config.ReplaceDynamicConf(config.DynamicConfigType{
		EmailProvider: "smtp",
		SMTPHost:      "smtp.example.com",
		SMTPPort:      587,
		SMTPUsername:  "mailer@example.com",
		SMTPPassword:  "secret",
	})
	if err := VerifyEmailProvider(); err != nil {
		t.Fatalf("VerifyEmailProvider() valid = %v, want nil", err)
	}
}

func startFakeSMTPServer(t *testing.T) (host string, port int, captured *strings.Builder, done <-chan error) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake smtp: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	tcpAddr := ln.Addr().(*net.TCPAddr)
	var mu sync.Mutex
	buf := &strings.Builder{}
	errCh := make(chan error, 1)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			errCh <- err
			return
		}
		defer func() { _ = conn.Close() }()

		reader := bufio.NewReader(conn)
		writeLine := func(line string) {
			_, _ = fmt.Fprintf(conn, "%s\r\n", line)
		}

		writeLine("220 localhost ESMTP test")
		inData := false
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				errCh <- err
				return
			}
			trimmed := strings.TrimRight(line, "\r\n")
			if inData {
				if trimmed == "." {
					inData = false
					writeLine("250 2.0.0 Ok")
					continue
				}
				mu.Lock()
				buf.WriteString(trimmed)
				buf.WriteByte('\n')
				mu.Unlock()
				continue
			}

			upper := strings.ToUpper(trimmed)
			switch {
			case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
				writeLine("250-localhost")
				writeLine("250 AUTH PLAIN")
			case strings.HasPrefix(upper, "AUTH PLAIN"):
				writeLine("235 2.7.0 Authentication successful")
			case strings.HasPrefix(upper, "MAIL FROM:"):
				writeLine("250 2.1.0 Ok")
			case strings.HasPrefix(upper, "RCPT TO:"):
				writeLine("250 2.1.5 Ok")
			case upper == "DATA":
				inData = true
				writeLine("354 End data with <CR><LF>.<CR><LF>")
			case upper == "QUIT":
				writeLine("221 2.0.0 Bye")
				errCh <- nil
				return
			default:
				writeLine("502 Command not implemented")
			}
		}
	}()

	return tcpAddr.IP.String(), tcpAddr.Port, buf, errCh
}

func TestSendWithSMTP(t *testing.T) {
	t.Run("sends message over plaintext SMTP when SMTPTls is false", func(t *testing.T) {
		host, port, captured, done := startFakeSMTPServer(t)
		dc := config.DynamicConfigType{
			EmailProvider: "smtp",
			SMTPHost:      host,
			SMTPPort:      port,
			SMTPUsername:  "noreply@example.com",
			SMTPPassword:  "app-secret",
			SMTPTls:       false,
		}
		if err := sendWithSMTP(dc, "dest@example.com", "Test Subject", "<p>Hello</p>"); err != nil {
			t.Fatalf("sendWithSMTP: %v", err)
		}
		if err := <-done; err != nil {
			t.Fatalf("fake smtp server: %v", err)
		}

		msg := captured.String()
		for _, want := range []string{
			"From: noreply@example.com",
			"To: dest@example.com",
			"Subject: Test Subject",
			"Content-Type: text/html; charset=UTF-8",
			"<p>Hello</p>",
		} {
			if !strings.Contains(msg, want) {
				t.Fatalf("SMTP message missing %q; got:\n%s", want, msg)
			}
		}
	})

	t.Run("fails when SMTPTls is true and server lacks STARTTLS", func(t *testing.T) {
		host, port, _, _ := startFakeSMTPServer(t)
		dc := config.DynamicConfigType{
			EmailProvider: "smtp",
			SMTPHost:      host,
			SMTPPort:      port,
			SMTPUsername:  "noreply@example.com",
			SMTPPassword:  "app-secret",
			SMTPTls:       true,
		}
		err := sendWithSMTP(dc, "dest@example.com", "Test Subject", "<p>Hello</p>")
		if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
			t.Fatalf("err = %v, want STARTTLS unsupported error (port %s)", err, strconv.Itoa(port))
		}
	})
}
