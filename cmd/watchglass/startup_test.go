package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/demo"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/web"
)

// A first run with no config file creates one with no watches (0600) and
// carries on: config.Load accepts what it wrote.
func TestEnsureConfigCreatesAMissingFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	created, err := ensureConfig(p)
	if err != nil || !created {
		t.Fatalf("ensureConfig = %v, %v; want created", created, err)
	}
	raw, err := os.ReadFile(p)
	if err != nil || string(raw) != "watches: []\n" {
		t.Fatalf("created file = %q, %v", raw, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
			t.Errorf("created with mode %v, want 0600: it can come to hold passwords", fi.Mode().Perm())
		}
	}
	cfg, err := config.Load(p)
	if err != nil || len(cfg.Watches) != 0 {
		t.Fatalf("Load after create: %v, %+v", err, cfg)
	}
	// Second run: the file is there and is left alone.
	if created, err := ensureConfig(p); created || err != nil {
		t.Errorf("second ensureConfig = %v, %v; want untouched", created, err)
	}
}

// -config /config/sub/config.yaml on a fresh volume: the missing
// directories are made too.
func TestEnsureConfigCreatesMissingDirectories(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a", "b", "config.yaml")
	if created, err := ensureConfig(p); err != nil || !created {
		t.Fatalf("ensureConfig = %v, %v", created, err)
	}
	if _, err := config.Load(p); err != nil {
		t.Fatal(err)
	}
}

