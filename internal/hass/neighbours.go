package hass

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Two watchglass with their own base_topic can still have a watch of the
// same name, and then they write the same discovery topics: the device and
// entity IDs come from the watch's slug alone. Home Assistant shows one
// device, with the readings of whichever one started or sent its configs
// last. Moving
// the IDs apart changes every entity ID, so this release keeps them and
// does this instead:
//
//   - a clear (a watch deleted or renamed, an optional entity dropped, a
//     stray swept, a clear replayed for HA) is only sent on a topic whose
//     config on the broker is this watchglass's own, or that holds none
//     (mayClear), so one never removes the other's device;
//   - when another watchglass empties its own config on a topic this one
//     publishes for a current watch, this one's is sent again (reassert),
//     so the device of the watchglass that still has the watch comes back.
//     An empty config from anyone else (Home Assistant's "Delete device")
//     is left alone, as with one watchglass;
//   - when the other one stops (its status says offline) while the broker
//     holds its config, this one sends its own again (takeBack), so the
//     device shows the meter that is still read;
//   - the clash is logged once and shown with the connection state
//     (Status). The warning goes when either side renames its watch, and
//     while the other one is stopped.
//
// What the broker holds is followed through the strayFilter subscription,
// which sees every config, retained ones when it is made and live ones as
// they are published. Which slugs the other one has comes from its owner
// record (<its base_topic>/.owners/<client_id>), and whether it runs from
// its <base_topic>/status, both followed from the moment one of its
// configs shows up on a node of ours.

// cfgCopy is the last config seen on one discovery topic of a
// watchglass-<slug> node.
type cfgCopy struct {
	slug string
	// base is the base_topic whose status the config's availability names
	// ("" when it names none); wg says the config is a watchglass one (a
	// unique_id for this slug).
	base string
	wg   bool
	// gone says the last message was empty: the broker holds no config.
	gone bool
	// live says it came as it was published, not as the retained copy a
	// subscription hands over; gen is the connection it came on and seq
	// its place among everything noteCopy and onOtherRecord saw.
	live bool
	gen  uint64
	seq  uint64
}

// recordMeta is the newest owner record message seen under one other
// base_topic.
type recordMeta struct {
	seq  uint64
	live bool
}

// neighbours is the state behind the guard and the warning. The maps are
// filled on paho's goroutines and read by the worker, all under nbMu.
type neighbours struct {
	copies map[string]cfgCopy
	// records are the other base_topics' owner records, by base_topic and
	// record key; recLast the newest message under each.
	records map[string]map[string][]string
	recLast map[string]recordMeta
	// known are the other base_topics seen naming a watchglass config,
	// for the worker to follow (followed is the worker's own map of those
	// it subscribed to on this connection).
	known map[string]bool
	// emptied are discovery topics whose config from another watchglass was
	// emptied, by topic, with their slug, for the worker to check
	// (reassert); emptiedAt is when the last of them came.
	emptied   map[string]string
	emptiedAt time.Time
	// status is each other base_topic's last word on <base_topic>/status
	// ("online" or "offline"); wentOffline are the ones that said
	// "offline" live, for the worker (takeBack).
	status      map[string]string
	wentOffline map[string]bool
	// cameOnline is when (seq) each other base_topic last said "online"
	// live: a new run, whose owner record on the broker is its earlier
	// run's until it sends its own, a couple of seconds later.
	cameOnline map[string]uint64
	gen        uint64
	seq        uint64
	// warning is what Status shows, built by the worker.
	warning string
}

func newNeighbours() neighbours {
	return neighbours{
		copies: map[string]cfgCopy{}, records: map[string]map[string][]string{},
		recLast: map[string]recordMeta{}, known: map[string]bool{}, emptied: map[string]string{},
		status: map[string]string{}, wentOffline: map[string]bool{}, cameOnline: map[string]uint64{},
	}
}

