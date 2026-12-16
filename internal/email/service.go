// Copyright 2026-2030 Aptlogica Technologies Pvt Ltd
// Licensed under the Apache License, Version 2.0
// Websites: https://www.aptlogica.com | https://www.serenibase.com
// Support: support@aptlogica.com | support@serenibase.com

package email

import (
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/aptlogica/sereni-email-smtp/internal/config"
)

const (
	// smtpConnectTimeout covers connecting, the implicit TLS handshake and the server greeting.
	smtpConnectTimeout = 30 * time.Second
	// smtpSessionTimeout covers everything after that; it is long enough for large attachments.
	smtpSessionTimeout = 5 * time.Minute
)

// headerInjectionPattern matches control characters that could be used for header injection
var headerInjectionPattern = regexp.MustCompile(`[\x00-\x1F\x7F]`)

// bodyControlCharsPattern matches null bytes and other unsafe control characters
// while allowing tab, regular newlines, and carriage returns
var bodyControlCharsPattern = regexp.MustCompile(`[\x00-\x08\x0B\x0C\x0E-\x1F\x7F]`)

// sanitizeHeader removes control characters to prevent email header injection
func sanitizeHeader(input string) string {
	return headerInjectionPattern.ReplaceAllString(input, "")
}

// sanitizeEmailAddress uses net/mail to ensure the address is safe and correctly formatted
func sanitizeEmailAddress(input string) string {
	addr, err := mail.ParseAddress(input)
	if err != nil {
		// If it's not a valid RFC 5322 address, fallback to a strict header sanitization
		// but ideally this should have been caught by IsValidEmail
		return sanitizeHeader(input)
	}
	if addr.Name == "" {
		return addr.Address
	}
	return addr.String()
}

// envelopeAddress returns the bare address for MAIL FROM and RCPT TO, which do
// not accept a display name.
func envelopeAddress(input string) string {
	addr, err := mail.ParseAddress(input)
	if err != nil {
		return sanitizeHeader(input)
	}
	return addr.Address
}

// formatFromHeader combines the sender name and address for the From header.
// Without a name, from is returned unchanged.
func formatFromHeader(name, from string) string {
	name = strings.TrimSpace(sanitizeHeader(name))
	if name == "" {
		return from
	}
	return (&mail.Address{Name: name, Address: envelopeAddress(from)}).String()
}

// encodeSubject encodes a non-ASCII subject as RFC 2047 encoded words, one per
// line so that long subjects stay within the SMTP line limit. ASCII subjects
// are returned unchanged.
func encodeSubject(subject string) string {
	encoded := mime.QEncoding.Encode("utf-8", subject)
	if encoded == subject {
		return subject
	}
	return strings.ReplaceAll(encoded, "?= =?", "?=\r\n =?")
}

// sanitizeBody removes null bytes and other control characters that could enable smuggling
// while preserving normal message content including newlines
func sanitizeBody(input string) string {
	return bodyControlCharsPattern.ReplaceAllString(input, "")
}

// verifySanitizedForSMTP is a fail-closed gate applied immediately before an SMTP
// message is assembled. Sanitization elsewhere strips unsafe characters, but this
// re-checks the values that will actually be written to the wire and refuses to
// proceed if any header field still contains a control character (e.g. CR/LF, which
// would allow injecting extra headers or SMTP commands) or the body still contains
// any control character other than the newlines it is intentionally allowed to carry.
func verifySanitizedForSMTP(from string, to []string, subject, body string, attachments []Attachment) error {
	if headerInjectionPattern.MatchString(from) {
		return fmt.Errorf("sanitization check failed: sender contains illegal control characters")
	}
	if headerInjectionPattern.MatchString(subject) {
		return fmt.Errorf("sanitization check failed: subject contains illegal control characters")
	}
	for _, addr := range to {
		if headerInjectionPattern.MatchString(addr) {
			return fmt.Errorf("sanitization check failed: recipient contains illegal control characters")
		}
	}
	if bodyControlCharsPattern.MatchString(body) {
		return fmt.Errorf("sanitization check failed: body contains illegal control characters")
	}
	for _, att := range attachments {
		if headerInjectionPattern.MatchString(att.Filename) || headerInjectionPattern.MatchString(att.ContentType) {
			return fmt.Errorf("sanitization check failed: attachment metadata contains illegal control characters")
		}
	}
	return nil
}

