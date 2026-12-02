package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/darrenhuai/watchglass/internal/config"
	"github.com/darrenhuai/watchglass/internal/hass"
	"github.com/darrenhuai/watchglass/internal/ocr"
	"github.com/darrenhuai/watchglass/internal/runner"
	"github.com/darrenhuai/watchglass/internal/source"
	"github.com/darrenhuai/watchglass/internal/state"
	"github.com/darrenhuai/watchglass/internal/supervisor"
)

// retainedClient is an MQTT client that keeps what a broker would, and
// every payload sent to a topic, in order.
type retainedClient struct {
	mu       sync.Mutex
	down     bool
	retained map[string]string
	sent     map[string][]string
}

func (c *retainedClient) Publish(topic string, _ byte, retain bool, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent[topic] = append(c.sent[topic], string(payload))
	if retain && len(payload) > 0 {
		c.retained[topic] = string(payload)
	} else if retain {
		delete(c.retained, topic)
	}
	return nil
}

func (c *retainedClient) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.down
}

func (c *retainedClient) Status() (string, error) { return hass.StateConnected, nil }
func (c *retainedClient) Close()                  {}

// waitTopics waits until watch's topics say avail, health and the
// Problem's state and reason.
func (c *retainedClient) waitTopics(t *testing.T, watch, avail, health, state, reason string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		c.mu.Lock()
		var p struct {
			State      string            `json:"state"`
			Attributes map[string]string `json:"attributes"`
		}
		base := "watchglass/" + watch + "/"
		_ = json.Unmarshal([]byte(c.retained[base+"problem"]), &p)
		a, h := c.retained[base+"available"], c.retained[base+"health"]
		c.mu.Unlock()
		if a == avail && h == health && p.State == state && strings.HasPrefix(p.Attributes["reason"], reason) && (reason != "" || p.Attributes["reason"] == "") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: available %q, health %q, problem %+v; want %q, %q, %s %q", watch, a, h, p, avail, health, state, reason)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Every watch that fails to start at boot, for a real reason of each kind
// and before the broker is connected, shows in Home Assistant as not
// running; the one that starts doesn't. Starting them once they are fixed
// clears it, and a restart that works shows nothing.
func TestFailedBootShowsInHomeAssistant(t *testing.T) {
	sup := supervisor.New(nil, state.New(5), ocr.Engines{}, t.Logf)
	sup.NewSource = func(w config.Watch) (source.Source, error) {
		if _, err := source.For(w); err != nil {
			return nil, err
		}
		return fakeStartSource{}, nil
	}
	defer sup.StopAll()
	client := &retainedClient{down: true, retained: map[string]string{}, sent: map[string][]string{}}
	pub := hass.NewPublisher(client, config.MQTT{BaseTopic: "watchglass", DiscoveryPrefix: "homeassistant", ClientID: "watchglass"}, t.Logf)
	defer pub.Close()
	sup.OnEvent, sup.OnHealth = pub.OnEvent, pub.OnHealth
	sup.OnReport = func(name string, rp runner.Report) { pub.OnReport(name, hass.Report(rp)) }
	sup.OnStart = tellStart(pub)

	good := config.Watch{Name: "good", Source: "http://unused.invalid/snap.jpg", Interval: config.Duration(time.Second),
		Region: config.Region{W: 1, H: 1}, Engine: "sevenseg", Trigger: config.Trigger{Type: "value", Confirm: 1}}
	line, engine, gate, src := good, good, good, good
	line.Name, line.Notify = "line", []string{"ntfy://ntfy.sh/"}
	line.Unit, line.DeviceClass, line.MaxRise = "kWh", "energy", 5
	engine.Name, engine.Engine = "engine", ""
	gate.Name, gate.Gate = "gate", &config.Gate{Region: good.Region, Pattern: "x", Engine: "rapidocr"}
	gate.StaleAfter = config.Duration(time.Hour)
	src.Name, src.Source = "src", "rtmp://admin:hallway-cam-pw@192.168.1.9/live"
	watches := []config.Watch{good, line, engine, gate, src}

	pub.SyncAsync(watches)
	bootWatches(context.Background(), sup, watches, false, t.Logf)
	client.mu.Lock()
	client.down = false
	client.mu.Unlock()
	pub.Reconnected()
	reasons := map[string]string{
		"line":   "not running: notify line 1 (ntfy://ntfy.sh) can't be used: no topic",
		"engine": "not running: this trigger type reads text with tesseract, and tesseract isn't installed.",
		"gate":   "not running: the gate is read with rapidocr, and no Python with the rapidocr package was found.",
		"src":    "not running: the source can't be used: unsupported source: expected one of",
	}
	for name, reason := range reasons {
		client.waitTopics(t, name, "offline", "offline", "ON", reason)
	}
	client.waitTopics(t, "good", "online", "online", "OFF", "")
	client.mu.Lock()
	for topic, payload := range client.retained {
		if strings.Contains(payload, "hallway-cam-pw") || strings.HasPrefix(topic, "watchglass/good/") && strings.Contains(payload, "offline") {
			t.Errorf("published %s: %s", topic, payload)
		}
	}
	client.mu.Unlock()

	for name := range reasons {
		fixed := good
		fixed.Name = name
		if err := sup.Restart(context.Background(), fixed); err != nil {
			t.Fatal(err)
		}
		client.waitTopics(t, name, "online", "online", "OFF", "")
	}
	// The gate's watch again, with stale_after and nothing it can read.
	stale := good
	stale.Name, stale.StaleAfter = "gate", gate.StaleAfter
	if err := sup.Restart(context.Background(), gate); err == nil {
		t.Fatal("the start works")
	}
	client.waitTopics(t, "gate", "offline", "offline", "ON", reasons["gate"])
	if err := sup.Restart(context.Background(), stale); err != nil {
		t.Fatal(err)
	}
	client.waitTopics(t, "gate", "offline", "online", "ON", "no reading since it started")

	// Three Saves that work.
	for range 3 {
		if err := sup.Restart(context.Background(), good); err != nil {
			t.Fatal(err)
		}
		client.waitTopics(t, "good", "online", "online", "OFF", "")
	}
	sup.StopAll()
	client.mu.Lock()
	defer client.mu.Unlock()
	for _, key := range []string{"available", "health", "problem"} {
		for _, payload := range client.sent["watchglass/good/"+key] {
			if payload == "offline" || strings.Contains(payload, `"ON"`) {
				t.Errorf("good's %s said %s", key, payload)
			}
		}
	}
}
