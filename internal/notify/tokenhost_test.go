package notify

import (
	"strings"
	"testing"
)

// secretWord is in every made-up credential below, so a test can look for
// it in whatever watchglass shows.
const secretWord = "kiwisekret"

// Every service shoutrrr v0.17.1 offers, with a made-up credential where
// that service keeps one. where says which part of the URL holds it: Label
// must never show it, and Redact (which keeps the path on purpose, so a
// person can check a suggested rewrite) must hide it unless it is in the
// path.
var serviceURLs = []struct {
	name, url, secret, where string
}{
	{"bark", "bark://:" + secretWord + "devicekey@bark.example.com/", secretWord + "devicekey", "pass"},
	{"discord", "discord://" + secretWord + "token0123456789@123456789012345678", secretWord + "token0123456789", "user"},
	{"generic", "generic+https://hooks.example.com/hook/" + secretWord + "path?token=" + secretWord + "q", secretWord + "path", "path"},
	{"gotify", "gotify://gotify.example.com/A" + secretWord + "tok", secretWord + "tok", "path"},
	{"googlechat", "googlechat://chat.googleapis.com/v1/spaces/FOO/messages?key=" + secretWord + "k&token=" + secretWord + "t", secretWord + "k", "query"},
	{"ifttt", "ifttt://" + secretWord + "webhookkey/?events=watchglass", secretWord + "webhookkey", "host"},
	{"join", "join://shoutrrr:" + secretWord + "apikey@join/?devices=phone", secretWord + "apikey", "pass"},
	{"lark", "lark://open.larksuite.com/" + secretWord + "token", secretWord + "token", "path"},
	{"matrix", "matrix://bot:" + secretWord + "pw@matrix.example.com/?rooms=!room:example.com", secretWord + "pw", "pass"},
	{"mattermost", "mattermost://mm.example.com/" + secretWord + "token", secretWord + "token", "path"},
	{"mqtt", "mqtt://user:" + secretWord + "pw@broker.example.com:1883/alerts", secretWord + "pw", "pass"},
	{"notifiarr", "notifiarr://" + secretWord + "apikey", secretWord + "apikey", "host"},
	{"ntfy", "ntfy://user:" + secretWord + "pw@ntfy.example.com/topic", secretWord + "pw", "pass"},
	{"opsgenie", "opsgenie://api.opsgenie.com/" + secretWord + "apikey", secretWord + "apikey", "path"},
	{"pagerduty", "pagerduty://events.pagerduty.com/" + secretWord + "integration", secretWord + "integration", "path"},
	{"pushbullet", "pushbullet://o." + secretWord + "abcdefghijklmnopqrstu", "o." + secretWord + "abcdefghijklmnopqrstu", "host"},
	{"pushover", "pushover://shoutrrr:" + secretWord + "apptoken@uQiRzpo4DXghDmr9QzzfQu27cmVRsG/", secretWord + "apptoken", "pass"},
	{"rocketchat", "rocketchat://rc.example.com/" + secretWord + "a/" + secretWord + "b/general", secretWord + "a", "path"},
	{"signal", "signal://user:" + secretWord + "pw@signal.example.com:8080/+15551234567/+15557654321", secretWord + "pw", "pass"},
	{"slack", "slack://hook:T00000000-B00000000-" + secretWord + "xxxxxxxxxxxx@webhook", "T00000000-B00000000-" + secretWord + "xxxxxxxxxxxx", "user"},
	{"slack bot", "slack://xoxb:" + secretWord + "-123456789012-123456789012@C0123456789", secretWord + "-123456789012-123456789012", "pass"},
	{"smtp", "smtp://me:" + secretWord + "pw@smtp.example.com:587/?from=a@example.com&to=b@example.com", secretWord + "pw", "pass"},
	{"teams", "teams://?host=https%3A%2F%2Fprod.example.com%2Fworkflows%2F" + secretWord + "sig", "https://prod.example.com/workflows/" + secretWord + "sig", "query"},
	{"telegram", "telegram://123456789:" + secretWord + "AAE@telegram?chats=@channel", secretWord + "AAE", "pass"},
	{"twilio", "twilio://ACsid:" + secretWord + "auth@+15551234567/+15557654321", secretWord + "auth", "pass"},
	{"wecom", "wecom://" + secretWord + "botkey", secretWord + "botkey", "host"},
	{"zulip", "zulip://bot%40example.com:" + secretWord + "key@zulip.example.com/?stream=alerts", secretWord + "key", "pass"},
}