// configNode is the slug of a discovery config topic on a watchglass node
// (<prefix>/<component>/watchglass-<slug>/<object>/config).
func (p *Publisher) configNode(topic string) (string, bool) {
	rest, ok := strings.CutPrefix(topic, p.cfg.DiscoveryPrefix+"/")
	if !ok {
		return "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 4 || parts[3] != "config" {
		return "", false
	}
	slug, ok := strings.CutPrefix(parts[1], "watchglass-")
	if !ok || slug == "" {
		return "", false
	}
	return slug, true
}

// discoveredConfig is the part of a discovery config that says whose it is.
type discoveredConfig struct {
	UniqueID          string `json:"unique_id"`
	AvailabilityTopic string `json:"availability_topic"`
	Availability      []struct {
		Topic string `json:"topic"`
	} `json:"availability"`
}

// statusBase is the base_topic whose <base_topic>/status the config's
// availability names, or "".
func (c discoveredConfig) statusBase() string {
	topics := []string{c.AvailabilityTopic}
	for _, a := range c.Availability {
		topics = append(topics, a.Topic)
	}
	for _, t := range topics {
		if base, ok := strings.CutSuffix(t, "/status"); ok && base != "" {
			return base
		}
	}
	return ""
}

// noteCopy runs on paho's goroutines for every message on strayFilter. It
// keeps the last config seen on each topic of a watchglass node. A retained
// message is the copy the broker had when the subscription was made, so it
// never replaces a live one seen on the same connection, which is newer
// (paho can hand them over in either order).
func (p *Publisher) noteCopy(topic string, payload []byte, retained bool) {
	slug, ok := p.configNode(topic)
	if !ok {
		return
	}
	c := cfgCopy{slug: slug, gone: len(payload) == 0, live: !retained}
	if !c.gone {
		var cfg discoveredConfig
		if json.Unmarshal(payload, &cfg) == nil {
			c.base = cfg.statusBase()
			c.wg = strings.HasPrefix(cfg.UniqueID, "watchglass_"+slug+"_")
		}
	}
	p.nbMu.Lock()
	defer p.nbMu.Unlock()
	nb := &p.nb
	// Another base_topic is worth following even when its copy is older
	// than what this connection has seen on the topic.
	if c.wg && c.base != "" && c.base != p.cfg.BaseTopic && !nb.known[c.base] {
		nb.known[c.base] = true
		p.wakeSweep()
	}
	old, had := nb.copies[topic]
	if retained && had && old.live && old.gen == nb.gen {
		return
	}
	nb.seq++
	c.gen, c.seq = nb.gen, nb.seq
	nb.copies[topic] = c
	// Only an empty message that removed another watchglass's config is
	// that one dropping a watch of the same name (reassert). Any other
	// client emptying a config, such as Home Assistant's "Delete device"
	// on this watchglass's own, is left alone, as with one watchglass.
	if c.gone && c.live && had && !old.gone && old.wg && old.base != "" && old.base != p.cfg.BaseTopic {
		nb.emptied[topic] = slug
		nb.emptiedAt = time.Now()
	}
	p.wakeSweep()
}

// mayClear says whether a clear may go out on discovery topic: the broker
// holds no config there, or the one it holds names this watchglass's
// status. A config another watchglass wrote is its own, and the device in
// Home Assistant is its device.
func (p *Publisher) mayClear(topic string) bool {
	p.nbMu.Lock()
	defer p.nbMu.Unlock()
	c, ok := p.nb.copies[topic]
	return !ok || c.gone || c.base == p.cfg.BaseTopic
}

// onOtherRecord runs on paho's goroutines for each owner record under
// another watchglass's base_topic.
func (p *Publisher) onOtherRecord(base, topic string, payload []byte, retained bool) {
	key, ok := strings.CutPrefix(topic, base+"/"+ownersLevel+"/")
	if !ok || key == "" || strings.Contains(key, "/") {
		return
	}
	var rec ownerRecord
	if len(payload) > 0 && json.Unmarshal(payload, &rec) != nil {
		return
	}
	p.nbMu.Lock()
	nb := &p.nb
	if nb.records[base] == nil {
		nb.records[base] = map[string][]string{}
	}
	if len(payload) == 0 {
		delete(nb.records[base], key)
	} else {
		nb.records[base][key] = rec.Slugs
	}
	nb.seq++
	nb.recLast[base] = recordMeta{seq: nb.seq, live: !retained}
	p.nbMu.Unlock()
	p.wakeSweep()
}

