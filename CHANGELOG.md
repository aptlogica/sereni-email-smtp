# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]
- Initial open-source hygiene files added.

### Added
- `EMAIL_API_KEY`: when set, `/api/v1/email` endpoints require a matching `X-API-Key` header. When it is not set, the service logs a warning at startup. **A future release will require it.**
- `from_name` on `/api/v1/email/send`, and `FROM_NAME` as the default sender name for all emails.
- `SMTP_TLS_MODE`: `starttls` (default) or `implicit` for port 465. Unknown values stop the service at startup.

### Changed
- SMTP connections now time out: 30 seconds to connect and 5 minutes for the rest of the session.
- Plain-text emails declare `Content-Type: text/plain; charset=UTF-8`.

### Fixed
- Non-ASCII subjects and attachment names are encoded so they display correctly.
- Plain-text bodies are no longer HTML-escaped (`Don't` was sent as `Don&#39;t`).
- SMTP sender and recipient commands use the bare address when a display name is included.
- The `dev-env` and `test-email` Makefile targets.