// A file that is there but broken is the user's: run stops at Load with
// the parse error and never rewrites it.
func TestRunLeavesAMalformedConfigAlone(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	broken := "watches:\n  - name: printer\n    source: [unclosed\n"
	if err := os.WriteFile(p, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	err := run(options{configPath: p, dbPath: filepath.Join(dir, "w.db"), listen: "127.0.0.1:0", tempDir: dir})
	if err == nil || !strings.Contains(err.Error(), "parse") {
		t.Fatalf("run = %v, want a parse error", err)
	}
	if raw, _ := os.ReadFile(p); string(raw) != broken {
		t.Errorf("malformed config was modified: %q", raw)
	}
	if _, err := os.Stat(filepath.Join(dir, "w.db")); err == nil {
		t.Error("nothing past Load should have run (the history db was created)")
	}
}

// -demo writes its own config and db under the temp dir, fresh each start,
// and never creates or changes a config.yaml in the working directory.
func TestPrepareDemoLeavesTheWorkingConfigAlone(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	root := t.TempDir()

	d, err := prepareDemo(root, false)
	if err != nil {
		t.Fatal(err)
	}
	dir, cfgPath, dbPath := d.dir, d.cfgPath, d.dbPath
	if _, err := os.Stat(filepath.Join(cwd, "config.yaml")); !os.IsNotExist(err) {
		t.Errorf("prepareDemo created config.yaml in the working directory (%v)", err)
	}
	if filepath.Dir(dir) != root || !strings.HasPrefix(filepath.Base(dir), "watchglass-demo") ||
		filepath.Dir(cfgPath) != dir || filepath.Dir(dbPath) != dir {
		t.Errorf("demo paths %q %q %q should be in a watchglass-demo folder under %s", dir, cfgPath, dbPath, root)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Watches) != 4 || cfg.Watches[0].Source != "demo:printer" || cfg.Watches[1].Source != "demo:sevenseg" ||
		cfg.Watches[2].Source != "demo:meter" || cfg.Watches[3].Source != "demo:boiler" {
		t.Errorf("demo watches = %+v", cfg.Watches)
	}

	// An existing working-directory config is not touched either, and a
	// restart resets both the config and the history.
	mine := "watches: []\n# mine\n"
	if err := os.WriteFile(filepath.Join(cwd, "config.yaml"), []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("watches: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, []byte("old history"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.unlock()
	d2, err := prepareDemo(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.unlock()
	if d2.dir != dir {
		t.Errorf("a restart moved the demo from %s to %s", dir, d2.dir)
	}
	if raw, _ := os.ReadFile(filepath.Join(cwd, "config.yaml")); string(raw) != mine {
		t.Errorf("working-directory config changed: %q", raw)
	}
	if raw, _ := os.ReadFile(cfgPath); string(raw) != string(demo.Config(true)) {
		t.Errorf("demo config not rewritten fresh: %q", raw)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Errorf("the last demo's history should be cleared (%v)", err)
	}
}

// A second -demo while one is running stops before it touches anything:
// on Unix deleting the first one's open history would succeed and quietly
// orphan it.
func TestPrepareDemoRefusesWhileAnotherDemoRuns(t *testing.T) {
	root := t.TempDir()
	d, err := prepareDemo(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.dbPath, []byte("first demo's history"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareDemo(root, false); !errors.Is(err, errDemoBusy) || !strings.Contains(err.Error(), d.dir) {
		t.Fatalf("second prepareDemo = %v, want errDemoBusy naming %s", err, d.dir)
	}
	if raw, _ := os.ReadFile(d.dbPath); string(raw) != "first demo's history" {
		t.Errorf("the running demo's history was touched: %q", raw)
	}
	d.unlock()
	d2, err := prepareDemo(root, false)
	if err != nil {
		t.Fatalf("after the first demo stopped: %v", err)
	}
	d2.unlock()
}

// A config.yaml someone planted as a link is replaced, never written
// through to what it points at.
func TestPrepareDemoNeverWritesThroughALink(t *testing.T) {
	root := t.TempDir()
	d, err := prepareDemo(root, false)
	if err != nil {
		t.Fatal(err)
	}
	d.unlock()
	victim := filepath.Join(t.TempDir(), "victim.txt")
	if err := os.WriteFile(victim, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Remove(d.cfgPath)
	if err := os.Symlink(victim, d.cfgPath); err != nil {
		t.Skipf("can't make symlinks here: %v", err)
	}
	d2, err := prepareDemo(root, false)
	if err != nil {
		t.Fatal(err)
	}
	d2.unlock()
	if raw, _ := os.ReadFile(victim); string(raw) != "precious" {
		t.Errorf("the link's target was overwritten: %q", raw)
	}
	if fi, err := os.Lstat(d2.cfgPath); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("config.yaml should be a fresh regular file (%v, %v)", fi, err)
	}
}

// On Unix the temp dir is shared: the demo folder is per-uid and private,
// and one that is a link (to a folder somebody else controls) is refused.
func TestDemoDirIsPrivateOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows temp dir is already per-user")
	}
	root := t.TempDir()
	want := filepath.Join(root, fmt.Sprintf("watchglass-demo-%d", os.Getuid()))
	if err := os.Mkdir(want, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(want, 0o777) // past the umask: opened up, as an older watchglass or a stranger might leave it
	d, err := prepareDemo(root, false)
	if err != nil {
		t.Fatal(err)
	}
	d.unlock()
	if d.dir != want {
		t.Errorf("demo dir = %s, want %s", d.dir, want)
	}
	if fi, _ := os.Stat(d.dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("demo dir mode = %v, want 0700", fi.Mode().Perm())
	}

	elsewhere := t.TempDir()
	linked := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(linked, filepath.Base(want))); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareDemo(linked, false); err == nil || !strings.Contains(err.Error(), "not a directory owned by") {
		t.Errorf("a linked demo dir: prepareDemo = %v, want a refusal", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("files were written through the link: %v", entries)
	}
}

// Running -demo on a port that is taken fails before the demo's files are
// reset, so the demo already running there keeps its history, and the
// error says what to do.
func TestRunOnATakenPortFailsBeforeTouchingTheDemo(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	root := t.TempDir()
	d, err := prepareDemo(root, false)
	if err != nil {
		t.Fatal(err)
	}
	d.unlock()
	if err := os.WriteFile(d.dbPath, []byte("running demo's history"), 0o600); err != nil {
		t.Fatal(err)
	}
	listen := taken.Addr().String()
	err = run(options{demo: true, listen: listen, tempDir: root})
	if err == nil || !strings.Contains(err.Error(), "Another program is already using "+listen) {
		t.Fatalf("run = %v, want the port-taken explanation", err)
	}
	// The hint keeps -demo: without it, following it starts the user's
	// own config.
	if !strings.Contains(err.Error(), "start watchglass from a terminal on a free port with -demo -listen 127.0.0.1:") {
		t.Errorf("run = %v, want the hint to keep -demo", err)
	}
	if raw, _ := os.ReadFile(d.dbPath); string(raw) != "running demo's history" {
		t.Errorf("the demo was reset before the listen failed: %q", raw)
	}
}

// The hint names the first of the next ten ports that binds, as the flag
// to add rather than a command ("watchglass -listen ..." fails as typed
// in PowerShell and in a Unix shell).
func TestListenErrorSuggestsAFreePort(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	_, lerr := net.Listen("tcp", taken.Addr().String())
	if lerr == nil {
		t.Fatal("listening twice on one port succeeded")
	}
	port := taken.Addr().(*net.TCPAddr).Port
	got := listenError(taken.Addr().String(), false, lerr).Error()
	m := regexp.MustCompile(`\nAnother program is already using 127\.0\.0\.1:\d+\. Close it, or start watchglass from a terminal on a free port with -listen 127\.0\.0\.1:(\d+)$`).FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("listenError = %q", got)
	}
	// The port it names was free when it said so (another program on this
	// machine may have taken it since, so only the range is checked here).
	if p, _ := strconv.Atoi(m[1]); p <= port || p > port+10 {
		t.Errorf("suggested port %d, want one of %d to %d", p, port+1, port+10)
	}
	if strings.Contains(got, "watchglass -listen") {
		t.Errorf("listenError = %q: a command typed as is fails in PowerShell", got)
	}
	// Anything else passes through unchanged.
	other := errors.New("listen tcp: lookup nowhere: no such host")
	if got := listenError("nowhere:80", false, other); got != other {
		t.Errorf("listenError(other) = %v", got)
	}
}

// Taken ports are skipped; with all ten taken it doesn't call the one it
// names free; -demo stays in the flag.
func TestListenErrorChecksThePortItSuggests(t *testing.T) {
	taken := map[string]bool{}
	origFree, origAnswers := portFree, portAnswers
	portFree = func(addr string) bool { return !taken[addr] }
	portAnswers = func(string) bool { return false }
	t.Cleanup(func() { portFree, portAnswers = origFree, origAnswers })
	inUse := &net.OpError{Op: "listen", Net: "tcp", Err: &os.SyscallError{Syscall: "bind", Err: syscall.EADDRINUSE}}
	for p := 8081; p <= 8083; p++ {
		taken[fmt.Sprintf("127.0.0.1:%d", p)] = true
	}
	cases := []struct {
		name, listen string
		demo         bool
		want         string
	}{
		{"skips taken ports", "127.0.0.1:8080", false, "Close it, or start watchglass from a terminal on a free port with -listen 127.0.0.1:8084"},
		{"demo", "127.0.0.1:8080", true, "Close it, or start watchglass from a terminal on a free port with -demo -listen 127.0.0.1:8084"},
		{"all interfaces", ":9000", false, "Close it, or start watchglass from a terminal on a free port with -listen :9001"},
		{"last port", "127.0.0.1:65535", false, "Close it, or start watchglass from a terminal on another port with -listen"},
	}
	for _, c := range cases {
		got := listenError(c.listen, c.demo, inUse).Error()
		if !strings.HasSuffix(got, c.want) {
			t.Errorf("%s: %q, want it to end %q", c.name, got, c.want)
		}
	}
	for p := 8084; p <= 8090; p++ {
		taken[fmt.Sprintf("127.0.0.1:%d", p)] = true
	}
	got := listenError("127.0.0.1:8080", true, inUse).Error()
	if want := "Close it, or start watchglass from a terminal on another port, for example with -demo -listen 127.0.0.1:8091"; !strings.HasSuffix(got, want) {
		t.Errorf("all ten taken: %q, want it to end %q", got, want)
	}
}

// With -listen on every interface (no host, 0.0.0.0 or ::) the next ports
// are tried on 127.0.0.1: binding every interface, even for a moment, can
// raise a Windows Firewall prompt while watchglass exits with an error.
// The hint still names the host the user gave. Any other host is tried as
// it is. For every interface a port that binds on loopback is also
// connected to on 127.0.0.1 and ::1, to see a program listening on every
// interface. No socket is opened here: portFree and portAnswers record
// what they are asked.
func TestListenErrorProbesLoopbackForAllInterfaces(t *testing.T) {
	var asked []string
	origFree, origAnswers := portFree, portAnswers
	portFree = func(addr string) bool {
		asked = append(asked, "bind "+addr)
		return addr != "127.0.0.1:8081" && addr != "192.168.1.5:8081"
	}
	portAnswers = func(addr string) bool {
		asked = append(asked, "dial "+addr)
		return false
	}
	t.Cleanup(func() { portFree, portAnswers = origFree, origAnswers })
	inUse := &net.OpError{Op: "listen", Net: "tcp", Err: &os.SyscallError{Syscall: "bind", Err: syscall.EADDRINUSE}}
	loopback := []string{"bind 127.0.0.1:8081", "bind 127.0.0.1:8082", "dial 127.0.0.1:8082", "dial [::1]:8082"}
	cases := []struct {
		listen, want string
		probes       []string
	}{
		{":8080", "-listen :8082", loopback},
		{"0.0.0.0:8080", "-listen 0.0.0.0:8082", loopback},
		{"[::]:8080", "-listen [::]:8082", loopback},
		{"192.168.1.5:8080", "-listen 192.168.1.5:8082", []string{"bind 192.168.1.5:8081", "bind 192.168.1.5:8082"}},
		{"localhost:8080", "-listen localhost:8081", []string{"bind localhost:8081"}},
	}
	for _, c := range cases {
		asked = nil
		got := listenError(c.listen, false, inUse).Error()
		if !strings.HasSuffix(got, "on a free port with "+c.want) {
			t.Errorf("%s: %q, want it to end %q", c.listen, got, c.want)
		}
		if !reflect.DeepEqual(asked, c.probes) {
			t.Errorf("%s: tried %q, want %q", c.listen, asked, c.probes)
		}
	}
}

// Windows lets 127.0.0.1:N bind while another program listens on
// 0.0.0.0:N (or [::]:N), and watchglass's own listen on every interface
// would then fail the same way. Here every loopback bind succeeds, as it
// does there; a port something answers on, over IPv4 or IPv6, is skipped.
// A listen on one address doesn't connect: the bind there is what counts.
func TestListenErrorSkipsAPortHeldOnEveryInterface(t *testing.T) {
	var dialed []string
	origFree, origAnswers := portFree, portAnswers
	portFree = func(string) bool { return true }
	portAnswers = func(addr string) bool {
		dialed = append(dialed, addr)
		return addr == "127.0.0.1:8081" || addr == "[::1]:8082"
	}
	t.Cleanup(func() { portFree, portAnswers = origFree, origAnswers })
	inUse := &net.OpError{Op: "listen", Net: "tcp", Err: &os.SyscallError{Syscall: "bind", Err: syscall.EADDRINUSE}}
	for _, listen := range []string{":8080", "0.0.0.0:8080", "[::]:8080"} {
		host, _, _ := net.SplitHostPort(listen)
		want := "on a free port with -listen " + net.JoinHostPort(host, "8083")
		if got := listenError(listen, false, inUse).Error(); !strings.HasSuffix(got, want) {
			t.Errorf("%s: %q, want it to end %q", listen, got, want)
		}
	}
	dialed = nil
	if got, want := listenError("192.168.1.5:8080", false, inUse).Error(), "on a free port with -listen 192.168.1.5:8081"; !strings.HasSuffix(got, want) {
		t.Errorf("one address: %q, want it to end %q", got, want)
	}
	if len(dialed) != 0 {
		t.Errorf("one address: connected to %q, want no connect", dialed)
	}
}

// The same with a real socket: something listening on 127.0.0.1:N stands
// in for a program on every interface that a connect reaches. The bind is
// made to succeed, as Windows' loopback bind does beside a program on
// 0.0.0.0:N, so only the connect can see that N is taken.
func TestListenErrorConnectsToSeeAPortHeldOnEveryInterface(t *testing.T) {
	// The hint looks at the ten ports after the one asked for, so the held
	// port needs room after it: one near 65535 is kept open and another
	// one taken.
	var held net.Listener
	for range 20 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if l.Addr().(*net.TCPAddr).Port <= 65525 {
			held = l
			break
		}
	}
	if held == nil {
		t.Skip("every port the system handed out was near 65535")
	}
	n := held.Addr().(*net.TCPAddr).Port
	orig := portFree
	portFree = func(string) bool { return true }
	t.Cleanup(func() { portFree = orig })
	inUse := &net.OpError{Op: "listen", Net: "tcp", Err: &os.SyscallError{Syscall: "bind", Err: syscall.EADDRINUSE}}
	got := listenError(":"+strconv.Itoa(n-1), false, inUse).Error()
	m := regexp.MustCompile(`on a free port with -listen :(\d+)$`).FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("listenError = %q", got)
	}
	// Another program on this machine may answer on the ports after N, so
	// only the range is checked past N.
	if p, _ := strconv.Atoi(m[1]); p <= n || p > n+9 {
		t.Errorf("suggested port %d, which is the one held (%d) or out of range", p, n)
	}
}

// Jenkins on 8080 is not watchglass: the double-click "already running"
// path must not send the browser there, and the healthcheck fails.
func TestProbeRejectsAnotherProgram(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<title>Jenkins</title>"))
	}))
	defer srv.Close()
	listen := strings.TrimPrefix(srv.URL, "http://")
	if err := probeWatchglass(listen); err == nil || !strings.Contains(err.Error(), "isn't watchglass") {
		t.Errorf("probeWatchglass = %v, want it to say this isn't watchglass", err)
	}
	if got := runHealthcheck(listen); got != 1 {
		t.Errorf("healthcheck against another program = %d, want 1", got)
	}
}

