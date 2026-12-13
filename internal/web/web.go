// Package web serves watchglass's local UI: watch list, the draw-a-rectangle
// calibration loop, live readouts, and config editing. All mutations write
// back to config.yaml via config.Save — the file stays the source of truth.
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"image"
	"image/png"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/hass"
	"github.com/darrenhuai/watchglass/internal/imgproc"
	"github.com/darrenhuai/watchglass/internal/notify"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/supervisor"
	"github.com/darrenhuai/watchglass/internal/trigger"
)

//go:embed templates/*.html static/*
var assets embed.FS

type Server struct {
	// NewSource builds the frame source for snapshot/test grabs. An
	// unsupported source scheme is a configuration error that must surface
	// at the HTTP request rather than silently failing. Tests inject fakes.
	NewSource func(w config.Watch) (source.Source, error)
	// RunCtx is the parent context for watches the UI starts or restarts.
	RunCtx context.Context
	// OnConfigChanged, when set, is called with the new watch list after
	// every successful config mutation (save, create, delete), outside s.mu.
	// NOTE: the calling handler still holds applyMu at that point (released
	// by its deferred Unlock on return), so the hook must not block — Task 7
	// wires it through a non-blocking ordered queue for exactly this reason.
	// The MQTT publisher uses it to resync discovery.
	OnConfigChanged func(watches []config.Watch)
	// BasePath, when non-empty, is prefixed to every link, form action, and
	// redirect the UI generates (e.g. "/watchglass" put in front of
	// "/watch/printer"). It exists for running behind a reverse proxy that
	// serves watchglass under a subpath: the proxy strips the prefix before
	// forwarding, so watchglass's own routes stay mounted at "/" exactly as
	// today (Handler below never sees or matches BasePath) — only what
	// watchglass writes back out needs the prefix reapplied. main sets this
	// once, before Handler is called, after validating it starts with "/"
	// and trimming any trailing slash; leaving it empty (the default) is
	// byte-identical to the pre-BasePath behavior. Pages get it as their
	// Base field through base(r), which the "u" and "watchURL" FuncMap
	// entries take first, so it must not change once serving starts. An
	// ingress request (ingress.go) gets its own prefix instead.
	BasePath string
	// Ingress turns Home Assistant ingress mode on (ingress.go): a request
	// from IngressFrom carrying a valid X-Ingress-Path gets that prefix on
	// every link and skips basic auth, since Home Assistant already logged
	// the user in. Off (the default) the header is ignored. Set once,
	// before Handler is called, like BasePath.
	Ingress bool
	// IngressFrom is the one address ingress requests come from: the
	// Supervisor's. Set with Ingress.
	IngressFrom netip.Addr
	// ingressWarn makes ingressPath's "header isn't the documented shape"
	// log line a one-off.
	ingressWarn sync.Once
	// DemoDir is set when watchglass runs with -demo: the folder its
	// throwaway config and history live in. Every page then carries a
	// banner saying so (layout.html, the "demoDir" func). Set once, before
	// Handler is called, like BasePath.
	DemoDir string
	// MQTTStatus, when set (config.yaml has an mqtt: block), reports the
	// broker connection (hass.Publisher.Status): "connected", "connecting"
	// or "not connected" with an error whose text is the reason. The
	// topbar shows it on every page (haStatus, hastatus.go). Set once,
	// before Handler is called.
	MQTTStatus func() (string, error)

	cfgPath string
	mu      sync.Mutex // guards cfg
	cfg     *config.Config
	// applyMu serializes each watch mutation's persist-then-apply sequence
	// (mutateConfig followed by the matching sup.Start/Restart/Stop+Drop
	// call) across create, save, and remove. Without it, two concurrent
	// requests touching the same watch could persist in one order but apply
	// to the supervisor in the other, leaving it running a stale config
	// while the file shows the latest one.
	//
	// Lock ordering: applyMu is always acquired before mu, never the
	// reverse. mu is only ever held briefly inside mutateConfig/findWatch
	// and never across a blocking supervisor call (sup.Stop blocks until
	// the watch's goroutine exits), so this ordering cannot deadlock.
	applyMu sync.Mutex
	sup     *supervisor.Supervisor
	reg     *state.Registry
	engines ocr.Engines
	// enginesMu guards engines against SetRapidOCR, which main calls once
	// a second check for rapidocr ends.
	enginesMu sync.RWMutex
	tmpl      *template.Template
	logf      func(string, ...any)
	// frames caps the decoded frames the snapshot and Test routes hold at
	// once (frameslot.go).
	frames chan struct{}
	// valueOf, acceptOf and acceptRiseOf stand in for the supervisor's
	// Value, AcceptLower and AcceptRise in tests (meter.go); nil uses the
	// supervisor's.
	valueOf      func(name string) (runner.ValueStatus, bool)
	acceptOf     func(name string, v float64) error
	acceptRiseOf func(name string, v float64) error
	// gateOf stands in for the supervisor's Gate in tests (gate.go).
	gateOf func(name string) (runner.GateStatus, bool)
	// reportOf stands in for the supervisor's Report in tests (stale.go).
	reportOf func(name string) (runner.Report, bool)

	// created holds the watches Create made in this run that haven't been
	// saved since (createdMu guards it). Only such a watch can be "not set
	// up yet" (isNew): a watch the user saved as a whole-frame
	// pixel_change, or wrote that way in config.yaml, is set up as it is.
	createdMu sync.Mutex
	created   map[string]bool
}

// markCreated notes that Create just made watch name.
func (s *Server) markCreated(name string) {
	s.createdMu.Lock()
	defer s.createdMu.Unlock()
	if s.created == nil {
		s.created = map[string]bool{}
	}
	s.created[name] = true
}

// takeCreated reports whether Create made watch name and it hasn't been
// saved since, and forgets it: a save or a delete ends that.
func (s *Server) takeCreated(name string) bool {
	s.createdMu.Lock()
	defer s.createdMu.Unlock()
	was := s.created[name]
	delete(s.created, name)
	return was
}

// isNew reports whether w is a watch Create made that is still as Create
// made it: never saved since, and not changed by hand in config.yaml
// either (notSetUp).
func (s *Server) isNew(w config.Watch) bool {
	s.createdMu.Lock()
	created := s.created[w.Name]
	s.createdMu.Unlock()
	return created && notSetUp(w)
}

func New(cfgPath string, cfg *config.Config, sup *supervisor.Supervisor, reg *state.Registry, engines ocr.Engines, logf func(string, ...any)) (*Server, error) {
	s := &Server{
		NewSource: source.For,
		RunCtx:    context.Background(),
		cfgPath:   cfgPath,
		cfg:       cfg,
		sup:       sup,
		reg:       reg,
		engines:   engines,
		logf:      logf,
		frames:    make(chan struct{}, frameSlots),
	}
	// "u" and "watchURL" take the page's Base first: the prefix is per
	// request (BasePath, or an ingress request's own; see base in
	// ingress.go), so templates pass $.Base rather than reading it from
	// the Server.
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"b64png": func(b []byte) template.URL {
			return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(b))
		},
		"dur": func(d config.Duration) string { return d.String() },
		"u":   func(base, p string) string { return base + p },
		// demoDir reads DemoDir fresh: New builds and parses templates
		// before main has set it (it's assigned on the returned *Server
		// afterward). That's safe because DemoDir is set once, before
		// Handler is ever called, and never mutated while serving.
		"demoDir": func() string { return s.DemoDir },
		// haStatus reads MQTTStatus fresh, like demoDir; it takes the
		// page's Base for the line's data-src.
		"haStatus": s.haStatus,
		// watchURL is the only way a watch name enters a URL: names may hold
		// '%', '\', spaces or non-ASCII, which a bare concatenation leaves
		// to be decoded (or path-normalized) into a different name.
		"watchURL":         watchURL,
		"pageTitle":        pageTitle,
		"shortErr":         summarizeErr,
		"errHint":          errHint,
		"reading":          viewReading,
		"readingFor":       viewSampleReading,
		"matchedNote":      func() string { return matchedNote },
		"skippedNote":      func() string { return skippedNote },
		"pointSkippedNote": func() string { return pointSkippedNote },
		"blankSkippedNote": func() string { return blankSkippedNote },
		"letterNote":       func() string { return letterSkippedNote },
		"pct":              confidencePct,
		"lowConf":          func(c float64) bool { return c < lowConfidence },
		"unsureDigit":      func() int { return ocr.UnsureDigit },
		"isoTime":          isoTime,
		"ppSet":            preprocessSet,
		"ppSummary":        preprocessSummary,
		"rotateOptions":    func() []rotateOption { return rotateOptions },
		"trigLabel":        triggerLabel,
		"confirmHelp":      confirmHelp,
		"patternHelp":      patternHelp,
		"patternHolder":    patternPlaceholder,
		"redact":           redactSource,
		"deviceClasses":    func() []string { return config.DeviceClasses },
		"hasValue":         config.HasValue,
		"isCounterClass":   func(c string) bool { return slices.Contains(config.CounterClasses, c) },
		"counterClasses":   func() string { return strings.Join(config.CounterClasses, " ") },
		"unitSuggestions":  unitSuggestions,
		"unitsJSON":        unitsJSON,
		"unitList":         unitList,
		"engineNote": func(w config.Watch, tess, rapid bool) engineNote {
			return engineNoteFor(w, tess, rapid)
		},
	}).ParseFS(assets, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	s.tmpl = tmpl
	return s, nil
}

// watchURL is base + "/watch/" + the path-escaped name + suffix (e.g.
// "/save"), base being the request's prefix (s.base(r)). ServeMux matches
// {name} against the escaped path and PathValue hands the handler the
// unescaped name back.
func watchURL(base, name, suffix string) string {
	return base + "/watch/" + url.PathEscape(name) + suffix
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(assets))
	// Browsers still probe /favicon.ico whatever the page links; send them
	// to the SVG instead of answering every new tab with a 404.
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, s.base(r)+"/static/favicon.svg", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("POST /watch/new", s.create)
	mux.HandleFunc("GET /watch/{name}", s.detail)
	mux.HandleFunc("GET /watch/{name}/snapshot", s.snapshot)
	mux.HandleFunc("GET /watch/{name}/live", s.live)
	mux.HandleFunc("GET /ha-status", s.haStatusFragment)
	mux.HandleFunc("POST /watch/{name}/test", s.testRegion)
	mux.HandleFunc("POST /watch/{name}/test-notify", s.testNotify)
	mux.HandleFunc("POST /watch/{name}/save", s.save)
	mux.HandleFunc("POST /watch/{name}/delete", s.remove)
	// A value watch's readings out, and a counter's accept (meter.go).
	mux.HandleFunc("GET /watch/{name}/history.csv", s.historyCSV)
	mux.HandleFunc("POST /watch/{name}/accept-lower", s.acceptLower)
	mux.HandleFunc("POST /watch/{name}/accept-rise", s.acceptRise)
	mux.HandleFunc("POST /watch/{name}/move-box", s.moveBox)
	mux.HandleFunc("POST /watch/{name}/keep-box", s.keepBox)
	// cop rejects cross-origin browser POSTs (via Sec-Fetch-Site, falling
	// back to Origin-vs-Host) to the POST routes above — CSRF protection
	// for /watch/new, /watch/{name}/test, /test-notify, /save, /delete,
	// /accept-lower, /accept-rise, /move-box and /keep-box
	// (a cross-site page must not make watchglass post to URLs of its
	// choosing any more than it may change the config).
	// Non-browser clients (curl, scripts) send neither header and are
	// unaffected; GET/HEAD/OPTIONS are always allowed regardless.
	//
	// Wrapped INSIDE withAuth (auth runs first): an unauthenticated request
	// gets a plain 401 without also probing whether it would have passed
	// the cross-origin check, and curl-with-Basic-Auth automation — which
	// carries no Sec-Fetch-Site/Origin headers either way — keeps working
	// unchanged on both layers.
	// Through the Supervisor's ingress proxy the page and its posts share
	// Home Assistant's origin, so the browser sends Sec-Fetch-Site:
	// same-origin and cop lets them through; a cross-site page posting to
	// the ingress URL is still refused. The proxy passes Origin and Host
	// through as the browser sent them, so the Origin-vs-Host fallback
	// holds too (TestIngressKeepsCrossOriginProtection).
	//
	// withIngress runs first: it decides whether r is an ingress request,
	// which withAuth (Home Assistant has logged the user in already) and
	// every link on the page depend on.
	cop := http.NewCrossOriginProtection()
	return identify(s.withIngress(s.withAuth(cop.Handler(mux))))
}

