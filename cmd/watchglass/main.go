package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/demo"
	"github.com/darrenhuai/watchglass/internal/hass"
	"github.com/darrenhuai/watchglass/internal/history"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/supervisor"
	"github.com/darrenhuai/watchglass/internal/web"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to config file (created, with no watches, if it doesn't exist)")
	dbPath := flag.String("db", "watchglass.db", "path to sqlite history database")
	listen := flag.String("listen", "127.0.0.1:8080", "web UI listen address (localhost-only by default; add an auth: block to config.yaml before exposing it)")
	basePath := flag.String("base-path", "", "URL path prefix for links/redirects when running behind a reverse proxy that strips it (e.g. /watchglass); empty (default) leaves the UI unprefixed")
	ingress := flag.Bool("ingress", false, "Home Assistant ingress mode, for the add-on (also WATCHGLASS_INGRESS=1): requests from the Supervisor get its X-Ingress-Path prefix on every link and skip basic auth; off (default) ignores the header")
	ingressFrom := flag.String("ingress-from", supervisorAddr, "the one address ingress requests come from (the Supervisor's); only change it to test against a stand-in proxy")
	python := flag.String("python", "", "Python interpreter for engine: rapidocr (default: first of python3, python on PATH that imports rapidocr)")
	tesseract := flag.String("tesseract", "", "tesseract binary for reading text (default: tesseract on PATH, else where the installers put it, on Windows %ProgramFiles%\\Tesseract-OCR)")
	demoMode := flag.Bool("demo", false, "try watchglass on its built-in fake cameras (a printer, a scale, an electricity meter and a boiler), with its own config in the temp dir that is reset on every start; -config and -db are not touched (also WATCHGLASS_DEMO=1)")
	healthcheck := flag.Bool("healthcheck", false, "check that the watchglass on -listen answers: exit 0 if it does, 1 if not (for container health checks)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("watchglass", appVersion())
		return
	}
	if *healthcheck {
		os.Exit(runHealthcheck(*listen))
	}

	// Double-clicked in Explorer: the console window is watchglass's own
	// and closes the moment it exits, so an error waits for Enter or
	// nobody would ever read it.
	explorer := launchedFromExplorer()
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "watchglass:", err)
		if explorer {
			waitForEnter()
		}
		os.Exit(1)
	}

	bp, err := normalizeBasePath(*basePath)
	if err != nil {
		fail(err)
	}
	from, err := parseIngressFrom(*ingressFrom)
	if err != nil {
		fail(err)
	}
	o := options{
		configPath:  *configPath,
		dbPath:      *dbPath,
		listen:      *listen,
		basePath:    bp,
		ingress:     *ingress || envTrue("WATCHGLASS_INGRESS"),
		ingressFrom: from,
		python:      *python,
		tesseract:   *tesseract,
		demo:        *demoMode || envTrue("WATCHGLASS_DEMO"),
		openBrowser: explorer,
		tempDir:     os.TempDir(),
	}
	if o.demo {
		flag.Visit(func(f *flag.Flag) {
			if f.Name == "config" || f.Name == "db" {
				log.Printf("demo: ignoring -%s %s; the demo keeps its own config and history", f.Name, f.Value)
			}
		})
	}
	if err := run(o); err != nil {
		fail(err)
	}
}

// redactBootErr masks any URL password in an error that stops watchglass
// at boot, the way the web UI and the logs show a source. config.Load's
// refusals quote a source they can't use ("unsupported source
// \"ftp://user:pass@cam/...\""), and that text goes to the console, a
// container's log and the add-on's log page. sources are the URLs the
// error may quote, when the caller knows them. The result still unwraps to
// err, so errors.Is keeps working (permissionHint relies on it).
func redactBootErr(err error, sources ...string) error {
	if err == nil {
		return nil
	}
	msg := source.RedactText(err.Error(), sources...)
	if msg == err.Error() {
		return err
	}
	return &redactedErr{msg: msg, err: err}
}

type redactedErr struct {
	msg string
	err error
}

func (e *redactedErr) Error() string { return e.msg }
func (e *redactedErr) Unwrap() error { return e.err }