// sanitizeAttachments strips header-injection characters from each
// attachment's Filename/ContentType before they can reach a MIME part
// header - the same treatment sanitizeHeader gives Subject/From/To.
// ContentBase64 is left untouched here; buildMultipartEmailMessage validates
// it decodes cleanly when the message is assembled.
func sanitizeAttachments(attachments []Attachment) []Attachment {
	if len(attachments) == 0 {
		return nil
	}
	sanitized := make([]Attachment, len(attachments))
	for i, att := range attachments {
		filename := sanitizeHeader(att.Filename)
		if filename == "" {
			filename = "attachment"
		}
		sanitized[i] = Attachment{
			Filename:      filename,
			ContentType:   sanitizeHeader(att.ContentType),
			ContentBase64: att.ContentBase64,
		}
	}
	return sanitized
}

// EmailService provides methods for sending emails and managing OTPs.
type EmailService struct {
	SMTPHost      string
	SMTPPort      int
	SMTPUsername  string
	SMTPPassword  string
	FromEmail     string
	otpStore      map[string]OTPEntry
	mutex         sync.RWMutex
	BulkBatchSize int
	// FromName is the sender name used when a request does not set one.
	FromName string
	// TLSMode is config.TLSModeStartTLS or config.TLSModeImplicit. Empty means STARTTLS.
	TLSMode string
	// TrustedDomainConfig for URL validation in templates
	TrustedDomainConfig *TrustedDomainConfig
	// SendEmailFunc, if set, will be used instead of the real SMTP send flow.
	SendEmailFunc func(to []string, subject, body string, isHTML bool, attachments []Attachment) error
	// SendBulkEmailFunc allows overriding bulk send behavior in tests.
	SendBulkEmailFunc func(recipients []string, subject, body string, isHTML bool) ([]string, error)
	// Dial allows injecting a dialer for smtp clients (used in tests).
	Dial func(addr string) (SmtpClient, error)
}

// OTPEntry represents a one-time password entry for email verification.
type OTPEntry struct {
	Code    string
	Email   string
	Created time.Time
	Expiry  time.Time
}

// NewEmailService creates a new EmailService instance with the given SMTP configuration and batch size.
func NewEmailService(smtpHost string, smtpPort int, smtpUsername, smtpPassword, fromEmail string, batchSize int) *EmailService {
	service := &EmailService{
		SMTPHost:            smtpHost,
		SMTPPort:            smtpPort,
		SMTPUsername:        smtpUsername,
		SMTPPassword:        smtpPassword,
		FromEmail:           fromEmail,
		otpStore:            make(map[string]OTPEntry),
		BulkBatchSize:       batchSize,
		TrustedDomainConfig: DefaultTrustedDomainConfig(), // Use secure defaults
	}

	service.Dial = func(addr string) (SmtpClient, error) {
		return dialSMTP(addr, service.TLSMode == config.TLSModeImplicit, smtpConnectTimeout)
	}

	// Start cleanup goroutine for expired OTPs
	go service.cleanupExpiredOTPs()

	return service
}

// dialSMTP connects to the SMTP server and reads its greeting. With implicitTLS
// the connection is encrypted from the first byte; otherwise the caller is
// expected to upgrade it with STARTTLS.
func dialSMTP(addr string, implicitTLS bool, connectTimeout time.Duration) (SmtpClient, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(connectTimeout)
	dialer := &net.Dialer{Deadline: deadline}
	var conn net.Conn
	if implicitTLS {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: host})
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return nil, err
	}

	// The dialer's deadline stops applying once connected, so set it again for
	// the greeting: a server that never sends one would otherwise block forever.
	if err := conn.SetDeadline(deadline); err != nil {
		conn.Close()
		return nil, err
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(smtpSessionTimeout)); err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}

// SetTrustedDomains configures the list of trusted domains for URL validation
func (es *EmailService) SetTrustedDomains(domains []string, allowHTTP bool) {
	es.mutex.Lock()
	defer es.mutex.Unlock()
	es.TrustedDomainConfig = &TrustedDomainConfig{
		TrustedDomains: domains,
		AllowHTTPS:     true,
		AllowHTTP:      allowHTTP,
	}
}

// SendEmail sends an email using the default sender name.
func (es *EmailService) SendEmail(to []string, subject, body string, isHTML bool, attachments []Attachment) error {
	return es.sendEmail("", to, subject, body, isHTML, attachments)
}

