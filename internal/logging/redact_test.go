package logging

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

// The redaction net (redact.go): the value of an attribute whose KEY looks like a secret is replaced, whatever the value is. Every test has its paired control: the same call through a logger with no net (a plain
// slog handler) DOES write the canary, so the absence in the other is the net's doing; and a name that is not secret is kept.

const canary = "CANARY-redact-7731"

func TestIsSecretKey_TheNineWordsOfTheBriefAndTheirSpellings(t *testing.T) {
	secret := []string{
		"password", "Password", "PASSWORD", "passwd", "user_password", "new-password", "passwordHash", "db.password",
		"token", "access_token", "refresh-token", "refreshToken", "accessToken", "id_token", "bearer", "totp_code", "csrf_token",
		"secret", "client_secret", "jwt_secret", "m1_key_secret",
		"key", "api_key", "apiKey", "APIKey", "apikey", "private_key", "idempotency_key", "x-api-key", "m3_admin_token",
		"authorization", "Authorization", "proxy_authorization",
		"cookie", "set-cookie", "Cookie", "setcookie", "session_cookie",
		"credential", "credentials", "db_credentials",
		"code", "enrolment_code", "error_code", "totp", "otp",
		"email", "user_email", "emails", "emailAddress", "to_email",
	}
	for _, k := range secret {
		if !IsSecretKey(k) {
			t.Errorf("IsSecretKey(%q) = false: the value would be written to the log", k)
		}
	}
	// the control: names that say nothing of a secret are kept (the net is not a blanket)
	plain := []string{
		"", "msg", "level", "time", "request_id", "route", "method", "status", "duration_ms", "bytes", "user_id", "job", "module", "instance", "version", "addr", "host", "loop", "kind", "reason", "error", "rows",
		"keyboard", "monkey", "codec", "decode", "encoder", "tokenizer", "secretary", "mailbox", "emailed", "passport", "cookiejar", "authors", "status_line",
	}
	for _, k := range plain {
		if IsSecretKey(k) {
			t.Errorf("IsSecretKey(%q) = true: a harmless name was redacted", k)
		}
	}
}

func TestIsSecretKey_ANameThatSaysItHoldsAnIdOrANumberOfTheThingIsKept(t *testing.T) {
	kept := []string{"key_id", "token_id", "key_version", "m1_key_version", "token_count", "secret_length", "password_len", "code_size", "keys_count", "credential_age", "token_ttl", "cookie_set", "secret_state", "email_count", "token_expires_at"}
	for _, k := range kept {
		if IsSecretKey(k) {
			t.Errorf("IsSecretKey(%q) = true, want false: it names an id, a count or a time of the thing, not the thing", k)
		}
	}
	// the control: the same words with no such last word are the thing itself
	for _, k := range []string{"key", "token", "password", "secret", "code", "email", "key_value", "token_value", "password_hash", "secret_text", "code_text", "email_body"} {
		if !IsSecretKey(k) {
			t.Errorf("IsSecretKey(%q) = false", k)
		}
	}
	// a lone benign word is not a secret and a lone secret word is: the exemption needs a name AND a word of the thing
	if IsSecretKey("count") || IsSecretKey("id") || !IsSecretKey("key") {
		t.Error("a lone word was judged by the exemption")
	}
}

func TestLogger_ASecretShapedKeyHasItsValueReplacedInBothFormats(t *testing.T) {
	for _, format := range []string{FormatJSON, FormatText} {
		var buf bytes.Buffer
		log, err := NewWith(Options{Level: "debug", Format: format}, &buf)
		if err != nil {
			t.Fatal(err)
		}
		log.Info("secrets", "password", canary, "token", canary, "secret", canary, "key", canary, "authorization", "Bearer "+canary, "cookie", canary, "credential", canary, "code", canary, "email", canary+"@example.test",
			"refresh_token", canary, "apiKey", canary)
		log.Info("kept", "route", "/v1/jobs", "status", 200)
		out := buf.String()
		if strings.Contains(out, canary) {
			t.Fatalf("%s: the canary reached the log:\n%s", format, out)
		}
		if n := strings.Count(out, RedactedText); n != 11 {
			t.Errorf("%s: %d values were replaced, want 11:\n%s", format, n, out)
		}
		if !strings.Contains(out, "/v1/jobs") || !strings.Contains(out, "200") {
			t.Errorf("%s: an ordinary attribute was lost:\n%s", format, out)
		}

		// the control: the same call through a plain handler writes the canary, so the replacement above was the net's
		var plain bytes.Buffer
		var h slog.Handler = slog.NewJSONHandler(&plain, nil)
		if format == FormatText {
			h = slog.NewTextHandler(&plain, nil)
		}
		slog.New(h).Info("secrets", "password", canary, "token", canary)
		if !strings.Contains(plain.String(), canary) {
			t.Fatalf("%s: control failed: a plain slog handler did not write the canary", format)
		}
	}
}

