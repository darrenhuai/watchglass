package source

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Masking the passwords in a camera's URL. Every grab error (so the log,
// the down alert, the watch's status and what is saved of it) and the
// source line on a watch's page come through RedactURL or RedactText, and
// both use the same search (secretsIn).
//
// Three things make it more than a pattern for "user:password@":
//
//   - Cameras take the login in many places: before the host, in the
//     query, and in the path (rtsp://cam/user=admin&password=...&channel=1,
//     or the same with underscores, on Xiongmai cameras and recorders).
//   - People type a password as it is, with the / ? # & or space a URL
//     needs written as %2F and so on. The URL doesn't work then, which is
//     when its error is logged and sent.
//   - Where a password like that ends is a guess. The guess masks too much
//     rather than too little.

// masked stands in for a password.
const masked = "xxxxx"

// secretNameRe matches the end of a parameter name (letters, digits, "_"
// and "-") that holds a password or a token. These are only the names that
// are masked. What counts as a login in a watch's saved state is
// loginParams, which can't grow with this list.
var secretNameRe = regexp.MustCompile(`(?i)(?:^|[_-])(?:` +
	`[a-z0-9]*(?:pass[_-]?word|passwd|passphrase|passcode|pwd|token|api[_-]?key|secret|credentials?)|` +
	`(?:login|user|usr|admin)?pass|loginpas|pw|psw|psd|pin|key|sig|auth|signature)$`)

// nextParamRe finds the parameter after a password. Only names cameras
// use end a password: in "password=a&b=c" the "&b=c" may be the rest of
// it, and so may "_b=c" in a path that joins its parameters with "_".
var nextParamRe = regexp.MustCompile(`(?i)[&;,|/?#_]-?(?:` +
	`channel|channel_?id|channelno|chn|ch|cam|cam_?id|camera|camera_?id|id|device|monitor|` +
	`stream|stream_?id|stream_?type|subtype|type|profile|profile_?id|real_stream|src|source|name|view|` +
	`mode|cmd|action|command|snapshot|next_url|x|y|w|h|width|height|size|scale|res|resolution|rotate|` +
	`quality|compression|fps|framerate|rate|maxfps|bitrate|format|codec|video|audio|` +
	`unicast|proto|protocol|transport|transportmode|timeout|time|ts|rs|rnd|rand|random|count|` +
	`user|username|usr|login|loginuse|account|uid|` +
	`password|passwd|passphrase|pass|pwd|psw|pw|loginpas|token|api[_-]?key|secret|auth|signature)=`)

var (
	// colonRe is the ":" between user and password, percent-encoded too:
	// encoding "admin:password" whole is an easy mistake.
	colonRe = regexp.MustCompile(`(?i):|%3a`)
	// hostRe matches text that starts with an IP address, or a host and
	// its port: what follows the "@" that ends a login.
	hostRe = regexp.MustCompile(`(?i)^(?:(?:[0-9]{1,3}\.){3}[0-9]{1,3}(?:[:/?#]|$)|\[[0-9a-f:.]+\]|[a-z0-9][a-z0-9.-]*:[0-9]{1,5}(?:[/?#]|$))`)
	// namedHostRe matches text that starts with a host's name, dots and
	// all, and then its path: "camera.local/live" after the "@" of
	// "rtsp://john:12/05/1990@camera.local/live". A file name (snap@2x.jpg)
	// has no path after it, and a version (pkg@1.2.3/) ends in a number.
	namedHostRe = regexp.MustCompile(`(?i)^(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*[/?#]`)
	// accountRe is a user name cameras come with, which nobody gives a
	// host.
	accountRe = regexp.MustCompile(`(?i)^(?:admin|administrator|root|user|guest|operator|viewer|supervisor)[0-9]*$`)
)

// span is where a secret is in a text: the bytes from from up to to.
type span struct {
	from, to int
	// misread: the password has a "/", "?" or "#" in it as typed, so what
	// opens the URL ends the host there and takes part of the password for
	// a host name or a port, which its errors then name.
	misread bool
}

// RedactURL is raw, a URL, for an error message or a page, with its
// passwords masked ("user:xxxxx@", "password=xxxxx"). The rest is left as
// written, so the message still names the camera, the user and the
// channel. All of raw is the URL, whatever characters it has.
func RedactURL(raw string) string {
	return maskSpans(raw, secretsIn(raw, true))
}

