package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/demo"
	"github.com/darrenhuai/watchglass/internal/history"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/supervisor"
	"github.com/darrenhuai/watchglass/internal/web"
)

// First-run and start-up helpers: the version, the auto-created config,
// demo mode, the ready URL and the container health check.

// version is set at build time (-ldflags "-X main.version=0.1.8") by
// GoReleaser and the Dockerfile; see appVersion for other builds.
var version = "dev"

// options is everything run needs from the command line and environment.
type options struct {
	configPath, dbPath, listen, basePath, python string
	// ingress is Home Assistant ingress mode (-ingress or
	// WATCHGLASS_INGRESS=1, see internal/web/ingress.go); ingressFrom is
	// the address ingress requests may come from (-ingress-from).
	ingress     bool
	ingressFrom netip.Addr
	// tesseract is the -tesseract flag: the binary to read text with, when
	// it isn't on PATH or in the usual install places (ocr.FindTesseract).
	tesseract string
	// demo runs the built-in fake cameras from a throwaway config under
	// the temp dir (see prepareDemo); configPath and dbPath are ignored.
	demo bool
	// openBrowser opens the ready URL in the default browser: set when
	// watchglass.exe was double-clicked in Explorer.
	openBrowser bool
	// tempDir is where the demo lives; os.TempDir() unless a test says.
	tempDir string
}

// appVersion is the build's version: the one stamped in by the release
// build, else the module version `go install ...@v0.1.8` records, else
// "dev".
func appVersion() string {
	if version != "dev" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return strings.TrimPrefix(bi.Main.Version, "v")
	}
	return version
}

// supervisorAddr is where the Home Assistant Supervisor's ingress proxy
// connects from, per the add-on docs ("Only connections from 172.30.32.2
// must be allowed"): the -ingress-from default.
const supervisorAddr = "172.30.32.2"

// parseIngressFrom validates -ingress-from: one IP address, no port.
func parseIngressFrom(s string) (netip.Addr, error) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("-ingress-from %q must be one IP address (the Supervisor's is %s)", s, supervisorAddr)
	}
	return a, nil
}

// envTrue reads an on/off environment variable: 1, true, yes or on.
func envTrue(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// emptyConfig is what a config file that doesn't exist yet starts as.
const emptyConfig = "watches: []\n"

// ensureConfig creates path, holding an empty watch list, when it doesn't
// exist yet, so a first run in an empty directory (or on a fresh container
// volume) comes up with the web UI instead of exiting. Anything else wrong
// with an existing file (it can't be read, it doesn't parse) is left for
// config.Load to report: a file that is there is never rewritten here.
func ensureConfig(path string) (created bool, err error) {
	_, err = os.Stat(path)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, permissionHint(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, permissionHint(err)
	}
	// O_EXCL: a file that appeared since the Stat is someone else's.
	// 0o600, like config.Save: the file can come to hold passwords.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, permissionHint(err)
	}
	if _, err := f.WriteString(emptyConfig); err != nil {
		f.Close()
		return false, err
	}
	return true, f.Close()
}

// permissionHint adds who watchglass runs as to a permission error (which
// already names the path): in a container the fix is nearly always the
// owner of a bind-mounted directory.
func permissionHint(err error) error {
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if uid := os.Getuid(); uid >= 0 {
		return fmt.Errorf("%w (watchglass runs as uid %d, gid %d, which needs write access there)", err, uid, os.Getgid())
	}
	return err
}

// historyNote is the one start-up line about a history database that
// can't keep everything, or "": one that can't be written at all (readings
// aren't recorded either; nothing tries to, so there is no error per poll),
// or one that can be written but can't take the trigger state table.
func historyNote(store *history.Store) string {
	if err := store.WriteErr(); err != nil {
		return "history: the database can't be written, so readings aren't recorded and what each watch knows isn't kept across restarts (a restart can repeat an alert): " + permissionHint(err).Error()
	}
	if err := store.TriggerStateErr(); err != nil {
		return "history: can't keep what each watch knows across restarts, so a restart can repeat an alert: " + permissionHint(err).Error()
	}
	return ""
}

