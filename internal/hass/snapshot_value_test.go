package hass

import (
	"testing"

	"github.com/darrenhuai/watchglass/internal/config"
)

// A value watch never fires, so it has no snapshot camera: the entity
// would sit empty in Home Assistant for good. Its config is cleared (an
// earlier run or type may have left one), once per run, and comes back
// when the watch becomes a numeric one, which fires.
func TestValueWatchHasNoSnapshot(t *testing.T) {
	const topic = "homeassistant/camera/watchglass-m/snapshot/config"
	fc := &fakeClient{}
	p := NewPublisher(fc, mqttCfg(), func(string, ...any) {})
	p.Sync([]config.Watch{meterWatch("m", "kWh", "energy")})
	if c := fc.find(t, topic); c.payload != "" || !c.retain {
		t.Errorf("a value watch must clear its snapshot config, got %+v", c)
	}
	fc.pubs = nil
	p.Sync([]config.Watch{meterWatch("m", "kWh", "energy")})
	for _, pb := range fc.pubs {
		if pb.topic == topic || pb.topic == "watchglass/m/snapshot" {
			t.Errorf("cleared again: %+v", pb)
		}
	}
	fc.pubs = nil
	p.Sync([]config.Watch{numericWatch("m", "kWh", "energy")})
	if c := fc.find(t, topic); c.payload == "" {
		t.Error("a numeric watch fires and must have its snapshot camera")
	}
	fc.pubs = nil
	p.Sync([]config.Watch{meterWatch("m", "kWh", "energy")})
	if c := fc.find(t, topic); c.payload != "" || !c.retain {
		t.Errorf("snapshot config must be cleared on a switch to value, got %+v", c)
	}
	// The retained picture of the last fire goes with it, or HA would
	// show it forever on an entity that no longer exists.
	if c := fc.find(t, "watchglass/m/snapshot"); c.payload != "" || !c.retain {
		t.Errorf("the retained picture must be cleared on a switch to value, got %+v", c)
	}
}