func TestReadyURLAndDialAddr(t *testing.T) {
	bound := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 51234}
	cases := []struct{ listen, want string }{
		{"127.0.0.1:8080", "http://127.0.0.1:8080/"},
		{"0.0.0.0:8080", "http://127.0.0.1:8080/"},
		{":8080", "http://127.0.0.1:8080/"},
		{"[::]:8080", "http://127.0.0.1:8080/"},
		{"localhost:9000", "http://localhost:9000/"},
		{"[::1]:8080", "http://[::1]:8080/"},
		{"192.168.1.5:8080", "http://192.168.1.5:8080/"},
	}
	for _, c := range cases {
		if got := readyURL(c.listen, nil); got != c.want {
			t.Errorf("readyURL(%q) = %q, want %q", c.listen, got, c.want)
		}
	}
	// :0 logs the port actually bound.
	if got := readyURL("127.0.0.1:0", bound); got != "http://127.0.0.1:51234/" {
		t.Errorf("readyURL with a bound port = %q", got)
	}
}

// The README's Linux one-liner, typed into an SSH session on a Pi: the
// ready line says http://127.0.0.1:8080/, which only opens on the Pi. The
// next line says how to open it from the computer the person is at.
func TestSSHHintOnALoopbackAddressOverSSH(t *testing.T) {
	const conn = "192.168.1.31 52144 192.168.1.20 22"
	got := sshHint("127.0.0.1:8080", "http://127.0.0.1:8080/", "config.yaml", false, conn, "pi")
	for _, want := range []string{
		"over SSH",
		"http://127.0.0.1:8080/ only opens in a browser on this machine",
		"ssh -L 8080:127.0.0.1:8080 pi@192.168.1.20",
		"auth: block to config.yaml",
		"-listen 0.0.0.0:8080",
		// The release archives have no docs folder: a full link.
		"(see https://github.com/darrenhuai/watchglass/blob/master/docs/security.md#reaching-it-from-other-machines)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("sshHint = %q\nwant it to contain %q", got, want)
		}
	}
	// The config already has an auth: block: only -listen is left to do.
	got = sshHint("127.0.0.1:8080", "http://127.0.0.1:8080/", "config.yaml", true, conn, "pi")
	if !strings.Contains(got, "ssh -L 8080:127.0.0.1:8080 pi@192.168.1.20") ||
		!strings.Contains(got, "start watchglass with -listen 0.0.0.0:8080 (the auth: block in config.yaml already asks for a password") ||
		strings.Contains(got, "add an auth: block") {
		t.Errorf("sshHint with an auth: block = %q, want the port forward and -listen, not \"add an auth: block\"", got)
	}
	// The port actually bound, and no user when $USER is empty.
	got = sshHint("localhost:0", "http://localhost:51234/", "config.yaml", false, conn, "")
	if !strings.Contains(got, "ssh -L 51234:localhost:51234 192.168.1.20 ") {
		t.Errorf("sshHint for a bound port = %q", got)
	}
	// The demo's config is rewritten on every start: only the port forward.
	got = sshHint("127.0.0.1:8080", "http://127.0.0.1:8080/", "", false, conn, "pi")
	if got == "" || strings.Contains(got, "auth:") || strings.Contains(got, "-listen") {
		t.Errorf("sshHint in the demo = %q, want the port forward only", got)
	}
	// No SSH session, or an address other machines can already reach: no hint.
	for _, c := range []struct{ listen, url, conn string }{
		{"127.0.0.1:8080", "http://127.0.0.1:8080/", ""},
		{"0.0.0.0:8080", "http://127.0.0.1:8080/", conn},
		{"192.168.1.20:8080", "http://192.168.1.20:8080/", conn},
	} {
		if got := sshHint(c.listen, c.url, "config.yaml", false, c.conn, "pi"); got != "" {
			t.Errorf("sshHint(%q, conn %q) = %q, want none", c.listen, c.conn, got)
		}
	}
}