// normalizeBasePath validates and trims -base-path. Empty stays empty — the
// default, byte-identical to pre-BasePath behavior. A non-empty value must
// start with "/" (the actual mistake this guards against: a bare
// "watchglass" would silently produce relative links); one trailing slash
// is trimmed for convenience so "-base-path /watchglass/" and
// "-base-path /watchglass" behave the same.
func normalizeBasePath(bp string) (string, error) {
	if bp == "" {
		return "", nil
	}
	if !strings.HasPrefix(bp, "/") {
		return "", fmt.Errorf("-base-path %q must start with \"/\" (e.g. -base-path /watchglass)", bp)
	}
	return strings.TrimSuffix(bp, "/"), nil
}

func run(o options) error {
	// Bound first, before any watch starts and before -demo resets its
	// files: a port that is taken fails the start-up cleanly instead of
	// after a second copy of every watch has begun polling (and
	// notifying), or after a second -demo has wiped the first one's
	// history.
	ln, err := net.Listen("tcp", o.listen)
	if err != nil {
		// Double-clicked while the first copy is still running: send the
		// browser to that one rather than failing. Only if it really is
		// watchglass answering; 8080 is a popular port.
		if o.openBrowser && probeWatchglass(o.listen) == nil {
			url := readyURL(o.listen, nil)
			fmt.Printf("watchglass is already running at %s; opening it.\n", url)
			return openBrowser(url)
		}
		return listenError(o.listen, o.demo, err)
	}
	defer ln.Close()

	var engines ocr.Engines
	// rapidSlow: the check for rapidocr got no answer in time; it runs
	// again in the background once the web UI is up (recheckRapidOCR).
	var rapidSlow bool
	demoDir := ""
	newConfig := false // config.yaml didn't exist and was just created empty
	if o.demo {
		// demo-printer reads the text when tesseract is here, so the
		// engines are found before its config is written.
		engines, rapidSlow = detectEngines(o.python, o.tesseract)
		d, err := prepareDemo(o.tempDir, engines.Tesseract != nil)
		if err != nil {
			return err
		}
		defer d.unlock()
		demoDir, o.configPath, o.dbPath = d.dir, d.cfgPath, d.dbPath
		log.Printf("demo: %d fake cameras and %d watches; config and history in %s, reset on every start", len(demo.Scenes), demo.Watches, d.dir)
		if engines.Tesseract == nil {
			log.Printf("demo: tesseract isn't installed, so demo-printer watches for the pixels changing instead of reading PRINT COMPLETE")
		}
	} else {
		created, err := ensureConfig(o.configPath)
		if err != nil {
			return err
		}
		if created {
			abs, _ := filepath.Abs(o.configPath)
			log.Printf("created %s (empty; add watches in the web UI)", abs)
		}
		newConfig = created
	}

	cfg, err := config.Load(o.configPath)
	if err != nil {
		return permissionHint(redactBootErr(err))
	}

	store, err := history.Open(o.dbPath)
	if err != nil {
		return fmt.Errorf("open history db: %w", permissionHint(err))
	}
	defer store.Close()
	if line := historyNote(store); line != "" {
		log.Print(line)
	}

	var pruneDone chan struct{}
	// Defer join before closing store: ctx.Done() → pruneDone → store.Close() (LIFO).
	defer func() {
		if pruneDone != nil {
			<-pruneDone
		}
	}()

	if !o.demo {
		engines, rapidSlow = detectEngines(o.python, o.tesseract)
	}
	// A watch whose engine isn't here doesn't start, and says what to
	// install on its page, in the list and in Home Assistant; the rest
	// run (supervisor.Start, startWatches).

	needsFFmpegWatch := ""
	for _, w := range cfg.Watches {
		kind, err := config.SourceKind(w.Source)
		if err != nil {
			return redactBootErr(err, w.Source)
		}
		if kind == "ffmpeg" && needsFFmpegWatch == "" {
			needsFFmpegWatch = w.Name
		}
	}
	if needsFFmpegWatch != "" {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			return fmt.Errorf("watch %q uses an rtsp/device source but ffmpeg is not on PATH; "+
				"install it (e.g. apt install ffmpeg / choco install ffmpeg)", needsFFmpegWatch)
		}
	}

	ctx, stop := runContext()
	defer stop()

	reg := state.New(10)
	var pub *hass.Publisher
	// Registered before StopAll's defer so LIFO runs StopAll first, then
	// this: watches drain their last publishes, then MQTT says offline.
	defer func() {
		if pub != nil {
			pub.Close()
		}
	}()
	sup := supervisor.New(store, reg, engines, log.Printf)
	defer sup.StopAll()
	if rapidSlow {
		sup.SetRapidOCR(nil, supervisor.ErrRapidOCRChecking)
	}

	if cfg.MQTT != nil {
		// hass.Start makes the publisher before it starts connecting, and
		// every established connection (the first and each reconnect)
		// resyncs discovery and state from the publisher's own copy of the
		// watch list, which SyncAsync keeps current: the boot list below,
		// then every UI save (ws.OnConfigChanged). Nothing is published
		// while the broker is away, and a dead broker never blocks startup:
		// paho retries in the background, and Status says why it can't
		// connect (the web UI's topbar, and a log line at most once a
		// minute).
		pub, err = hass.Start(*cfg.MQTT, log.Printf)
		if err != nil {
			return fmt.Errorf("mqtt: %w", err)
		}
		pub.SyncAsync(cfg.Watches)
		sup.OnEvent = pub.OnEvent
		sup.OnHealth = pub.OnHealth
		sup.OnReport = func(name string, rp runner.Report) { pub.OnReport(name, hass.Report(rp)) }
		sup.OnStart = tellStart(pub)
		log.Printf("mqtt: publishing to %s (discovery prefix %s); changes to the mqtt: block need a restart", hass.RedactBroker(cfg.MQTT.Broker), cfg.MQTT.DiscoveryPrefix)
	}

	if cfg.HistoryDays > 0 {
		retention := time.Duration(cfg.HistoryDays) * 24 * time.Hour
		prune := func() {
			n, err := store.Prune(time.Now().Add(-retention))
			if err != nil {
				log.Printf("history: prune: %v", err)
				return
			}
			if n > 0 {
				log.Printf("history: pruned %d readings older than %d days", n, cfg.HistoryDays)
			}
		}
		prune()
		pruneDone = make(chan struct{})
		go func() {
			defer close(pruneDone)
			t := time.NewTicker(24 * time.Hour)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					prune()
				}
			}
		}()
	}

	bootWatches(ctx, sup, cfg.Watches, newConfig, log.Printf)

	ws, err := web.New(o.configPath, cfg, sup, reg, engines, log.Printf)
	if err != nil {
		return err
	}
	ws.RunCtx = ctx
	ws.BasePath = o.basePath
	ws.Ingress = o.ingress
	ws.IngressFrom = o.ingressFrom
	ws.DemoDir = demoDir
	var publish func([]config.Watch)
	if pub != nil {
		// UI saves hand the publisher the new list through the same
		// SyncAsync queue the reconnect resync reads from, so a save racing
		// a reconnect can't desync the two: whichever lands second just
		// republishes the same current state the first one did.
		publish = pub.SyncAsync
		ws.MQTTStatus = pub.Status
	}
	ws.OnConfigChanged = configChanged(sup, publish)
	if rapidSlow {
		go recheckRapidOCR(ctx, func(ctx context.Context) (*ocr.RapidOCR, error) {
			return probeRapidOCRWithin(ctx, o.python, rapidRecheckTimeout)
		}, func(e ocr.Engine, why error) {
			sup.SetRapidOCR(e, why)
			if e != nil {
				ws.SetRapidOCR(e)
			}
		}, func() int {
			// The web server's list, not the one at start-up: a watch
			// saved while it waited starts with what was saved.
			return ws.RetryFailed(ctx, supervisor.ErrRapidOCRChecking)
		}, log.Printf)
	}

	if cfg.Auth == nil && !isLoopback(o.listen) {
		// SUPERVISOR_TOKEN: the Home Assistant add-on runs this same image.
		// In ingress mode its port isn't published unless the user maps it
		// in the add-on's Network settings, so the WARNING isn't true by
		// default there; a plain note says what the mapping would mean.
		if o.ingress {
			log.Printf("ingress mode: requests through the Home Assistant sidebar are behind Home Assistant's login; anything that reaches %s directly isn't (add an auth: block to config.yaml before publishing the port in the add-on's Network settings)", o.listen)
		} else if envTrue("WATCHGLASS_IN_CONTAINER") && os.Getenv("SUPERVISOR_TOKEN") == "" {
			// The image listens on 0.0.0.0 on purpose: inside a container
			// that is the only way to be reachable at all, and the port
			// mapping (127.0.0.1:8080:8080 in the compose file) decides who
			// can. Every start said WARNING about it, and it isn't one.
			log.Printf("listening on %s inside the container; the port mapping decides who can reach it (add an auth: block to config.yaml before publishing it beyond localhost)", o.listen)
		} else {
			log.Printf("WARNING: web UI is listening on %s with NO authentication: anyone who can reach it "+
				"controls your watches and sees your streams; add an auth: block or bind to localhost", o.listen)
		}
	}

	srv := &http.Server{Handler: ws.Handler()}
	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(shCtx)
	}()
	url := readyURL(o.listen, ln.Addr())
	logReady(log.Printf, o, url, cfg.Auth != nil, os.Getenv)
	if o.openBrowser {
		if err := openBrowser(url); err != nil {
			log.Printf("couldn't open a browser (%v); open %s yourself", err, url)
		}
		fmt.Println("watchglass is running. Close this window to stop it.")
	}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// bootWatches starts the configured watches at boot. First it drops the