// RedactText masks every URL password in s the way RedactURL does. s is
// free text (an error, ffmpeg's output), where a URL ends at a space or a
// quote, or a whole source as config.yaml has it, spaces and all (the
// page's source line). inputs are URLs known to be in play: whatever s
// quotes of one is masked as that URL is, also where it breaks off in the
// middle of the password.
func RedactText(s string, inputs ...string) string {
	for _, in := range inputs {
		s = redactKnown(s, in)
	}
	if isSource(s) {
		return maskSpans(s, sourceSecrets(s))
	}
	return maskSpans(s, secretsIn(s, false))
}

// redactKnown masks what s quotes of the URL in, from its start to the
// first byte that differs, so a quote cut off in the password is covered.
func redactKnown(s, in string) string {
	spans := secretsIn(in, true)
	if len(spans) == 0 || spans[0].from == 0 {
		return s
	}
	head := in[:spans[0].from]
	var b strings.Builder
	for {
		i := strings.Index(s, head)
		if i < 0 {
			break
		}
		n := len(head)
		for n < len(in) && i+n < len(s) && s[i+n] == in[n] {
			n++
		}
		var quoted []span
		for _, sp := range spans {
			if sp.from < n {
				quoted = append(quoted, span{from: sp.from, to: min(sp.to, n)})
			}
		}
		b.WriteString(s[:i])
		b.WriteString(maskSpans(in[:n], quoted))
		s = s[i+n:]
	}
	b.WriteString(s)
	return b.String()
}

// maskSpans is s with each of spans (sorted, apart from each other)
// masked.
func maskSpans(s string, spans []span) string {
	if len(spans) == 0 {
		return s
	}
	var b strings.Builder
	at := 0
	for _, sp := range spans {
		b.WriteString(s[at:sp.from])
		b.WriteString(masked)
		at = sp.to
	}
	b.WriteString(s[at:])
	return b.String()
}

// mergeSpans sorts spans and joins the ones that overlap.
func mergeSpans(spans []span) []span {
	sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	var out []span
	for _, sp := range spans {
		if n := len(out); n > 0 && (sp.from < out[n-1].to || sp.from == out[n-1].from) {
			out[n-1].to = max(out[n-1].to, sp.to)
			out[n-1].misread = out[n-1].misread || sp.misread
			continue
		}
		out = append(out, sp)
	}
	return out
}

// secretsIn finds the passwords in s, sorted and apart from each other.
// With whole, all of s is one URL; otherwise a URL or a parameter ends at
// a space, a quote or an angle bracket, or, when it opens right after a
// quote, at the quote that closes it (Get "http://cam/?password=a b").
func secretsIn(s string, whole bool) []span {
	t := newScan(s, whole)
	var out []span
	for _, loc := range schemes(t.d) {
		end := t.end(loc[1])
		if t.asWritten(loc[0], loc[1]) {
			from := t.raw(loc[1])
			if sp, ok := passwordIn(s[from:t.raw(end)]); ok {
				out = append(out, span{from + sp.from, from + sp.to, sp.misread})
			}
			continue
		}
		// A URL percent-encoded inside another's query
		// (?src=rtsp%3A%2F%2Fadmin%3A...). Its own "&" would be encoded.
		for i := loc[1]; i < end; i++ {
			if (t.d[i] == '&' || t.d[i] == '#') && t.asWritten(i, i+1) {
				end = i
			}
		}
		if sp, ok := passwordIn(t.d[loc[1]:end]); ok {
			out = append(out, span{from: t.raw(loc[1] + sp.from), to: t.raw(loc[1] + sp.to)})
		}
	}
	logins := out
	for i := 0; ; {
		from := nextSecret(t.d, i)
		if from < 0 {
			break
		}
		// "pass=word" before the host is a password, not a parameter whose
		// value has the host in it.
		if to, inLogin := t.loginEnd(logins, from); inLogin {
			i = to
			continue
		}
		to := t.valueEnd(from)
		out = append(out, span{from: t.raw(from), to: t.raw(to)})
		i = to
	}
	return mergeSpans(out)
}

// Both searches below read backwards from the part that is rare, "://" and
// "=": ffmpeg's output can be over 100 KB with neither in it.

// schemes finds the start of each URL in s: where its scheme starts, and
// where what follows "://" does. Backslashes before the ":" are how one is
// written inside an ffmpeg filter (movie=rtsp\://...).
func schemes(s string) [][2]int {
	var out [][2]int
	for at := 0; ; {
		i := strings.Index(s[at:], "://")
		if i < 0 {
			return out
		}
		i += at
		at = i + len("://")
		end := i
		for end > 0 && s[end-1] == '\\' {
			end--
		}
		start, letter := end, -1
		for start > 0 && (isAlnum(s[start-1]) || strings.IndexByte("+.-", s[start-1]) >= 0) {
			start--
			if c := s[start] | 0x20; c >= 'a' && c <= 'z' {
				letter = start // a scheme starts with one
			}
		}
		if letter >= 0 {
			out = append(out, [2]int{letter, at})
		}
	}
}

