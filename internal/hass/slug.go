package hass

import (
	"fmt"
	"hash/fnv"
	"strings"
)

// Slug turns a free-form watch name into an MQTT/discovery-safe identifier:
// lowercase, with runs of anything outside [a-z0-9_-] collapsed to one '-'.
// A name with none of those (Счётчик, 电表) gets "watch-" and eight hex
// digits of a hash of the name instead, so it still reaches Home
// Assistant. Every name that had a slug keeps it: the device and entity
// IDs come from it.
func Slug(name string) string {
	if s := asciiSlug(name); s != "" {
		return s
	}
	if strings.TrimSpace(name) == "" {
		return ""
	}
	h := fnv.New32a()
	h.Write([]byte(name))
	return fmt.Sprintf("watch-%08x", h.Sum32())
}

func asciiSlug(name string) string {
	var b strings.Builder
	lastDash := true // suppress leading dashes
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// SlugClash is a watch Home Assistant doesn't get because a watch before
// it in the list has the same slug: Sync keeps the first and leaves out
// the rest.
type SlugClash struct {
	Name  string // the watch left out
	Owner string // the earlier watch that has the slug
	Slug  string
}

// SlugClashes lists, in order, the watches Sync leaves out of Home
// Assistant because an earlier watch has their slug.
func SlugClashes(names []string) []SlugClash {
	var out []SlugClash
	taken := map[string]string{}
	for _, name := range names {
		slug := Slug(name)
		if slug == "" {
			continue
		}
		if owner, ok := taken[slug]; ok {
			out = append(out, SlugClash{Name: name, Owner: owner, Slug: slug})
			continue
		}
		taken[slug] = name
	}
	return out
}