// sendEmail sends an email with fromName as the sender name, falling back to
// es.FromName when it is blank.
func (es *EmailService) sendEmail(fromName string, to []string, subject, body string, isHTML bool, attachments []Attachment) error {
	// Sanitize inputs to prevent header injection - ALWAYS do this first
	sanitizedTo, sanitizedSubject, sanitizedBody, sanitizedFrom, err := prepareSanitizedEmail(es.FromEmail, to, subject, body, isHTML)
	if err != nil {
		return err
	}
	sanitizedAttachments := sanitizeAttachments(attachments)
	if strings.TrimSpace(fromName) == "" {
		fromName = es.FromName
	}
	fromHeader := formatFromHeader(fromName, sanitizedFrom)

	// SECURITY: fail closed if sanitization somehow left unsafe control characters
	// in place. This is a hard gate immediately before the SMTP message is built,
	// not just a best-effort cleanup, so no unsanitized content can reach the wire.
	if err := verifySanitizedForSMTP(fromHeader, sanitizedTo, sanitizedSubject, sanitizedBody, sanitizedAttachments); err != nil {
		return err
	}

	// If a SendEmailFunc is provided (tests), use it with sanitized inputs
	if es.SendEmailFunc != nil {
		return es.SendEmailFunc(sanitizedTo, sanitizedSubject, sanitizedBody, isHTML, sanitizedAttachments)
	}

	auth := smtp.PlainAuth("", es.SMTPUsername, es.SMTPPassword, es.SMTPHost)

	// Set up the message
	message, err := buildEmailMessage(isHTML, fromHeader, sanitizedTo, sanitizedSubject, sanitizedBody, sanitizedAttachments)
	if err != nil {
		return err
	}

	// Connect to server
	// Use injected Dial for testability
	conn, err := es.Dial(fmt.Sprintf("%s:%d", es.SMTPHost, es.SMTPPort))
	if err != nil {
		return err
	}
	defer conn.Close()

	// With implicit TLS the connection is already encrypted
	if es.TLSMode != config.TLSModeImplicit {
		if err = conn.StartTLS(&tls.Config{ServerName: es.SMTPHost}); err != nil {
			return err
		}
	}

	envelopeTo := make([]string, len(sanitizedTo))
	for i, addr := range sanitizedTo {
		envelopeTo[i] = envelopeAddress(addr)
	}
	return deliverViaSMTP(conn, auth, envelopeAddress(sanitizedFrom), envelopeTo, message)
}

// prepareSanitizedEmail sanitizes recipients, subject, body and the sender address,
// and validates that a usable sender address remains after sanitization.
func prepareSanitizedEmail(fromEmail string, to []string, subject, body string, isHTML bool) (sanitizedTo []string, sanitizedSubject, sanitizedBody, sanitizedFrom string, err error) {
	sanitizedSubject = sanitizeHeader(subject)

	sanitizedTo = make([]string, len(to))
	for i, addr := range to {
		sanitizedTo[i] = sanitizeEmailAddress(addr)
	}

	// Plain-text bodies are declared as text/plain, so they are not HTML-escaped:
	// the reader would see the escape codes.
	sanitizedBody = sanitizeBody(body)
	if isHTML {
		sanitizedBody = SanitizeHTMLContent(sanitizedBody)
	}

	// Sanitize FromEmail before SMTP envelope usage
	sanitizedFrom = sanitizeEmailAddress(fromEmail)
	if sanitizedFrom == "" {
		err = fmt.Errorf("invalid or empty sender email after sanitization")
	}

	return sanitizedTo, sanitizedSubject, sanitizedBody, sanitizedFrom, err
}

// buildEmailMessage constructs the raw SMTP message for either an HTML or
// plain text email. With no attachments this is a flat, single-part message
// (used by bulk, templates and OTP); attachments switch to a MIME
// multipart/mixed envelope built by buildMultipartEmailMessage.
func buildEmailMessage(isHTML bool, from string, to []string, subject, body string, attachments []Attachment) (string, error) {
	subject = encodeSubject(subject)
	if len(attachments) == 0 {
		return buildSimpleEmailMessage(isHTML, from, to, subject, body), nil
	}
	return buildMultipartEmailMessage(isHTML, from, to, subject, body, attachments)
}

func buildSimpleEmailMessage(isHTML bool, from string, to []string, subject, body string) string {
	if isHTML {
		return fmt.Sprintf(
			"From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n%s",
			from,
			Join(to, ", "),
			subject,
			body,
		)
	}
	return fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		from,
		Join(to, ", "),
		subject,
		body,
	)
}

// base64LineLength is the classic MIME line-wrap width (RFC 2045 caps a
// body line at 76 characters for base64-encoded content).
const base64LineLength = 76

