package app

import (
	"context"
	"errors"
	"log/slog"

	"github.com/coldmail-platform/platform/internal/adminapi"
	"github.com/coldmail-platform/platform/internal/alerts"
	"github.com/coldmail-platform/platform/internal/breakglass"
	"github.com/coldmail-platform/platform/internal/config"
	"github.com/coldmail-platform/platform/internal/modclient"
)

// THE ALERT ENGINE AND THE BREAK-GLASS WATCH IN THE SERVICE (Phase 8, chunk A4; Docs/alerts.md). One alerts.Webhook is the Notifier of the whole process: every part that raises an alert (the job engine, the
// break-glass watch, the test route of the admin API, and later the conditions of chunk B2) is handed THE SAME Notifier, so there is one dedupe memory, one queue and one worker per instance. With no
// PLATFORM_ALERT_WEBHOOK_URL it only logs; it never blocks and never fails its caller.
//
// THE HOOKS (all in this file or one line in app.go): newAlerts builds the bundle once the instance's name is known and Run keeps it in apiDeps.Alerts; the rest of the wiring asks the bundle, never the
// Webhook directly:
//
//	deps.Alerts.Notifier()    the alerts.Notifier to hand to anything that raises alerts (never nil: alerts.Nop when there is no bundle, as in a test that builds apiDeps by hand)
//	deps.Alerts.Sender()      what the admin API's test route sends through (nil when there is no bundle)
//	deps.Alerts.Watch()       the break-glass watch's status for the admin API (nil when module 3 cannot be asked)
//	deps.Alerts.Background()  the functions runLoops runs beside the loops: the webhook's worker (stopped and drained on shutdown) and the watch (read-only, in EVERY instance)

// alertsBundle is the alert engine and the break-glass watch of one process.
type alertsBundle struct {
	// Webhook is the notifier: always set in a bundle newAlerts returned.
	Webhook *alerts.Webhook
	// Watcher is the break-glass watch; nil when module 3's address or operator key is not set (a process that cannot ask module 3 has nothing to watch: the admin API then says `unknown`).
	Watcher *breakglass.Watcher
}

// newAlerts builds the alert engine from cfg, and the watch when module 3 can be asked. instance is this instance's name (the `instance` of every alert). An address, a secret or a setting that the alert
// package refuses is a configuration error naming the variable (exit status 2), and its text holds none of the values.
func newAlerts(cfg config.Config, instance string, log *slog.Logger) (*alertsBundle, error) {
	hook, err := alerts.NewWebhook(alerts.WebhookConfig{
		URL:          cfg.AlertWebhookURL.Reveal(),
		Secret:       cfg.AlertWebhookSecret.Reveal(),
		DedupeWindow: cfg.AlertDedupe,
		Timeout:      cfg.AlertTimeout,
		Instance:     instance,
	}, log)
	if err != nil {
		return nil, &config.Error{Problems: []config.Problem{{Name: alertVariable(err), Reason: err.Error()}}}
	}
	b := &alertsBundle{Webhook: hook}
	if cfg.M3URL == "" || cfg.M3AdminToken.Reveal() == "" {
		log.Info("the break-glass watch is not started: module 3 cannot be asked in this process", "set", config.VarM3URL+" and "+config.VarM3AdminToken)
		return b, nil
	}
	probe, err := breakglass.NewProbe(cfg.M3URL, cfg.M3AdminToken, nil, modclient.FromConfig(cfg))
	if err != nil {
		return nil, &config.Error{Problems: []config.Problem{{Name: config.VarM3URL, Reason: "is not usable by the module 3 break-glass probe: " + modclientWord(err)}}}
	}
	b.Watcher, err = breakglass.NewWatcher(breakglass.WatchConfig{
		Prober:     probe,
		Notifier:   hook,
		Every:      cfg.BreakGlassProbe,
		AlertAfter: cfg.BreakGlassAlertAfter,
		Log:        log.With("loop", "breakglass"), // a loop writes a `loop` attribute and never a request id it does not have (Phase 8 B2)
	})
	if err != nil {
		return nil, &config.Error{Problems: []config.Problem{{Name: config.VarBreakGlassProbeSeconds, Reason: err.Error()}}}
	}
	return b, nil
}

// alertVariable names the dial an alert package refusal is about.
func alertVariable(err error) string {
	switch {
	case errors.Is(err, alerts.ErrSecretWithoutURL), errors.Is(err, alerts.ErrSecretShape):
		return config.VarAlertWebhookSecret
	case errors.Is(err, alerts.ErrConfigRange):
		return config.VarAlertDedupeMinutes
	}
	return config.VarAlertWebhookURL // the address rules of url.go
}

// Notifier is what everything that raises alerts is handed. It is never nil: a nil bundle (apiDeps built by hand in a test) or one without a webhook gives alerts.Nop.
func (b *alertsBundle) Notifier() alerts.Notifier {
	if b == nil || b.Webhook == nil {
		return alerts.Nop
	}
	return b.Webhook
}

// Sender is the alert engine as the admin API's test route needs it; nil (a nil INTERFACE, not a typed nil) when there is none.
func (b *alertsBundle) Sender() adminapi.AlertSender {
	if b == nil || b.Webhook == nil {
		return nil
	}
	return b.Webhook
}

// Stats are the alert engine's counters (raised, delivered, failed, dropped, deduplicated, retried, per kind) for the metrics endpoint of chunk B2: `deps.Alerts.Stats()`. A bundle with no engine reports zeros.
func (b *alertsBundle) Stats() alerts.Stats {
	if b == nil || b.Webhook == nil {
		return alerts.Stats{ByKind: map[string]alerts.KindStats{}}
	}
	return b.Webhook.Stats()
}

// Watch is the break-glass watch as the admin API needs it; nil (a nil interface) when there is none.
func (b *alertsBundle) Watch() adminapi.BreakGlassWatch {
	if b == nil || b.Watcher == nil {
		return nil
	}
	return b.Watcher
}

// Background returns the functions runLoops runs until the loops' context ends: the webhook's worker, which on the end of that context delivers what it can within two seconds and stops (it is stopped AFTER the
// job engine, which may raise an alert in its last step), and the break-glass watch, which probes at once and then every PLATFORM_BREAKGLASS_PROBE_SECONDS and only reads.
func (b *alertsBundle) Background() []func(context.Context) {
	if b == nil {
		return nil
	}
	var out []func(context.Context)
	if b.Webhook != nil {
		hook := b.Webhook
		out = append(out, func(ctx context.Context) {
			hook.Start(ctx)
			<-ctx.Done()
			hook.Close() // waits for the worker's drain, at most about three seconds
		})
	}
	if b.Watcher != nil {
		out = append(out, b.Watcher.Run)
	}
	return out
}