// nextSecret is where the value of the first secret parameter whose "="
// is at i or after it starts, or -1.
func nextSecret(s string, i int) int {
	for {
		eq := strings.IndexByte(s[i:], '=')
		if eq < 0 {
			return -1
		}
		eq += i
		i = eq + 1
		start := eq
		for start > 0 && (isAlnum(s[start-1]) || s[start-1] == '_' || s[start-1] == '-') {
			start--
		}
		if secretNameRe.MatchString(s[start:eq]) {
			return i
		}
	}
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z'
}

// scan is a text being searched: as written, and with its %XX escapes
// decoded, which is how "pass%77ord=" and "%26password%3D" are found.
type scan struct {
	d      string // decoded
	at     []int  // where each byte of d starts in the text, and its end; nil when nothing is escaped
	whole  bool
	quoted []span // URLs in quotes, in d
}

func newScan(s string, whole bool) *scan {
	t := &scan{d: s, whole: whole}
	if strings.Contains(s, "%") {
		d := make([]byte, 0, len(s))
		t.at = make([]int, 0, len(s)+1)
		for i := 0; i < len(s); {
			t.at = append(t.at, i)
			if s[i] == '%' && i+3 <= len(s) {
				if c, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
					d = append(d, byte(c))
					i += 3
					continue
				}
			}
			d = append(d, s[i])
			i++
		}
		t.at = append(t.at, len(s))
		t.d = string(d)
	}
	if whole {
		return t
	}
	for _, loc := range schemes(t.d) {
		open := loc[0] - 1
		if open < 0 || t.d[open] != '"' && t.d[open] != '\'' || !t.asWritten(open, open+1) {
			continue
		}
		for j := loc[1]; j < len(t.d) && t.d[j] != '\n'; j++ {
			if t.d[j] == t.d[open] && t.d[j-1] != '\\' && t.asWritten(j, j+1) {
				t.quoted = append(t.quoted, span{from: loc[0], to: j})
				break
			}
		}
	}
	return t
}

// raw is where byte i of the decoded text starts in the text as written.
func (t *scan) raw(i int) int {
	if t.at == nil {
		return i
	}
	return t.at[i]
}

// asWritten reports whether the decoded bytes from i up to j have no
// escape among them.
func (t *scan) asWritten(i, j int) bool { return t.raw(j)-t.raw(i) == j-i }

// loginEnd is where the one of logins (spans of the text as written) that
// byte i of the decoded text is in ends, in the decoded text.
func (t *scan) loginEnd(logins []span, i int) (int, bool) {
	for _, l := range logins {
		if r := t.raw(i); l.from < r && r <= l.to {
			for i < len(t.d) && t.raw(i) < l.to {
				i++
			}
			return i, true
		}
	}
	return 0, false
}

// end is where the URL or parameter that i is in ends.
func (t *scan) end(i int) int {
	if t.whole {
		return len(t.d)
	}
	for _, q := range t.quoted {
		if q.from <= i && i <= q.to {
			return q.to
		}
	}
	for ; i < len(t.d); i++ {
		if strings.IndexByte(" \t\r\n\v\f\"'<>", t.d[i]) >= 0 && t.asWritten(i, i+1) {
			break
		}
	}
	return i
}

// valueEnd is where the value that starts at from ends: before the next
// parameter (nextParamRe), or with its URL. An encoded "&" is part of the
// value, unless the value's own "=" is encoded as well.
func (t *scan) valueEnd(from int) int {
	end := t.end(from)
	encoded := !t.asWritten(from-1, from)
	for _, loc := range nextParamRe.FindAllStringIndex(t.d[from:end], -1) {
		if encoded || t.asWritten(from+loc[0], from+loc[0]+1) {
			return from + loc[0]
		}
	}
	return end
}

