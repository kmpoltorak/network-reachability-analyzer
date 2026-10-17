package alerts

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var fallbackRoots sync.Once

func smtpFixture(t *testing.T, certificate tls.Certificate, startTLS bool) (Destination, <-chan string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	messages := make(chan string, 1)
	go func() {
		defer close(done)
		connection, err := listener.Accept()
		if err != nil {
			return
		}
		defer connection.Close()
		connection.SetDeadline(time.Now().Add(10 * time.Second))
		wire := textproto.NewConn(connection)
		_ = wire.PrintfLine("220 localhost SMTP test")
		secured := false
		for {
			line, err := wire.ReadLine()
			if err != nil {
				return
			}
			command := strings.SplitN(line, " ", 2)[0]
			switch command {
			case "EHLO":
				if startTLS && !secured {
					_ = wire.PrintfLine("250-localhost\r\n250-STARTTLS\r\n250 AUTH PLAIN")
				} else {
					_ = wire.PrintfLine("250-localhost\r\n250 AUTH PLAIN")
				}
			case "STARTTLS":
				if !startTLS {
					_ = wire.PrintfLine("502 STARTTLS unavailable")
					continue
				}
				_ = wire.PrintfLine("220 Begin TLS")
				secure := tls.Server(connection, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
				if err := secure.Handshake(); err != nil {
					t.Error(err)
					return
				}
				wire = textproto.NewConn(secure)
				secured = true
			case "AUTH":
				fields := strings.Fields(line)
				if !secured || len(fields) != 3 {
					t.Error("SMTP credentials sent before verified STARTTLS")
					return
				}
				decoded, _ := base64.StdEncoding.DecodeString(fields[2])
				if string(decoded) != "\x00test-user\x00test-password" {
					t.Error("incorrect SMTP authentication")
				}
				_ = wire.PrintfLine("235 Authenticated")
			case "MAIL", "RCPT":
				_ = wire.PrintfLine("250 Accepted")
			case "DATA":
				_ = wire.PrintfLine("354 Send message")
				data, err := io.ReadAll(io.LimitReader(wire.DotReader(), 1<<20))
				if err != nil {
					t.Error(err)
					return
				}
				messages <- string(data)
				_ = wire.PrintfLine("250 Queued")
			case "QUIT":
				_ = wire.PrintfLine("221 Bye")
				return
			default:
				t.Errorf("unexpected SMTP command %s", command)
				return
			}
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	number, _ := strconv.Atoi(port)
	return Destination{
		Name: "SMTP fixture", Kind: "smtp", SMTPHost: host, SMTPPort: number,
		SMTPUser: "test-user", SecretEnv: "NRA_NOTIFY_SMTP_TEST",
		From: "sender@example.com", To: []string{"operator@example.net"},
	}, messages
}

func TestSMTPVerifiedSTARTTLSAndHeaderBoundary(t *testing.T) {
	certificateServer := httptest.NewTLSServer(http.NotFoundHandler())
	certificate := certificateServer.TLS.Certificates[0]
	root := certificateServer.Certificate()
	certificateServer.Close()
	// Force a test-only CA on every supported platform. No insecure certificate
	// option is added to the production SMTP client.
	t.Setenv("GODEBUG", "x509usefallbackroots=1")
	fallbackRoots.Do(func() {
		pool := x509.NewCertPool()
		pool.AddCert(root)
		x509.SetFallbackRoots(pool)
	})
	t.Setenv("NRA_NOTIFY_SMTP_TEST", "test-password")
	destination, messages := smtpFixture(t, certificate, true)
	err := Send(context.Background(), destination, Message{Title: "Example outage\r\nBcc: injected@example.net", Status: "OPEN"})
	if err != nil {
		t.Fatal(err)
	}
	message, err := mail.ReadMessage(strings.NewReader(<-messages))
	if err != nil {
		t.Fatal(err)
	}
	if message.Header.Get("Bcc") != "" || message.Header.Get("Subject") != "Network reachability notification" {
		t.Fatal("incident title crossed the email header boundary")
	}
	body, _ := io.ReadAll(message.Body)
	if !strings.Contains(string(body), "Example outage") {
		t.Fatal("SMTP message lost the incident body")
	}
	plain, _ := smtpFixture(t, certificate, false)
	if err := Send(context.Background(), plain, Message{Title: "Test"}); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatal("SMTP silently sent over plaintext")
	}
}
