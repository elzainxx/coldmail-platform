package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"
)

// THE WEBHOOK NOTIFIER (Phase 8, Docs/phase-8-spec.md decision 6; the receiver's side is Docs/alerts.md). One Webhook is the Notifier of a whole process:
//
//   - Notify (and Submit) NEVER block, never return an error and never panic: an alert is a report, not a step. The alert is judged, its detail is filtered (detail.go), it is deduplicated by its Key within
//     DedupeWindow, and it is put on a queue of QueueSize places; a FULL queue drops the NEWEST alert and counts it (Stats.Dropped), so a dead receiver can never make the platform slower or bigger.
//   - ONE worker goroutine (Start, stopped by Close or by the context of Start) takes the queue in order and POSTs each alert as JSON, at most one in flight. A delivery that fails in a way that may pass (no
//     answer, a timeout, a 408, 425, 429 or 5xx) is tried again after 1, 4 and 16 seconds (Retries, BackoffBase); any other answer is final. A delivery that has failed for good is logged ONCE, at error, with the
//     alert's kind and key, the status and one word for why. Redirects are never followed (a 3xx is a failure), the answer's body is read to at most 4 KiB and thrown away, and no proxy is used.
//   - With NO address (URL empty) nothing is sent anywhere: every alert is logged at warn (a warning) or error (a critical) with its kind and key, once per dedupe window per key. That is the whole alert
//     engine of a deployment that has not set a webhook yet, and it is what an operator sees in the log.
//   - THE ADDRESS AND THE SECRET ARE NEVER LOGGED. The address is judged by ParseWebhookURL at New; only its host is ever written down. A transport error is reduced to ONE WORD (net/http's own text names the
//     address). The secret signs the body (HMAC-SHA256 of `timestamp + "." + body`, header X-Alert-Signature) and appears nowhere.
//
// WHAT IS NOT CHECKED, said plainly: that the receiver acts on an alert (the platform learns only the status it answered); that two instances do not both raise the same condition (each instance has its own
// dedupe memory and its own queue; the conditions that must be raised once are raised by the leader's loop); and that an alert survives a restart (the queue and the dedupe memory are in memory).

// The defaults and bounds of WebhookConfig.
const (
	DefaultDedupeWindow = 30 * time.Minute
	DefaultTimeout      = 5 * time.Second
	DefaultQueueSize    = 64
	DefaultRetries      = 3
	DefaultBackoffBase  = time.Second

	MaxDedupeWindow = 24 * time.Hour
	MaxTimeout      = 60 * time.Second
	MaxQueueSize    = 10000
	MaxRetries      = 6

	// MinSecretBytes and MaxSecretBytes bound PLATFORM_ALERT_WEBHOOK_SECRET: at least the size of the HMAC-SHA256 output, printable ASCII with no space.
	MinSecretBytes = 32
	MaxSecretBytes = 256

	// backoffFactor is the growth of the wait between two tries: 1 s, 4 s, 16 s with the default base.
	backoffFactor = 4
	// maxResponseBytes is how much of the receiver's answer is read before it is thrown away. Never logged.
	maxResponseBytes = 4096
	// closeWait is how long Close (and the end of the context of Start) gives the worker to deliver what it can.
	closeWait = 2 * time.Second
	// failedHold is how long a key whose delivery failed for good is kept from being raised again (so a dead receiver is not asked again by every pass of a loop), at most the dedupe window.
	failedHold = 5 * time.Minute
	// maxKeyBytes and maxSummaryChars bound what an alert may say of itself.
	maxKeyBytes     = 200
	maxSummaryChars = 300
	// maxSeen bounds the dedupe memory: past it the oldest entries go.
	maxSeen = 4096
	// pruneEvery is how often (at most) expired dedupe entries are swept.
	pruneEvery = time.Minute

	userAgent = "coldmail-platform-alerts/1"
)

// The names of the two headers a receiver verifies with (Docs/alerts.md).
const (
	HeaderSignature = "X-Alert-Signature"
	HeaderTimestamp = "X-Alert-Timestamp"
)