// buildMultipartEmailMessage builds a multipart/mixed message: one part for
// the HTML/plain body, one base64-encoded part per attachment. Uses
// mime/multipart.Writer for the part/boundary mechanics - it is normally
// reached for HTTP request bodies, but it writes exactly the
// "--boundary\r\nheaders\r\n\r\nbody\r\n" wire format RFC 2046 defines for
// email too, so it's a correct, well-tested way to assemble one here.
func buildMultipartEmailMessage(isHTML bool, from string, to []string, subject, body string, attachments []Attachment) (string, error) {
	var buf strings.Builder
	boundary, err := writeMultipartBody(&buf, isHTML, body, attachments)
	if err != nil {
		return "", err
	}

	headers := fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n",
		from,
		Join(to, ", "),
		subject,
		boundary,
	)
	return headers + buf.String(), nil
}

// writeMultipartBody writes the body part and attachment parts of a
// multipart/mixed message to w and returns the boundary it used. Split out
// of buildMultipartEmailMessage so the underlying writer can be swapped for
// one that fails, letting tests exercise mw.CreatePart/Write/Close errors
// that a real strings.Builder never produces.
func writeMultipartBody(w io.Writer, isHTML bool, body string, attachments []Attachment) (string, error) {
	mw := multipart.NewWriter(w)

	bodyContentType := "text/plain; charset=UTF-8"
	if isHTML {
		bodyContentType = "text/html; charset=UTF-8"
	}
	bodyHeader := textproto.MIMEHeader{}
	bodyHeader.Set("Content-Type", bodyContentType)
	bodyPart, err := mw.CreatePart(bodyHeader)
	if err != nil {
		return "", fmt.Errorf("create message body part: %w", err)
	}
	if _, err := bodyPart.Write([]byte(body)); err != nil {
		return "", fmt.Errorf("write message body part: %w", err)
	}

	for _, att := range attachments {
		if err := writeAttachmentPart(mw, att); err != nil {
			return "", err
		}
	}

	if err := mw.Close(); err != nil {
		return "", fmt.Errorf("close multipart message: %w", err)
	}

	return mw.Boundary(), nil
}

// writeAttachmentPart decodes an attachment's base64 content (validating it
// up front, since a bad ContentBase64 would otherwise silently truncate the
// part) and re-encodes it into the part, line-wrapped as RFC 2045 requires.
func writeAttachmentPart(mw *multipart.Writer, att Attachment) error {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(att.ContentBase64))
	if err != nil {
		return fmt.Errorf("attachment %q: invalid base64 content: %w", att.Filename, err)
	}

	contentType := att.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	// A quote inside the filename would break the quoted-string the header
	// value is wrapped in; sanitizeAttachments already stripped control
	// characters (the injection risk), so only the quote itself is left to
	// neutralize for well-formed output.
	quotedFilename := strings.ReplaceAll(att.Filename, `"`, "'")
	disposition := fmt.Sprintf(`attachment; filename="%s"`, quotedFilename)
	if mime.QEncoding.Encode("utf-8", quotedFilename) != quotedFilename {
		// Non-ASCII names need the RFC 2231 form: filename*=utf-8''...
		disposition = mime.FormatMediaType("attachment", map[string]string{"filename": quotedFilename})
	}

	header := textproto.MIMEHeader{}
	header.Set("Content-Type", contentType)
	header.Set("Content-Transfer-Encoding", "base64")
	header.Set("Content-Disposition", disposition)

	part, err := mw.CreatePart(header)
	if err != nil {
		return fmt.Errorf("attachment %q: create part: %w", att.Filename, err)
	}
	if err := writeBase64Lines(part, decoded); err != nil {
		return fmt.Errorf("attachment %q: write content: %w", att.Filename, err)
	}
	return nil
}

// writeBase64Lines writes data as standard base64, wrapped at
// base64LineLength characters per line - most MTAs tolerate an unwrapped
// line, but wrapping is what the MIME spec actually requires.
func writeBase64Lines(w io.Writer, data []byte) error {
	encoded := base64.StdEncoding.EncodeToString(data)
	for i := 0; i < len(encoded); i += base64LineLength {
		end := min(i+base64LineLength, len(encoded))
		if _, err := w.Write([]byte(encoded[i:end] + "\r\n")); err != nil {
			return err
		}
	}
	return nil
}

// deliverViaSMTP authenticates and transmits the message over an already-connected SMTP client.
func deliverViaSMTP(conn SmtpClient, auth smtp.Auth, from string, to []string, message string) error {
	// Authenticate
	if err := conn.Auth(auth); err != nil {
		return err
	}

	// Send email
	if err := conn.Mail(from); err != nil {
		return err
	}

	for _, addr := range to {
		if err := conn.Rcpt(addr); err != nil {
			return err
		}
	}

	writer, err := conn.Data()
	if err != nil {
		return err
	}

	// message is built exclusively from values that already passed through
	// prepareSanitizedEmail (header/body sanitization) and the fail-closed
	// verifySanitizedForSMTP gate in SendEmail before deliverViaSMTP was ever
	// called, so no unsanitized input reaches the wire here. The CodeQL
	// go/email-injection query has no sanitizer/barrier model (it is a plain
	// source->sink taint query - see EmailInjectionCustomizations.qll), so it
	// cannot recognize that sanitization even though it is applied upstream.
	// codeql[go/email-injection]
	if _, err := writer.Write([]byte(message)); err != nil {
		return err
	}

	if err := writer.Close(); err != nil {
		return err
	}

	return conn.Quit()
}

