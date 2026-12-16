# Email fix plan: gaps

Gaps found when comparing the fix plan (fixes 3, 5, 7 and 12) with the code on `master` at `8068fd7`, checked on 2026-12-15. None of the planned changes were in the code at that point. All checked items below have since been implemented.

| Fix | What the plan covers |
|---|---|
| 3 | API key check on `/api/v1/email` |
| 5 | Sender name (`from_name`) |
| 7 | Implicit TLS for port 465 (`SMTP_TLS_MODE`) and removing MailHog |
| 12 | Encoding non-ASCII subjects |

## Must fix

### Fix 5: sender name

- [x] **Use only the bare address in SMTP commands.** If `FROM_EMAIL` is `Sereni <a@b.com>`, the whole string is passed to MAIL FROM today. Recipients in that form also pass validation and reach RCPT TO unchanged. Parse each address and use only the bare part for both commands.
- [x] **Carry `from_name` through to the message.** `SendEmail` has no parameter for it, and `SendEmailFunc` has the same signature and is used widely in tests. Add an internal send function that takes the name, and keep `SendEmail` as a wrapper.
- [x] **Keep the plain address when there is no name.** `mail.Address` with an empty name changes `a@b.com` to `<a@b.com>` in the From header.

### Fix 7: implicit TLS

- [x] **Pass the TLS mode to the email service.** `cmd/server/main.go` is missing from the plan's file list, and `NewEmailService` has no TLS setting. Use a field or setter, because changing the constructor would break many existing calls.
- [x] **Add a connection timeout.** `smtp.Dial` was still waiting after 8 seconds on a server that sent nothing, which is how port 465 fails today. Plain `tls.Dial` has no timeout either. Use a dialer with a timeout for both modes.
- [x] **Define default and invalid values.** Default to `starttls`, stop at startup on an unknown value, and warn if port 465 is used with `starttls`.

### Fix 12: character encoding

- [x] **Declare the charset on plain-text emails.** They have no `MIME-Version` or `Content-Type` header, so `’` in the body can still show wrongly after the subject is fixed. Add `Content-Type: text/plain; charset=UTF-8` in `buildSimpleEmailMessage`.
- [x] **Stop HTML-escaping plain-text bodies.** `Don't "quote"` is sent as `Don&#39;t &#34;quote&#34;`, and readers see those codes. The escaping is in `prepareSanitizedEmail`. Check for tests that expect it.
- [x] **Encode the subject in both message builders.** Do it in `buildSimpleEmailMessage` and `buildMultipartEmailMessage`, after the `verifySanitizedForSMTP` check.
- [x] **Encode attachment names.** Names such as `résumé.pdf` are sent raw in `Content-Disposition`.

## Decisions made

| Fix | Decision |
|---|---|
| 5 | `FROM_NAME` is the default sender name for all emails; `from_name` on a send request overrides it. |
| 3 | A bad API key returns 401 with the code `invalid_api_key`, so callers can tell it from a wrong OTP. |
| 3 | The setting is named `EMAIL_API_KEY` instead of `API_KEY`, so an unrelated variable cannot turn the check on. |
| 3 | `X-API-Key` was not added to the CORS headers, because the key must not be used from browsers. |

Still open: list the services that call this API, and choose the release that will require the key.

## Supporting changes

### Makefile

- [x] `dev-env` also starts `redis`, which is not in `docker-compose.yml`. Removing only MailHog leaves the target broken.
- [x] `docker-run` needs to pass the new environment variables.
- [x] `test-email` posts to `/send` instead of `/api/v1/email/send`, and needs to send the API key.

### Tests

- [x] API key: correct, wrong, missing, and not configured (allowed with a warning). `/health` stays open.
- [x] Sender name: with and without a name, non-ASCII names, line breaks in the name, and a bare address in MAIL FROM.
- [x] TLS: `implicit` skips STARTTLS, `starttls` behaves as today, an invalid mode stops startup, and a silent server times out.
- [x] Encoding: non-ASCII subject with and without attachments, ASCII subject unchanged, and plain-text body with quotes and `’`.

### Documentation

- [x] Add the new settings to `.env.example` and the README.
- [x] Add the API key and `from_name` to the Swagger docs.
- [x] Add the changes to `CHANGELOG.md`, including the future API key requirement.