// onOtherStatus runs on paho's goroutines for another watchglass's
// <base_topic>/status: "online" when it connects, "offline" when it stops
// (its last will if it dies).
func (p *Publisher) onOtherStatus(base string, payload []byte, retained bool) {
	s := string(payload)
	if s != "online" && s != "offline" {
		return
	}
	p.nbMu.Lock()
	p.nb.status[base] = s
	if s == "offline" && !retained {
		p.nb.wentOffline[base] = true
	}
	if s == "online" && !retained {
		p.nb.seq++
		p.nb.cameOnline[base] = p.nb.seq
	}
	p.nbMu.Unlock()
	p.wakeSweep()
}

// neighbours runs on the worker after a sync, a connect and every message
// the subscriptions bring. It follows the owner records and status of
// every other base_topic seen, sends again the configs another client
// emptied for a current watch, or left behind when it stopped, and works
// out the clashes.
func (p *Publisher) neighbours() {
	p.followOthers()
	p.reassert()
	p.takeBack()
	p.findClashes()
}

// followOthers subscribes to the status and owner records of every other
// base_topic seen that this connection doesn't follow yet. The broker
// hands their retained messages over after the subscription is made, in
// no set order, so findClashes leaves a newly followed base_topic alone
// for sweepSettle: until its status has come, a record or config left by
// a watchglass that no longer runs looks like one that does.
func (p *Publisher) followOthers() {
	s, ok := p.c.(subscriber)
	if !ok || !p.followed || !p.c.Connected() {
		return
	}
	p.nbMu.Lock()
	var bases []string
	for base := range p.nb.known {
		if _, done := p.followedBases[base]; !done {
			bases = append(bases, base)
		}
	}
	p.nbMu.Unlock()
	sort.Strings(bases)
	for _, base := range bases {
		p.followedBases[base] = time.Now()
		time.AfterFunc(p.sweepSettle, p.wakeSweep)
		if strings.ContainsAny(base, "+#") {
			continue
		}
		err := s.Subscribe(base+"/status", func(_ string, payload []byte, retained bool) {
			p.onOtherStatus(base, payload, retained)
		})
		if errRecords := s.Subscribe(base+"/"+ownersLevel+"/+", func(topic string, payload []byte, retained bool) {
			p.onOtherRecord(base, topic, payload, retained)
		}); err == nil {
			err = errRecords
		}
		if err != nil && !p.warned[otherKey(base)] {
			p.warned[otherKey(base)] = true
			p.logf("mqtt: can't read the watch list and status of the watchglass on base_topic %q, so this one can't tell when that one stops using a watch name: %v", base, err)
		}
	}
}

// settling says whether base was followed on this connection less than
// sweepSettle ago (or not yet), so its status may still be on the way.
func (p *Publisher) settling(base string) bool {
	at, ok := p.followedBases[base]
	return !ok || time.Since(at) < p.sweepSettle
}

// otherKey is the warned key for another base_topic: a control character
// never appears in an owner record key (ownerKey), so the two never meet.
func otherKey(base string) string { return "\x01" + base }

// takeBack runs after another watchglass said "offline" live: every
// discovery config of a current watch that the broker still holds from
// that one is sent again as this watchglass's own, so the device both
// share shows the readings of the one still running instead of going
// unavailable. When the other one starts again it sends its own.
func (p *Publisher) takeBack() {
	p.nbMu.Lock()
	gone := p.nb.wentOffline
	p.nb.wentOffline = map[string]bool{}
	var topics []string
	for topic, c := range p.nb.copies {
		if gone[c.base] && !c.gone {
			topics = append(topics, topic)
		}
	}
	p.nbMu.Unlock()
	if len(topics) == 0 || !p.c.Connected() {
		return
	}
	sort.Strings(topics)
	claimed := p.claimedSlugs()
	logged := map[string]bool{}
	for _, topic := range topics {
		slug, _ := p.configNode(topic)
		raw := p.lastCfg[slug][topic]
		if !claimed[slug] || len(raw) == 0 {
			continue
		}
		if !logged[slug] {
			logged[slug] = true
			p.logf("mqtt: the other watchglass with a watch named %s went offline; sending this one's Home Assistant device again", p.watchName(slug))
		}
		p.publish(topic, true, raw)
	}
}