// SmtpClient abstracts the subset of smtp.Client used by SendEmail
type SmtpClient interface {
	StartTLS(config *tls.Config) error
	Auth(a smtp.Auth) error
	Mail(from string) error
	Rcpt(to string) error
	Data() (io.WriteCloser, error)
	Close() error
	Quit() error
}

func (es *EmailService) SendBulkEmail(recipients []string, subject, body string, isHTML bool) ([]string, error) {
	if es.SendBulkEmailFunc != nil {
		return es.SendBulkEmailFunc(recipients, subject, body, isHTML)
	}
	var failedEmails []string
	var wg sync.WaitGroup
	var mu sync.Mutex

	es.mutex.RLock()
	batchSize := es.BulkBatchSize
	es.mutex.RUnlock()
	if batchSize <= 0 {
		batchSize = 10
	}
	semaphore := make(chan struct{}, batchSize)

	for _, recipient := range recipients {
		if !IsValidEmail(recipient) {
			mu.Lock()
			failedEmails = append(failedEmails, recipient)
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(email string) {
			defer wg.Done()
			semaphore <- struct{}{}        // Acquire semaphore
			defer func() { <-semaphore }() // Release semaphore

			err := es.SendEmail([]string{email}, subject, body, isHTML, nil)
			if err != nil {
				mu.Lock()
				failedEmails = append(failedEmails, email)
				mu.Unlock()
			}
		}(recipient)
	}

	wg.Wait()
	return failedEmails, nil
}

func (es *EmailService) GenerateAndSendOTP(to string, expiryMinutes int) (string, error) {
	// Validate email address before storing/sending
	if !IsValidEmail(to) {
		return "", fmt.Errorf("invalid email address")
	}

	// Generate random OTP
	otp := GenerateOTP()

	// Create OTP entry
	expiryTime := time.Now().Add(time.Duration(expiryMinutes) * time.Minute)
	otpEntry := OTPEntry{
		Code:    otp,
		Email:   to,
		Created: time.Now(),
		Expiry:  expiryTime,
	}

	// Store OTP
	es.mutex.Lock()
	es.otpStore[fmt.Sprintf("%s:%s", to, otp)] = otpEntry
	es.mutex.Unlock()

	// Use template for OTP email
	templateData := map[string]interface{}{
		"otp":    otp,
		"expiry": expiryMinutes,
	}

	err := es.SendTemplateEmail([]string{to}, "otp_template", templateData)
	if err != nil {
		return "", err
	}

	return otp, nil
}

func (es *EmailService) VerifyOTP(email, otp string) bool {
	key := fmt.Sprintf("%s:%s", email, otp)
	es.mutex.Lock()
	defer es.mutex.Unlock()

	entry, exists := es.otpStore[key]
	if !exists || time.Now().After(entry.Expiry) {
		return false
	}
	delete(es.otpStore, key)
	return true
}

func (es *EmailService) SendTransactionalEmail(request *EmailRequest) error {
	// Validate recipient list regardless of template usage
	if !IsValidEmailList(request.To) {
		return fmt.Errorf("invalid recipient email(s)")
	}

	// Process template if provided
	subject := request.Subject
	body := request.Body

	if request.Template != "" {
		renderedSubject, renderedBody, err := es.RenderTemplate(request.Template, request.TemplateData)
		if err != nil {
			return fmt.Errorf("failed to render template: %w", err)
		}
		subject = renderedSubject
		body = renderedBody
	}

	// Sanitize subject and body before passing to SendEmail
	sanitizedSubject := sanitizeHeader(subject)
	sanitizedBody := sanitizeBody(body)

	return es.sendEmail(request.FromName, request.To, sanitizedSubject, sanitizedBody, request.IsHTML, request.Attachments)
}

func (es *EmailService) cleanupExpiredOTPs() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for range ticker.C {
		es.mutex.Lock()
		for key, entry := range es.otpStore {
			if time.Now().After(entry.Expiry) {
				delete(es.otpStore, key)
			}
		}
		es.mutex.Unlock()
	}
}

func Join(elements []string, sep string) string {
	return strings.Join(elements, sep)
}
