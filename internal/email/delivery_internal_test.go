// Copyright 2026-2030 Aptlogica Technologies Pvt Ltd
// Licensed under the Apache License, Version 2.0
// Websites: https://www.aptlogica.com | https://www.serenibase.com
// Support: support@aptlogica.com | support@serenibase.com

package email

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"io"
	"mime"
	"net"
	"net/http/httptest"
	"net/mail"
	"net/smtp"
	"strings"
	"testing"
	"time"

	"github.com/aptlogica/sereni-email-smtp/internal/config"
)

type recordingClient struct {
	startTLS bool
	from     string
	rcpt     []string
	data     bytes.Buffer
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func (c *recordingClient) StartTLS(*tls.Config) error    { c.startTLS = true; return nil }
func (c *recordingClient) Auth(smtp.Auth) error          { return nil }
func (c *recordingClient) Mail(from string) error        { c.from = from; return nil }
func (c *recordingClient) Rcpt(to string) error          { c.rcpt = append(c.rcpt, to); return nil }
func (c *recordingClient) Data() (io.WriteCloser, error) { return nopCloser{&c.data}, nil }
func (c *recordingClient) Close() error                  { return nil }
func (c *recordingClient) Quit() error                   { return nil }

func newRecordingService(from string) (*EmailService, *recordingClient) {
	client := &recordingClient{}
	es := NewEmailService("smtp.example.com", 587, "u", "p", from, 1)
	es.Dial = func(string) (SmtpClient, error) { return client, nil }
	return es, client
}

func parseSent(t *testing.T, c *recordingClient) *mail.Message {
	t.Helper()
	msg, err := mail.ReadMessage(bytes.NewReader(c.data.Bytes()))
	if err != nil {
		t.Fatalf("sent message does not parse: %v\n%s", err, c.data.String())
	}
	return msg
}

func TestFromName(t *testing.T) {
	tests := []struct {
		label, fromEmail, defaultName, requestName, wantName string
	}{
		{"no name", "a@b.com", "", "", ""},
		{"request name", "a@b.com", "", "Sereni Support", "Sereni Support"},
		{"default name", "a@b.com", "Default", "", "Default"},
		{"blank request name uses default", "a@b.com", "Default", "  ", "Default"},
		{"request overrides default", "a@b.com", "Default", "Request", "Request"},
		{"name inside FROM_EMAIL", "Sereni <a@b.com>", "", "", "Sereni"},
		{"request overrides FROM_EMAIL", "Sereni <a@b.com>", "", "Other", "Other"},
		{"special characters", "a@b.com", "", `Séréni, "Inc"`, `Séréni, "Inc"`},
		{"line breaks removed", "a@b.com", "", "X\r\nBcc: z@z.com", "XBcc: z@z.com"},
	}
	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			es, client := newRecordingService(tt.fromEmail)
			es.FromName = tt.defaultName
			err := es.SendTransactionalEmail(&EmailRequest{
				To: []string{"Pat <x@y.com>"}, Subject: "s", Body: "b", FromName: tt.requestName,
			})
			if err != nil {
				t.Fatal(err)
			}
			if client.from != "a@b.com" || len(client.rcpt) != 1 || client.rcpt[0] != "x@y.com" {
				t.Errorf("envelope must use bare addresses, got from=%q rcpt=%q", client.from, client.rcpt)
			}
			msg := parseSent(t, client)
			from, err := mail.ParseAddress(msg.Header.Get("From"))
			if err != nil {
				t.Fatal(err)
			}
			if from.Name != tt.wantName || from.Address != "a@b.com" {
				t.Errorf("From = %+v, want name %q", from, tt.wantName)
			}
			if msg.Header.Get("Bcc") != "" {
				t.Error("header injected through the sender name")
			}
		})
	}
}