// The refusals of NewWebhook besides the address's own (url.go). Fixed sentences.
var (
	ErrSecretWithoutURL = errors.New("an alert webhook secret needs an alert webhook address to sign for")
	ErrSecretShape      = errors.New("the alert webhook secret must be 32 to 256 characters of printable ASCII with no space")
	ErrConfigRange      = errors.New("an alert webhook setting is out of range (dedupe window up to 24 hours, timeout up to 60 seconds, queue 1 to 10000, retries up to 6)")
)

// ValidSecret is the rule PLATFORM_ALERT_WEBHOOK_SECRET is held to, here and in internal/config.
func ValidSecret(s string) bool {
	if len(s) < MinSecretBytes || len(s) > MaxSecretBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// WebhookConfig is what a Webhook is built from. It prints without its address and secret for every verb.
type WebhookConfig struct {
	// URL is the webhook address (https, or http on a private network: ParseWebhookURL). Empty means no delivery: alerts are only logged. It is a secret of a kind: it is never logged, only its host.
	URL string
	// Secret signs every body when set (HMAC-SHA256; header X-Alert-Signature). It needs URL.
	Secret string
	// DedupeWindow is how long a Key is delivered at most once; 0 means DefaultDedupeWindow.
	DedupeWindow time.Duration
	// Timeout bounds one delivery attempt, the answer's body included; 0 means DefaultTimeout.
	Timeout time.Duration
	// QueueSize is the number of alerts waiting for delivery; 0 means DefaultQueueSize.
	QueueSize int
	// Retries is how many more tries a delivery that failed in a way that may pass gets; 0 means DefaultRetries and a negative number means none.
	Retries int
	// BackoffBase is the wait before the first retry (each next one is four times as long); 0 means DefaultBackoffBase. Tests make it small.
	BackoffBase time.Duration
	// Instance is the name of this platform instance, sent as `instance` in every body.
	Instance string
	// Now is the clock of the dedupe memory, the `at` of a body and the timestamp of a signature; nil means time.Now. Tests inject one.
	Now func() time.Time
}

func secretState(s string) string {
	if s == "" {
		return "[unset]"
	}
	return "[set]"
}

// String renders the config without its address and secret, whatever the verb or the sink.
func (c WebhookConfig) String() string {
	return "alerts.WebhookConfig{url: " + secretState(c.URL) + ", secret: " + secretState(c.Secret) + ", instance: " + c.Instance + "}"
}

// Format renders the same for every verb (fmt does not route %d or %x through String).
func (c WebhookConfig) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.String()) }

// GoString is what %#v prints.
func (c WebhookConfig) GoString() string { return c.String() }

// LogValue implements slog.LogValuer.
func (c WebhookConfig) LogValue() slog.Value { return slog.StringValue(c.String()) }

// KindStats are the counters of one kind of alert.
type KindStats struct {
	Raised    uint64 // accepted after the dedupe (logged, or queued for delivery)
	Delivered uint64 // the receiver answered 2xx
	Failed    uint64 // delivery failed for good, or the alert was lost at shutdown
	Dropped   uint64 // the queue was full, or the notifier was closed
	Deduped   uint64 // the same key was accepted within the window
}

// Stats are the counters of a Webhook since it was built, for the metrics endpoint (chunk B2). A kind that is not on the closed list is counted under "other".
type Stats struct {
	Raised        uint64
	Delivered     uint64
	Failed        uint64
	Dropped       uint64
	Deduped       uint64
	LogOnly       uint64 // alerts that were only logged because no address is configured
	Retried       uint64 // extra tries made
	DetailDropped uint64 // detail entries removed by the filter (detail.go)
	QueueLen      int    // alerts waiting right now
	QueueSize     int
	ByKind        map[string]KindStats
}

type delivery struct {
	kind, key string
	body      []byte
}

// Webhook is the Notifier that delivers to an address, or logs when it has none. Build it with NewWebhook.
type Webhook struct {
	target  string // the full address; "" in log-only mode
	host    string // the one part of it that may be logged
	secret  []byte
	window  time.Duration
	timeout time.Duration
	retries int
	backoff time.Duration
	inst    string
	now     func() time.Time
	log     *slog.Logger
	client  *http.Client

	queue    chan delivery
	quit     chan struct{} // closed once: Close, or the end of Start's context
	quitOnce sync.Once
	done     chan struct{} // closed when the worker has ended (or never will run)

	mu        sync.Mutex
	started   bool
	closed    bool
	seen      map[string]time.Time // key -> the time before which the same key is not raised again
	lastPrune time.Time
	st        Stats
}