// saved trigger state of any watch deleted or renamed in config.yaml while
// watchglass was off, unless the config was only just created: then an
// empty list most likely means a wrong -config path next to the real -db,
// and wiping every watch's state would repeat all their alerts on the next
// correct start. A stale row left by that is dropped on the next change in
// the web UI or the next boot.
func bootWatches(ctx context.Context, sup *supervisor.Supervisor, watches []config.Watch, newConfig bool, logf func(string, ...any)) {
	if !newConfig {
		sup.ForgetExcept(watches)
	}
	startWatches(ctx, sup, watches, logf)
}

// configChanged is what runs after every save, create and delete in the web
// UI, with the new watch list. A deleted watch's saved trigger state goes
// with it, so a watch created later under the same name starts as a new
// one; the handler has already stopped the watch, so nothing writes that
// row again. Then Home Assistant hears about the list, if MQTT is on
// (publish is nil when it isn't).
func configChanged(sup *supervisor.Supervisor, publish func([]config.Watch)) func([]config.Watch) {
	return func(watches []config.Watch) {
		sup.ForgetExcept(watches)
		if publish != nil {
			publish(watches)
		}
	}
}

// tellStart passes how each start of a watch went to Home Assistant, so a
// watch that isn't running doesn't look healthy there: with the reason the
// web UI gives when it failed.
func tellStart(pub *hass.Publisher) func(string, *supervisor.StartFailure) {
	return func(name string, failed *supervisor.StartFailure) {
		if failed == nil {
			pub.OnStarted(name)
			return
		}
		pub.OnStartFailed(name, web.StartReason(failed.Err), failed.Since)
	}
}