func TestLogger_TheNetReachesEveryWayAnAttributeCanBeAdded(t *testing.T) {
	var buf bytes.Buffer
	log, err := New("debug", &buf)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRequestID(context.Background(), "req_1")
	log.With("password", canary).InfoContext(ctx, "with")                                               // an attribute of the logger itself
	log.WithGroup("credentials").InfoContext(ctx, "group", "anything", canary)                          // an ordinary name inside a secret group
	log.InfoContext(ctx, "nested", slog.Group("outer", slog.String("token", canary)))                   // a secret name inside an ordinary group
	log.LogAttrs(ctx, slog.LevelInfo, "attrs", slog.String("secret", canary), slog.Int("code", 123456)) // another kind of value than a string
	log.Log(ctx, slog.LevelWarn, "any", "Authorization", canary)
	if out := buf.String(); strings.Contains(out, canary) || strings.Contains(out, "123456") {
		t.Fatalf("a secret reached the log:\n%s", out)
	}
	got := lines(t, &buf)
	if len(got) != 5 {
		t.Fatalf("%d lines, want 5", len(got))
	}
	for i, l := range got {
		if i == 1 { // a logger with a group puts every attribute of the call, the request id too, inside the group (slog's rule); nothing of the platform logs through a group
			continue
		}
		if l[RequestIDKey] != "req_1" {
			t.Errorf("line %d lost the request id: %v", i, l)
		}
	}
}

func TestLogger_AGroupNamedLikeASecretRedactsWhatIsInsideAndAnOrdinaryOneKeepsIt(t *testing.T) {
	var buf bytes.Buffer
	log, _ := New("info", &buf)
	log.Info("g", slog.Group("headers", slog.String("accept", "text/html")), slog.Group("credentials", slog.String("user", "someone")))
	got := lines(t, &buf)
	hdr, _ := got[0]["headers"].(map[string]any)
	cred, _ := got[0]["credentials"].(map[string]any)
	if hdr["accept"] != "text/html" || cred["user"] != RedactedText {
		t.Fatalf("groups: headers %v credentials %v", hdr, cred)
	}
}

func TestLogger_TheTimeKeyIsStillUTCAndTheBuiltInKeysAreNeverRedacted(t *testing.T) {
	var buf bytes.Buffer
	log, _ := New("info", &buf)
	log.Info("a message that says token and password")
	l := lines(t, &buf)[0]
	if ts, _ := l["time"].(string); !strings.HasSuffix(ts, "Z") {
		t.Errorf("time %v is not UTC", l["time"])
	}
	if l["msg"] != "a message that says token and password" || l["level"] != "INFO" {
		t.Errorf("a built-in key was changed: %v", l)
	}
}

func TestSafeKey_OnlyTheBareKeyOfAnAlertIsKept(t *testing.T) {
	safe := func(v string) bool { return strings.HasPrefix(v, "job_stale:") || v == "break_glass_on" }
	var buf bytes.Buffer
	log, err := NewWith(Options{Level: "info", SafeKey: safe}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("alert raised", "kind", "job_stale", "key", "job_stale:42")
	log.Info("not an alert", "key", canary)
	log.Info("other name", "api_key", "job_stale:42")
	log.Info("grouped", slog.Group("g", slog.String("key", "job_stale:42")))
	log.Info("an int", "key", 7)
	out := buf.String()
	if strings.Count(out, "job_stale:42") != 1 {
		t.Errorf("the key of the alert was not kept exactly once:\n%s", out)
	}
	if strings.Contains(out, canary) {
		t.Errorf("a bare key that is not an alert's reached the log:\n%s", out)
	}
	// the control: with no SafeKey the alert's key is redacted too, so the exemption is what kept it above
	var plain bytes.Buffer
	l2, _ := New("info", &plain)
	l2.Info("alert raised", "kind", "job_stale", "key", "job_stale:42")
	if strings.Contains(plain.String(), "job_stale:42") {
		t.Errorf("control failed: a bare key was kept with no SafeKey:\n%s", plain.String())
	}
}

func TestParseFormat_VocabularyAndTheErrorNeverEchoes(t *testing.T) {
	for in, want := range map[string]string{"": FormatJSON, "json": FormatJSON, " JSON ": FormatJSON, "text": FormatText, "Text": FormatText} {
		if got, err := ParseFormat(in); err != nil || got != want {
			t.Errorf("ParseFormat(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	_, err := ParseFormat("yaml-CANARY")
	if err == nil || strings.Contains(err.Error(), "CANARY") {
		t.Fatalf("an unknown format: %v", err)
	}
	for _, n := range FormatNames() {
		if !strings.Contains(err.Error(), n) {
			t.Errorf("the error does not list %q: %v", n, err)
		}
	}
	if _, err := NewWith(Options{Level: "info", Format: "xml"}, &bytes.Buffer{}); err == nil {
		t.Error("NewWith accepted an unknown format")
	}
}

func TestNewWith_TheTextFormatIsNotJSONAndStillCarriesTheRequestID(t *testing.T) {
	var buf bytes.Buffer
	log, err := NewWith(Options{Level: "info", Format: FormatText}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	log.InfoContext(WithRequestID(context.Background(), "req_text"), "hello", "k", "v")
	out := buf.String()
	if strings.HasPrefix(strings.TrimSpace(out), "{") || !strings.Contains(out, "msg=hello") || !strings.Contains(out, "request_id=req_text") || !strings.Contains(out, "k=v") {
		t.Fatalf("text output = %q", out)
	}
	if Contextual(log) != log {
		t.Error("the text logger is not a context logger")
	}
}