// What run logs once it listens: the ready line, then the SSH hint built
// from the environment, with the config file and auth: block the start
// actually has.
func TestLogReady(t *testing.T) {
	env := map[string]string{"SSH_CONNECTION": "192.168.1.31 52144 192.168.1.20 22", "USER": "pi"}
	noSSH := map[string]string{"USER": "pi"}
	const url = "http://127.0.0.1:8080/"
	plain := options{configPath: "/home/pi/config.yaml", listen: "127.0.0.1:8080"}
	demoRun := plain
	demoRun.demo = true
	ingress := options{listen: "0.0.0.0:8080", ingress: true}
	proxied := plain
	proxied.basePath = "/watchglass"
	for _, c := range []struct {
		name    string
		o       options
		hasAuth bool
		env     map[string]string
		want    []string // one entry per logged line, each a substring
		notWant string
	}{
		{"ssh, no auth", plain, false, env, []string{
			"ready: open " + url,
			"ssh -L 8080:127.0.0.1:8080 pi@192.168.1.20 and open http://127.0.0.1:8080/ there, or add an auth: block to /home/pi/config.yaml and start watchglass with -listen 0.0.0.0:8080"}, ""},
		{"ssh, auth set", plain, true, env, []string{
			"ready: open " + url,
			"or start watchglass with -listen 0.0.0.0:8080 (the auth: block in /home/pi/config.yaml already asks for a password"}, "add an auth: block"},
		{"ssh, demo", demoRun, false, env, []string{
			"ready: open " + url,
			"ssh -L 8080:127.0.0.1:8080 pi@192.168.1.20"}, "auth:"},
		{"no ssh", plain, false, noSSH, []string{"ready: open " + url}, ""},
		{"ingress", ingress, false, env, []string{"in ingress mode"}, ""},
		{"base path", proxied, false, env, []string{"links start with /watchglass"}, ""},
	} {
		var lines []string
		logf := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
		logReady(logf, c.o, url, c.hasAuth, func(k string) string { return c.env[k] })
		if len(lines) != len(c.want) {
			t.Errorf("%s: logged %d lines, want %d: %q", c.name, len(lines), len(c.want), lines)
			continue
		}
		for i, w := range c.want {
			if !strings.Contains(lines[i], w) {
				t.Errorf("%s: line %d = %q\nwant it to contain %q", c.name, i, lines[i], w)
			}
		}
		if c.notWant != "" && strings.Contains(strings.Join(lines, "\n"), c.notWant) {
			t.Errorf("%s: logged %q, which should not say %q", c.name, lines, c.notWant)
		}
	}
}