var _ Submitter = (*Webhook)(nil)

// NewWebhook builds the notifier. It never opens a connection. An address that breaks the rules of url.go, a secret of the wrong shape (or with no address), or a setting out of range is an error whose text
// holds none of the values; the logger receives one info line saying whether alerts are delivered and, if so, to which HOST.
func NewWebhook(cfg WebhookConfig, log *slog.Logger) (*Webhook, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	w := &Webhook{
		window: cfg.DedupeWindow, timeout: cfg.Timeout, retries: cfg.Retries, backoff: cfg.BackoffBase, inst: oneLine(cfg.Instance, 63), now: cfg.Now, log: log,
		quit: make(chan struct{}), done: make(chan struct{}), seen: map[string]time.Time{},
	}
	if w.window == 0 {
		w.window = DefaultDedupeWindow
	}
	if w.timeout == 0 {
		w.timeout = DefaultTimeout
	}
	switch {
	case w.retries == 0:
		w.retries = DefaultRetries
	case w.retries < 0:
		w.retries = 0
	}
	if w.backoff == 0 {
		w.backoff = DefaultBackoffBase
	}
	if w.now == nil {
		w.now = time.Now
	}
	size := cfg.QueueSize
	if size == 0 {
		size = DefaultQueueSize
	}
	if w.window < 0 || w.window > MaxDedupeWindow || w.timeout < 0 || w.timeout > MaxTimeout || size < 0 || size > MaxQueueSize || w.retries > MaxRetries || w.backoff < 0 {
		return nil, ErrConfigRange
	}
	w.queue = make(chan delivery, size)
	w.st.QueueSize = size
	w.st.ByKind = map[string]KindStats{}

	if cfg.Secret != "" {
		if cfg.URL == "" {
			return nil, ErrSecretWithoutURL
		}
		if !ValidSecret(cfg.Secret) {
			return nil, ErrSecretShape
		}
		w.secret = []byte(cfg.Secret)
	}
	if cfg.URL != "" {
		u, err := ParseWebhookURL(cfg.URL)
		if err != nil {
			return nil, err
		}
		w.target, w.host = u.String(), HostOf(u)
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil // the body names no secret, but the address may: nothing is handed to a proxy
		tr.DisableKeepAlives = true
		w.client = &http.Client{
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // a redirect is never followed
		}
		log.Info("alerts are delivered to a webhook", "host", w.host, "signed", len(w.secret) > 0, "dedupe_window", w.window.String(), "timeout", w.timeout.String(), "queue", size, "retries", w.retries)
	} else {
		log.Info("alerts are only logged: no webhook address is configured", "dedupe_window", w.window.String())
	}
	return w, nil
}

// Delivery implements Submitter.
func (w *Webhook) Delivery() string {
	if w != nil && w.target != "" {
		return DeliveryWebhook
	}
	return DeliveryLogOnly
}

// Notify implements Notifier.
func (w *Webhook) Notify(ctx context.Context, a Alert) { w.Submit(ctx, a) }