// IdentityHeader is set on every response, a 401 from withAuth included,
// so `watchglass -healthcheck` (and a double-clicked second copy looking
// for the first) can tell this server from whatever else answers on the
// port: Jenkins, Tomcat and dev servers all like 8080 too.
const IdentityHeader = "X-Watchglass"

func identify(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(IdentityHeader, "1")
		next.ServeHTTP(w, r)
	})
}

// withAuth enforces HTTP Basic over the whole UI when an auth block is
// configured. Credentials are read under the config lock on every request
// so a future config reload picks them up without a restart. An ingress
// request is let through: Home Assistant authenticated the user before
// the Supervisor forwarded it, and a second login prompt inside the
// sidebar would be wrong (a direct request to the same port still gets
// the prompt).
func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		auth := s.cfg.Auth
		s.mu.Unlock()
		if auth == nil || isIngress(r) {
			next.ServeHTTP(w, r)
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || !timingSafeEqual(user, auth.Username) || !timingSafeEqual(pass, auth.Password) {
			w.Header().Set("WWW-Authenticate", `Basic realm="watchglass"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// timingSafeEqual compares via sha256 digests so length differences leak
// nothing and the comparison is constant-time.
func timingSafeEqual(a, b string) bool {
	da := sha256.Sum256([]byte(a))
	db := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(da[:], db[:]) == 1
}

// Watches returns a copy of the current watch list, safe to read without
// holding s.mu.
func (s *Server) Watches() []config.Watch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]config.Watch(nil), s.cfg.Watches...)
}

// findWatch returns a copy of the named watch under the config lock.
func (s *Server) findWatch(name string) (config.Watch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.cfg.Watches {
		if w.Name == name {
			return w, true
		}
	}
	return config.Watch{}, false
}

type indexRow struct {
	Watch  config.Watch
	Latest state.Sample
	Has    bool
	Status watchStatus
	// FiredAgo is "12 s ago" when the watch fired before its latest
	// reading (that one carries the fired tag itself). The fired sample
	// only stays latest for one interval, shorter than index.js's poll, so
	// without this a fire could come and go without the list showing it.
	FiredAgo string
	// AlertsFailing is set when the watch's last alert didn't reach its
	// notify URLs: the sentence the row's "alerts failing" marker carries
	// as its title (the Live panel shows the same one). A later send that
	// goes through clears it. AlertsRetrying is the same while the alert
	// is still being tried at a URL that didn't take it.
	AlertsFailing  string
	AlertsRetrying string
	// Value is a numeric or value watch's published number (meter.go).
	Value *valueView
	// Gate is a gated watch's gate (gate.go); the row says when it has
	// been shut a long time.
	Gate *gateView
	// Moved is the position warning (drift.go) when the picture around
	// the box has moved or can't be found: the row marker.
	Moved *driftMark
	// Stale says the watch has had no clean reading for stale_after
	// (stale.go).
	Stale *staleView
}

// agoText says how long ago something was, in the same words as app.js's
// stale badge: "just now", "40 s ago", "3 min ago", "5 h ago", "2 days ago".
// The list is re-rendered on every poll, so it stays current.
func agoText(d time.Duration) string {
	switch {
	case d < 5*time.Second:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%d s ago", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%d days ago", int(d/(24*time.Hour)))
}

// watchStatus is a watch's true health for display, derived from three
// independent signals that must_fix 1 found the UI conflating: whether the
// supervisor actually has the watch running (not just whether config.yaml
// lists it), and — if it is running — whether its source has been failing
// health.Tracker's consecutive-failure threshold. Rendered on the dashboard
// list, the detail page's status pill, and the Live panel's staleness
// badge, so a failed-restart or fetch-failing watch never looks like a
// genuinely healthy one in any of the three places.
type watchStatus struct {
	State   string // "running" | "stopped" | "error"
	Message string // set only for "error": health.Event.Message, or a crash's (state.Crash)
	// Reason is set only for "stopped", when the watch's last start
	// failed: why, as a sentence (friendlyStartError).
	Reason string
	Since  time.Time
}

// Summary is the sentence the page shows for the state: what failed, for
// "error", or why a "stopped" watch didn't start; "" otherwise.
func (st watchStatus) Summary() string {
	if st.State == "stopped" {
		return st.Reason
	}
	return summarizeErr(st.Message)
}

// isRunning reports whether name is currently running in the supervisor.
func (s *Server) isRunning(name string) bool {
	for _, n := range s.sup.Running() {
		if n == name {
			return true
		}
	}
	return false
}

// statusFor derives a watch's display status. A watch that isn't running at
// all (e.g. config.yaml still lists it, but a "Save & restart" failed to
// actually restart it — must_fix 1 case 1) always reads as "stopped",
// regardless of any stale health verdict left over from before, with the
// reason when its last start failed (at boot too). A running
// watch whose source has been failing reads as "error" (must_fix 1 case 2),
// and so does one whose last frame crashed the reader (a contained panic,
// state.Crash) until a poll finishes clean; everything else reads as "running".
func (s *Server) statusFor(name string, running bool) watchStatus {
	if !running {
		st := watchStatus{State: "stopped"}
		if f, ok := s.sup.StartFailure(name); ok {
			st.Reason, st.Since = friendlyStartError(f.Err), f.Since
		}
		return st
	}
	c, crashed := s.reg.GetCrash(name)
	if h, ok := s.reg.GetHealth(name); ok && h.Down {
		// A run of crashes that turned into down is one failure: it has
		// been failing since the first crash, with no reading since.
		since := h.Since
		if crashed && c.Since.Before(since) {
			since = c.Since
		}
		return watchStatus{State: "error", Message: h.Message, Since: since}
	}
	if crashed {
		return watchStatus{State: "error", Message: c.Message, Since: c.Since}
	}
	return watchStatus{State: "running"}
}

// indexData feeds index.html: the watch rows, a one-shot confirmation
// after a create/delete redirect, and — when a create was rejected — the
// add form's submitted values and field errors.
type indexData struct {
	Rows  []indexRow
	Flash *flash
	Form  formState
	// ConfigFile is the config file's base name, for the delete
	// confirmation's "is removed from …".
	ConfigFile string
	// Base is the request's link prefix (s.base), for the "u" and
	// "watchURL" template funcs and index.js's data-src.
	Base string
}

// pollHeader marks index.js's background refresh of the list. Such a
// request must not consume the one-shot flash cookie: the confirmation
// belongs to the page load the user navigated to, not to a poll that
// happens to land between a redirect's Set-Cookie and its GET.
const pollHeader = "X-Watchglass-Poll"

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	s.renderIndex(w, r, http.StatusOK, formState{})
}

func (s *Server) renderIndex(w http.ResponseWriter, r *http.Request, status int, form formState) {
	s.mu.Lock()
	watches := append([]config.Watch(nil), s.cfg.Watches...)
	s.mu.Unlock()
	rows := make([]indexRow, 0, len(watches))
	now := time.Now()
	for _, wc := range watches {
		latest, has := s.reg.Latest(wc.Name)
		row := indexRow{
			Watch:  wc,
			Latest: latest,
			Has:    has,
			Status: s.statusFor(wc.Name, s.isRunning(wc.Name)),
			Value:  s.valueFor(wc),
			Gate:   s.gateFor(wc),
			Stale:  s.staleFor(wc),
		}
		if t, ok := s.reg.LastFired(wc.Name); ok && !(has && latest.Fired) {
			row.FiredAgo = agoText(now.Sub(t))
		}
		switch dv := s.deliveryFor(wc, latest, has); dv.State {
		case "failed", "dropped":
			row.AlertsFailing = dv.Sentence()
		case "retrying":
			row.AlertsRetrying = dv.Sentence()
		}
		if row.Status.State == "error" {
			// The error row draws no gate tag to tell the lens for it.
			row.Moved = s.driftWarning(r, wc.Name)
		} else {
			row.Moved = s.listMoved(r, wc, row.Gate, row.Stale)
		}
		rows = append(rows, row)
	}
	data := indexData{Rows: rows, Form: form, ConfigFile: s.configFile(), Base: s.base(r)}
	if r.Method == http.MethodGet && r.Header.Get(pollHeader) == "" {
		data.Flash = s.takeFlash(w, r)
	}
	s.renderStatus(w, status, "index.html", data)
}

func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	wc, ok := s.findWatch(r.PathValue("name"))
	if !ok {
		noWatchText(w, r)
		return
	}
	src, err := s.NewSource(wc)
	if err != nil {
		sourceError(w, err)
		return
	}
	release, ok := s.takeFrameSlot(w, r, busySnapshotText)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), grabTimeout)
	defer cancel()
	img, err := src.Grab(ctx)
	if err != nil {
		grabError(w, err)
		return
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}

type liveData struct {
	Name string
	// Engine is the watch's configured engine: it decides whether a '?'
	// in a reading is the seven-segment decoder's "digit not read" or just
	// text that has a question mark in it.
	Engine string
	// Trigger is the watch's trigger: with Engine it says what the watch
	// does with a '?' reading (viewReadingFor).
	Trigger config.Trigger
	// Recent is newest first; the readout shows Recent[0]. Tiles is the
	// filmstrip: Recent with runs of equal readings collapsed.
	Recent []state.Sample
	Tiles  []stripTile
	Status watchStatus
	// Delivery is how the watch's alerts are getting out (the line under
	// the readout), and FiredTag what the newest reading's fired tag adds
	// when that reading is a fire: "sent", "not delivered", "sending" or "".
	Delivery deliveryView
	FiredTag string
	// Progress is the newest reading's step towards Confirm
	// (confirmProgress), nil when it isn't on its way to a fire.
	Progress *progressView
	// Value is the number the watch publishes and what a counter holds
	// back (meter.go), nil for a watch without one; Base is the link
	// prefix, for the accept form.
	Value *valueView
	Base  string
	// Gate is what a gated watch's gate did on the last poll (gate.go),
	// nil for a watch without one.
	Gate *gateView
	// Stale says the watch has had no clean reading for stale_after
	// (stale.go), nil otherwise.
	Stale *staleView
	// Drift is the position warning and its actions (drift.go), nil
	// when there is nothing to say.
	Drift *driftView
	// Slow says the watch's polls take longer than its interval, as a
	// sentence (slowText); "" when they fit.
	Slow string
	// NotSetUp: Create made the watch and it hasn't been saved since
	// (isNew), so the readout doesn't call its readings fires and the
	// panel leaves out the notes about the box and the alerts.
	NotSetUp bool
}

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	wc, ok := s.findWatch(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	recent := s.reg.Recent(name)
	var latest state.Sample
	if len(recent) > 0 {
		latest = recent[0]
	}
	dv := s.deliveryFor(wc, latest, len(recent) > 0)
	status := s.statusFor(name, s.isRunning(name))
	// A watch still as Create made it "fires" on any change in the whole
	// picture: its readings are shown, but not as fires, and with no
	// steps towards one.
	fresh := s.isNew(wc)
	var progress *progressView
	if fresh {
		quiet := make([]state.Sample, len(recent))
		for i, smp := range recent {
			smp.Fired, smp.Pending, smp.Need = false, 0, 0
			quiet[i] = smp
		}
		recent = quiet
	} else {
		progress = confirmProgress(wc.Trigger, latest, viewReadingFor(wc.Trigger, wc.Engine, latest.Reading, latest.Unsure).Skipped)
	}
	s.renderCached(w, r, "live.html", liveData{
		Name:     name,
		Engine:   wc.Engine,
		Trigger:  wc.Trigger,
		Recent:   recent,
		Tiles:    collapseSamples(recent),
		Status:   status,
		Delivery: dv,
		FiredTag: dv.firedTag,
		Progress: progress,
		Value:    s.valueFor(wc),
		Base:     s.base(r),
		Gate:     s.gateFor(wc),
		Stale:    s.staleFor(wc),
		Drift:    s.driftFor(r, name),
		Slow:     s.slowText(name, status),
		NotSetUp: fresh,
	})
}

// deliveryView is what the page says about a watch's alerts. State is
// "failed" (the last alert didn't get through; it stays until one does),
// "retrying" (a URL didn't take it and will be tried again), "dropped"
// (it was let go before a URL took it: the condition cleared, the watch
// was restarted), "sending",
// "sent", "none" (no notify URLs, so fires only show here), "restored"
// (nothing sent since watchglass started, but the history database knows
// the last fire from before and whether its alert went out: Sent) or ""
// (nothing sent yet).
type deliveryView struct {
	State string
	At    time.Time // when the alert it describes was raised
	Kind  string    // "fired", "down", "recovered" or "moved"
	Text  string    // "failed": what went wrong, in sentences (deliveryText); "retrying": why it waits (retryText); "dropped": why it was let go (droppedText)
	More  string    // "retrying", "dropped": the URLs given up on meanwhile, in sentences
	MQTT  bool      // "none": fires still go out over MQTT
	Sent  bool      // "restored": the alert went out
	// NextTry is when the next try is due ("retrying") and Tries how many
	// tries the alert has had ("retrying"; "sent" when more than one).
	NextTry time.Time
	Tries   int
	// SentAt is when the last URL took it ("sent").
	SentAt time.Time
	// Change: the watch fires on a change (ocr_changed, pixel_change),
	// so a fire alert has no condition to clear; it is kept until it is
	// delivered or a newer change replaces it.
	Change bool
	// Again: "dropped" by a restart, a fire alert of a watch with a
	// condition (ocr_match, numeric) goes out again if the condition
	// still holds (the runner's restart re-send). A change alert doesn't:
	// the restarted watch takes what it sees as its starting point.
	Again bool
	// firedTag is the suffix for the newest reading's fired tag.
	firedTag string
}

// NextText says when the next try is due: "in 30 s", "in 1 min 40 s",
// or "now" once it is.
func (d deliveryView) NextText() string {
	left := time.Until(d.NextTry).Round(time.Second)
	switch {
	case left <= 0:
		return "now"
	case left < time.Minute:
		return fmt.Sprintf("in %d s", int(left/time.Second))
	case left%time.Minute == 0:
		return fmt.Sprintf("in %d min", int(left/time.Minute))
	}
	return fmt.Sprintf("in %d min %d s", int(left/time.Minute), int(left%time.Minute/time.Second))
}

// TriesText counts the tries so far: "1 try so far", "3 tries so far".
func (d deliveryView) TriesText() string {
	if d.Tries == 1 {
		return "1 try so far"
	}
	return fmt.Sprintf("%d tries so far", d.Tries)
}

// Gone is what ends the tries besides a delivery: for a fire, the
// condition clearing, or a newer change for a watch that fires on one;
// for a stream alert, the stream changing again; for a move alert, the
// warning going (drift.go).
func (d deliveryView) Gone() string {
	switch d.Kind {
	case "down":
		return "the camera comes back"
	case "recovered":
		return "the camera goes down again"
	case "moved":
		return "the picture around the box is back or the box is moved or kept"
	}
	if d.Change {
		return "a newer change replaces it"
	}
	return "the condition clears"
}

// KindNote names a non-fire alert: "" for a fire, " (stream down)",
// " (stream recovered)", " (camera moved or covered)".
func (d deliveryView) KindNote() string {
	switch d.Kind {
	case "down":
		return " (stream down)"
	case "recovered":
		return " (stream recovered)"
	case "moved":
		return " (camera moved or covered)"
	}
	return ""
}

// AtText is At as the page first shows it, in the server's zone: the
// time, with the date in front when it isn't today (app.js's localizeTimes
// says the same in the viewer's zone).
func (d deliveryView) AtText() string {
	now := time.Now()
	if y, m, dd := d.At.Date(); y == now.Year() && m == now.Month() && dd == now.Day() {
		return d.At.Format("15:04:05")
	}
	return d.At.Format("Jan 2, 15:04:05")
}

// Sentence is the failure (or the wait) as one line for a title
// attribute, the time in the server's zone.
func (d deliveryView) Sentence() string {
	switch d.State {
	case "retrying":
		return d.Text + "; trying again " + d.NextText() + ". The alert" + d.KindNote() + " from " + d.At.Format("15:04:05") + " is not delivered yet (" + d.TriesText() + ")."
	case "dropped":
		return "Last alert" + d.KindNote() + " at " + d.At.Format("15:04:05") + " was not sent: " + d.Text
	}
	return "Last alert" + d.KindNote() + " at " + d.At.Format("15:04:05") + " could not be delivered: " + d.Text
}

// deliveryFor works out deliveryView for a watch from the registry.
// latest is the newest reading (has: there is one), whose fired tag the
// view also decides.
func (s *Server) deliveryFor(wc config.Watch, latest state.Sample, has bool) deliveryView {
	if len(wc.Notify) == 0 {
		if wc.Trigger.Type == "value" {
			// It never fires: there are no alerts to miss.
			return deliveryView{}
		}
		s.mu.Lock()
		mqtt := s.cfg.MQTT != nil
		s.mu.Unlock()
		return deliveryView{State: "none", MQTT: mqtt}
	}
	var v deliveryView
	d, done := s.reg.GetDelivery(wc.Name)
	sendingAt, sending := s.reg.Sending(wc.Name)
	switch {
	case done && d.Dropped != "":
		v = deliveryView{State: "dropped", At: d.TS, Kind: d.Kind, Text: droppedText(d.Dropped, d.Retrying, d.Tries),
			Again: d.Dropped == runner.DroppedByRestart && d.Kind == "fired" && (wc.Trigger.Type == "ocr_match" || wc.Trigger.Type == "numeric")}
		if d.Err != "" {
			v.More = deliveryText(d.Err)
		}
	case done && d.Retrying != "":
		v = deliveryView{State: "retrying", At: d.TS, Kind: d.Kind, Text: retryText(d.Retrying), NextTry: d.NextTry, Tries: d.Tries,
			Change: wc.Trigger.Type == "ocr_changed" || wc.Trigger.Type == "pixel_change"}
		if d.Err != "" {
			v.More = deliveryText(d.Err)
		}
	case done && !d.OK && !d.Skipped:
		v = deliveryView{State: "failed", At: d.TS, Kind: d.Kind, Text: deliveryText(d.Err)}
	case sending:
		v = deliveryView{State: "sending", At: sendingAt, Kind: "fired"}
	case done && d.OK:
		v = deliveryView{State: "sent", At: d.TS, Kind: d.Kind, Tries: d.Tries, SentAt: d.SentAt}
	default:
		// Nothing raised since watchglass started: the fire before the
		// restart, from the saved trigger state.
		if rf, ok := s.reg.RestoredFire(wc.Name); ok {
			v = deliveryView{State: "restored", At: rf.TS, Kind: "fired", Sent: rf.Sent}
		}
	}
	if has && latest.Fired {
		switch {
		case done && d.TS.Equal(latest.TS) && d.OK:
			v.firedTag = "sent"
		case done && d.TS.Equal(latest.TS) && d.Retrying != "" && d.Dropped == "":
			v.firedTag = "retrying"
		case done && d.TS.Equal(latest.TS) && !d.Skipped:
			v.firedTag = "not delivered"
		case sending && sendingAt.Equal(latest.TS):
			v.firedTag = "sending"
		}
	}
	return v
}

// sourceError and grabError answer /snapshot and /test when no frame could
// be had. The body is text/plain in two parts: a one-line summary for
// people (plus errHint's advice, when there is some), then the full error
// chain. app.js shows the first line and keeps
// the rest behind a "Technical detail" disclosure, always via textContent:
// the chain echoes the source URL, which is user input.
func sourceError(w http.ResponseWriter, err error) {
	http.Error(w, friendlyConfigError(err).Msg+"\n"+err.Error(), http.StatusBadRequest)
}

func grabError(w http.ResponseWriter, err error) {
	http.Error(w, withHint(summarizeErr(err.Error()), err.Error())+"\n"+err.Error(), http.StatusBadGateway)
}

// testGrabError is grabError for Test this region: the person has just
// pressed it, so a refused login is worded for that press (testGrabText).
func testGrabError(w http.ResponseWriter, err error) {
	http.Error(w, testGrabText(err)+"\n"+err.Error(), http.StatusBadGateway)
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	s.renderStatus(w, http.StatusOK, name, data)
}

func (s *Server) renderStatus(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		s.logf("render %s: %v", name, err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

// pageTitle names each page in the tab, history and bookmarks. A watch's
// state leads the detail title so a failing watch is visible in a tab
// strip; app.js keeps that prefix current as the watch changes state.
func pageTitle(data any) string {
	const app = "watchglass"
	switch d := data.(type) {
	case indexData:
		return "Watches · " + app
	case detailData:
		prefix := ""
		if d.Status.State == "error" || d.Status.State == "stopped" {
			prefix = "[" + d.Status.State + "] "
		}
		return prefix + d.Watch.Name + " · " + app
	case errorPageData:
		return d.Title + " · " + app
	}
	return app
}

// flash is a one-shot confirmation carried across the redirect that ends a
// successful save, create or delete. Kind is "saved", "created" or
// "deleted"; Subject is the watch name, or the time for "saved". Reason is
// set only on a create that was written but whose watch didn't start, which
// turns the confirmation into a warning. File is the config file's base
// name (the -config flag can point anywhere), filled in when it is read.
type flash struct {
	Kind    string
	Subject string
	Reason  string
	File    string
	At      time.Time // "saved" only: when
}

// flashReasonMax keeps the cookie well under browser size limits; a start
// failure's summary is one sentence, so this only trims pathological ones.
const flashReasonMax = 300

const flashCookie = "wg_flash"

// setFlash stores the confirmation in a short-lived cookie rather than a
// query parameter, so the redirect Location stays the plain page URL and a
// reload or a shared link never repeats it.
// Each part is escaped on its own before they are joined, so a watch name
// (or a reason) holding '|' can't spill into the next field.
// The cookie's Path is the request's prefix, so through an ingress proxy
// it is scoped to the add-on's own path on Home Assistant's origin. It is
// Secure when the browser came over https (secureRequest): a Secure cookie
// on a plain-http page would never come back, and the flash would vanish.
func (s *Server) setFlash(w http.ResponseWriter, r *http.Request, kind, subject, reason string) {
	v := kind + "|" + url.QueryEscape(subject)
	if reason != "" {
		if r := []rune(reason); len(r) > flashReasonMax {
			reason = string(r[:flashReasonMax-1]) + "…"
		}
		v += "|" + url.QueryEscape(reason)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     flashCookie,
		Value:    url.QueryEscape(v),
		Path:     s.base(r) + "/",
		MaxAge:   60,
		HttpOnly: true,
		Secure:   secureRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// secureRequest reports whether the browser reached watchglass over https:
// a TLS connection, or an ingress request whose X-Forwarded-Proto says
// https. Home Assistant sets that header on every ingress request (the
// one it was sent, else its own scheme; homeassistant/components/hassio/
// ingress.py) and the Supervisor passes it on. From any other peer it is a
// header anyone can send, so it counts for ingress requests only. A list
// ("https, http") is read by its first entry, the browser's side.
func secureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !isIngress(r) {
		return false
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// takeFlash reads and clears the confirmation. It must run before the
// response headers are written.
func (s *Server) takeFlash(w http.ResponseWriter, r *http.Request) *flash {
	c, err := r.Cookie(flashCookie)
	if err != nil {
		return nil
	}
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Value: "", Path: s.base(r) + "/", MaxAge: -1, HttpOnly: true,
		Secure: secureRequest(r), SameSite: http.SameSiteLaxMode})
	v, err := url.QueryUnescape(c.Value)
	if err != nil {
		return nil
	}
	parts := strings.Split(v, "|")
	if len(parts) < 2 || len(parts) > 3 {
		return nil
	}
	for i := 1; i < len(parts); i++ {
		if parts[i], err = url.QueryUnescape(parts[i]); err != nil {
			return nil
		}
	}
	f := &flash{Kind: parts[0], Subject: parts[1], File: s.configFile()}
	if len(parts) == 3 {
		f.Reason = parts[2]
	}
	switch f.Kind {
	case "saved":
		// Subject is the save time (RFC 3339, UTC); the page shows it in the
		// viewer's zone once app.js has run.
		if f.At, err = time.Parse(time.RFC3339, f.Subject); err != nil {
			return nil
		}
		f.Reason = ""
		return f
	case "deleted", "accepted", "drift-moved", "drift-moved-gate", "drift-kept", "drift-gone", "drift-changed":
		f.Reason = ""
		return f
	case "created", "acceptfail":
		return f
	}
	return nil
}

// configFile is the config file's base name for user-facing copy.
func (s *Server) configFile() string {
	if s.cfgPath == "" {
		return "the config file"
	}
	return filepath.Base(s.cfgPath)
}

// formState carries a rejected form back into its page, so a typo costs
// one correction instead of every edit: Values holds what was typed into
// the free-text fields (an invalid duration can't live in a config.Watch),
// Errors the problems in form order.
type formState struct {
	Values map[string]string
	Errors []fieldError
	// Failure is set when the input was fine but the config file couldn't
	// be written: the form comes back with everything still typed in, so
	// retrying is one click once the file is writable again.
	Failure *writeFailure
	// Notify lists the notify lines a save refused, each with its reason
	// and the URL it probably meant, shown under the Notify box.
	Notify []notifyProblem
}

// notifyProblem is one notify line that can't be used (notify.Check).
// Fix is the full rewrite a "Use this" button puts in the line; FixShown
// is the same with its credentials masked, for the page to show.
type notifyProblem struct {
	Line     int
	Label    string
	Reason   string
	Fix      string
	FixShown string
}

// notifyLines splits the Notify box into its URLs, one per non-blank line,
// the same way for Save and for Send test notification.
func notifyLines(v string) []string {
	var out []string
	for _, line := range strings.Split(v, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// checkNotify runs notify.Check on each line: the same test a watch's start
// runs, so a list the form accepts is one the watch starts with.
func checkNotify(urls []string) []notifyProblem {
	var out []notifyProblem
	for i, u := range urls {
		p := notify.Check(u)
		if p == nil {
			continue
		}
		np := notifyProblem{Line: i + 1, Label: notify.Label(u), Reason: p.Reason, Fix: p.Fix}
		if p.Fix != "" {
			np.FixShown = notify.Redact(p.Fix)
		}
		out = append(out, np)
	}
	return out
}

// writeFailure explains a save or create that couldn't be written.
type writeFailure struct {
	Title   string // what didn't happen, e.g. "Couldn't save printer"
	Message string // the state things are in now
	Detail  string // the raw error chain, behind a disclosure
}

// Val is the submitted text for field name, or fallback on a fresh page.
func (f formState) Val(name, fallback string) string {
	if v, ok := f.Values[name]; ok {
		return v
	}
	return fallback
}

// Rejected is true when the page is a save that was refused or couldn't be
// written: the form shows the submitted values, which differ from the file,
// so it is dirty from the start (the Save bar says so and app.js asks
// before the page is left).
func (f formState) Rejected() bool { return len(f.Errors) > 0 || f.Failure != nil }

// Err is the error for field name, or "".
func (f formState) Err(name string) string {
	for _, e := range f.Errors {
		if e.Field == name {
			return e.Msg
		}
	}
	return ""
}

// fieldAnchors maps a form field to the element the error summary's link
// for it jumps to.
var fieldAnchors = map[string]string{
	"name":         "new-name",
	"source":       "new-source",
	"region":       "stage",
	"ttype":        "f-ttype",
	"engine":       "f-engine",
	"pattern":      "f-pattern",
	"op":           "f-op",
	"tthreshold":   "f-threshold",
	"confirm":      "f-confirm",
	"cooldown":     "f-cooldown",
	"interval":     "f-interval",
	"max_interval": "f-maxinterval",
	"health_after": "f-health",
	"pp_threshold": "f-binarize",
	"pp_upscale":   "f-upscale",
	"pp_rotate":    "f-rotate",
	"notify":       "f-notify",
	"unit":         "f-unit",
	"device_class": "f-dclass",
	"counter":      "f-counter",
	"max_rise":     "f-maxrise",
}

// Anchor is "" for an error that belongs to no single field.
func (e fieldError) Anchor() string { return fieldAnchors[e.Field] }

// wholeFrame is the region Create gives a new watch: all of the picture.
var wholeFrame = config.Region{X: 0, Y: 0, W: 1, H: 1}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	src := config.LowerScheme(strings.TrimSpace(r.FormValue("source")))
	// A rejected create comes back to the list with the add form still
	// filled in and the problem next to its field, not to a separate page.
	form := formState{Values: map[string]string{"name": r.FormValue("name"), "source": r.FormValue("source")}}
	// Each field is checked on its own so one round trip reports both a bad
	// name and a bad source; config.Validate (inside mutateConfig below)
	// stops at the first problem and stays the check that counts.
	if name == "" {
		form.Errors = append(form.Errors, fieldError{"name", "Enter a name for the watch."})
	} else if err := config.ValidWatchName(name); err != nil {
		form.Errors = append(form.Errors, friendlyConfigError(err))
	} else if _, taken := s.findWatch(name); taken {
		form.Errors = append(form.Errors, friendlyConfigError(fmt.Errorf("duplicate watch name %q", name)))
	} else if owner, slug, clash := s.slugTaken(name); clash {
		// Home Assistant would never get this watch (hass.SlugClashes). Only
		// here: a config.yaml that already has such a pair still loads.
		form.Errors = append(form.Errors, fieldError{"name", fmt.Sprintf("Home Assistant can't tell this name apart from the watch %q: both give the ID %s. %s Pick a name whose ID differs, for example with a Latin word or another number.", owner, slug, haIDRule)})
	}
	if src == "" {
		form.Errors = append(form.Errors, fieldError{"source", "Enter the camera's source URL."})
	} else if _, err := config.SourceKind(src); err != nil {
		form.Errors = append(form.Errors, friendlyConfigError(err))
	}
	if len(form.Errors) > 0 {
		s.renderIndex(w, r, http.StatusBadRequest, form)
		return
	}
	nw := config.Watch{
		Name:     name,
		Source:   src,
		Interval: config.Duration(5 * time.Second),
		Region:   wholeFrame,
		Trigger:  config.Trigger{Type: "pixel_change", Threshold: 25, Cooldown: config.Duration(5 * time.Minute)},
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	err := s.mutateConfig(func(c *config.Config) error {
		c.Watches = append(c.Watches, nw)
		return nil
	})
	if err != nil {
		if errors.Is(err, errSaveFailed) {
			form.Failure = &writeFailure{
				Title:   "Couldn't create the watch",
				Message: "watchglass couldn't write " + s.configFile() + ", so nothing was created. Make the file writable, then press Create again.",
				Detail:  err.Error(),
			}
			s.renderIndex(w, r, http.StatusInternalServerError, form)
			return
		}
		form.Errors = append(form.Errors, friendlyConfigError(err))
		s.renderIndex(w, r, http.StatusBadRequest, form)
		return
	}
	// Start from the canonical, post-Validate watch rather than nw:
	// Validate defaults Trigger.Confirm (0 -> 3) on the copy mutateConfig
	// persisted, but nw itself is untouched by that — starting the
	// supervisor with nw would run trigger.New's own default (1) while
	// config.yaml (and the UI) say 3.
	canonical, ok := s.findWatch(name)
	if !ok {
		// Should be unreachable: mutateConfig just appended and persisted
		// this watch under applyMu, and nothing else can remove it while
		// applyMu is held. Fall back to nw so the watch still starts.
		s.logf("ERROR: create %s: watch vanished immediately after persisting; starting with pre-validation config", name)
		canonical = nw
	}
	// A name create accepts has no live watch, so any readings under it
	// are an older watch's: one deleted or renamed by hand in config.yaml
	// (the web UI's delete drops them itself). Usually no rows: one index
	// seek.
	s.dropReadings(name)
	s.markCreated(name)
	startReason := ""
	if err := s.sup.Start(s.RunCtx, canonical); err != nil {
		// The watch is already persisted to config.yaml (the redirect below
		// reflects that), but it did not start. The detail page's stopped
		// pill shows the state, and the flash turns into a warning with the
		// reason rather than a plain "Created"; log loudly here too so it
		// doesn't slip by unnoticed in server logs.
		s.logf("ERROR: create %s: watch saved to config.yaml but failed to start: %s", name, supervisor.WithoutName(name, err))
		startReason = friendlyStartError(err)
		if !strings.HasSuffix(startReason, ".") {
			startReason += "."
		}
	}
	s.notifyConfigChanged()
	s.setFlash(w, r, "created", name, startReason)
	http.Redirect(w, r, watchURL(s.base(r), name, ""), http.StatusSeeOther)
}

type detailData struct {
	Watch  config.Watch
	Status watchStatus
	// TesseractAvailable is false when the server started with no tesseract on
	// PATH — should_fix 2: the detail page uses it to disable/annotate the
	// OCR-only trigger types in the Type dropdown instead of only failing
	// after Save writes a config whose restart is already known to fail.
	// The built-in seven-segment decoder is always present, so the template
	// only locks those types while the watch's engine is tesseract.
	TesseractAvailable bool
	// RapidOCRAvailable is false when boot found no Python with the rapidocr
	// package — the same lock/annotation as TesseractAvailable, applied
	// while the watch's engine is rapidocr.
	RapidOCRAvailable bool
	// TesseractInstall is the command that installs tesseract on this OS,
	// for the engine note (ocr.TesseractInstall).
	TesseractInstall string
	// ShowTLS puts the Certificate checkbox (tls_insecure) on the page:
	// an https:// source, a watch that already has it on, or an http://
	// camera that redirected to an https watchglass doesn't accept.
	ShowTLS bool
	// Fresh is set while the watch's trigger is still Create's default
	// (isFresh): the page offers the "What are you watching?" presets.
	Fresh bool
	// Base is the request's link prefix (s.base): what the "u" and
	// "watchURL" template funcs put in front of server-rendered links, and
	// what app.js prefixes the fetch URLs it builds client-side with — see
	// the #stage data-base attribute in detail.html.
	Base string
	// ConfigFile is the config file's base name, for copy that names it.
	ConfigFile string
	// MQTT is whether config.yaml has an mqtt: block: the Home Assistant
	// fieldset (Unit, Device class) says whether HA gets them now.
	MQTT bool
	// HASkip is set when Home Assistant doesn't get this watch: a watch
	// before it in config.yaml has a name that gives the same ID.
	HASkip *hass.SlugClash
	// Flash is the confirmation after a save or create redirect.
	Flash *flash
	// Form is set when a save was rejected: the page is re-rendered with
	// what was submitted (Watch holds every field that parsed) and the
	// field errors, and nothing was written.
	Form formState
	// SavedInterval is the interval in the config file, which a
	// pixel_change Test goes by when the Interval field doesn't hold a
	// usable one (testInterval). On a rejected save Watch.Interval is the
	// submitted value, so the field carries this one in data-saved for
	// app.js's "Comparing two frames N s apart…" line.
	SavedInterval config.Duration
	// HistoryKept says how far back the history database goes, for the
	// CSV link: "for the last 30 days" (history_days).
	HistoryKept string
}

func (s *Server) detail(w http.ResponseWriter, r *http.Request) {
	wc, ok := s.findWatch(r.PathValue("name"))
	if !ok {
		s.noWatch(w, r)
		return
	}
	data := s.detailFor(r, wc)
	data.Flash = s.takeFlash(w, r)
	s.render(w, "detail.html", data)
}

func (s *Server) detailFor(r *http.Request, wc config.Watch) detailData {
	saved := wc.Interval
	if sw, ok := s.findWatch(wc.Name); ok {
		saved = sw.Interval
	}
	status := s.statusFor(wc.Name, s.isRunning(wc.Name))
	return detailData{
		Watch:              wc,
		SavedInterval:      saved,
		Status:             status,
		TesseractAvailable: s.ocrEngines().Tesseract != nil,
		RapidOCRAvailable:  s.ocrEngines().RapidOCR != nil,
		TesseractInstall:   ocr.TesseractInstall(),
		Fresh:              isFresh(wc),
		ShowTLS:            strings.HasPrefix(wc.Source, "https://") || wc.TLSInsecure || wantsTLSInsecure(status.Message),
		Base:               s.base(r),
		ConfigFile:         s.configFile(),
		MQTT:               s.MQTTStatus != nil,
		HASkip:             s.haSkipFor(wc.Name),
		HistoryKept:        s.historyKept(),
	}
}

// haIDRule says how hass.Slug makes a watch's Home Assistant ID, for the
// messages about two names that give the same one: an ID like "1" (from
// Котёл 1 and Бойлер 1) looks arbitrary without it. detail.html's ha-skip
// note has the same sentence.
const haIDRule = "Home Assistant's ID for a watch is its name in lower case, keeping only a to z, 0 to 9, _ and -, with one dash in place of anything else between them."

// noWatch answers a page or a form post for a watch that isn't there (a
// bookmark to a deleted or renamed watch, a Save pressed in the seconds
// before the Live panel noticed): the error page, with a way back to the
// list. Status 404.
func (s *Server) noWatch(w http.ResponseWriter, r *http.Request) {
	s.renderError(w, r, http.StatusNotFound, errorPageData{
		Title:     "No watch called " + r.PathValue("name"),
		Message:   "It may have been deleted or renamed.",
		BackURL:   "/",
		BackLabel: "All watches",
	})
}

// noWatchText is noWatch for the requests app.js makes itself (the
// snapshot, Test this region, Send test notification), which show the
// body as text: the same words, without the page around them.
func noWatchText(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "No watch called "+r.PathValue("name")+". It may have been deleted or renamed.", http.StatusNotFound)
}

// errorPageData feeds error.html, which is only for failures a form can't
// fix in place: a saved watch didn't restart, a delete failed, a watch
// vanished mid-save. (An unwritable config file on save or create re-renders
// the form instead, with everything still typed in.) (must_fix 3: these used to be bare http.Error
// text bodies with no way back into the app.)
type errorPageData struct {
	Title   string // the h1: what didn't happen, e.g. "Couldn't save printer"
	Message string // one or two sentences: what state things are in now
	Reason  string // the cause in plain words, when there is one
	Detail  string // the raw error chain, behind a disclosure
	// BackURL is relative to "/"; renderError prefixes the request's base.
	BackURL   string
	BackLabel string
	// Base is the request's link prefix (s.base), set by renderError.
	Base string
}

// renderError writes a styled, on-brand error page. Falls back to
// http.Error if the template itself fails to render, matching s.render.
func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, data errorPageData) {
	var buf bytes.Buffer
	data.Base = s.base(r)
	data.BackURL = data.Base + data.BackURL
	if err := s.tmpl.ExecuteTemplate(&buf, "error.html", data); err != nil {
		s.logf("render error.html: %v", err)
		http.Error(w, data.Title+": "+data.Message, status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

// parseRegion reads and validates a normalized region (0.0-1.0) from form
// fields x, y, w, h.
func parseRegion(r *http.Request) (config.Region, error) {
	f := func(name string) (float64, error) {
		v, err := strconv.ParseFloat(r.FormValue(name), 64)
		if err != nil {
			return 0, fmt.Errorf("region %s must be a number between 0 and 1", strings.ToUpper(name))
		}
		// strconv.ParseFloat happily accepts "NaN"/"Inf"/"-Inf" as valid
		// floats, and NaN in particular sails through every plain
		// comparison the bounds check below performs, so it must be
		// rejected explicitly here.
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("region %s must be a number between 0 and 1", strings.ToUpper(name))
		}
		return v, nil
	}
	var reg config.Region
	var err error
	if reg.X, err = f("x"); err != nil {
		return reg, err
	}
	if reg.Y, err = f("y"); err != nil {
		return reg, err
	}
	if reg.W, err = f("w"); err != nil {
		return reg, err
	}
	if reg.H, err = f("h"); err != nil {
		return reg, err
	}
	// A region dragged to the frame's edge can arrive with x+w a rounding
	// step past 1 (each edge rounded to four decimals on its own); that is
	// the edge, not a region outside the frame.
	reg = reg.Clamp()
	if reg.W <= 0 || reg.H <= 0 || reg.X < 0 || reg.Y < 0 || reg.X+reg.W > 1 || reg.Y+reg.H > 1 {
		return reg, errors.New("region must fit inside the frame: X and Y at least 0, W and H above 0, X+W and Y+H at most 1")
	}
	return reg, nil
}

// regionTooSmallText is Test's 400 for a region that covers no whole pixel
// of frame (only reachable by posting fractions the stage can't draw).
func regionTooSmallText(frame image.Rectangle) string {
	return fmt.Sprintf("The region is smaller than one pixel of the %d×%d frame. Drag a bigger box.", frame.Dx(), frame.Dy())
}

// errRotate is parsePreprocess's refusal of a pp_rotate that isn't one of
// the Rotate select's four values (the caller adds the capital and the
// full stop).
var errRotate = errors.New("rotate must be 0, 90, 180 or 270 degrees clockwise")

// parsePreprocess reads preprocess options from form fields pp_rotate,
// pp_grayscale, pp_invert, pp_threshold, pp_upscale. All fields are
// optional. A request without pp_rotate (curl, a page loaded before the
// field existed) keeps savedRotate, the way one without engine keeps the
// saved engine: dropping the turn would stop a sideways watch reading.
func parsePreprocess(r *http.Request, savedRotate int) (config.Preprocess, error) {
	var p config.Preprocess
	p.Grayscale = r.FormValue("pp_grayscale") == "on"
	p.Invert = r.FormValue("pp_invert") == "on"
	p.Rotate = savedRotate
	if _, ok := r.Form["pp_rotate"]; ok { // r.Form: FormValue above parsed it
		n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("pp_rotate")))
		if err != nil || !config.ValidRotate(n) {
			return p, errRotate
		}
		p.Rotate = n
	}
	if v := r.FormValue("pp_threshold"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 255 {
			return p, fmt.Errorf("binarize must be a whole number from 0 to 255")
		}
		p.Threshold = n
	}
	if v := r.FormValue("pp_upscale"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 4 {
			return p, fmt.Errorf("upscale must be off, 2x, 3x or 4x")
		}
		p.Upscale = n
	}
	return p, nil
}

type testResult struct {
	Crop template.URL
	// At is when the frame was tested; Engine names the reader, "" when
	// the trigger type reads no text (pixel_change).
	At     time.Time
	Engine string
	// Read is true when an engine actually read the crop (Text may still
	// be empty: nothing legible). Reading is Text split for display.
	Read    bool
	Text    string
	Reading readingView
	Words   []ocr.Word
	Note    string
	// NoteDetail is the raw error behind a failed read, shown under Note
	// behind "Technical detail".
	NoteDetail string
	// Verdict is the trigger's condition checked against this one reading.
	Verdict *testVerdict
	// Pixel is set for a pixel_change Test, which compares two frames:
	// Crop is then the region in the first one.
	Pixel *pixelTest
	// Crashed: the Test panicked (testCrashed). Crop is then the region
	// as the camera sent it, before any preprocessing, or empty when the
	// panic came before there was a frame; Note says where it crashed.
	Crashed bool
	// Gate is the gate's reading on the same frame, for a gated watch;
	// GateClosed says it read and didn't open, so the frame is a skip.
	Gate       *gateTest
	GateClosed bool
	// SmallDigits is the digits' height in the camera's picture, in
	// whole px, when the seven-segment decoder read digits too small to
	// trust (smallDigits); 0 otherwise.
	SmallDigits int
	// SmallBox is the box's height in the camera's picture, in whole px,
	// when the seven-segment decoder read no digit in a box under 18 px
	// tall (smallBox); 0 otherwise.
	SmallBox int
}

// pixelTest is the second half of a pixel_change Test: the region in the
// second frame and how long after the first it arrived.
type pixelTest struct {
	Second template.URL
	// Gap is the time between the two frames, as the result words it
	// ("3.0 s").
	Gap string
	// Changed is the measured share of the region, as the result words it
	// ("4.2%"), and Threshold the form's Threshold ("20%").
	Changed   string
	Threshold string
}

// testVerdict answers "would this fire?" for one test. State is "met",
// "unmet", "skipped" (a numeric watch ignores this reading), "info" (the
// type can't be judged from one frame) or "invalid" (the trigger settings
// themselves don't work).
type testVerdict struct {
	State  string
	Title  string
	Detail string
}

// verdictFor checks trig against the test's reading. It says "condition
// met", never "will notify": edges, Confirm and Cooldown depend on the
// readings around this one.
func verdictFor(trig config.Trigger, engine, reading string, unsure bool, errs []fieldError) *testVerdict {
	// Only a request without ttype on a saved pixel_change watch gets here
	// with that type (curl, an older client): the engine read the crop, and
	// one frame says nothing about a change, so there is no verdict. The
	// form's pixel_change Test compares two frames (testPixelChange).
	if trig.Type == "pixel_change" {
		return nil
	}
	// Only a threshold the numeric check needs can stop it; a bad Confirm
	// or Cooldown is Save's to report (their base values stand in).
	for _, e := range errs {
		if e.Field == "tthreshold" && trig.Type == "numeric" {
			return &testVerdict{State: "invalid", Title: "Can't check the trigger", Detail: e.Msg}
		}
	}
	v := readingVerdict(trig, engine, reading, unsure)
	return &v
}

// Verdict is what Test this region says about one reading from engine:
// its State ("met", "unmet", "skipped", "info" or "invalid"), Title and
// Detail. internal/docscheck checks each recipe's stated result with it,
// so a recipe can't promise a result Test doesn't show.
func Verdict(trig config.Trigger, engine, reading string) (state, title, detail string) {
	return VerdictRead(trig, engine, reading, false)
}

// VerdictRead is Verdict for a reading that comes with unsure, as
// trigger.Evaluator.ObserveRead takes it: a '?' in reading is a digit the
// seven-segment decoder wasn't sure of (ocr.HasUnsureDigit).
func VerdictRead(trig config.Trigger, engine, reading string, unsure bool) (state, title, detail string) {
	v := readingVerdict(trig, engine, reading, unsure)
	return v.State, v.Title, v.Detail
}

// readingVerdict is the verdict for one reading, judged as a running
// watch with that engine judges it (trigger.CheckRead; unsure as there). A seven-segment
// '?' is a digit the decoder couldn't read: a numeric watch skips the
// reading, and the page says so instead of answering for the digits that
// were read. ocr_match judges the text as read, '?' included, because the
// watch does: the washer recipe's pattern catches "?", the End screen.
func readingVerdict(trig config.Trigger, engine, reading string, unsure bool) testVerdict {
	cond, err := trigger.CheckRead(trig, engine, reading, unsure)
	if err != nil {
		return testVerdict{State: "invalid", Title: "Can't check the trigger", Detail: friendlyConfigError(fmt.Errorf("trigger: %w", err)).Msg}
	}
	detail := cond.Detail
	if trig.Type == "ocr_match" && engine == "sevenseg" && strings.Contains(reading, "?") && cond.Met {
		detail = "The text as read, ? included, matches the pattern"
	}
	switch {
	case !cond.Evaluable:
		return testVerdict{State: "info", Title: "No verdict from one reading", Detail: detail + "."}
	case trig.Type == "value" && !cond.Skipped:
		// No condition to meet: the verdict is the number it would record.
		if !cond.HasValue {
			return testVerdict{State: "unmet", Title: "No number read", Detail: detail + "."}
		}
		return testVerdict{State: "met", Title: "Value read", Detail: detail + ". The watch publishes it once most of the last readings agree; it never sends an alert."}
	case cond.Skipped:
		return testVerdict{State: "skipped", Title: "Reading skipped", Detail: detail + "."}
	case !cond.Met:
		return testVerdict{State: "unmet", Title: "Condition not met", Detail: detail + "."}
	}
	confirm := trig.Confirm
	if confirm <= 0 {
		confirm = 3 // config.Validate's default
	}
	when := "on the first reading like this"
	if confirm > 1 {
		// Confirm counts readings that meet the condition (trigger.go
		// condKey), not identical texts.
		when = fmt.Sprintf("after %d readings in a row meet it", confirm)
	}
	return testVerdict{State: "met", Title: "Condition met", Detail: detail + ". The watch fires " + when + ", unless it was already met or Cooldown is running."}
}

func (s *Server) testRegion(w http.ResponseWriter, r *http.Request) {
	wc, ok := s.findWatch(r.PathValue("name"))
	if !ok {
		noWatchText(w, r)
		return
	}
	// Error bodies here are text/plain (see grabError); app.js renders a
	// non-OK answer as text, never as markup.
	region, err := parseRegion(r)
	if err != nil {
		http.Error(w, upperFirst(err.Error()), http.StatusBadRequest)
		return
	}
	prep, err := parsePreprocess(r, wc.Preprocess.Rotate)
	if err != nil {
		http.Error(w, upperFirst(err.Error()), http.StatusBadRequest)
		return
	}
	// The Certificate box as the form has it: ticking it and pressing Test
	// tries the camera that way before anything is saved.
	testWatch := wc
	testWatch.TLSInsecure = formTLSInsecure(r, wc.TLSInsecure)
	src, err := s.NewSource(testWatch)
	if err != nil {
		sourceError(w, err)
		return
	}
	// The slot is held to the end: the crop (the whole frame, for a
	// full-frame region) lives until the answer is written.
	release, ok := s.takeFrameSlot(w, r, busyTestText)
	if !ok {
		return
	}
	defer release()
	grabCtx, cancelGrab := context.WithTimeout(r.Context(), grabTimeout)
	defer cancelGrab()
	// A panic anywhere from here on (the source fetching the frame, the
	// crop, the preprocessing, the engine, the trigger check) is a bug in
	// watchglass. It fails this Test with words, and the crop to report
	// it with when there is one, where net/http would drop the connection.
	// step says how far the Test got, for the words.
	var crop *image.RGBA
	step := runner.StepGrab
	if err := runner.Contain(func() error {
		// A person asking: tried even while a refused login is waiting
		// (at most once every source.ForcedTryGap).
		img, err := src.Grab(source.Forced(grabCtx))
		cancelGrab()
		if err != nil {
			testGrabError(w, err)
			return nil
		}
		step = runner.StepRead
		// The fractions are checked in parseRegion, but only the frame
		// says how many pixels they cover: a box that rounds to no pixel
		// at all has nothing to read or show (png.Encode refuses an
		// empty image).
		var frame image.Rectangle
		crop, frame = imgproc.Crop(img, region), img.Bounds()
		if crop.Bounds().Empty() {
			http.Error(w, regionTooSmallText(frame), http.StatusBadRequest)
			return nil
		}
		s.testCrop(w, r, wc, src, crop, frame, region, prep, img)
		return nil
	}); err != nil {
		s.testCrashed(w, r, wc, step, crop, err)
	}
}

// testCrop is the Test of one region after the grab: crop is the region
// in the frame (frame is its size) and prep the form's preprocessing.
func (s *Server) testCrop(w http.ResponseWriter, r *http.Request, wc config.Watch, src source.Source, crop *image.RGBA, frame image.Rectangle, region config.Region, prep config.Preprocess, img image.Image) {
	// pixel_change reads no text: its Test grabs a second frame and
	// measures what the watch would. (Only when the form says so: a request
	// without ttype, from curl or an older client, is read by the engine as
	// before.) It gets the crop and the frame's size, not the frame: the
	// frame is dropped here, before the wait between the two grabs.
	if r.FormValue("ttype") == "pixel_change" {
		s.testPixelChange(w, r, wc, src, crop, frame, region)
		return
	}
	// pixel_change compares the crop as the camera sends it, so its Test
	// shows that crop: Rotate turns it for the engines that read it only
	// (runner.Tick does the same). The Preprocess controls are hidden for
	// pixel_change but still submit, hence the check here. The type is the
	// form's when it sends one and the saved one otherwise (curl, an older
	// client), as for the verdict below, so a pixel_change watch with a
	// leftover rotate in its file isn't turned here when the runner doesn't.
	ttype := wc.Trigger.Type
	if _, ok := r.Form["ttype"]; ok {
		ttype = r.FormValue("ttype")
	}
	if ttype == "pixel_change" {
		prep.Rotate = 0
	}
	prepped := imgproc.Apply(crop, prep)
	var buf bytes.Buffer
	if err := png.Encode(&buf, prepped); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res := testResult{
		Crop: template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())),
		At:   time.Now(),
	}
	// The trigger as the form has it now (unsaved edits included), so the
	// verdict answers for what the user is looking at. A request without
	// ttype (curl, an older client) is judged by the saved trigger.
	trig, trigErrs := wc.Trigger, []fieldError(nil)
	if _, ok := r.Form["ttype"]; ok {
		trig, trigErrs = triggerFromForm(r, wc.Trigger)
	}
	// The form's engine wins over the saved one so the decoder can be tried
	// before saving; a request without the field (curl, an older client)
	// reads with whatever the watch is configured for.
	engName := r.FormValue("engine")
	if engName == "" {
		engName = wc.Engine
	}
	res.Engine = engName
	if res.Engine == "" {
		res.Engine = "tesseract"
	}
	// Letters as the form has it (a checkbox: sent only when ticked, so a
	// form that sends engine and no letters has it off); a request
	// without the engine field reads with the saved setting.
	letters := wc.Letters
	if _, ok := r.Form["engine"]; ok {
		letters = r.FormValue("letters") == "on"
	}
	engine, err := s.ocrEngines().ForWatch(engName, letters)
	switch {
	case errors.Is(err, ocr.ErrNoTesseract):
		res.Note = "tesseract isn't installed, so this shows the crop only. Install it (" + ocr.TesseractInstall() + ") and restart watchglass to read text, or for a digit display try Engine: sevenseg."
	case errors.Is(err, ocr.ErrNoRapidOCR):
		res.Note = "rapidocr isn't installed, so this shows the crop only. Install it with pip install rapidocr onnxruntime and restart watchglass."
	case err != nil:
		res.Note = upperFirst(fmt.Sprintf("engine unavailable: %v", err)) + "."
	default:
		// The read has its own budget, sized for the engine (see
		// testReadBudgets), after the grab's.
		budget := testReadBudget(res.Engine)
		ctx, cancel := context.WithTimeout(r.Context(), budget)
		defer cancel()
		if e, ok := engine.(ocr.MeasuringEngine); ok {
			var d ocr.Detail
			d, err = e.RecognizeDetail(ctx, prepped)
			res.Text, res.Words = d.Text, d.Words
			res.SmallDigits = smallDigits(d.DigitHeight, prep)
			res.SmallBox = smallBox(d.DigitHeight, prepped.Bounds().Dy(), prep)
		} else if e, ok := engine.(ocr.DetailedEngine); ok {
			res.Text, res.Words, err = e.RecognizeWords(ctx, prepped)
		} else {
			res.Text, err = engine.Recognize(ctx, prepped)
		}
		if err != nil {
			timedOut := errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)
			res.Note = readFailureNote(res.Engine, budget, timedOut)
			res.NoteDetail = err.Error()
			break
		}
		res.Read = true
		unsure := ocr.HasUnsureDigit(res.Text, res.Words)
		res.Reading = viewTestReading(trig, res.Engine, res.Text, res.Words)
		res.Verdict = verdictFor(trig, res.Engine, res.Text, unsure, trigErrs)
		if res.Verdict != nil && res.Reading.PointsOnly() {
			res.Verdict.Detail = pointDetail(res.Verdict.Detail)
		}
	}
	// A gated watch reads its gate from the same frame (gate.go); a closed
	// gate is a skip whatever the value box says.
	if res.Gate = s.testGate(r.Context(), r, wc, img, engName, letters, prep); res.Gate != nil && res.Gate.Read && !res.Gate.Open {
		res.Verdict, res.GateClosed = closedVerdict(res.Gate), true
	}
	s.render(w, "testresult.html", res)
}

// testCrashed answers a Test that panicked (testRegion) with the plain
// sentence for the step it got to, the crop as the camera sent it when
// the panic came after one was made (crop is nil before that: the source
// crashed, and there is no frame to report), and the panic value under
// Technical detail; the panic goes to the log with its stack. Nothing has
// been written to w yet: the reading code writes only once it is done.
func (s *Server) testCrashed(w http.ResponseWriter, r *http.Request, wc config.Watch, step runner.Step, crop *image.RGBA, err error) {
	detail := err.Error()
	var ce *runner.CrashError
	if errors.As(err, &ce) {
		ce.Step = step
		detail = ce.Detail()
		s.logf("watch %s: Test: %v\n%s", wc.Name, ce, ce.Stack)
	} else {
		s.logf("watch %s: Test: %v", wc.Name, err)
	}
	res := testResult{At: time.Now(), Crashed: true,
		Note:       upperFirst(step.Sentence()) + ".",
		NoteDetail: detail}
	if r.FormValue("ttype") != "pixel_change" {
		res.Engine = r.FormValue("engine")
		if res.Engine == "" {
			res.Engine = wc.Engine
		}
		if res.Engine == "" {
			res.Engine = "tesseract"
		}
	}
	if crop != nil {
		if u, perr := pngDataURL(crop); perr == nil {
			res.Crop = u
		}
	}
	s.render(w, "testresult.html", res)
}

// testNotifyTimeout bounds one test send. shoutrrr's routers give up after
// their own 10 s whatever the context says; the ntfy client honours it.
const testNotifyTimeout = 10 * time.Second

// testNotifyMax is the most lines one test sends to.
const testNotifyMax = 10

// notifyTestRow is one line of the Notify box after a test send.
type notifyTestRow struct {
	Line  int
	Label string // scheme://host, never the credential
	OK    bool
	// Cause is what went wrong sending (a phrase after Label, see
	// deliveryCause); Problem is why the URL couldn't be used at all, with
	// Fix/FixShown when there is an obvious rewrite.
	Cause   string
	Problem *notifyProblem
	// Fix is the rewrite for a URL that was sent to but failed in a way
	// with one obvious remedy (plain http behind an https URL).
	Fix *notifyProblem
}

type notifyTestData struct {
	Name string
	At   time.Time
	Rows []notifyTestRow
	Sent int
}

// testNotify sends a test notification to each URL in the form's Notify
// box as it is now, saved or not, and says line by line whether it got
// there. Nothing is written and the running watch is untouched. Error
// bodies are text/plain, like /test's.
func (s *Server) testNotify(w http.ResponseWriter, r *http.Request) {
	wc, ok := s.findWatch(r.PathValue("name"))
	if !ok {
		noWatchText(w, r)
		return
	}
	lines := notifyLines(r.FormValue("notify"))
	switch {
	case len(lines) == 0:
		http.Error(w, "There's nothing to send to yet: add a notification URL first.", http.StatusBadRequest)
		return
	case len(lines) > testNotifyMax:
		http.Error(w, fmt.Sprintf("Test at most %d URLs at a time.", testNotifyMax), http.StatusBadRequest)
		return
	}
	title := "watchglass: " + wc.Name + " (test)"
	body := "Test from watchglass: " + wc.Name + " can reach you."
	rows := make([]notifyTestRow, len(lines))
	var wg sync.WaitGroup
	for i, u := range lines {
		rows[i] = notifyTestRow{Line: i + 1, Label: notify.Label(u)}
		if ps := checkNotify([]string{u}); len(ps) > 0 {
			ps[0].Line = i + 1
			rows[i].Problem = &ps[0]
			continue
		}
		wg.Add(1)
		go func(row *notifyTestRow, u string) {
			defer wg.Done()
			n, err := notify.NewShoutrrr([]string{u})
			if err == nil {
				ctx, cancel := context.WithTimeout(r.Context(), testNotifyTimeout)
				err = n.Send(ctx, title, body)
				cancel()
			}
			var se *notify.SendError
			switch {
			case err == nil:
				row.OK = true
			case errors.As(err, &se) && len(se.Failures) > 0:
				row.Cause = upperFirst(deliveryCause(se.Failures[0].Msg, row.Label))
				// A server that answered https with plain http has one obvious
				// fix, the same URL on +http://: offer it like a refused URL's.
				if low := strings.ToLower(se.Failures[0].Msg); strings.Contains(low, "gave http response to https client") ||
					strings.Contains(low, "first record does not look like a tls handshake") {
					if fix := plainHTTPFix(u); fix != "" {
						row.Fix = &notifyProblem{Line: row.Line, Fix: fix, FixShown: notify.Redact(fix)}
					}
				}
			default:
				row.Cause = upperFirst(deliveryCause(notify.Scrub(err.Error(), []string{u}), row.Label))
			}
		}(&rows[i], u)
	}
	wg.Wait()
	data := notifyTestData{Name: wc.Name, At: time.Now(), Rows: rows}
	for _, row := range rows {
		if row.OK {
			data.Sent++
		}
	}
	s.render(w, "notifytest.html", data)
}

// triggerFromForm reads the trigger fields of the detail form, the same way
// for Save and for Test. A field that doesn't parse keeps base's value and
// is reported.
func triggerFromForm(r *http.Request, base config.Trigger) (config.Trigger, []fieldError) {
	var errs []fieldError
	trig := config.Trigger{
		Type:    r.FormValue("ttype"),
		Pattern: r.FormValue("pattern"),
		Op:      r.FormValue("op"),
	}
	if v := strings.TrimSpace(r.FormValue("tthreshold")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err != nil {
			errs = append(errs, fieldError{"tthreshold", "Threshold must be a number."})
			trig.Threshold = base.Threshold
		} else {
			trig.Threshold = f
		}
	}
	if v := strings.TrimSpace(r.FormValue("confirm")); v != "" {
		if n, err := strconv.Atoi(v); err != nil {
			errs = append(errs, fieldError{"confirm", "Confirm must be a whole number, 1 or more."})
			trig.Confirm = base.Confirm
		} else {
			trig.Confirm = n
		}
	}
	if v := strings.TrimSpace(r.FormValue("cooldown")); v != "" {
		if d, err := time.ParseDuration(v); err != nil {
			errs = append(errs, fieldError{"cooldown", fmt.Sprintf("Cooldown %q isn't a duration. %s", v, durationPhrase["cooldown"])})
			trig.Cooldown = base.Cooldown
		} else {
			trig.Cooldown = config.Duration(d)
		}
	}
	return trig, errs
}

// durationPhrase is the hint each duration field's parse error ends with,
// in the same words as the field's title attribute in detail.html.
var durationPhrase = map[string]string{
	"interval":     "Use a number with a unit, for example 5s, 1m30s or 2h.",
	"cooldown":     "Use for example 30s or 5m, or 0 for none.",
	"max_interval": "Use for example 10m, or leave it empty to turn it off.",
}

// wantsTLSInsecure is whether tls_insecure is what an error says to set.
func wantsTLSInsecure(msg string) bool {
	return strings.Contains(msg, source.ErrCertNotTrusted.Error()) || strings.Contains(msg, source.ErrOldHTTPS.Error())
}

// formTLSInsecure is the Certificate checkbox's answer when the page had
// it (tls_shown), else the saved value: an unchecked box sends nothing,
// so its absence only means "off" on a page that showed it.
func formTLSInsecure(r *http.Request, saved bool) bool {
	if r.FormValue("tls_shown") == "" {
		return saved
	}
	return r.FormValue("tls_insecure") != ""
}

// parseWatchForm builds an updated copy of base from the detail form. It
// reads every field and reports every problem, in form order, rather than
// stopping at the first: the save handler re-renders the form with all of
// them marked. Fields that failed keep base's value in the returned watch.
func parseWatchForm(base config.Watch, r *http.Request) (config.Watch, []fieldError) {
	var errs []fieldError
	fail := func(field, msg string) { errs = append(errs, fieldError{field, msg}) }
	w := base

	if region, err := parseRegion(r); err != nil {
		fail("region", upperFirst(err.Error())+". Drag on the snapshot to draw it again.")
	} else {
		w.Region = region
	}
	// A client that omits the field (curl, a script, a stale page) keeps the
	// saved engine; the detail form always sends it. Resetting a sevenseg
	// watch to tesseract on a box without it would stop the watch and drop
	// the engine line from the file in one go.
	if _, ok := r.Form["engine"]; ok {
		w.Engine = r.FormValue("engine")
	} else {
		w.Engine = base.Engine
	}
	// The Engine select always submits a value, so a watch that never said
	// which engine would gain engine: tesseract in the file on its first
	// save. "" is how the default is spelled; "tesseract" is kept only
	// where the file already spelled it out.
	if w.Engine == "tesseract" && base.Engine != "tesseract" {
		w.Engine = ""
	}
	// Letters is the seven-segment decoder's letter table: a checkbox the
	// form sends only when ticked, and only shown for that engine, so it
	// is kept for sevenseg alone (config.Validate refuses it elsewhere). A
	// client that omits engine keeps the saved value, as above.
	if _, ok := r.Form["engine"]; ok {
		w.Letters = w.Engine == "sevenseg" && r.FormValue("letters") == "on"
	} else {
		w.Letters = base.Letters
	}
	w.TLSInsecure = formTLSInsecure(r, base.TLSInsecure)
	// An empty numeric field means 0 (Validate applies the defaults), as
	// before; an unparseable one keeps base's value alongside its error.
	trig, trigErrs := triggerFromForm(r, base.Trigger)
	errs = append(errs, trigErrs...)
	if trig.Type == "pixel_change" {
		w.Letters = false // pixel_change reads nothing, so letters would do nothing
	}
	if v := strings.TrimSpace(r.FormValue("interval")); v == "" {
		fail("interval", "Enter an interval. "+durationPhrase["interval"])
	} else if d, err := time.ParseDuration(v); err != nil {
		fail("interval", fmt.Sprintf("Interval %q isn't a duration. %s", v, durationPhrase["interval"]))
	} else {
		w.Interval = config.Duration(d)
	}
	w.MaxInterval = 0
	if v := strings.TrimSpace(r.FormValue("max_interval")); v != "" {
		if d, err := time.ParseDuration(v); err != nil {
			fail("max_interval", fmt.Sprintf("Max interval %q isn't a duration. %s", v, durationPhrase["max_interval"]))
			w.MaxInterval = base.MaxInterval
		} else {
			w.MaxInterval = config.Duration(d)
		}
	}
	w.HealthAfter = 0
	if v := strings.TrimSpace(r.FormValue("health_after")); v != "" {
		if n, err := strconv.Atoi(v); err != nil {
			fail("health_after", "Down after must be a whole number of failed grabs.")
			w.HealthAfter = base.HealthAfter
		} else {
			w.HealthAfter = n
		}
	}
	w.StaleAfter = staleFromForm(r, base, trig.Type, fail)
	if prep, err := parsePreprocess(r, base.Preprocess.Rotate); err != nil {
		field := "pp_threshold"
		if strings.HasPrefix(err.Error(), "upscale") {
			field = "pp_upscale"
		}
		if errors.Is(err, errRotate) {
			field = "pp_rotate"
		}
		fail(field, upperFirst(err.Error())+".")
	} else {
		w.Preprocess = prep
	}
	w.Notify = notifyLines(r.FormValue("notify"))
	// Every line is checked before anything is written: a URL shoutrrr can't
	// use would be saved and then stop the watch at its restart.
	for _, p := range checkNotify(w.Notify) {
		fail("notify", fmt.Sprintf("Notify line %d: %s", p.Line, p.Reason))
	}
	w.Trigger = trig
	gate, gateErrs := gateFromForm(r, base, w.Trigger.Type)
	w.Gate = gate
	errs = append(errs, gateErrs...)
	// Unit and Device class describe a numeric or value watch's number to
	// Home Assistant; the form shows them only for those, and another type
	// drops them (config.Validate refuses them there). A client that omits
	// the fields keeps the saved values, like engine. So do Counter and
	// Max rise (meterFromForm).
	if config.HasValue(w.Trigger.Type) {
		if _, ok := r.Form["unit"]; ok {
			w.Unit = config.NormalizeUnit(strings.TrimSpace(r.FormValue("unit")))
		}
		if _, ok := r.Form["device_class"]; ok {
			w.DeviceClass = r.FormValue("device_class")
		}
		if err := config.CheckUnit(w.Unit, w.DeviceClass); err != nil {
			field := "unit"
			if _, known := config.DeviceClassUnits[w.DeviceClass]; w.DeviceClass != "" && !known {
				field = "device_class"
			}
			fail(field, unitMessage(w.Unit, w.DeviceClass, err))
		}
		for _, e := range meterFromForm(r, &w, base) {
			fail(e.Field, e.Msg)
		}
	} else {
		w.Unit, w.DeviceClass, w.Counter, w.MaxRise = "", "", false, 0
	}
	// The detail form hides Pattern/Compare/Threshold for the types that
	// never read them (app.js's updateTriggerFields mirrors trigger.New's
	// switch), but a hidden control still submits, so whatever was left in
	// it would be persisted unvalidated — config.Validate only compiles
	// Pattern for ocr_match/numeric — and, invisible in the UI, could never
	// be cleared, only to break a later hand edit of the type. Drop what
	// the type ignores.
	switch w.Trigger.Type {
	case "pixel_change":
		w.Trigger.Pattern, w.Trigger.Op = "", ""
	case "ocr_changed":
		w.Trigger.Pattern, w.Trigger.Op, w.Trigger.Threshold = "", "", 0
	case "ocr_match":
		w.Trigger.Op, w.Trigger.Threshold = "", 0
	case "value":
		// A value watch never fires, so it has no use for a cooldown
		// either (Create's 5m would otherwise stay in config.yaml).
		w.Trigger.Op, w.Trigger.Threshold, w.Trigger.Cooldown = "", 0, 0
	}
	return w, errs
}

// watchFormValues is what the detail form's free-text fields held when it
// was submitted, shown back verbatim on a rejected save.
func watchFormValues(r *http.Request) map[string]string {
	v := map[string]string{}
	for _, k := range []string{"tthreshold", "confirm", "cooldown", "interval", "max_interval", "health_after", "stale_after", "max_rise"} {
		v[k] = r.FormValue(k)
	}
	return v
}

// statusFor maps a mutateConfig error to its HTTP status: config.Save I/O
// failures are server errors, everything else is caller error.
func statusFor(err error) int {
	if errors.Is(err, errSaveFailed) {
		return http.StatusInternalServerError
	}
	return http.StatusBadRequest
}

// errSaveFailed marks a mutateConfig failure that happened at the
// config.Save (disk I/O) step rather than in fn or Validate — callers use
// errors.Is to tell a server-side failure (retrying won't help the client)
// apart from a client-shaped validation failure (it will).
var errSaveFailed = errors.New("config save failed")

// mutateConfig applies fn to a shallow copy of the config — only the
// Watches slice header is copied, so each config.Watch's inner slices
// (e.g. Notify) still share their backing arrays with the current config.
// fn must replace whole Watch structs wholesale rather than editing their
// inner slices in place. mutateConfig then validates the result, saves it
// to disk, and installs it as current — all under the config lock. An
// error from fn or Validate leaves both the in-memory config and the file
// untouched; an error from config.Save is wrapped in errSaveFailed.
func (s *Server) mutateConfig(fn func(*config.Config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Shallow-copy the whole config so top-level fields (MQTT, and anything
	// added later) survive UI saves, then give Watches its own slice.
	nextVal := *s.cfg
	nextVal.Watches = append([]config.Watch(nil), s.cfg.Watches...)
	// MQTT is a pointer: without its own copy, next.Validate()'s in-place
	// defaulting (ClientID, BaseTopic, ...) would mutate the live config's
	// MQTT struct even when fn or Validate later rejects the mutation.
	if s.cfg.MQTT != nil {
		m := *s.cfg.MQTT
		nextVal.MQTT = &m
	}
	if s.cfg.Auth != nil {
		a := *s.cfg.Auth
		nextVal.Auth = &a
	}
	next := &nextVal
	if err := fn(next); err != nil {
		return err
	}
	if err := next.Validate(); err != nil {
		return err
	}
	if err := config.Save(s.cfgPath, next); err != nil {
		return fmt.Errorf("%w: %v", errSaveFailed, err)
	}
	s.cfg = next
	return nil
}

// notifyConfigChanged hands the current watch list to the OnConfigChanged
// hook, if set. The hook itself runs outside s.mu (released below before
// calling it), but NOT outside applyMu — the calling handler still holds
// it until its deferred Unlock fires on return — so the hook must not
// block; see the OnConfigChanged field doc.
func (s *Server) notifyConfigChanged() {
	if s.OnConfigChanged == nil {
		return
	}
	s.mu.Lock()
	watches := append([]config.Watch(nil), s.cfg.Watches...)
	s.mu.Unlock()
	s.OnConfigChanged(watches)
}

// errWatchVanished is a save racing a delete of the same watch.
var errWatchVanished = errors.New("watch vanished")

func (s *Server) save(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	base, ok := s.findWatch(name)
	if !ok {
		s.noWatch(w, r)
		return
	}
	// renderError prefixes BasePath itself.
	backURL, backLabel := "/watch/"+url.PathEscape(name), "Back to "+name
	// A rejected save re-renders the form with what was submitted and every
	// problem marked next to its field (status 400); nothing is written.
	rejected := func(updated config.Watch, errs []fieldError) {
		data := s.detailFor(r, updated)
		data.Form = formState{Values: watchFormValues(r), Errors: errs, Notify: checkNotify(updated.Notify)}
		s.renderStatus(w, http.StatusBadRequest, "detail.html", data)
	}
	updated, ferrs := parseWatchForm(base, r)
	if len(ferrs) > 0 {
		rejected(updated, ferrs)
		return
	}
	if msg := s.blockedTrigger(base, updated); msg != "" {
		rejected(updated, []fieldError{{"ttype", msg}})
		return
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	err := s.mutateConfig(func(c *config.Config) error {
		for i := range c.Watches {
			if c.Watches[i].Name == name {
				c.Watches[i] = updated
				return nil
			}
		}
		return errWatchVanished
	})
	switch {
	case errors.Is(err, errSaveFailed):
		// Nothing is wrong with the input, so the form comes back exactly as
		// submitted with the failure above it (never history.back(), which
		// can't be trusted to restore typed text).
		data := s.detailFor(r, updated)
		kept := "the watch keeps running with its previous settings"
		if !s.isRunning(name) {
			kept = "the watch keeps its previous settings"
		}
		data.Form = formState{Values: watchFormValues(r), Failure: &writeFailure{
			Title:   "Couldn't save " + name,
			Message: "watchglass couldn't write " + s.configFile() + ", so nothing was saved and " + kept + ". Your changes are still below; make the file writable, then save again.",
			Detail:  err.Error(),
		}}
		s.renderStatus(w, http.StatusInternalServerError, "detail.html", data)
		return
	case errors.Is(err, errWatchVanished):
		s.renderError(w, r, http.StatusNotFound, errorPageData{
			Title:     "Couldn't save " + name,
			Message:   "This watch was deleted while you were editing it, so there was nothing to save.",
			BackURL:   "/",
			BackLabel: "All watches",
		})
		return
	case err != nil:
		rejected(updated, []fieldError{friendlyConfigError(err)})
		return
	}
	// The save is in config.yaml: whatever the watch was, it is set up
	// now, even saved unchanged as Create's whole-frame pixel_change.
	wasNew := s.takeCreated(name) && notSetUp(base)
	canonical, ok := s.findWatch(name)
	if !ok {
		s.renderError(w, r, http.StatusInternalServerError, errorPageData{
			Title:     "Couldn't save " + name,
			Message:   "The watch disappeared right after it was saved.",
			BackURL:   "/",
			BackLabel: "All watches",
		})
		return
	}
	// Restart, with the old crops dropped in between when the save changes
	// what the watch reads: kept, a strip of upright crops would sit beside
	// the first turned one (or a crop of the old region beside the new)
	// until enough readings pushed them out. Between Stop and Start, so no
	// reading of the old run lands after the drop and no reading of the new
	// one before it.
	s.sup.Stop(name)
	if readsDifferently(base, canonical) {
		s.reg.DropSamples(name)
	}
	// The first save that gives a new watch its own trigger type starts
	// it fresh: what it read until now was Create's whole-frame
	// pixel_change ("96.6% changed"), which would otherwise open its
	// history.csv. A watch saved before, or written by hand, keeps its
	// readings whatever it was.
	if wasNew && base.Trigger.Type != canonical.Trigger.Type {
		s.dropReadings(name)
	}
	restartErr := s.sup.Start(s.RunCtx, canonical)
	// A delivery failure was about the URLs the watch had; new ones haven't
	// been tried, so "alerts failing" would now be a claim about the wrong
	// list. (Send test notification tries them without waiting for a fire.)
	// Cleared after Restart's Stop, so no report from the old run can land
	// after it, and before the failure return, since a stopped watch with a
	// new list must not keep the old list's claim either.
	if !slices.Equal(base.Notify, canonical.Notify) {
		s.reg.ClearDelivery(name)
	}
	if err := restartErr; err != nil {
		// must_fix 1 case 1: Restart calls Stop then Start, so a Start
		// failure here (e.g. the trigger type was switched to ocr_match/
		// numeric with no tesseract on PATH) leaves the watch fully stopped
		// even though config.yaml now holds the new config — s.isRunning
		// will correctly read false and the dashboard/detail page will show
		// it stopped, not a stale healthy LED. Say so explicitly here too.
		s.logf("ERROR: save %s: saved, but restart failed: %s; the watch is now stopped", name, supervisor.WithoutName(name, err))
		didnt, stays := notRestarted(name, err)
		s.renderError(w, r, http.StatusInternalServerError, errorPageData{
			Title:     "Saved, but the watch " + didnt,
			Message:   "The new settings are in " + s.configFile() + ", but " + stays,
			Reason:    friendlyStartError(err),
			Detail:    err.Error(),
			BackURL:   backURL,
			BackLabel: backLabel,
		})
		return
	}
	s.notifyConfigChanged()
	s.setFlash(w, r, "saved", time.Now().UTC().Format(time.RFC3339), "")
	http.Redirect(w, r, watchURL(s.base(r), name, ""), http.StatusSeeOther)
}

// readsDifferently reports whether b's crops are a different picture from
// a's, or read another way: another region, another camera (the login
// aside, as runner.Fingerprint has it), another turn or preparation of the
// crop (preprocess as imgproc.Apply reads it), another engine or another
// trigger type. pixel_change compares the crop as the camera sends it and
// reads neither engine nor preprocess, so between two pixel_change
// watches only the region and the camera count.
func readsDifferently(a, b config.Watch) bool {
	camera := func(w config.Watch) string {
		if u, err := url.Parse(w.Source); err == nil && source.StripLogin(u) {
			return u.String()
		}
		return w.Source
	}
	prep := func(p config.Preprocess) config.Preprocess {
		if p.Upscale < 2 {
			p.Upscale = 0
		}
		if p.Threshold > 0 {
			p.Grayscale = false
		}
		return p
	}
	engine := func(w config.Watch) string {
		if w.Engine == "" {
			return "tesseract"
		}
		return w.Engine
	}
	if a.Region != b.Region || camera(a) != camera(b) || a.Trigger.Type != b.Trigger.Type {
		return true
	}
	// A new gate keeps other phases' readings out from here on; the old
	// strip may hold them.
	if (a.Gate == nil) != (b.Gate == nil) || (a.Gate != nil && (a.Gate.Region != b.Gate.Region || a.Gate.Pattern != b.Gate.Pattern)) {
		return true
	}
	if a.Trigger.Type == "pixel_change" {
		return false
	}
	return prep(a.Preprocess) != prep(b.Preprocess) || engine(a) != engine(b)
}

// blockedTrigger says why the submitted trigger can't run on this box: a
// text trigger type on an engine whose reader isn't installed. Writing
// that config would only stop the watch (Restart fails right after the
// save), so a CHANGE of type or engine into that state is refused before
// anything is written. A watch already saved in that state (a hand-edited
// file, or the engine gone since) still saves its other fields: its type
// is never disabled in the form, and the restart failure page says why.
func (s *Server) blockedTrigger(base, updated config.Watch) string {
	t := updated.Trigger.Type
	if t == "pixel_change" || (t == base.Trigger.Type && engineName(updated.Engine) == engineName(base.Engine)) {
		return ""
	}
	engines := s.ocrEngines()
	switch missingEngine(updated.Engine, engines.Tesseract != nil, engines.RapidOCR != nil) {
	case "tesseract":
		alt := "sevenseg"
		if engines.RapidOCR != nil {
			alt = "sevenseg or rapidocr"
		}
		return t + " reads text with tesseract, and tesseract isn't installed on this box, so saving this would stop the watch. Nothing was saved: switch Engine to " + alt + ", or install tesseract (" + ocr.TesseractInstall() + ") and restart watchglass."
	case "rapidocr":
		return t + " reads text with rapidocr, and no Python with the rapidocr package was found, so saving this would stop the watch. Nothing was saved: run pip install rapidocr onnxruntime and restart watchglass, or switch Engine."
	}
	return ""
}

// ocrEngines is the engines this box has, as watchglass found them.
func (s *Server) ocrEngines() ocr.Engines {
	s.enginesMu.RLock()
	defer s.enginesMu.RUnlock()
	return s.engines
}

// RetryFailed starts again each watch whose last start failed for cause
// (supervisor.RetryFailed), with the settings config.yaml has now: a watch
// saved while it waited, whose restart failed for the same cause, starts
// with what was saved, not what it had at start-up. It holds applyMu, so
// no save, create or delete is half done meanwhile. It returns how many
// of them now run.
func (s *Server) RetryFailed(ctx context.Context, cause error) int {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	return s.sup.RetryFailed(ctx, s.Watches(), cause)
}

// SetRapidOCR hands the pages the rapidocr engine a second check found
// after start-up, so the form offers it and Test reads with it.
func (s *Server) SetRapidOCR(e ocr.Engine) {
	s.enginesMu.Lock()
	defer s.enginesMu.Unlock()
	s.engines.RapidOCR = e
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, ok := s.findWatch(name); !ok {
		s.noWatch(w, r)
		return
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	// Persist first, then act on the supervisor/registry: if config.Save
	// fails (e.g. disk I/O error), the watch must still be running with its
	// history intact, matching config.yaml which still lists it. Stopping
	// and dropping it first would orphan a "removed" watch that the file
	// still says is present.
	err := s.mutateConfig(func(c *config.Config) error {
		out := c.Watches[:0]
		for _, wc := range c.Watches {
			if wc.Name != name {
				out = append(out, wc)
			}
		}
		c.Watches = out
		return nil
	})
	if err != nil {
		msg := "watchglass couldn't write " + s.configFile() + ", so " + name + " wasn't deleted and keeps running."
		if !errors.Is(err, errSaveFailed) {
			msg = "The rest of " + s.configFile() + " didn't validate, so " + name + " wasn't deleted and keeps running."
		}
		s.renderError(w, r, statusFor(err), errorPageData{
			Title:     "Couldn't delete " + name,
			Message:   msg,
			Detail:    err.Error(),
			BackURL:   "/",
			BackLabel: "All watches",
		})
		return
	}
	s.sup.Stop(name)
	s.reg.Drop(name)
	s.sup.Drift.Forget(name)
	s.takeCreated(name)
	// The dialog said the reading history is discarded: after Stop (which
	// waits for the run to end, so nothing records under the name now)
	// its rows go, or a watch created later under the same name would
	// export them in its history.csv. In chunks, so other watches'
	// readings wait a moment at most, and before the redirect, so the
	// promise holds when the list comes back.
	s.dropReadings(name)
	s.notifyConfigChanged()
	s.setFlash(w, r, "deleted", name, "")
	http.Redirect(w, r, s.base(r)+"/", http.StatusSeeOther)
}

// dropReadings deletes the readings the history database holds under
// name (history.Store.DropReadings), and logs how many went. Nothing
// without a database.
func (s *Server) dropReadings(name string) {
	store := s.sup.History()
	if store == nil {
		return
	}
	n, err := store.DropReadings(name)
	if err != nil {
		s.logf("watch %s: couldn't drop its %d-row reading history: %v", name, n, err)
		return
	}
	if n > 0 {
		s.logf("watch %s: dropped its reading history (%d rows)", name, n)
	}
}
