// Package notify fans out fire events to notification targets using
// shoutrrr URL strings (ntfy://, discord://, generic://, ...).
package notify

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"

	"github.com/nicholas-fedor/shoutrrr"
	"github.com/nicholas-fedor/shoutrrr/pkg/router"
	"github.com/nicholas-fedor/shoutrrr/pkg/types"
)

// Notifier sends a titled notification to whatever targets an
// implementation is configured with.
type Notifier interface {
	// Send delivers title/body. ctx is accepted for interface
	// compatibility but is not currently honored for cancellation.
	Send(ctx context.Context, title, body string) error
}

// ImageSender is a Notifier that can also deliver an image attachment.
// The runner type-asserts for it on fired events with a crop available.
type ImageSender interface {
	SendImage(ctx context.Context, title, body string, png []byte) error
}

// LineSender is a Notifier whose notify URLs can be sent to one at a
// time, so the runner can try again at the one that didn't take an alert
// without sending it twice to the ones that did. Lines are the URLs as
// Label shows them (scheme://host), in list order; SendLine sends to the
// one at index line, with the png where that line can carry it (ntfy)
// and as text elsewhere. Its error is scrubbed of the URL and any
// credential, ready to show, without the "line N of M" prefix SendError
// adds.
type LineSender interface {
	Lines() []string
	SendLine(ctx context.Context, line int, title, body string, png []byte) error
}

// target is one line of a watch's notify list. ntfy URLs are delivered by
// direct HTTP (so they can carry the crop as an attachment); every other
// URL gets a shoutrrr router of its own, so each line's failure is its own
// and says which line it was (a router shared by several URLs reports its
// errors in completion order, not per URL).
type target struct {
	line   int    // 1-based position in the list
	label  string // scheme://host, safe to show (see Label)
	url    string // as configured, for scrubbing errors
	ntfy   string // the ntfy HTTP endpoint, or ""
	sender *router.ServiceRouter
	login  *matrixLogin // for a Matrix line with a user and a password, or nil
	title  bool         // the service takes a title (takesTitle)
}

// Shoutrrr is a Notifier backed by the shoutrrr library, fanning out a
// single Send call to every configured service URL. ntfy URLs are held out
// of the shoutrrr routers and delivered by direct HTTP instead, so Shoutrrr
// can also send image attachments (see SendImage) to those targets.
type Shoutrrr struct {
	targets []target
}

// NewShoutrrr builds a Shoutrrr sender from a list of shoutrrr service
// URLs (e.g. "ntfy://...", "discord://...", "generic+https://...").
// ntfy:// and ntfys:// URLs (and the local-server ntfy+http(s):// form) are
// held out for direct HTTP delivery; every other URL goes to a shoutrrr
// router. A URL Check refuses is refused here with the same words, so the
// form (which runs Check) and a watch's start never disagree. The error
// names the line that can't be used and its host, never the rest of the
// URL, which is often the credential.
func NewShoutrrr(urls []string) (*Shoutrrr, error) {
	s := &Shoutrrr{}
	for i, u := range urls {
		t := target{line: i + 1, label: Label(u), url: u}
		if p := Check(u); p != nil {
			return nil, fmt.Errorf("line %d (%s): %s", t.line, t.label, p.Reason)
		}
		if n := ntfyTarget(u); n != "" {
			t.ntfy = n
		} else {
			if err := t.newSender(); err != nil {
				return nil, fmt.Errorf("line %d (%s): %s", t.line, t.label, initProblem(err, u))
			}
		}
		s.targets = append(s.targets, t)
	}
	return s, nil
}

// newSender makes the line's shoutrrr router. It contacts no server: in
// shoutrrr v0.17.1 only Matrix does when its sender is made, to log in,
// and watchglass does that at the first send (matrix.go).
func (t *target) newSender() error {
	var err error
	t.title = takesTitle(t.url)
	if p, ok := matrixUser(t.url); ok {
		t.login = matrixLoginFor(p)
		t.sender, err = shoutrrr.CreateSenderWithOptions(types.SenderOptions{HTTPClient: matrixHTTP{t.login}}, matrixSenderURL(p))
		return err
	}
	var opts types.SenderOptions
	switch scheme, _, _ := strings.Cut(strings.TrimSpace(t.url), ":"); strings.ToLower(scheme) {
	case "telegram":
		opts.HTTPClient = telegramClient
	case "discord":
		opts.HTTPClient = discordClient
	case "slack", "pagerduty":
		opts.HTTPClient = bodylessBusy
	case "bark":
		opts.HTTPClient = barkClient
	}
	t.sender, err = shoutrrr.CreateSenderWithOptions(opts, pagerDutyWithPort(t.url))
	return err
}

// pagerDutyWithPort gives a pagerduty:// URL with no port the HTTPS port,
// and one with no host PagerDuty's events host. shoutrrr v0.17.1 doesn't
// apply its own defaults for them, so pagerduty://events.pagerduty.com/KEY
// posted to https://events.pagerduty.com:0 and every alert was lost. Any
// other URL is returned as it is.
func pagerDutyWithPort(u string) string {
	scheme, _, _ := strings.Cut(strings.TrimSpace(u), ":")
	if !strings.EqualFold(scheme, "pagerduty") {
		return u
	}
	p, err := url.Parse(strings.TrimSpace(u))
	if err != nil || p.Port() != "" {
		return u
	}
	host := p.Hostname()
	if host == "" {
		host = "events.pagerduty.com"
	}
	p.Host = net.JoinHostPort(host, "443")
	return p.String()
}