// demoDirName is the folder under the temp dir that -demo keeps its
// config and history in (demoDir adds the uid on Unix, where the temp dir
// is shared).
const demoDirName = "watchglass-demo"

// errDemoBusy is what lockDemo returns when another -demo holds the lock.
var errDemoBusy = errors.New("another watchglass -demo is running")

// demoFiles is where a -demo run keeps its files, and the lock it holds on
// them until unlock runs.
type demoFiles struct {
	dir, cfgPath, dbPath string
	unlock               func()
}

// prepareDemo writes a fresh demo config (demo.Config) into the demo dir
// (demoDir) and clears the history the last demo left, so every -demo
// start is the same. It never looks at -config. It takes the demo lock
// first, so a second -demo fails before it changes anything the first one
// is using; the caller holds the lock (runs unlock) until it exits.
func prepareDemo(root string, readText bool) (demoFiles, error) {
	dir, err := demoDir(root)
	if err != nil {
		return demoFiles{}, err
	}
	unlock, err := lockDemo(dir)
	if errors.Is(err, errDemoBusy) {
		return demoFiles{}, fmt.Errorf("%w with its files in %s; stop it first (Ctrl+C in its window)", err, dir)
	}
	if err != nil {
		return demoFiles{}, permissionHint(err)
	}
	d := demoFiles{dir: dir, cfgPath: filepath.Join(dir, "config.yaml"), dbPath: filepath.Join(dir, "watchglass.db"), unlock: unlock}
	fail := func(err error) (demoFiles, error) {
		unlock()
		return demoFiles{}, err
	}
	// The config is removed and created afresh (O_EXCL) rather than
	// overwritten, so whatever sits at that name, a link included, is
	// replaced and never written through.
	for _, p := range []string{d.dbPath, d.dbPath + "-wal", d.dbPath + "-shm", d.dbPath + "-journal", d.cfgPath + ".tmp", d.cfgPath} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fail(fmt.Errorf("couldn't reset the demo in %s: %w", dir, err))
		}
	}
	f, err := os.OpenFile(d.cfgPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(permissionHint(err))
	}
	if _, err := f.Write(demo.Config(readText)); err != nil {
		f.Close()
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	return d, nil
}

// detectEngines finds the OCR engines this box has and says what it found
// in one log line (engineReport). rapidSlow is a check for rapidocr that
// got no answer in time: main checks again in the background.
func detectEngines(python, tesseract string) (engines ocr.Engines, rapidSlow bool) {
	engines, line, rapidSlow := findEngines(python, tesseract, ocr.FindTesseract, probeRapidOCR)
	log.Print(line)
	return engines, rapidSlow
}

// rapidProbeTimeout bounds the check for rapidocr at start-up, so a wedged
// interpreter can't hold up boot. rapidRecheckTimeout bounds the second
// check, after a first that ran out of time: it runs in the background,
// while everything else is up, so it can wait longer for a slow machine.
const (
	rapidProbeTimeout   = 15 * time.Second
	rapidRecheckTimeout = 2 * time.Minute
)

// probeTimedOut is a check for rapidocr that ran out of time: that says
// nothing about whether rapidocr is installed.
type probeTimedOut struct{ err error }

func (p *probeTimedOut) Error() string { return p.err.Error() }
func (p *probeTimedOut) Unwrap() error { return p.err }

// probeRapidOCR is ocr.DetectRapidOCR with the start-up deadline. rapidocr
// is a Python package, so being on PATH proves nothing (on Windows python3
// is usually the Store stub): the probe imports it.
func probeRapidOCR(python string) (*ocr.RapidOCR, error) {
	return probeRapidOCRWithin(context.Background(), python, rapidProbeTimeout)
}

// probeRapidOCRWithin is ocr.DetectRapidOCR bounded by d, with a check
// that ran out of time marked as one (probeTimedOut).
func probeRapidOCRWithin(ctx context.Context, python string, d time.Duration) (*ocr.RapidOCR, error) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	r, err := ocr.DetectRapidOCR(ctx, python)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, &probeTimedOut{err}
	}
	return r, err
}

