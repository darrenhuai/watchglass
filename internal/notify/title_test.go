package notify

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nicholas-fedor/shoutrrr"
	"github.com/nicholas-fedor/shoutrrr/pkg/router"
	"github.com/nicholas-fedor/shoutrrr/pkg/types"
)

// okTransport answers every request with 200 and an empty JSON object,
// and counts them.
type okTransport struct{ n int }

func (o *okTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	o.n++
	if req.Body != nil {
		io.Copy(io.Discard, req.Body)
	}
	return &http.Response{StatusCode: 200, Status: "200 OK", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
}

// titleURLs is a URL each service of shoutrrr v0.17.1 starts with.
var titleURLs = map[string]string{
	"bark":       "bark://:devicekey@bark.example.com/",
	"discord":    "discord://token0123456789@123456789012345678",
	"generic":    "generic+https://hooks.example.com/hook?template=json",
	"googlechat": "googlechat://chat.googleapis.com/v1/spaces/FOO/messages?key=k&token=t",
	"gotify":     "gotify://gotify.example.com/Aaaaaaaaaaaaaaa",
	"hangouts":   "hangouts://chat.googleapis.com/v1/spaces/FOO/messages?key=k&token=t",
	"ifttt":      "ifttt://webhookkey/?events=watchglass",
	"join":       "join://shoutrrr:apikey@join/?devices=phone",
	"lark":       "lark://open.larksuite.com/token",
	"logger":     "logger://",
	"matrix":     "matrix://:accesstoken@matrix.example.com/?rooms=!room:example.com",
	"mattermost": "mattermost://mm.example.com/token",
	"mqtt":       "mqtt://127.0.0.1:1/alerts",
	"mqtts":      "mqtts://127.0.0.1:1/alerts",
	"notifiarr":  "notifiarr://apikey",
	"ntfy":       "ntfy://ntfy.example.com/topic",
	"opsgenie":   "opsgenie://api.opsgenie.com/apikey",
	"pagerduty":  "pagerduty://events.pagerduty.com/0123456789abcdef0123456789abcdef",
	"pushbullet": "pushbullet://o.abcdefghijklmnopqrstuvwxyz123456",
	"pushover":   "pushover://shoutrrr:azGDORePK8gMaC0QOYAMyEEuzJnyUi@uQiRzpo4DXghDmr9QzzfQu27cmVRsG/",
	"rocketchat": "rocketchat://rc.example.com/tokena/tokenb/general",
	"signal":     "signal://signal.example.com:8080/+15551234567/+15557654321",
	"slack":      "slack://hook:T00000000-B00000000-XXXXXXXXXXXXXXXXXXXXXXXX@webhook",
	"smtp":       "smtp://me:pw@127.0.0.1:1/?from=a@example.com&to=b@example.com",
	"teams":      "teams://?host=https%3A%2F%2Fprod-00.westus.logic.azure.com%3A443%2Fworkflows%2Fabc%2Ftriggers%2Fmanual%2Fpaths%2Finvoke%3Fsig%3Dx",
	"telegram":   "telegram://123456789:AAEabcdefghijklmnopqrstuvwxyz012345@telegram?chats=@channel",
	"twilio":     "twilio://ACsid:auth@+15551234567/+15557654321",
	"wecom":      "wecom://botkey",
	"zulip":      "zulip://bot%40example.com:key@zulip.example.com/?stream=alerts",
}

// A send passes the alert's title to every service that takes one, and
// only to those: a service that turns the option down turned down every
// alert (wecom, mqtt and pagerduty never delivered). Checked against
// every service shoutrrr has, by sending with a title as watchglass did.
func TestTitleOnlyWhereTaken(t *testing.T) {
	var r router.ServiceRouter
	for _, scheme := range r.ListServices() {
		u, ok := titleURLs[scheme]
		if !ok {
			t.Errorf("no URL to try %s with: add one to titleURLs", scheme)
			continue
		}
		rt := &okTransport{}
		s, err := shoutrrr.CreateSenderWithOptions(types.SenderOptions{HTTPClient: &http.Client{Transport: rt}}, u)
		if err != nil {
			t.Errorf("%s: %v", scheme, err)
			continue
		}
		errs := fmt.Sprint(s.Send("body", &types.Params{"title": "watchglass: oven"}))
		refused := strings.Contains(errs, "not a valid config key: title")
		if refused == takesTitle(u) {
			t.Errorf("%s: takesTitle = %v, but a send with a title %s", scheme, takesTitle(u), map[bool]string{true: "is turned down: " + errs, false: "goes"}[refused])
		}
	}
	for _, u := range []string{"WECOM://botkey", "mqtt+tcp://x/y", " pagerduty://x/y"} {
		if takesTitle(u) {
			t.Errorf("takesTitle(%q) = true", u)
		}
	}
}

// A wecom line delivers: the send leaves the title out.
func TestWecomDelivers(t *testing.T) {
	var got []string
	standInFor(t, "qyapi.weixin.qq.com", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, string(b))
		io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	})
	s, err := NewShoutrrr([]string{"wecom://botkey-1234"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SendLine(context.Background(), 0, "watchglass: oven", "oven: pattern matched", nil); err != nil {
		t.Fatalf("wecom: %v", err)
	}
	if len(got) != 1 || !strings.Contains(got[0], "oven: pattern matched") {
		t.Errorf("wecom got %q", got)
	}
}

// A pagerduty line with no port, or no host, posts to PagerDuty's events
// host on the HTTPS port: shoutrrr alone posted to port 0, so every alert
// was lost. standInFor refuses any address but events.pagerduty.com:443.
func TestPagerDutyWithoutAPortDelivers(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	for _, u := range []string{
		"pagerduty://events.pagerduty.com/" + key,
		"pagerduty:///" + key,
		"pagerduty://events.pagerduty.com:443/" + key,
	} {
		var got []string
		standInFor(t, "events.pagerduty.com", func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got = append(got, r.URL.Path+" "+string(b))
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"status":"success","message":"Event processed"}`)
		})
		s, err := NewShoutrrr([]string{u})
		if err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		if err := s.SendLine(context.Background(), 0, "watchglass: oven", "oven: pattern matched", nil); err != nil {
			t.Errorf("%s: %v", u, err)
		}
		if len(got) != 1 || !strings.HasPrefix(got[0], "/v2/enqueue ") || !strings.Contains(got[0], "oven: pattern matched") {
			t.Errorf("%s: stand-in got %q", u, got)
		}
	}
}

func TestPagerDutyWithPort(t *testing.T) {
	for in, want := range map[string]string{
		"pagerduty://events.pagerduty.com/KEY":      "pagerduty://events.pagerduty.com:443/KEY",
		"pagerduty:///KEY":                          "pagerduty://events.pagerduty.com:443/KEY",
		" PagerDuty://events.eu.pagerduty.com/KEY":  "pagerduty://events.eu.pagerduty.com:443/KEY",
		"pagerduty://events.pagerduty.com:8443/KEY": "pagerduty://events.pagerduty.com:8443/KEY",
		"pagerduty://h/KEY?severity=critical":       "pagerduty://h:443/KEY?severity=critical",
		"discord://token@channel":                   "discord://token@channel",
	} {
		if got := pagerDutyWithPort(in); got != want {
			t.Errorf("pagerDutyWithPort(%q) = %q, want %q", in, got, want)
		}
	}
}