// passwordIn finds the password of a user:password@ in rest, what follows
// a URL's "://". A URL's login ends at the last "@" before the first "/",
// "?" or "#". A password typed with one of those in it doesn't follow that
// rule, and shows itself in two ways:
//
//   - what follows the first ":" can't be a port (admin:pa/ss@cam), or
//     could be one but the rest doesn't fit (admin:2024#x@cam; a camera's
//     URL has no "#"). "http://cam:8080/snap@2x.jpg" is a host and its
//     port, so a port followed by a path counts only after a user name no
//     host has, or when a host follows the "@": an address, a name and its
//     port, or a dotted name and a path (john:12/05/1990@camera.local/live)
//     when what comes before the ":" isn't a host itself (isHostName).
//   - there is another "@" with a host after it (admin:P@ss/1@192.0.2.7).
func passwordIn(rest string) (span, bool) {
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	login := rest[:end]
	last := strings.LastIndex(rest, "@") // in all of rest
	if at := strings.LastIndex(login, "@"); at >= 0 {
		if colon := colonRe.FindStringIndex(login[:at]); colon != nil {
			if last > end && !strings.Contains(rest[end:last], "://") &&
				(rest[end] == '#' || !strings.ContainsAny(login[at+1:], ".:[") && hostRe.MatchString(rest[last+1:])) {
				return span{colon[1], last, true}, true
			}
			return span{from: colon[1], to: at}, true
		}
		// "me@mail.example:pa/ss@cam": a user name with an "@" in it. Most
		// of the time what follows the "@" is the host and its port.
		host := login[at+1:]
		colon := colonRe.FindStringIndex(host)
		if last < end || colon == nil || isPort(host[colon[1]:]) || strings.HasPrefix(host, "[") {
			return span{}, false
		}
		return span{at + 1 + colon[1], last, true}, true
	}
	if strings.HasPrefix(login, "[") {
		return span{}, false // an IPv6 address
	}
	colon := colonRe.FindStringIndex(login)
	if colon == nil {
		return span{}, false
	}
	user, port := login[:colon[0]], isPort(login[colon[1]:])
	if last < 0 {
		// The "@" encoded with the password: "admin:word%40cam/".
		if at := strings.LastIndex(rest, "%40"); at >= colon[1] && !port {
			return span{from: colon[1], to: at}, true
		}
		return span{}, false
	}
	after := rest[last+1:]
	hostAfter := hostRe.MatchString(after) || namedHostRe.MatchString(after) && !isHostName(user)
	if port && rest[end] != '#' && (strings.Contains(rest[end:last], "://") ||
		!hostAfter && (strings.Contains(user, ".") || !accountRe.MatchString(user))) {
		return span{}, false
	}
	return span{colon[1], last, true}, true
}

// isHostName reports whether s, what comes before a ":" and a number, can
// only be a host: an IP address, or a name on the local network
// (camera.local, nvr.home.arpa). Nobody's user name looks like that, so
// "http://192.0.2.7:8080/users/me@example.com/photo.jpg" is a host, its
// port and a path, not a login with "8080/users/me" for its password.
// Other names stay a login (john.smith:12/05/1990@camera.local/live):
// "cam:8080/a/b@c.d/e.jpg" reads the same as "cam1user:12/b@c.d/e.jpg".
func isHostName(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	return localHostRe.MatchString(s)
}

// localHostRe matches a dotted name that ends in a suffix only hosts on a
// home or office network have.
var localHostRe = regexp.MustCompile(`(?i)^(?:[a-z0-9-]+\.)+(?:local|lan|home|arpa|internal|localdomain)$`)

// isPort reports whether s is a port number.
func isPort(s string) bool {
	_, err := strconv.ParseUint(s, 10, 16)
	return err == nil
}

// isSource reports whether s is a watch's whole source rather than text
// that may quote one. "ffmpeg: " also starts a grab's error ("ffmpeg:
// exit status 1: ..."), which no arguments look like.
func isSource(s string) bool {
	if strings.Contains(s, "\n") {
		return false
	}
	if args, ok := strings.CutPrefix(s, "ffmpeg:"); ok {
		trimmed := strings.TrimSpace(args)
		return strings.HasPrefix(trimmed, "-") || trimmed == args && args != "" ||
			strings.Contains(trimmed, "://") && !strings.Contains(args, ": ")
	}
	for _, scheme := range []string{"http://", "https://", "rtsp://", "rtsps://"} {
		if strings.HasPrefix(s, scheme) {
			return true
		}
	}
	return false
}

var (
	fieldRe = regexp.MustCompile(`\S+`)
	// optionRe matches an ffmpeg option (-rtsp_transport, -c:v).
	optionRe = regexp.MustCompile(`^-[A-Za-z][A-Za-z0-9_-]*(?::[A-Za-z0-9:_]+)?$`)
	// secretOptionRe matches the ffmpeg options whose value is a secret or
	// may hold one, such as an API key in a header.
	secretOptionRe = regexp.MustCompile(`(?i)^-(?:headers|cookies?|authorization|[a-z_-]*(?:password|passphrase|secret|token)|` +
		`[a-z_]*decryption_keys?|cryptokey|key|key_pem|activation_bytes|audible_key|srtp_in_params|srtp_out_params|rtmp_conn)$`)
)