// reassert sends again the config of a current watch that another
// watchglass emptied: it deleted or renamed a watch of the same name while
// the broker held its config, and Home Assistant dropped the device both
// share. The config this watchglass sent itself is not emptied here: its
// slug is unclaimed by then, or its entity is no longer one the watch has.
// It waits reassertSettle after the last empty message, so the clears of
// one delete or rename, which come one topic at a time, are answered (and
// logged) together.
func (p *Publisher) reassert() {
	p.nbMu.Lock()
	if len(p.nb.emptied) == 0 {
		p.nbMu.Unlock()
		return
	}
	if due := p.nb.emptiedAt.Add(reassertSettle); time.Now().Before(due) {
		p.nbMu.Unlock()
		if !due.Equal(p.reassertDue) {
			p.reassertDue = due
			time.AfterFunc(time.Until(due), p.wakeSweep)
		}
		return
	}
	emptied := p.nb.emptied
	p.nb.emptied = map[string]string{}
	p.nbMu.Unlock()
	if !p.c.Connected() {
		return
	}
	claimed := p.claimedSlugs()
	topics := make([]string, 0, len(emptied))
	for topic := range emptied {
		topics = append(topics, topic)
	}
	sort.Strings(topics)
	logged := map[string]bool{}
	for _, topic := range topics {
		slug := emptied[topic]
		raw := p.lastCfg[slug][topic]
		if !claimed[slug] || len(raw) == 0 || !p.stillEmpty(topic) {
			continue
		}
		if !logged[slug] {
			logged[slug] = true
			p.logf("mqtt: another client removed the Home Assistant device of %s, which this watchglass still has; sending it again", p.watchName(slug))
		}
		p.publish(topic, true, raw)
	}
}

// stillEmpty says whether the last message on topic was an empty one.
func (p *Publisher) stillEmpty(topic string) bool {
	p.nbMu.Lock()
	defer p.nbMu.Unlock()
	c, ok := p.nb.copies[topic]
	return ok && c.gone
}

// reassertSettle is how long reassert waits after the last empty message.
const reassertSettle = 250 * time.Millisecond