// Submit hands one alert over and says what became of it. It never blocks (the queue is a non-blocking send), never panics and never fails the caller; a nil Webhook drops the alert.
func (w *Webhook) Submit(ctx context.Context, a Alert) (out Outcome) {
	if w == nil {
		return OutcomeClosed
	}
	defer func() {
		if recover() != nil { // an alert must never take its caller down; whatever went wrong, this one is lost
			w.count(a.Kind, func(k *KindStats, s *Stats) { k.Dropped++; s.Dropped++ })
			out = OutcomeClosed
		}
	}()
	if ctx == nil {
		ctx = context.Background() // a logger that reads its context must not meet a nil one
	}
	kind, key := oneLine(a.Kind, 64), oneLine(a.Key, maxKeyBytes)
	if kind == "" {
		kind = "unknown"
	}
	if key == "" {
		key = kind
	}
	now := w.now()

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		w.count(kind, func(k *KindStats, s *Stats) { k.Dropped++; s.Dropped++ })
		return OutcomeClosed
	}
	w.prune(now)
	if until, ok := w.seen[key]; ok && now.Before(until) {
		w.mu.Unlock()
		w.count(kind, func(k *KindStats, s *Stats) { k.Deduped++; s.Deduped++ })
		return OutcomeDeduped
	}
	w.remember(key, now.Add(w.window), now)
	w.mu.Unlock()

	severity := a.Severity
	if severity != Warning && severity != Critical {
		severity = Warning
	}
	summary := oneLine(a.Summary, maxSummaryChars)
	detail, dropped := sanitizeDetail(a.Detail)
	w.count(kind, func(k *KindStats, s *Stats) { k.Raised++; s.Raised++; s.DetailDropped += uint64(dropped) })

	// THE ALERT IS LOGGED whatever the delivery is: it is what an operator reads, and with no address it is all there is.
	lvl := slog.LevelWarn
	if severity == Critical {
		lvl = slog.LevelError
	}
	w.log.Log(ctx, lvl, "alert raised", "kind", kind, "key", key, "severity", string(severity), "summary", summary, "delivery", w.Delivery())
	if w.target == "" {
		w.count(kind, func(_ *KindStats, s *Stats) { s.LogOnly++ })
		return OutcomeLogged
	}

	body, err := json.Marshal(struct {
		Kind     string         `json:"kind"`
		Key      string         `json:"key"`
		Severity string         `json:"severity"`
		Summary  string         `json:"summary"`
		Detail   map[string]any `json:"detail"`
		Instance string         `json:"instance"`
		At       string         `json:"at"`
	}{kind, key, string(severity), summary, detail, w.inst, now.UTC().Format(time.RFC3339)})
	if err != nil { // cannot happen: the detail holds only numbers, bools and strings
		w.forget(key)
		w.count(kind, func(k *KindStats, s *Stats) { k.Dropped++; s.Dropped++ })
		return OutcomeQueueFull
	}
	select {
	case w.queue <- delivery{kind: kind, key: key, body: body}:
		return OutcomeQueued
	default:
		w.forget(key) // it was never sent: the next raise of the same key may try again
		w.count(kind, func(k *KindStats, s *Stats) { k.Dropped++; s.Dropped++ })
		w.log.Warn("alert dropped: the delivery queue is full", "kind", kind, "key", key)
		return OutcomeQueueFull
	}
}

// remember records a key until the given time and bounds the memory. The caller holds w.mu.
func (w *Webhook) remember(key string, until, now time.Time) {
	if _, ok := w.seen[key]; !ok && len(w.seen) >= maxSeen {
		var oldest string
		var at time.Time
		first := true
		for k, t := range w.seen {
			if first || t.Before(at) {
				oldest, at, first = k, t, false
			}
		}
		delete(w.seen, oldest)
	}
	w.seen[key] = until
}

// prune drops the entries whose window has passed, at most once a minute. The caller holds w.mu.
func (w *Webhook) prune(now time.Time) {
	if now.Sub(w.lastPrune) < pruneEvery {
		return
	}
	w.lastPrune = now
	for k, until := range w.seen {
		if !now.Before(until) {
			delete(w.seen, k)
		}
	}
}

func (w *Webhook) forget(key string) {
	w.mu.Lock()
	delete(w.seen, key)
	w.mu.Unlock()
}

// holdBriefly shortens the dedupe entry of a key whose delivery failed for good: it is kept from being raised again for failedHold, never longer than the window.
func (w *Webhook) holdBriefly(key string) {
	hold := min(failedHold, w.window)
	w.mu.Lock()
	if until, ok := w.seen[key]; ok {
		if shorter := w.now().Add(hold); shorter.Before(until) { // never longer than the window the key already had
			w.seen[key] = shorter
		}
	}
	w.mu.Unlock()
}