// sourceSecrets finds the secrets in a watch's source. An ffmpeg: source
// is its arguments, split at spaces: each URL is searched on its own, and
// the value of an option like -headers is a secret whole. Arguments that
// are no option and follow a URL or such a value can only be the rest of
// one that has a space in it.
func sourceSecrets(src string) []span {
	args, ok := strings.CutPrefix(src, "ffmpeg:")
	if !ok {
		return secretsIn(src, true)
	}
	start := len(src) - len(args)
	fields := fieldRe.FindAllStringIndex(args, -1)
	arg := func(i int) string { return args[fields[i][0]:fields[i][1]] }
	var out []span
	for i := 0; i < len(fields); i++ {
		first, value := i, false
		if secretOptionRe.MatchString(arg(i)) && i+1 < len(fields) {
			i++
			first, value = i, true
		}
		if value || strings.Contains(arg(i), "://") || nextSecret(arg(i), 0) >= 0 {
			for i+1 < len(fields) && !optionRe.MatchString(arg(i+1)) && !strings.Contains(arg(i+1), "://") {
				i++
			}
			// "rtsp://admin:my -word@cam/": a login that stops before its "@".
			if !value && loginCutShort(args[fields[first][0]:fields[i][1]]) {
				for j := i + 1; j < len(fields); j++ {
					if strings.Contains(arg(j), "@") {
						i = j
						break
					}
				}
			}
		}
		from, to := start+fields[first][0], start+fields[i][1]
		if value {
			out = append(out, span{from: from, to: to})
			continue
		}
		for _, sp := range secretsIn(src[from:to], true) {
			out = append(out, span{from + sp.from, from + sp.to, sp.misread})
		}
	}
	return mergeSpans(out)
}

// loginCutShort reports whether s ends inside the login of its last URL:
// after a "user:" that no port follows, and before any "@".
func loginCutShort(s string) bool {
	i := strings.LastIndex(s, "://")
	if i < 0 {
		return false
	}
	rest := s[i+len("://"):]
	if strings.Contains(rest, "@") || strings.HasPrefix(rest, "[") {
		return false
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	_, port, ok := strings.Cut(rest, ":")
	return ok && !isPort(port)
}

// Some logins can't be read out of their source the way they are typed,
// and the errors that follow name pieces of the password outside any URL:
// "Failed to resolve hostname ss" for rtsp://admin:P@ss#1@192.0.2.7/, or
// "Error opening output file word@192.0.2.7/" for an ffmpeg: source with
// a space in the password. No search can tell such a piece from any other
// word, so these grabs say what to change in the source instead. (Their
// summary on the page is what follows the last ": ".)
const (
	encodeLogin = " can't be read as a URL: in the password, write % as %25, / as %2F, ? as %3F, # as %23, @ as %40, a space as %20"
	splitLogin  = " can't be read: its arguments end at spaces; write one in a password as %20 (a header can't have one)"
)

// unreadableLogin is what is wrong with a source whose login is misread,
// or "" when nothing is.
func unreadableLogin(src string) string {
	for _, sp := range sourceSecrets(src) {
		switch {
		case strings.HasPrefix(src, "ffmpeg:") && strings.ContainsAny(src[sp.from:sp.to], " \t\r\n"):
			return RedactText(src) + splitLogin
		case sp.misread:
			return RedactText(src) + encodeLogin
		}
	}
	return ""
}

// unparsedLogin reports whether err is Go refusing raw as a URL because
// of how its password is written. Its text can quote the password
// (invalid URL escape "%of").
func unparsedLogin(raw string, err error) bool {
	var ue *url.Error
	if !errors.As(err, &ue) || ue.Op != "parse" {
		return false
	}
	var escape url.EscapeError
	for _, sp := range secretsIn(raw, true) {
		// The three bytes it quotes can be the password's last ones and
		// the "@".
		if errors.As(err, &escape) && strings.Contains(raw[sp.from:min(sp.to+2, len(raw))], string(escape)) ||
			strings.Contains(err.Error(), "invalid userinfo") {
			return true
		}
	}
	return false
}

// hasSecretParam reports whether raw has a password or a token in its
// query or path (masked or not).
func hasSecretParam(raw string) bool {
	return nextSecret(newScan(raw, true).d, 0) >= 0
}