// -healthcheck: any answer below 500 is healthy (a 401 from a server with
// auth included); a 5xx or no answer is not.
func TestHealthcheck(t *testing.T) {
	for status, want := range map[int]int{200: 0, 401: 0, 303: 0, 500: 1, 503: 1} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" {
				t.Errorf("healthcheck asked for %q, want /", r.URL.Path)
			}
			w.Header().Set(web.IdentityHeader, "1")
			if status == 303 {
				http.Redirect(w, r, "/elsewhere", status)
				return
			}
			w.WriteHeader(status)
		}))
		listen := strings.TrimPrefix(srv.URL, "http://")
		if got := runHealthcheck(listen); got != want {
			t.Errorf("status %d: healthcheck = %d, want %d", status, got, want)
		}
		srv.Close()
		if status == 200 {
			if got := runHealthcheck(listen); got != 1 {
				t.Errorf("nothing listening: healthcheck = %d, want 1", got)
			}
		}
	}
}

func TestEnvTrue(t *testing.T) {
	for v, want := range map[string]bool{"1": true, "true": true, "YES": true, " on ": true, "": false, "0": false, "false": false, "demo": false} {
		t.Setenv("WATCHGLASS_TEST_FLAG", v)
		if got := envTrue("WATCHGLASS_TEST_FLAG"); got != want {
			t.Errorf("envTrue(%q) = %v, want %v", v, got, want)
		}
	}
}

