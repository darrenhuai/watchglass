// Package config loads and validates the watchglass YAML configuration.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/darrenhuai/watchglass/internal/demo"
)

// Preprocess holds per-watch image adjustments applied before OCR so text on
// LCDs/consoles becomes legible to the engine. The zero value is a no-op.
// Pixel-diff triggers always compare raw crops; preprocessing is OCR-only.
type Preprocess struct {
	// Rotate turns the crop clockwise by 90, 180 or 270 degrees before
	// anything else, for a camera or display mounted sideways; 0 is off. The
	// region stays a box on the frame as the camera sends it.
	Rotate    int  `yaml:"rotate,omitempty"`
	Grayscale bool `yaml:"grayscale,omitempty"`
	Invert    bool `yaml:"invert,omitempty"`
	Threshold int  `yaml:"threshold,omitempty"` // 0 = off; 1-255 binarize at this gray level
	Upscale   int  `yaml:"upscale,omitempty"`   // 0/1 = off; 2-4 integer nearest-neighbor
}

// ValidRotate reports whether deg is a turn Preprocess.Rotate takes.
func ValidRotate(deg int) bool {
	return deg == 0 || deg == 90 || deg == 180 || deg == 270
}

// MQTT configures the optional Home Assistant integration: one broker
// connection, retained auto-discovery configs, and per-watch state topics.
// Omit the block entirely to disable MQTT.
type MQTT struct {
	// Broker is the connection URL: tcp://host:1883, ssl://host:8883,
	// mqtt://, mqtts://, or ws://.
	Broker   string `yaml:"broker"`
	Username string `yaml:"username,omitempty"`
	Password string `yaml:"password,omitempty"`
	// ClientID defaults to "watchglass".
	ClientID string `yaml:"client_id,omitempty"`
	// BaseTopic prefixes every state topic; defaults to "watchglass".
	BaseTopic string `yaml:"base_topic,omitempty"`
	// DiscoveryPrefix is Home Assistant's discovery prefix; defaults to
	// "homeassistant".
	DiscoveryPrefix string `yaml:"discovery_prefix,omitempty"`
}

// Auth enables HTTP Basic authentication on the web UI. Credentials live in
// this file in plaintext (same posture as the MQTT password — the file is
// written 0o600); omit the block for no auth (fine on localhost).
type Auth struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

// Duration is a time.Duration that unmarshals from YAML strings like "5s".
type Duration time.Duration

func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var s string
	if err := value.Decode(&s); err != nil {
		return err
	}
	dur, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	*d = Duration(dur)
	return nil
}

