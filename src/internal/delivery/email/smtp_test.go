package email_test

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"codegen/internal/core"
	"codegen/internal/delivery/email"
)

func TestNewSMTSenderValidation(t *testing.T) {
	if _, err := email.NewSMTSender(nil); err == nil {
		t.Fatal("expected error for nil config")
	}
	if _, err := email.NewSMTSender(&email.Config{
		Host:        "smtp.example.com",
		Port:        587,
		Security:    "bogus",
		FromAddress: "no-reply@example.com",
		Timeout:     2 * time.Second,
	}); err == nil {
		t.Fatal("expected error for unsupported security mode")
	}
	for _, mode := range []string{email.SecurityStartTLS, email.SecurityTLS, email.SecurityNone} {
		s, err := email.NewSMTSender(&email.Config{
			Host:        "smtp.example.com",
			Port:        587,
			Security:    mode,
			FromAddress: "no-reply@example.com",
			Timeout:     2 * time.Second,
		})
		if err != nil || s == nil {
			t.Fatalf("NewSMTSender(%q) = %v, %v", mode, s, err)
		}
	}
}

func TestSMTSenderSendSuccessAgainstLocalMockServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var mu sync.Mutex
	var receivedData strings.Builder
	done := make(chan struct{})

	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

		r := bufio.NewReader(conn)
		writeLine := func(s string) {
			_, _ = fmt.Fprintf(conn, "%s\r\n", s)
		}
		writeLine("220 mock.smtp ESMTP")
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			trimmed := strings.TrimRight(line, "\r\n")
			if inData {
				if trimmed == "." {
					inData = false
					writeLine("250 2.0.0 OK")
					continue
				}
				mu.Lock()
				receivedData.WriteString(trimmed)
				receivedData.WriteByte('\n')
				mu.Unlock()
				continue
			}
			upper := strings.ToUpper(trimmed)
			switch {
			case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
				writeLine("250-mock.smtp")
				writeLine("250 OK")
			case strings.HasPrefix(upper, "MAIL FROM:"), strings.HasPrefix(upper, "RCPT TO:"):
				writeLine("250 OK")
			case upper == "DATA":
				inData = true
				writeLine("354 End data with <CR><LF>.<CR><LF>")
			case upper == "QUIT":
				writeLine("221 Bye")
				return
			default:
				writeLine("250 OK")
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	sender, err := email.NewSMTSender(&email.Config{
		Host:        host,
		Port:        port,
		Security:    email.SecurityNone,
		FromAddress: "no-reply@example.com",
		Timeout:     2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSMTSender: %v", err)
	}

	_, err = sender.Send(context.Background(), core.SendRequest{
		To:       "user@example.com",
		FromName: "Hedwig",
		Subject:  "Your code",
		Text:     "Your code is 123456.",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	<-done

	mu.Lock()
	body := receivedData.String()
	mu.Unlock()
	for _, want := range []string{"Subject: Your code", "Auto-Submitted: auto-generated", "Your code is 123456."} {
		if !strings.Contains(body, want) {
			t.Fatalf("SMTP DATA missing %q:\n%s", want, body)
		}
	}
}
