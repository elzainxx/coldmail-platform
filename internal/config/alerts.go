package config

import (
	"fmt"

	"github.com/coldmail-platform/platform/internal/alerts"
)

// THE ALERT DIALS (Phase 8, chunks A4 and B2; consumers: internal/alerts and internal/breakglass, built by internal/app in alerts.go; Docs/alerts.md). Alerts are sent as JSON to PLATFORM_ALERT_WEBHOOK_URL (empty: they
// are only logged), signed when PLATFORM_ALERT_WEBHOOK_SECRET is set, kept from repeating for PLATFORM_ALERT_DEDUPE_MINUTES, and each delivery attempt gets PLATFORM_ALERT_TIMEOUT_SECONDS. The break-glass watch asks
// module 3 every PLATFORM_BREAKGLASS_PROBE_SECONDS whether its credential reveal route is mounted and raises `break_glass_on` once it has been on for PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES.
const (
	VarAlertWebhookURL             = "PLATFORM_ALERT_WEBHOOK_URL"
	VarAlertWebhookSecret          = "PLATFORM_ALERT_WEBHOOK_SECRET"
	VarAlertDedupeMinutes          = "PLATFORM_ALERT_DEDUPE_MINUTES"
	VarAlertTimeoutSeconds         = "PLATFORM_ALERT_TIMEOUT_SECONDS"
	VarBreakGlassAlertAfterMinutes = "PLATFORM_BREAKGLASS_ALERT_AFTER_MINUTES"
	VarBreakGlassProbeSeconds      = "PLATFORM_BREAKGLASS_PROBE_SECONDS"
)

// The bounds of the alert dials. The first two are the bounds internal/alerts holds a Webhook to (MaxDedupeWindow is a day, MaxTimeout a minute; pinned equal by a test); a break-glass route that has been on for
// zero minutes is an alert at the first probe that sees it, and a week is the longest it may be left before it is called an alert at all; a probe is at most every ten seconds and at least every hour.
const (
	maxAlertDedupeMinutes = 1440
	maxAlertTimeoutSec    = 60

	maxBreakGlassAfterMin = 10080

	MinBreakGlassProbeSeconds = 10
	maxBreakGlassProbeSec     = 3600
)

var (
	alertWebhookURLDoc    = fmt.Sprintf("Where alerts are sent: an `https://` address (or `http://` only on a private network: a loopback, private or link-local address, `localhost`, a name ending `.localhost`, `.test`, `.internal` or `.local`, or a one-word service name such as `alerts-sink`), with no user name or password, no fragment and at most %d bytes of printable ASCII. Every alert is then one JSON `POST` (`kind`, `key`, `severity`, `summary`, `detail`, `instance`, `at`; `Docs/alerts.md`), at most one in flight, retried after 1, 4 and 16 seconds when the receiver does not answer or answers 408, 425, 429 or 5xx, never following a redirect, with a queue of 64 whose newest alert is dropped when it is full. Treat the address as a secret (receivers often put a token in it): it is never logged, only its host is. The default (unset) means nothing is sent anywhere: every alert is written to the log, at `warn` or `error`, once per dedupe window per key. A value that breaks the rules stops the service at start-up (exit status 2, naming this variable and never the value). Consumed by `internal/app` (`alerts.NewWebhook`, the notifier of the job engine, the break-glass watch and `POST /v1/admin/alerts/test`). Never printed or logged.", alerts.MaxURLBytes)
	alertWebhookSecretDoc = fmt.Sprintf("The secret that signs every alert: the body is sent with `X-Alert-Timestamp` (Unix seconds) and `X-Alert-Signature: sha256=` and the hexadecimal HMAC-SHA256, under this secret, of the timestamp, a full stop and the exact body bytes (a receiver's check is in `Docs/alerts.md`). %d to %d bytes of printable ASCII with no spaces (64 random hexadecimal characters are plenty). It needs `PLATFORM_ALERT_WEBHOOK_URL` (set without it, the service refuses to start). The default (unset) means alerts are sent unsigned. Consumed by `internal/app` (`alerts.WebhookConfig.Secret`). Never printed or logged.", alerts.MinSecretBytes, alerts.MaxSecretBytes)
	alertDedupeDoc        = fmt.Sprintf("Minutes the same alert key is kept from being raised again: the first alert with a key is delivered (or logged) and the same key is dropped for this long, so a condition that stays true is reported again once per window and not on every pass of a loop. A key whose delivery failed for good is kept for at most 5 minutes. Each platform instance has its own memory. Integer, 1 to %d. Consumed by `internal/app` (`alerts.WebhookConfig.DedupeWindow`).", maxAlertDedupeMinutes)
	alertTimeoutDoc       = fmt.Sprintf("Seconds one delivery attempt to the alert webhook may take, the answer included, before it counts as failed and is retried. Integer, 1 to %d. Consumed by `internal/app` (`alerts.WebhookConfig.Timeout`).", maxAlertTimeoutSec)
	breakGlassAlertDoc    = fmt.Sprintf("Minutes module 3's credential break-glass route (`ADMIN_BREAK_GLASS=enabled` in module 3) may stay enabled before the platform raises the critical alert `break_glass_on` (and again every dedupe window while it stays on). The platform learns whether the route is mounted by the probe of `PLATFORM_BREAKGLASS_PROBE_SECONDS`, in every instance; the route is off in production and a log warning and the admin console's banner show it from the first probe that finds it on. 0 raises the alert at the first probe that finds it on. Integer, 0 to %d. Consumed by `internal/app` (`breakglass.WatchConfig.AlertAfter`).", maxBreakGlassAfterMin)
	breakGlassProbeDoc    = fmt.Sprintf("Seconds between the probes that ask module 3 whether its credential break-glass route is mounted: a read-only `GET` of the route with no credential, which module 3 answers 405 when the route exists and 404 when it does not (any other answer, or none, is `unknown`, never `off`). The first probe is made at start. Every instance probes. Integer, %d to %d. Consumed by `internal/app` (`breakglass.WatchConfig.Every`).", MinBreakGlassProbeSeconds, maxBreakGlassProbeSec)
)

// alertsCrossCheck is the rule that joins two alert dials: the secret signs for an address, so it needs one.
func alertsCrossCheck(c Config) []Problem {
	if c.AlertWebhookSecret != "" && c.AlertWebhookURL == "" {
		return []Problem{{Name: VarAlertWebhookSecret, Reason: "is not usable without " + VarAlertWebhookURL + ": it signs the alerts sent to that address"}}
	}
	return nil
}

// loadAlertURL judges PLATFORM_ALERT_WEBHOOK_URL by the rules of internal/alerts. The reason it gives is the rule's fixed sentence; the value never appears in it.
func loadAlertURL(raw string) (Secret, string) {
	if _, err := alerts.ParseWebhookURL(raw); err != nil {
		return "", err.Error()
	}
	return Secret(raw), ""
}