// String spells a duration the way a person writes it ("5s", "10m",
// "1h30m"). time.Duration spells an hour "1h0m0s" and a minute "1m0s";
// nobody writes those by hand, so the trailing zero units go. The web UI
// shows durations through this, and time.ParseDuration reads every form
// back unchanged.
func (d Duration) String() string {
	s := time.Duration(d).String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// MarshalYAML writes durations in human-readable form (see String) so the
// config file the web UI saves stays hand-editable.
func (d Duration) MarshalYAML() (any, error) {
	return d.String(), nil
}

// Region is a normalized rectangle; all fields are 0.0–1.0.
type Region struct {
	X float64 `yaml:"x"`
	Y float64 `yaml:"y"`
	W float64 `yaml:"w"`
	H float64 `yaml:"h"`
}

// regionSlack is how far past 1 a region's far edge (x+w, y+h) may land and
// still count as on the edge. The editor works on a 1e-4 grid, so an
// overshoot of one grid step is rounding — binary float noise in the sum,
// or a client that rounded the two edges separately (0.0063 + 0.9938) —
// not a region that reaches outside the frame. Set halfway to the second
// step, so neither 1.0001 nor 1.0002 sits on the boundary in binary.
const regionSlack = 1.5e-4

// Clamp pulls a far edge that overshoots 1 by less than regionSlack back
// onto it, so a region drawn to the frame's edge never fails the bounds
// check over rounding. Anything further out is left for Validate to reject.
func (r Region) Clamp() Region {
	if s := r.X + r.W; s > 1 && s-1 < regionSlack {
		r.W = 1 - r.X
	}
	if s := r.Y + r.H; s > 1 && s-1 < regionSlack {
		r.H = 1 - r.Y
	}
	return r
}

type Trigger struct {
	Type      string  `yaml:"type"`      // pixel_change | ocr_match | ocr_changed | numeric | value
	Pattern   string  `yaml:"pattern"`   // regex for ocr_match / numeric and value extraction
	Op        string  `yaml:"op"`        // numeric: gt | lt
	Threshold float64 `yaml:"threshold"` // pixel_change: percent 0-100; numeric: compare value
	// Confirm is how many readings in a row must agree before a new state
	// is believed: readings that meet the condition (ocr_match, numeric),
	// or the same text (ocr_changed). pixel_change doesn't fire on it. It
	// also settles what Home Assistant is sent over MQTT: the reading once
	// the same text has held this many readings in a row (every type), and
	// a numeric watch's value as the median of the last 2*Confirm-1 numbers
	// (see trigger.Event.Settled and Value).
	Confirm int `yaml:"confirm"`
	// Cooldown delays notification of a persisting new state until the
	// window ends, rather than dropping it: a state that arrives and holds
	// through cooldown still fires once, at the first reading after expiry.
	// A state that reverts before expiry resolved on its own and never fires.
	// That delay-not-drop behavior applies to the edge-triggered text and
	// numeric trigger types (ocr_changed, ocr_match, numeric), which only
	// evaluate on a transition. pixel_change has no edge state: it re-fires
	// every reading where the diff is still above threshold, so a persisting
	// change re-fires once per cooldown interval rather than once total.
	Cooldown Duration `yaml:"cooldown"`
}

type Watch struct {
	Name     string   `yaml:"name"`
	Source   string   `yaml:"source"`
	Interval Duration `yaml:"interval"`
	// MaxInterval enables adaptive polling: when set above Interval, the poll
	// gap doubles (capped here) while nothing changes and snaps back to
	// Interval on any change. Zero or == Interval disables it.
	MaxInterval Duration `yaml:"max_interval,omitempty"`
	// HealthAfter is how many consecutive grab failures mark a stream down
	// (and send one notification). Defaults to 3.
	HealthAfter int `yaml:"health_after,omitempty"`
	// StaleAfter is how long the watch may go without a clean reading
	// before Home Assistant shows its value as unavailable (stale.go).
	// Zero, the default, is off.
	StaleAfter Duration `yaml:"stale_after,omitempty"`
	Region     Region   `yaml:"region"`
	// Gate, when set, reads the value only on frames where a second box
	// (a code like 1.8.0) matches a pattern (see gate.go). After Region,
	// so a UI save writes a new gate right under the region.
	Gate       *Gate      `yaml:"gate,omitempty"`
	Preprocess Preprocess `yaml:"preprocess,omitempty"`
	// Engine picks which text recognizer the OCR trigger types read the
	// crop with: "tesseract" (the default, also spelled "") for text,
	// "sevenseg" for the built-in seven-segment digit decoder, which needs
	// no external binary, or "rapidocr" for printed text tesseract
	// struggles with (needs a Python with the rapidocr package).
	// pixel_change watches never read it.
	Engine string `yaml:"engine,omitempty"`
	// Letters, for a sevenseg watch, reads the letters seven-segment fault
	// codes and status words are spelled with (E4, End, Err) instead of
	// '?'. Off by default: a cell that spells no digit reads '?'. Only a
	// sevenseg watch may set it.
	Letters bool     `yaml:"letters,omitempty"`
	Trigger Trigger  `yaml:"trigger"`
	Notify  []string `yaml:"notify"`
	// TLSInsecure accepts the camera's HTTPS certificate without checking
	// it, for the many cameras (Reolink, PiKVM) that ship a self-signed
	// one, and the encryption of a camera too old for today's. It applies
	// to this watch's http(s) source only.
	TLSInsecure bool `yaml:"tls_insecure,omitempty"`
	// Headers are extra request headers for an http(s) source, one
	// "Name: value" per item, the way curl -H takes them: an API key or a
	// token a camera or proxy wants. A list, not a map, because the
	// comment-keeping save (merge.go) merges lists and structs only.
	Headers []string `yaml:"headers,omitempty"`
	// Unit and DeviceClass describe a numeric watch's number to Home
	// Assistant (the MQTT value sensor): "°C" and "temperature", say, so
	// HA graphs it and keeps long-term statistics. Both are optional and
	// only mean something on a numeric watch. A DeviceClass needs one of
	// the units HA accepts for it (DeviceClassUnits); with no DeviceClass
	// the unit is free text ("rpm", "L").
	Unit        string `yaml:"unit,omitempty"`
	DeviceClass string `yaml:"device_class,omitempty"`
	// Counter and MaxRise are for a number that only goes up, like a
	// meter's total (see meter.go): never down, a rise limit, and
	// state_class total_increasing in Home Assistant.
	Counter bool    `yaml:"counter,omitempty"`
	MaxRise float64 `yaml:"max_rise,omitempty"`
	// CheckMoves, when set to false, stops the watch from checking
	// whether the picture around its box has moved (a bumped camera, a
	// screen that slid). Unset is on.
	CheckMoves *bool `yaml:"check_moves,omitempty"`
	// MoveAlert sends one alert to the notify URLs when the picture
	// around the box moves, or can't be found. Off unless set.
	MoveAlert bool `yaml:"move_alert,omitempty"`
}

// DeviceClasses are the Home Assistant sensor device classes a numeric or
// value watch can take, in the order the web UI offers them. Most are a
// "measurement" in HA's terms: a reading at a point in time. energy,
// water, gas and volume are running totals, so a watch with one of them
// is always a counter (CounterClasses, meter.go).
var DeviceClasses = []string{"temperature", "humidity", "pressure", "power", "energy", "voltage", "current", "battery", "water", "gas", "volume", "weight", "duration", "ph"}

// DeviceClassUnits are the units Home Assistant accepts for each device
// class (https://www.home-assistant.io/integrations/sensor/), spelled
// exactly as HA spells them; the first is what the web UI suggests. A
// device class with any other unit is refused, because HA would log an
// error and keep no statistics for it. HA's micro prefix is the Greek mu
// (U+03BC, "μA"), not the micro sign most keyboards type (U+00B5,
// "µA"): HA maps the micro sign to mu for µV, µg and µs but refuses
// µA with device class current, so NormalizeUnit turns one into the
// other before anything checks or sends a unit.
var DeviceClassUnits = map[string][]string{
	"temperature": {"°C", "°F", "K"},
	"humidity":    {"%"},
	"pressure":    {"hPa", "kPa", "Pa", "mPa", "bar", "cbar", "mbar", "psi", "mmHg", "inHg", "inH₂O", "atm"},
	"power":       {"W", "kW", "mW", "MW", "GW", "TW"},
	"voltage":     {"V", "mV", "μV", "kV", "MV"},
	"current":     {"A", "mA", "μA"},
	"weight":      {"kg", "g", "mg", "μg", "lb", "oz", "st"},
	"duration":    {"s", "min", "h", "d", "ms", "μs"},
	"energy":      {"kWh", "Wh", "MWh", "GWh", "TWh", "mWh", "J", "kJ", "MJ", "GJ", "cal", "kcal", "Mcal", "Gcal", "thm"},
	"water":       {"m³", "L", "gal", "ft³", "CCF", "MCF"},
	"gas":         {"m³", "L", "ft³", "CCF", "MCF"},
	"volume":      {"L", "mL", "m³", "gal", "fl. oz.", "ft³", "CCF", "MCF"},
	"battery":     {"%"},
	// pH has no unit in Home Assistant: the unit stays empty.
	"ph": {},
}

// maxUnitLen caps a free-text unit; HA shows it after every value.
const maxUnitLen = 16

// NormalizeUnit spells a unit the way Home Assistant does: the micro sign
// (U+00B5) becomes the Greek mu (U+03BC) HA's own units use. Load and the
// web UI's save both run it, so "µA" typed on a keyboard and HA's own
// "μA" are the same unit and the file ends up with HA's.
func NormalizeUnit(unit string) string {
	return strings.ReplaceAll(unit, "µ", "μ")
}

// CheckUnit validates a watch's unit and device_class together. The web
// UI calls it too, to mark the field.
func CheckUnit(unit, class string) error {
	if class != "" {
		units, ok := DeviceClassUnits[class]
		if !ok {
			return fmt.Errorf("device_class %q isn't one watchglass sends; use one of %s, or leave it out", class, strings.Join(DeviceClasses, ", "))
		}
		if len(units) == 0 {
			if unit != "" {
				return fmt.Errorf("device_class %s has no unit in Home Assistant; leave unit out", class)
			}
			return nil
		}
		if unit == "" {
			return fmt.Errorf("device_class %s needs a unit: %s", class, strings.Join(units, ", "))
		}
		for _, u := range units {
			if u == unit {
				return nil
			}
		}
		return fmt.Errorf("unit %q doesn't go with device_class %s; Home Assistant takes %s", unit, class, strings.Join(units, ", "))
	}
	if strings.TrimSpace(unit) != unit {
		return fmt.Errorf("unit %q has spaces around it", unit)
	}
	if len([]rune(unit)) > maxUnitLen {
		return fmt.Errorf("unit %q is longer than %d characters", unit, maxUnitLen)
	}
	for _, r := range unit {
		if unicode.IsControl(r) {
			return fmt.Errorf("unit %q has a control character in it", unit)
		}
	}
	return nil
}

// ParseHeader splits one headers: item into its name and value. The name
// must be an HTTP token and the value can't hold a line break.
func ParseHeader(h string) (name, value string, err error) {
	name, value, ok := strings.Cut(h, ":")
	name, value = strings.TrimSpace(name), strings.TrimSpace(value)
	if !ok || name == "" {
		return "", "", fmt.Errorf("header %q must look like \"Name: value\"", h)
	}
	for _, r := range name {
		if r <= ' ' || r >= 0x7f || strings.ContainsRune(`"(),/:;<=>?@[\]{}`, r) {
			return "", "", fmt.Errorf("header name %q has a character HTTP doesn't allow in a name", name)
		}
	}
	if strings.ContainsAny(value, "\r\n") {
		return "", "", fmt.Errorf("header %q has a line break in its value", name)
	}
	return name, value, nil
}

type Config struct {
	// HistoryDays is how many days of readings to keep in the history
	// database. Default 30; -1 keeps everything forever and is preserved
	// verbatim through save/load cycles (doesn't omitempty away). Consumers
	// gate pruning on HistoryDays > 0.
	HistoryDays int     `yaml:"history_days,omitempty"`
	Auth        *Auth   `yaml:"auth,omitempty"`
	MQTT        *MQTT   `yaml:"mqtt,omitempty"`
	Watches     []Watch `yaml:"watches"`
}

var validTypes = map[string]bool{
	"pixel_change": true, "ocr_match": true, "ocr_changed": true, "numeric": true, "value": true,
}

// validEngines are the Watch.Engine spellings; "" is tesseract.
var validEngines = map[string]bool{"": true, "tesseract": true, "sevenseg": true, "rapidocr": true}

// ValidWatchName rejects names that would make a watch unaddressable
// through the web UI's own routes (/watch/{name}, /watch/{name}/save, ...):
// '/' breaks path segmentation, '?' and '#' truncate the path at the query
// string / fragment, and control characters (including bare newlines) are
// never legitimate in a display name. "." and ".." are dot segments:
// browsers and Go's ServeMux resolve /watch/.. to / before any handler sees
// it, escaped (%2E) or not, so no link can ever reach such a watch. Every
// other character ('%', '\', spaces, non-ASCII) is fine, because the UI
// path-escapes names wherever they enter a URL. Leading/trailing whitespace is
// rejected outright rather than silently trimmed, since the create handler
// already trims before this runs — any survives-to-here whitespace means a
// caller (e.g. a saved config.yaml hand-edited or written by another tool)
// bypassed that. Exported so the web UI's create handler can report a bad
// name and a bad source together, before Validate stops at the first one.
func ValidWatchName(name string) error {
	if name == "" {
		return fmt.Errorf("name is required")
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("name %q must not have leading or trailing whitespace", name)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("name %q is reserved: it can't be used in a URL path", name)
	}
	for _, r := range name {
		if r == '/' || r == '?' || r == '#' || unicode.IsControl(r) {
			return fmt.Errorf("name %q must not contain '/', '?', '#', or control characters", name)
		}
	}
	return nil
}

// nonFinite reports whether v is NaN or +/-Inf. Plain comparisons (<, <=,
// >, >=) are all false against NaN, so bounds checks like "x < 0" silently
// let a NaN through; this must be checked explicitly wherever a float
// crosses from user input (web form or hand-edited YAML) into Validate.
func nonFinite(v float64) bool {
	return math.IsNaN(v) || math.IsInf(v, 0)
}

// SourceKind classifies a watch's source URL into the source tier that can
// read it (see sourcePrefixes).
//
// A bare scheme ("http://", "v4l2:") is rejected: nothing could ever be
// read from it, and the web UI's add form checks the same rule in the
// browser (index.html's source pattern), so the two must agree.
func SourceKind(source string) (string, error) {
	for _, p := range sourcePrefixes {
		if !strings.HasPrefix(source, p.prefix) {
			continue
		}
		if strings.TrimSpace(strings.TrimPrefix(source, p.prefix)) == "" {
			if p.prefix == "ffmpeg:" {
				// Duplicated in source.ffmpegInputArgs (config cannot import
				// source without an import cycle) — keep both checks in sync.
				return "", fmt.Errorf("ffmpeg: source has no arguments")
			}
			return "", fmt.Errorf("source %q has nothing after %s", source, p.prefix)
		}
		if p.kind == "demo" && !demo.Valid(strings.TrimSpace(strings.TrimPrefix(source, p.prefix))) {
			return "", fmt.Errorf("demo source %q: expected %s", source, demo.Names())
		}
		return p.kind, nil
	}
	return "", fmt.Errorf("unsupported source %q: expected one of "+
		"http:// https:// rtsp:// rtsps:// v4l2: dshow: ffmpeg:", sourceHead(source))
}

// LowerScheme is source with an http, https, rtsp or rtsps scheme in lower
// case: "Http://", as a phone keyboard starts it, is the same URL, and
// everything after this compares the scheme as it is here. Validate applies
// it to every watch. The other prefixes aren't URL schemes, and stay as
// they were typed.
func LowerScheme(source string) string {
	for _, p := range sourcePrefixes {
		if n := len(p.prefix); strings.HasSuffix(p.prefix, "://") && len(source) >= n && strings.EqualFold(source[:n], p.prefix) {
			return p.prefix + source[n:]
		}
	}
	return source
}

// sourceHead is as much of a source as an unsupported-source error
// quotes: its scheme as typed ("rstp://", "ffmepg:"), or the text before
// the first '/', '?', '&', '=' or space when it has none, at most 16
// characters, with "..." when there was more. Nothing before an '@',
// which is a login. Never the rest:
// a mistyped source can hold a password in a form nothing reads as a URL
// ("rtsp:/admin:pw@...", "admin:pw@host", "ffmepg:-headers X-Api-Key:pw"),
// and the error goes to the console, the container log and the add-on's
// log page.
func sourceHead(source string) string {
	head := source
	if i := strings.IndexAny(source, ":/@?&= \t"); i >= 0 {
		switch {
		case strings.HasPrefix(source[i:], "://"):
			head = source[:i+3]
		case source[i] == ':':
			head = source[:i+1]
		case source[i] == '@':
			head = ""
		default:
			head = source[:i]
		}
	}
	if r := []rune(head); len(r) > 16 {
		head = string(r[:16])
	}
	if head != source {
		head += "..."
	}
	return head
}

// sourcePrefixes are the source spellings SourceKind accepts, with the
// tier that reads each: "http" for plain snapshot URLs (pure Go, no
// dependencies), "ffmpeg" for anything needing a decoder subprocess, or
// "demo" for the fake cameras built into the binary (internal/demo).
// demo: is left out of the unsupported-source message on purpose: that
// message is about cameras, and the demo sources are named where they
// are offered.
var sourcePrefixes = []struct{ prefix, kind string }{
	{"rtsp://", "ffmpeg"}, {"rtsps://", "ffmpeg"},
	{"http://", "http"}, {"https://", "http"},
	{"ffmpeg:", "ffmpeg"}, {"v4l2:", "ffmpeg"}, {"dshow:", "ffmpeg"},
	{demo.Prefix, "demo"},
}

// Validate applies defaults (interval 5s, confirm 3) and validates every
// watch. Load calls it after parsing; the web UI calls it before Save.
func (c *Config) Validate() error {
	if c.MQTT != nil {
		m := c.MQTT
		if m.Broker == "" {
			return fmt.Errorf("mqtt: broker is required")
		}
		validBroker := false
		for _, p := range []string{"tcp://", "ssl://", "mqtt://", "mqtts://", "ws://"} {
			if strings.HasPrefix(m.Broker, p) {
				validBroker = true
			}
		}
		if !validBroker {
			return fmt.Errorf("mqtt: broker %q must start with tcp:// ssl:// mqtt:// mqtts:// or ws://", m.Broker)
		}
		if m.ClientID == "" {
			m.ClientID = "watchglass"
		}
		if m.BaseTopic == "" {
			m.BaseTopic = "watchglass"
		}
		if m.DiscoveryPrefix == "" {
			m.DiscoveryPrefix = "homeassistant"
		}
	}
	if c.Auth != nil && (c.Auth.Username == "" || c.Auth.Password == "") {
		return fmt.Errorf("auth: username and password are both required")
	}
	switch {
	case c.HistoryDays == 0:
		c.HistoryDays = 30
	case c.HistoryDays < -1:
		return fmt.Errorf("history_days must be a positive day count, 0 (default 30), or -1 (forever)")
	}
	seen := map[string]bool{}
	for i := range c.Watches {
		w := &c.Watches[i]
		if err := ValidWatchName(w.Name); err != nil {
			return fmt.Errorf("watch %d: %w", i, err)
		}
		if seen[w.Name] {
			return fmt.Errorf("duplicate watch name %q", w.Name)
		}
		seen[w.Name] = true
		if w.Source == "" {
			return fmt.Errorf("watch %q: source is required", w.Name)
		}
		w.Source = LowerScheme(w.Source)
		kind, err := SourceKind(w.Source)
		if err != nil {
			return fmt.Errorf("watch %q: %w", w.Name, err)
		}
		// Both only mean something to the pure-Go HTTP source; on another
		// source they'd be silently ignored, which reads as "set but not
		// working".
		if kind != "http" && (w.TLSInsecure || len(w.Headers) > 0) {
			return fmt.Errorf("watch %q: tls_insecure and headers only apply to http:// and https:// sources", w.Name)
		}
		for _, h := range w.Headers {
			if _, _, err := ParseHeader(h); err != nil {
				return fmt.Errorf("watch %q: headers: %w", w.Name, err)
			}
		}
		if w.Interval == 0 {
			w.Interval = Duration(5 * time.Second)
		}
		if time.Duration(w.Interval) < time.Second {
			return fmt.Errorf("watch %q: interval must be >= 1s", w.Name)
		}
		if w.MaxInterval != 0 && time.Duration(w.MaxInterval) < time.Duration(w.Interval) {
			return fmt.Errorf("watch %q: max_interval must be >= interval", w.Name)
		}
		if w.HealthAfter < 0 {
			return fmt.Errorf("watch %q: health_after must be >= 0", w.Name)
		}
		if w.HealthAfter == 0 {
			w.HealthAfter = 3
		}
		r := w.Region
		if nonFinite(r.X) || nonFinite(r.Y) || nonFinite(r.W) || nonFinite(r.H) {
			return fmt.Errorf("watch %q: region must be finite", w.Name)
		}
		// A far edge a rounding step past 1 is on the edge; the clamped
		// region is what runs and what a later Save writes back.
		r = r.Clamp()
		if r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > 1 || r.Y+r.H > 1 {
			return fmt.Errorf("watch %q: region must be normalized 0-1 with positive size", w.Name)
		}
		w.Region = r
		if !validTypes[w.Trigger.Type] {
			return fmt.Errorf("watch %q: unknown trigger type %q", w.Name, w.Trigger.Type)
		}
		// Checked for every type, not only the OCR ones: a stale value on a
		// pixel_change watch would otherwise surface only when the type is
		// switched later, and "" stays "" so the default is never written.
		if !validEngines[w.Engine] {
			return fmt.Errorf("watch %q: unknown engine %q (expected tesseract, sevenseg or rapidocr)", w.Name, w.Engine)
		}
		// pixel_change reads no text, so letters would do nothing there
		// (the web form drops it for that type). Checked before the engine:
		// on a pixel_change watch the engine is not what is wrong, and the
		// engine message would send the user to a second refusal.
		if w.Letters && w.Trigger.Type == "pixel_change" {
			return fmt.Errorf("watch %q: letters only applies to watches that read text or digits, not pixel_change", w.Name)
		}
		// Like unit on a non-numeric watch: set on another engine it would
		// be silently ignored, which reads as "set but not working".
		if w.Letters && w.Engine != "sevenseg" {
			return fmt.Errorf("watch %q: letters only applies to engine sevenseg", w.Name)
		}
		// move_alert is an alert the position check raises: with the check
		// off it could never be sent, which would read as set but not
		// working. Neither setting existed before v0.1.13.
		if w.MoveAlert && w.CheckMoves != nil && !*w.CheckMoves {
			return fmt.Errorf("watch %q: move_alert needs check_moves on: it alerts when the check sees a move", w.Name)
		}
		if nonFinite(w.Trigger.Threshold) {
			return fmt.Errorf("watch %q: trigger threshold must be finite", w.Name)
		}
		// Mirror trigger.New's exact constraints so a config that passes
		// Validate can never fail supervisor.Start: a config that's wrong in
		// a way only Start catches gets persisted anyway (the web UI has
		// already shown success), and the NEXT daemon boot crash-loops on
		// the very same watch it just failed to (re)start.
		switch w.Trigger.Type {
		case "ocr_match":
			if w.Trigger.Pattern == "" {
				return fmt.Errorf("watch %q: trigger: ocr_match requires a pattern", w.Name)
			}
			if _, err := regexp.Compile(w.Trigger.Pattern); err != nil {
				return fmt.Errorf("watch %q: trigger: pattern: %w", w.Name, err)
			}
		case "numeric", "value":
			if w.Trigger.Type == "numeric" && w.Trigger.Op != "gt" && w.Trigger.Op != "lt" {
				return fmt.Errorf("watch %q: trigger: numeric needs Compare set to above (gt) or below (lt), got %q; to record the number without an alert, use type value", w.Name, w.Trigger.Op)
			}
			// Pattern is optional for numeric and value (trigger.New falls
			// back to a generic number pattern); only validate it when set.
			// A value watch has no op or threshold: they are ignored, as
			// ocr_match ignores them.
			if w.Trigger.Pattern != "" {
				if _, err := regexp.Compile(w.Trigger.Pattern); err != nil {
					return fmt.Errorf("watch %q: trigger: pattern: %w", w.Name, err)
				}
			}
		case "pixel_change":
			if w.Trigger.Threshold <= 0 {
				return fmt.Errorf("watch %q: trigger: pixel_change threshold must be > 0", w.Name)
			}
		}
		if w.Trigger.Confirm == 0 {
			w.Trigger.Confirm = 3
		}
		// Like tls_insecure on a non-http source: set on another type they
		// would be silently ignored, which reads as "set but not working".
		if (w.Unit != "" || w.DeviceClass != "") && !HasValue(w.Trigger.Type) {
			return fmt.Errorf("watch %q: unit and device_class only apply to numeric and value watches", w.Name)
		}
		w.Unit = NormalizeUnit(w.Unit)
		if err := CheckUnit(w.Unit, w.DeviceClass); err != nil {
			return fmt.Errorf("watch %q: %w", w.Name, err)
		}
		if err := checkCounter(*w); err != nil {
			return fmt.Errorf("watch %q: %w", w.Name, err)
		}
		if err := checkStale(*w); err != nil {
			return fmt.Errorf("watch %q: %w", w.Name, err)
		}
		if err := checkPreprocess(w.Preprocess, "preprocess"); err != nil {
			return fmt.Errorf("watch %q: %w", w.Name, err)
		}
		if err := checkGate(w); err != nil {
			return fmt.Errorf("watch %q: %w", w.Name, err)
		}
		// Notify URLs: cheap sanity via url.Parse + a non-empty scheme.
		// Deliberately does NOT call shoutrrr.CreateSender here (that's a
		// per-service network/credential-shaped validation this layer isn't
		// meant to duplicate) — just enough to reject the empty/garbage
		// strings that would otherwise only surface as a Start failure.
		for _, n := range w.Notify {
			if strings.TrimSpace(n) == "" {
				return fmt.Errorf("watch %q: notify: empty URL", w.Name)
			}
			u, err := url.Parse(n)
			if err != nil || u.Scheme == "" {
				return fmt.Errorf("watch %q: notify: invalid URL %q (must include a scheme, e.g. ntfy://...)", w.Name, n)
			}
		}
	}
	return nil
}

func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// freshFile is what a config that doesn't exist yet is written as when cfg
// has nothing to say: an empty watch list, which a first run creates.
const freshFile = "watches: []\n"

// Save writes cfg to path atomically (tmp file + rename) so a crash mid-write
// never truncates the user's config. An existing file is merged into, not
// re-marshalled (see merge.go), and a save that changes nothing leaves it
// untouched. A missing file is written from scratch; a file Load could not
// read (a hand edit left half-done, say) is an error rather than something
// to overwrite, and the bytes written are read back first, so a save never
// leaves a file Load rejects.
func Save(path string, cfg *Config) error {
	raw, err := os.ReadFile(path)
	fresh := errors.Is(err, fs.ErrNotExist)
	if err != nil && !fresh {
		return err
	}
	if fresh {
		raw = nil // merged into an empty mapping: cfg's keys, in cfg's order
	}
	out, err := mergeFile(raw, cfg)
	if err != nil {
		return err
	}
	if out == nil {
		if !fresh {
			return nil
		}
		out = []byte(freshFile)
	}
	tmp := path + ".tmp"
	// 0o600: the file can hold a plaintext MQTT password (config.MQTT.Password).
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