// count updates the totals and the kind's counters under the lock.
func (w *Webhook) count(kind string, f func(*KindStats, *Stats)) {
	if !knownKind(kind) {
		kind = "other"
	}
	w.mu.Lock()
	k := w.st.ByKind[kind]
	f(&k, &w.st)
	w.st.ByKind[kind] = k
	w.mu.Unlock()
}

func knownKind(kind string) bool {
	for _, k := range Kinds() {
		if k == kind {
			return true
		}
	}
	return false
}

// Stats returns a copy of the counters.
func (w *Webhook) Stats() Stats {
	if w == nil {
		return Stats{ByKind: map[string]KindStats{}}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.st
	s.QueueLen = len(w.queue)
	s.ByKind = make(map[string]KindStats, len(w.st.ByKind))
	for k, v := range w.st.ByKind {
		s.ByKind[k] = v
	}
	return s
}

// Host is the host (and port) alerts are delivered to, "" when they are only logged: the one part of the address that may appear in a log or a screen.
func (w *Webhook) Host() string {
	if w == nil {
		return ""
	}
	return w.host
}

// ---- the worker --------------------------------------------------------------------------------------------------------------------------------------------------------------

// Start begins delivering, in ONE goroutine of its own, and returns at once. The worker ends, after delivering what it can within two seconds, when Close is called or ctx ends. A second Start, and a Start
// after Close, do nothing. With no address there is nothing to deliver and no goroutine is started.
func (w *Webhook) Start(ctx context.Context) {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.started || w.closed {
		w.mu.Unlock()
		return
	}
	w.started = true
	w.mu.Unlock()
	if w.target == "" {
		close(w.done)
		return
	}
	// the worker's own context outlives ctx by the closing wait: what is in flight when the process is asked to stop gets that long to finish
	wctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		select {
		case <-ctx.Done():
			w.signalQuit()
		case <-w.quit:
		}
	}()
	go w.run(wctx, cancel)
}

func (w *Webhook) signalQuit() { w.quitOnce.Do(func() { close(w.quit) }) }

func (w *Webhook) run(ctx context.Context, cancel context.CancelFunc) {
	defer close(w.done)
	defer cancel()
	go func() { // the budget of the closing wait: whatever is still in flight two seconds after the stop is cut
		select {
		case <-w.quit:
			t := time.NewTimer(closeWait)
			defer t.Stop()
			select {
			case <-t.C:
				cancel()
			case <-ctx.Done():
			}
		case <-ctx.Done():
		}
	}()
	for {
		select {
		case <-w.quit:
			w.drain(ctx)
			return
		case d := <-w.queue:
			w.deliver(ctx, d, w.retries)
		}
	}
}

// drain delivers what is queued, one try each, until the closing budget is spent; what is left is lost and said once.
func (w *Webhook) drain(ctx context.Context) {
	lost := 0
	for {
		select {
		case d := <-w.queue:
			if ctx.Err() != nil {
				lost++
				w.count(d.kind, func(k *KindStats, s *Stats) { k.Failed++; s.Failed++ })
				continue
			}
			w.deliver(ctx, d, 0)
		default:
			if lost > 0 {
				w.log.Error("alerts were not delivered: the notifier is stopping", "lost", lost)
			}
			return
		}
	}
}

// Close stops the worker and waits for it, at most about three seconds: what is queued is delivered with one try each within two seconds, and what is not is counted and logged. A Close of a Webhook that was
// never started counts what is queued as lost. It is safe to call more than once and from several goroutines; Notify after Close drops its alert (counted).
func (w *Webhook) Close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	started := w.started
	first := !w.closed
	w.closed = true
	w.mu.Unlock()
	w.signalQuit()
	if started {
		t := time.NewTimer(closeWait + time.Second)
		defer t.Stop()
		select {
		case <-w.done:
		case <-t.C:
			w.log.Warn("the alert worker did not stop in time")
		}
		return
	}
	if first {
		lost := 0
		for done := false; !done; {
			select {
			case d := <-w.queue:
				lost++
				w.count(d.kind, func(k *KindStats, s *Stats) { k.Failed++; s.Failed++ })
			default:
				done = true
			}
		}
		if lost > 0 {
			w.log.Error("alerts were not delivered: the notifier was closed before it was started", "lost", lost)
		}
		close(w.done)
	}
}