// recheckRapidOCR checks for rapidocr a second time, after the check at
// start-up ran out of time. The watches that read with it didn't start
// meanwhile, and say why (supervisor.ErrRapidOCRChecking). found hears the
// result: the engine, or nil with why it still can't be used
// (supervisor.ErrRapidOCRSlow when this check ran out of time too, nil
// when rapidocr isn't installed). retry then starts the waiting watches,
// which run, or fail again with the new reason. Nothing happens when ctx
// ends first: watchglass is stopping.
func recheckRapidOCR(ctx context.Context, check func(context.Context) (*ocr.RapidOCR, error), found func(ocr.Engine, error), retry func() int, logf func(string, ...any)) {
	r, err := check(ctx)
	if ctx.Err() != nil {
		return
	}
	var slow *probeTimedOut
	switch {
	case err == nil:
		found(r, nil)
		logf("engines: rapidocr=%s (it answered when checked again); starting the watches that read with it", r.Python)
	case errors.As(err, &slow):
		found(nil, supervisor.ErrRapidOCRSlow)
		logf("engines: rapidocr didn't answer within %s when checked again either; the watches that read with it stay stopped until watchglass restarts", rapidRecheckTimeout)
	default:
		found(nil, nil)
		logf("engines: rapidocr=unavailable (%v)", err)
	}
	retry()
}

// runContext is the context run serves under: it ends on Ctrl+C or
// SIGTERM. Tests end it themselves.
var runContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// findEngines is detectEngines with the lookups passed in, for tests.
//
// rapidocr is always probed, not only when a watch uses it: the web UI
// offers it for new watches only when it is there. Its absence is the
// normal case, so it is one word in the line; the probe's reasons are only
// spelled out when -python named an interpreter, which says the user
// expects it to work.
func findEngines(python, tesseract string, findTess func(string) (string, error), probeRapid func(string) (*ocr.RapidOCR, error)) (ocr.Engines, string, bool) {
	engines := ocr.Engines{SevenSeg: ocr.NewSevenSeg()}
	var tessNote, rapidNote string
	if bin, err := findTess(tesseract); err == nil {
		engines.Tesseract = ocr.NewTesseract(bin)
		tessNote = bin
	} else if tesseract != "" {
		tessNote = fmt.Sprintf("missing (%v)", err)
	} else {
		tessNote = "missing (" + ocr.TesseractInstall() + ", then restart watchglass; or pass -tesseract <path>)"
	}
	var slow *probeTimedOut
	rapid, err := probeRapid(python)
	if err == nil {
		engines.RapidOCR = rapid
		rapidNote = rapid.Python
	} else if errors.As(err, &slow) {
		// It may well be installed: a busy machine can take that long to
		// load it.
		rapidNote = "didn't answer within " + rapidProbeTimeout.String() + ", checking again in the background"
		if python != "" {
			rapidNote += " (" + err.Error() + ")"
		}
	} else if python != "" {
		rapidNote = fmt.Sprintf("unavailable (%v)", err)
	} else {
		rapidNote = "not installed"
	}
	return engines, "engines: tesseract=" + tessNote + ", sevenseg=built-in, rapidocr=" + rapidNote, slow != nil
}

// dialAddr is a host:port that reaches a server listening on listen: a
// wildcard host (":8080", "0.0.0.0:8080", "[::]:8080") becomes 127.0.0.1.
// A non-empty port replaces listen's (the port actually bound, for ":0").
func dialAddr(listen, port string) string {
	host, p, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if port != "" {
		p = port
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, p)
}

// readyURL is the address the start-up log tells people to open.
func readyURL(listen string, bound net.Addr) string {
	port := ""
	if bound != nil {
		_, port, _ = net.SplitHostPort(bound.String())
	}
	return "http://" + dialAddr(listen, port) + "/"
}