// watchName is the name of the current watch with slug, in quotes, for
// messages.
func (p *Publisher) watchName(slug string) string {
	var names []string
	for name, s := range p.slugs {
		if s == slug {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return `"` + slug + `"`
	}
	sort.Strings(names)
	return fmt.Sprintf("%q", names[0])
}

// clash is one watch name this watchglass shares with another one.
type clash struct{ base, slug string }

// findClashes works out which current watches another watchglass also
// has: its owner record lists the slug, or a config of its own stands on
// the slug's node and nothing newer from it says otherwise. New clashes
// are logged, and ones that went, and Status's warning is rebuilt.
func (p *Publisher) findClashes() {
	claimed := p.claimedSlugs()
	found := map[clash]bool{}
	p.nbMu.Lock()
	nb := &p.nb
	for base, recs := range nb.records {
		// A record from before the other one's latest start is its earlier
		// run's, and may list a watch it has renamed since.
		if base == p.cfg.BaseTopic || nb.cameOnline[base] > nb.recLast[base].seq {
			continue
		}
		for _, slugs := range recs {
			for _, slug := range slugs {
				if claimed[slug] {
					found[clash{base, slug}] = true
				}
			}
		}
	}
	for _, c := range nb.copies {
		if c.gone || !c.wg || c.base == "" || c.base == p.cfg.BaseTopic || !claimed[c.slug] {
			continue
		}
		// The other one's owner record outweighs a copy the broker kept
		// from before, and a record it sent after the copy came.
		if meta, ok := nb.recLast[c.base]; ok && (!c.live || meta.live && meta.seq > c.seq) {
			continue
		}
		found[clash{c.base, c.slug}] = true
	}
	// One that is stopped clashes with nothing until it starts again. A
	// record and configs left by this watchglass's own run under an
	// earlier base_topic are that too: its status says offline for good.
	stopped := map[string]bool{}
	for base, s := range nb.status {
		stopped[base] = s == "offline"
	}
	for c := range found {
		if stopped[c.base] {
			delete(found, c)
		}
	}
	p.nbMu.Unlock()

	// A base_topic whose status may still be on the way keeps what was
	// worked out before for it, and nothing new is said about it yet.
	for c := range found {
		if p.settling(c.base) {
			delete(found, c)
		}
	}
	for c := range p.clashes {
		if p.settling(c.base) && claimed[c.slug] {
			found[c] = true
		}
	}

	for c := range found {
		if !p.clashes[c] {
			p.logf("mqtt: another watchglass (base_topic %q) also has a watch named %s. Home Assistant shows them as one device, with the readings of whichever one started or sent its configs last. Rename the watch on one of them", c.base, p.watchName(c.slug))
		}
	}
	for c := range p.clashes {
		if !found[c] && claimed[c.slug] && !stopped[c.base] {
			p.logf("mqtt: the watchglass on base_topic %q no longer has a watch named %s", c.base, p.watchName(c.slug))
		}
	}
	p.clashes = found
	warning := p.clashWarning(found)
	p.nbMu.Lock()
	p.nb.warning = warning
	p.nbMu.Unlock()
}

// clashWarning is the warning Status shows for the clashes, or "".
func (p *Publisher) clashWarning(found map[clash]bool) string {
	if len(found) == 0 {
		return ""
	}
	bySlug := map[string][]string{}
	for c := range found {
		bySlug[c.slug] = append(bySlug[c.slug], fmt.Sprintf("%q", c.base))
	}
	slugs := make([]string, 0, len(bySlug))
	for slug := range bySlug {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)
	// Names shared with the same watchglass go in one sentence, in slug
	// order.
	var groups []string
	names := map[string][]string{}
	several := map[string]bool{}
	for _, slug := range slugs {
		bases := bySlug[slug]
		sort.Strings(bases)
		key := andList(bases)
		if names[key] == nil {
			groups = append(groups, key)
			several[key] = len(bases) > 1
		}
		names[key] = append(names[key], p.watchName(slug))
	}
	var b strings.Builder
	for _, key := range groups {
		subject := "Another watchglass (base_topic " + key + ") also has"
		if several[key] {
			subject = "Other watchglass (base_topic " + key + ") also have"
		}
		if n := names[key]; len(n) == 1 {
			fmt.Fprintf(&b, "%s a watch named %s. ", subject, n[0])
		} else {
			fmt.Fprintf(&b, "%s watches named %s. ", subject, andList(n))
		}
	}
	switch {
	case len(slugs) > 1:
		b.WriteString("Home Assistant shows each of these names as one device. Rename the watches so that no name is used twice.")
	case len(found) > 1:
		b.WriteString("Home Assistant shows them as one device. Rename the watch on all but one of them.")
	default:
		b.WriteString("Home Assistant shows them as one device. Rename the watch on one of them.")
	}
	return b.String()
}

// andList joins words as "a", "a and b" or "a, b and c".
func andList(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// NameClash is the error Status returns while the broker is connected but
// another watchglass has a watch with the same name as one of this one's:
// the connection is fine, and its text is the warning to show beside it.
type NameClash struct{ Text string }

func (e *NameClash) Error() string { return e.Text }

// clashError is Status's warning, or nil.
func (p *Publisher) clashError() error {
	p.nbMu.Lock()
	defer p.nbMu.Unlock()
	if p.nb.warning == "" {
		return nil
	}
	return &NameClash{Text: p.nb.warning}
}