// deliver makes one alert's tries and records the end of it: success, or ONE error line.
func (w *Webhook) deliver(ctx context.Context, d delivery, retries int) {
	var status int
	var why string
	attempts := 0
	for try := 0; ; try++ {
		attempts++
		status, why = w.attempt(ctx, d)
		if why == "" {
			w.count(d.kind, func(k *KindStats, s *Stats) { k.Delivered++; s.Delivered++ })
			w.log.Info("alert delivered", "kind", d.kind, "key", d.key, "status", status, "attempts", attempts)
			return
		}
		if try >= retries || !retryable(status, why) {
			break
		}
		w.count(d.kind, func(_ *KindStats, s *Stats) { s.Retried++ })
		if !w.wait(ctx, w.backoffFor(try)) {
			why = "stopping"
			break
		}
	}
	w.holdBriefly(d.key)
	w.count(d.kind, func(k *KindStats, s *Stats) { k.Failed++; s.Failed++ })
	w.log.Error("alert delivery failed", "kind", d.kind, "key", d.key, "status", status, "reason", why, "attempts", attempts, "host", w.host)
}

// backoffFor is the wait after the n-th failed try (n from 0): the base, then four times as much each time.
func (w *Webhook) backoffFor(n int) time.Duration {
	d := w.backoff
	for i := 0; i < n; i++ {
		d *= backoffFactor
	}
	return d
}

// wait sleeps d, or returns false at once when the notifier is stopping.
func (w *Webhook) wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-w.quit:
		return false
	case <-ctx.Done():
		return false
	}
}

// retryable says whether a failure may pass: no answer at all, or an answer that asks to try again. A certificate that does not verify, an answer that is final (any other 4xx, a redirect) and a stop are not.
func retryable(status int, why string) bool {
	switch why {
	case "http_status":
		return status == http.StatusRequestTimeout || status == http.StatusTooEarly || status == http.StatusTooManyRequests || status >= 500
	case "timeout", "dns", "connect", "network":
		return true
	}
	return false
}

// attempt makes one POST. It returns the status the receiver answered (0 for none) and "" when that is a 2xx, else ONE word for why not: http_status, redirect, timeout, canceled, dns, connect, tls or network.
func (w *Webhook) attempt(ctx context.Context, d delivery) (int, string) {
	actx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(actx, http.MethodPost, w.target, bytes.NewReader(d.body))
	if err != nil {
		return 0, "network" // cannot happen: the address passed ParseWebhookURL
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	ts := strconv.FormatInt(w.now().Unix(), 10)
	req.Header.Set(HeaderTimestamp, ts)
	if len(w.secret) > 0 {
		req.Header.Set(HeaderSignature, Sign(w.secret, ts, d.body))
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return 0, transportWord(err) // net/http's text holds the address: it is never kept
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes)) // read a little, never keep it, never log it
	_ = resp.Body.Close()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return resp.StatusCode, ""
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return resp.StatusCode, "redirect"
	}
	return resp.StatusCode, "http_status"
}

// Sign is the signature of a body: "sha256=" and the hex HMAC-SHA256, under secret, of the timestamp, a full stop and the exact body bytes. It is what a receiver recomputes (Docs/alerts.md).
func Sign(secret []byte, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// transportWord reduces a transport error to one word. The error's own text is never used: it names the address.
func transportWord(err error) string {
	var (
		ne      net.Error
		dns     *net.DNSError
		op      *net.OpError
		unknown x509.UnknownAuthorityError
		host    x509.HostnameError
		invalid x509.CertificateInvalidError
		verify  *tls.CertificateVerificationError
		record  tls.RecordHeaderError
	)
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &verify), errors.As(err, &unknown), errors.As(err, &host), errors.As(err, &invalid), errors.As(err, &record):
		return "tls"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case errors.As(err, &op) && op.Op == "dial":
		return "connect"
	}
	return "network"
}

// KindNames returns the kinds that have counters, sorted (a helper for the metrics endpoint and the tests).
func (s Stats) KindNames() []string {
	out := make([]string, 0, len(s.ByKind))
	for k := range s.ByKind {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