// logReady logs the line that says where to open watchglass, and after it
// sshHint's line when that applies. url is the ready URL, hasAuth whether
// the config has an auth: block, getenv os.Getenv outside tests.
func logReady(logf func(string, ...any), o options, url string, hasAuth bool, getenv func(string) string) {
	switch {
	case o.ingress:
		// The Supervisor reaches this address; people open the sidebar
		// entry, whose links carry the ingress prefix.
		logf("watchglass %s ready on %s in ingress mode (open it from the Home Assistant sidebar; ingress requests are accepted from %s)", appVersion(), url, o.ingressFrom)
	case o.basePath == "":
		logf("watchglass %s ready: open %s", appVersion(), url)
		// The demo's config is rewritten on every start, so an auth:
		// block added to it would be gone on the next one.
		configPath := o.configPath
		if o.demo {
			configPath = ""
		}
		if hint := sshHint(o.listen, url, configPath, hasAuth, getenv("SSH_CONNECTION"), getenv("USER")); hint != "" {
			logf("%s", hint)
		}
	default:
		// Behind a proxy that strips the prefix, every link on the page
		// starts with basePath, which only resolves through the proxy.
		logf("watchglass %s ready on %s (links start with %s, so open it through your reverse proxy)", appVersion(), url, o.basePath)
	}
}

// securityDocURL is where the hint below sends people for the auth: block.
// It is a full link because the release archives carry no docs folder.
const securityDocURL = "https://github.com/darrenhuai/watchglass/blob/master/docs/security.md#reaching-it-from-other-machines"

// sshHint is the line after "ready: open http://127.0.0.1:8080/" when
// watchglass was started from an SSH session on a loopback address, the
// usual first run on a Pi or a home server. That address only opens in a
// browser on the machine itself, and the person reading it is at another
// one, so the hint says how to get there: an SSH port forward (nothing to
// change, no password needed), or -listen with an auth: block. sshConn is
// $SSH_CONNECTION ("client-ip client-port server-ip server-port"); without
// it there is no hint. url is the ready URL. configPath is the config file
// an auth: block would go in, or "" for the demo, which then gets only the
// port forward. hasAuth means that file already has an auth: block, so
// -listen is all that is left to do. user ($USER) goes in front of the
// address in the ssh command when it is known.
func sshHint(listen, url, configPath string, hasAuth bool, sshConn, user string) string {
	fields := strings.Fields(sshConn)
	if len(fields) != 4 || !isLoopback(listen) {
		return ""
	}
	host, port, err := net.SplitHostPort(strings.TrimSuffix(strings.TrimPrefix(url, "http://"), "/"))
	if err != nil {
		return ""
	}
	server := fields[2]
	if user != "" {
		server = user + "@" + server
	}
	hint := fmt.Sprintf("you're connected over SSH, so %s only opens in a browser on this machine. "+
		"To open it from your own computer, forward the port with ssh -L %s:%s %s and open http://127.0.0.1:%s/ there",
		url, port, net.JoinHostPort(host, port), server, port)
	switch {
	case configPath == "":
	case hasAuth:
		hint += fmt.Sprintf(", or start watchglass with -listen 0.0.0.0:%s (the auth: block in %s already asks for a password; see %s)", port, configPath, securityDocURL)
	default:
		hint += fmt.Sprintf(", or add an auth: block to %s and start watchglass with -listen 0.0.0.0:%s (see %s)", configPath, port, securityDocURL)
	}
	return hint
}

// runHealthcheck is -healthcheck: exit status 0 when watchglass answers
// on listen (probeWatchglass), 1 when it doesn't.
func runHealthcheck(listen string) int {
	if err := probeWatchglass(listen); err != nil {
		fmt.Fprintln(os.Stderr, "watchglass: healthcheck:", err)
		return 1
	}
	return 0
}