// A07: one "engines:" line says what was found, and a missing engine
// nobody asked for is a word, not a Python traceback.
func TestFindEnginesReportsInOneLine(t *testing.T) {
	found := func(p string) func(string) (string, error) {
		return func(string) (string, error) { return p, nil }
	}
	missing := func(string) (string, error) { return "", errors.New("tesseract not found") }
	rapidOK := func(string) (*ocr.RapidOCR, error) { return ocr.NewRapidOCR(`C:\Py\python.exe`), nil }
	rapidNo := func(string) (*ocr.RapidOCR, error) {
		return nil, errors.New("no Python with the rapidocr package (python3: probe failed: ModuleNotFoundError: No module named 'rapidocr')")
	}

	e, line, _ := findEngines("", "", found(`C:\Program Files\Tesseract-OCR\tesseract.exe`), rapidNo)
	if want := `engines: tesseract=C:\Program Files\Tesseract-OCR\tesseract.exe, sevenseg=built-in, rapidocr=not installed`; line != want {
		t.Errorf("line = %q\nwant  %q", line, want)
	}
	if tess, ok := e.Tesseract.(*ocr.Tesseract); !ok || tess.Bin != `C:\Program Files\Tesseract-OCR\tesseract.exe` {
		t.Errorf("Tesseract = %#v, want the found binary", e.Tesseract)
	}
	if e.RapidOCR != nil || e.SevenSeg == nil {
		t.Errorf("engines = %#v", e)
	}
	if strings.Contains(line, "ModuleNotFoundError") {
		t.Error("an engine nobody asked for must not put its probe error in the log")
	}

	e, line, _ = findEngines("", "", missing, rapidOK)
	if want := "engines: tesseract=missing (" + ocr.TesseractInstall() + `, then restart watchglass; or pass -tesseract <path>), sevenseg=built-in, rapidocr=C:\Py\python.exe`; line != want {
		t.Errorf("line = %q\nwant  %q", line, want)
	}
	if e.Tesseract != nil || e.RapidOCR == nil {
		t.Errorf("engines = %#v", e)
	}

	// Named on the command line, a failure says why.
	_, line, _ = findEngines(`D:\py.exe`, `D:\tess.exe`, func(string) (string, error) { return "", errors.New(`-tesseract D:\tess.exe: not found`) }, rapidNo)
	for _, want := range []string{`tesseract=missing (-tesseract D:\tess.exe: not found)`, "rapidocr=unavailable (no Python with the rapidocr package"} {
		if !strings.Contains(line, want) {
			t.Errorf("line %q should contain %q", line, want)
		}
	}
}