// engineMissing is a start that failed because an engine the watch reads
// with isn't on this machine, or hasn't answered yet.
func engineMissing(err error) bool {
	for _, e := range []error{ocr.ErrNoTesseract, ocr.ErrNoRapidOCR, supervisor.ErrRapidOCRChecking, supervisor.ErrRapidOCRSlow} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// startWatches starts every configured watch, logging and continuing past
// any that fail to start rather than aborting: config.Validate (called by
// Load, above) rejects everything it knows how to check, but a Start
// failure is still possible for anything Validate can't see from the
// static config alone. Bug 1: this loop used to return the first Start
// error, which made run() (and so main) exit non-zero — fine on a normal
// launch, but fatal at boot under a restart-always supervisor
// (docker restart: unless-stopped): the very next start hits the exact
// same failing watch and exits again, crash-looping the whole daemon
// (every OTHER watch included) until someone hand-edits config.yaml. Since
// the web UI is what lets a user fix a bad watch's config in the first
// place, it must come up regardless of any individual watch's fate.
func startWatches(ctx context.Context, sup *supervisor.Supervisor, watches []config.Watch, logf func(string, ...any)) {
	for _, w := range watches {
		if err := sup.Start(ctx, w); err != nil {
			if engineMissing(err) {
				// The reason says what to install, or that the engine
				// is checked again: the config may be fine.
				logf("ERROR: watch %q failed to start: %s", w.Name, supervisor.WithoutName(w.Name, err))
				continue
			}
			logf("ERROR: watch %q failed to start: %s (fix its config in the web UI or config.yaml)", w.Name, supervisor.WithoutName(w.Name, err))
			continue
		}
		logf("watching %q (%s every %v)", w.Name, w.Trigger.Type, time.Duration(w.Interval))
	}
}