// noTitle are the services that turn down a send with a title, in
// shoutrrr v0.17.1: it isn't one of their options, and they check the
// options before sending ("not a valid config key: title"), so every alert
// to them failed. Every other service takes it, as an option or from the
// send's params (notifiarr), or lets it pass. TestTitleOnlyWhereTaken
// checks this against every service shoutrrr has.
var noTitle = map[string]bool{"wecom": true, "mqtt": true, "mqtts": true, "pagerduty": true}

// takesTitle is whether a send to the notify URL u may pass the alert's
// title.
func takesTitle(u string) bool {
	scheme, _, _ := strings.Cut(strings.TrimSpace(u), ":")
	scheme, _, _ = strings.Cut(strings.ToLower(scheme), "+")
	return !noTitle[scheme]
}

// initProblem is shoutrrr's reason a URL can't be used, without the
// wrappers that repeat the whole URL list ("creating sender for URLs
// [...]: error initializing router services: ").
func initProblem(err error, u string) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, "error initializing router services: "); i >= 0 {
		msg = msg[i+len("error initializing router services: "):]
	}
	return Scrub(msg, []string{u})
}

// Failure is one line of the notify list that didn't get the alert.
type Failure struct {
	Line  int
	Label string // scheme://host
	Msg   string // the cause, scrubbed of URLs and credentials
}

// SendError is a send that at least one line of the list didn't get.
// Its text is "line 2 of 3 (ntfy://ntfy.sh): ntfy: HTTP 404", one part
// per failed line joined by "; ", and never holds more of a URL than
// scheme://host. internal/web turns it into sentences.
type SendError struct {
	Total    int
	Failures []Failure
}

func (e *SendError) Error() string {
	parts := make([]string, len(e.Failures))
	for i, f := range e.Failures {
		parts[i] = fmt.Sprintf("line %d of %d (%s): %s", f.Line, e.Total, f.Label, f.Msg)
	}
	return strings.Join(parts, "; ")
}

// Send delivers title/body to every configured service URL at once (both
// the shoutrrr-routed targets and the direct-HTTP ntfy targets) and
// returns a *SendError naming each line that failed. ctx is not honored
// for cancellation on the shoutrrr half: the underlying ServiceRouter has
// no context support, but each router gives up after its own 10 s. The
// ntfy half DOES honor ctx, since it issues its own http.Request.
func (s *Shoutrrr) Send(ctx context.Context, title, body string) error {
	return s.send(ctx, title, body, nil)
}

// SendImage delivers the png as an ntfy attachment where possible and plain
// text everywhere else. With no ntfy targets it degrades to Send.
func (s *Shoutrrr) SendImage(ctx context.Context, title, body string, png []byte) error {
	return s.send(ctx, title, body, png)
}

func (s *Shoutrrr) send(ctx context.Context, title, body string, png []byte) error {
	errs := make([]error, len(s.targets))
	var wg sync.WaitGroup
	for i := range s.targets {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = s.SendLine(ctx, i, title, body, png)
		}(i)
	}
	wg.Wait()
	var fails []Failure
	for i, err := range errs {
		if err == nil {
			continue
		}
		t := s.targets[i]
		fails = append(fails, Failure{Line: t.line, Label: t.label, Msg: err.Error()})
	}
	if len(fails) == 0 {
		return nil
	}
	return &SendError{Total: len(s.targets), Failures: fails}
}

// Lines is each notify URL as scheme://host, in list order (LineSender).
func (s *Shoutrrr) Lines() []string {
	labels := make([]string, len(s.targets))
	for i, t := range s.targets {
		labels[i] = t.label
	}
	return labels
}

// SendLine delivers to the URL at index line only (LineSender): by direct
// HTTP with the png as an attachment for ntfy, as text through shoutrrr
// for the rest. The error is scrubbed of that URL and its credential.
func (s *Shoutrrr) SendLine(ctx context.Context, line int, title, body string, png []byte) error {
	if line < 0 || line >= len(s.targets) {
		return fmt.Errorf("no notify URL at line %d", line+1)
	}
	t := s.targets[line]
	var err error
	if t.ntfy != "" {
		err = ntfySend(ctx, t.ntfy, title, body, png)
	} else {
		err = t.send(ctx, title, body)
	}
	if err == nil {
		return nil
	}
	return errors.New(Scrub(err.Error(), []string{t.url}))
}

// send delivers through the line's shoutrrr router, which gives up after
// 10 s. A line that logs in does that first, so the login doesn't use up
// the message's 10 s: the router can't stop a send it gave up on, and one
// that then gets through arrives twice.
func (t *target) send(ctx context.Context, title, body string) error {
	if t.login != nil {
		lctx, cancel := context.WithTimeout(ctx, matrixTimeout)
		defer cancel()
		if _, err := t.login.get(lctx, ""); err != nil {
			return fmt.Errorf("matrix: %w", err)
		}
	}
	var params *types.Params
	if t.title {
		params = &types.Params{"title": title}
	}
	return errors.Join(t.sender.Send(body, params)...)
}