func TestFromHeaderWithoutNameIsUnchanged(t *testing.T) {
	es, client := newRecordingService("a@b.com")
	if err := es.SendEmail([]string{"x@y.com"}, "s", "b", false, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(client.data.String(), "From: a@b.com\r\n") {
		t.Errorf("unexpected From header: %q", client.data.String())
	}
}

func TestSubjectEncoding(t *testing.T) {
	attachment := []Attachment{{Filename: "a.txt", ContentBase64: "YQ=="}}
	for _, subject := range []string{"Plain subject", "It’s ready", strings.Repeat("é", 600)} {
		for _, attachments := range [][]Attachment{nil, attachment} {
			es, client := newRecordingService("a@b.com")
			if err := es.SendEmail([]string{"x@y.com"}, subject, "b", false, attachments); err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(client.data.String(), "\r\n") {
				if len(line) > 998 {
					t.Errorf("line of %d bytes exceeds the SMTP limit", len(line))
				}
			}
			raw := parseSent(t, client).Header.Get("Subject")
			for _, r := range raw {
				if r > 127 {
					t.Fatalf("raw non-ASCII in subject %q", raw)
				}
			}
			got, err := new(mime.WordDecoder).DecodeHeader(raw)
			if err != nil || got != subject {
				t.Errorf("decoded subject = %q (%v), want %q", got, err, subject)
			}
			if subject == "Plain subject" && raw != subject {
				t.Errorf("ASCII subject changed to %q", raw)
			}
		}
	}
}

func TestPlainTextBody(t *testing.T) {
	es, client := newRecordingService("a@b.com")
	body := `Don't "quote" <this> it’s`
	if err := es.SendEmail([]string{"x@y.com"}, "s", body, false, nil); err != nil {
		t.Fatal(err)
	}
	msg := parseSent(t, client)
	if got := msg.Header.Get("Content-Type"); got != "text/plain; charset=UTF-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got, _ := io.ReadAll(msg.Body); string(got) != body {
		t.Errorf("body = %q, want %q", got, body)
	}
}

func TestAttachmentFilenames(t *testing.T) {
	for _, name := range []string{"report.csv", "résumé.pdf"} {
		var buf bytes.Buffer
		if _, err := writeMultipartBody(&buf, false, "b", []Attachment{{Filename: name, ContentBase64: "YQ=="}}); err != nil {
			t.Fatal(err)
		}
		_, rest, _ := strings.Cut(buf.String(), "Content-Disposition: ")
		value, _, _ := strings.Cut(rest, "\r\n")
		_, params, err := mime.ParseMediaType(value)
		if err != nil || params["filename"] != name {
			t.Errorf("%q: header %q parsed to %v (%v)", name, value, params, err)
		}
		if strings.Contains(value, "é") {
			t.Errorf("raw non-ASCII in %q", value)
		}
	}
}

func TestTLSModeControlsStartTLS(t *testing.T) {
	for mode, want := range map[string]bool{"": true, config.TLSModeStartTLS: true, config.TLSModeImplicit: false} {
		es, client := newRecordingService("a@b.com")
		es.TLSMode = mode
		if err := es.SendEmail([]string{"x@y.com"}, "s", "b", false, nil); err != nil {
			t.Fatal(err)
		}
		if client.startTLS != want {
			t.Errorf("mode %q: StartTLS called = %v, want %v", mode, client.startTLS, want)
		}
	}
}

func TestDialSMTP_SilentServerTimesOut(t *testing.T) {
	for _, implicit := range []bool{false, true} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		start := time.Now()
		if _, err = dialSMTP(l.Addr().String(), implicit, 200*time.Millisecond); err == nil {
			t.Errorf("implicit=%v: expected a timeout", implicit)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("implicit=%v: took %v", implicit, elapsed)
		}
	}
}

func TestDialSMTP_PlainGreeting(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		if conn, err := l.Accept(); err == nil {
			_, _ = io.WriteString(conn, "220 ready\r\n")
		}
	}()
	client, err := dialSMTP(l.Addr().String(), false, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	client.Close()
}

func TestDialSMTP_Errors(t *testing.T) {
	if _, err := dialSMTP("no-port", false, time.Second); err == nil {
		t.Error("expected an error for an address without a port")
	}
}

// The certificate is untrusted, so the dial must fail, but only after a real
// TLS handshake: this proves encryption starts with the first byte and that
// the certificate is verified.
func TestDialSMTP_ImplicitTLSVerifiesCertificate(t *testing.T) {
	ts := httptest.NewUnstartedServer(nil)
	ts.StartTLS()
	cert := ts.TLS.Certificates[0]
	ts.Close()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	firstByte := make(chan byte, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		b, _ := r.Peek(1)
		firstByte <- b[0]
		_ = tls.Server(bufferedConn{conn, r}, &tls.Config{Certificates: []tls.Certificate{cert}}).Handshake()
	}()
	_, err = dialSMTP(l.Addr().String(), true, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("expected a certificate error, got %v", err)
	}
	if b := <-firstByte; b != 0x16 {
		t.Errorf("first byte = %#x, want a TLS handshake record (0x16)", b)
	}
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