// probeWatchglass GETs / on listen and reports whether a working watchglass
// answered: one that sets web.IdentityHeader, with any status below 500,
// the 401 a server with an auth: block gives an anonymous request
// included. No answer, a 5xx, or another program on the port is an error.
func probeWatchglass(listen string) error {
	client := &http.Client{
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	addr := dialAddr(listen, "")
	resp, err := client.Get("http://" + addr + "/")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.Header.Get(web.IdentityHeader) == "" {
		return fmt.Errorf("something answers on %s, but it isn't watchglass", addr)
	}
	if resp.StatusCode >= 500 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// listenError explains a failed listen. The common one is a port another
// program (or another watchglass) already has, and the fix is a free one:
// the first of the next ten ports that is free now (probeHost says how it
// is tried when listen is on every interface). The hint names the flag,
// not a command line: "watchglass -listen ..." typed as it is fails in
// PowerShell and in a Unix shell, where the binary is ./watchglass. With
// demo (watchglass started with -demo) the flag keeps -demo, or following
// the hint would start the user's own config instead of the demo.
func listenError(listen string, demo bool, err error) error {
	var errno syscall.Errno
	// 10048 is Windows' WSAEADDRINUSE, which syscall.EADDRINUSE isn't.
	if !errors.As(err, &errno) || (errno != syscall.EADDRINUSE && errno != 10048) {
		return err
	}
	flags := "-listen"
	if demo {
		flags = "-demo -listen"
	}
	msg := fmt.Sprintf("%v\nAnother program is already using %s. Close it, or start watchglass from a terminal ", err, listen)
	host, port, perr := net.SplitHostPort(listen)
	n, aerr := strconv.Atoi(port)
	if perr != nil || aerr != nil || n <= 0 || n > 65535 {
		return errors.New(msg + "on a free port with " + flags)
	}
	probe, everywhere := probeHost(host)
	for p := n + 1; p <= n+10 && p <= 65535; p++ {
		ps := strconv.Itoa(p)
		if !portFree(net.JoinHostPort(probe, ps)) {
			continue
		}
		if everywhere && (portAnswers(net.JoinHostPort("127.0.0.1", ps)) || portAnswers(net.JoinHostPort("::1", ps))) {
			continue
		}
		return errors.New(msg + "on a free port with " + flags + " " + net.JoinHostPort(host, ps))
	}
	// None of the ten is free: one past them, which wasn't tried.
	if p := n + 11; p <= 65535 {
		return errors.New(msg + "on another port, for example with " + flags + " " + net.JoinHostPort(host, strconv.Itoa(p)))
	}
	return errors.New(msg + "on another port with " + flags)
}

// probeHost is where listenError tries to bind the next ports for a
// -listen host, and whether that host is every interface (no host, 0.0.0.0
// or ::). For every interface the bind is tried on 127.0.0.1: binding every
// interface, even for a moment, can raise a Windows Firewall prompt while
// watchglass is exiting with an error, for a port it never uses. A loopback
// bind alone isn't enough there: Windows lets 127.0.0.1:N bind while
// another program listens on 0.0.0.0:N, and watchglass's own listen on
// every interface would then fail the same way. So for every interface
// listenError also counts a port as taken when a connect to it on loopback
// is answered (portAnswers), as it is by a program listening on every
// interface, IPv4 or IPv6. A program listening only on one other address
// isn't seen. Any other host is tried as it is.
func probeHost(host string) (probe string, everywhere bool) {
	if host == "" {
		return "127.0.0.1", true
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil && ip.IsUnspecified() {
		return "127.0.0.1", true
	}
	return host, false
}

// portAnswers reports whether something accepts a connection on addr now.
// A connect raises no firewall prompt. No answer within a short wait counts
// as nothing there: on Windows a refused connect to loopback can take a
// second or more to say so. A variable so a test can say which ports
// answer.
var portAnswers = func(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// portFree reports whether addr can be listened on now. A variable so a
// test can say which ports are taken.
var portFree = func(addr string) bool {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

// isLoopback reports whether listen only accepts connections from this
// machine.
func isLoopback(listen string) bool {
	return strings.HasPrefix(listen, "127.0.0.1") || strings.HasPrefix(listen, "localhost") ||
		strings.HasPrefix(listen, "[::1]")
}

// noFFmpegNote is the boot log's line for the watches that get their
// picture through ffmpeg, when it isn't installed; "" when none does.
func noFFmpegNote(watches []config.Watch) string {
	var names []string
	for _, w := range watches {
		if kind, err := config.SourceKind(w.Source); err == nil && kind == "ffmpeg" {
			names = append(names, strconv.Quote(w.Name))
		}
	}
	var who string
	switch len(names) {
	case 0:
		return ""
	case 1:
		who = "watch " + names[0] + " gets no picture without it"
	default:
		who = fmt.Sprintf("%d watches get no picture without it (%s)", len(names), strings.Join(names, ", "))
	}
	return "ffmpeg isn't installed, and " + who + ". Install it (" + source.FFmpegInstall() + ")"
}