func TestNoServiceShowsItsCredential(t *testing.T) {
	for _, c := range serviceURLs {
		if got := Label(c.url); strings.Contains(strings.ToLower(got), secretWord) {
			t.Errorf("%s: Label = %q shows the credential", c.name, got)
		}
		if got := Redact(c.url); c.where != "path" && strings.Contains(strings.ToLower(got), secretWord) {
			t.Errorf("%s: Redact = %q shows the credential", c.name, got)
		}
		// The token turns up in a failure's text on its own too (shoutrrr
		// quotes an ifttt or wecom key it refuses).
		msg := "line 1: refused " + c.secret + " and " + c.url
		if got := Scrub(msg, []string{c.url}); strings.Contains(strings.ToLower(got), secretWord) && c.where != "path" {
			t.Errorf("%s: Scrub = %q", c.name, got)
		}
		// Starting a watch with the line, which fails for a few of these
		// made-up values, never quotes the credential either.
		if _, err := NewShoutrrr([]string{c.url}); err != nil && strings.Contains(strings.ToLower(err.Error()), secretWord) {
			t.Errorf("%s: NewShoutrrr: %v", c.name, err)
		}
	}
}

// pushbullet, ifttt, wecom and notifiarr keep the token in the host, so
// their Label is the service and a mask, and the rest of their Redact
// is as for any other URL.
func TestTokenHostServicesAreMasked(t *testing.T) {
	cases := []struct{ in, label, redact string }{
		{"pushbullet://o.kiwitoken1234567890abcdefghij", "pushbullet://•••", "pushbullet://•••"},
		{"pushbullet://o.kiwitoken1234567890abcdefghij/device1", "pushbullet://•••", "pushbullet://•••/device1"},
		{"PUSHBULLET://o.kiwitoken1234567890abcdefghij", "pushbullet://•••", "pushbullet://•••"},
		{"ifttt://kiwiwebhookkey/?events=watchglass&title=x", "ifttt://•••", "ifttt://•••/?events=•••&title=x"},
		{"wecom://kiwibotkey-1234", "wecom://•••", "wecom://•••"},
		{"notifiarr://kiwiapikey123?channel=42", "notifiarr://•••", "notifiarr://•••?channel=42"},
		// One url.Parse refuses is masked all the same.
		{"pushbullet://kiwi%zztoken", "pushbullet://•••", "pushbullet://•••"},
		// Every other service keeps its host.
		{"pushover://shoutrrr:apptoken1234@uQiRzpo4DXghDmr9QzzfQu27cmVRsG/", "pushover://uQiRzpo4DXghDmr9QzzfQu27cmVRsG", "pushover://•••@uQiRzpo4DXghDmr9QzzfQu27cmVRsG/"},
	}
	for _, c := range cases {
		if got := Label(c.in); got != c.label {
			t.Errorf("Label(%q) = %q, want %q", c.in, got, c.label)
		}
		if got := Redact(c.in); got != c.redact {
			t.Errorf("Redact(%q) = %q, want %q", c.in, got, c.redact)
		}
	}
	// An ifttt line without events can't be used, and says so without the
	// key, in the place the watch list, the page and Home Assistant read it.
	_, err := NewShoutrrr([]string{"ntfy://ntfy.sh/a", "ifttt://kiwiwebhookkey"})
	if err == nil || strings.Contains(err.Error(), "kiwiwebhookkey") || !strings.HasPrefix(err.Error(), "line 2 (ifttt://•••): ") {
		t.Errorf("NewShoutrrr = %v", err)
	}
	// A send's failure, as the runner logs it.
	s, err := NewShoutrrr([]string{"wecom://kiwibotkey-1234"})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Lines(); len(got) != 1 || got[0] != "wecom://•••" {
		t.Errorf("Lines = %q", got)
	}
	msg := Scrub(`wecom: sending: Post "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=kiwibotkey-1234": refused kiwibotkey-1234`, []string{"wecom://kiwibotkey-1234"})
	if strings.Contains(msg, "kiwibotkey") {
		t.Errorf("Scrub = %q", msg)
	}
}
