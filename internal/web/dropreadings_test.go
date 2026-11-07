package web

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

// Deleting a watch drops its readings, as the delete dialog says: a new
// watch created under the same name starts with an empty history.csv.
// The rows used to stay, and the new watch exported every one of them.
// Another watch's rows are untouched.
func TestDeleteThenRecreateStartsAnEmptyHistory(t *testing.T) {
	s, store := newMeterServer(t)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if err := store.Record("meter", base.Add(time.Duration(i)*time.Minute), "OLD", false); err != nil {
			t.Fatal(err)
		}
		if err := store.Record("other", base.Add(time.Duration(i)*time.Minute), "KEEP", false); err != nil {
			t.Fatal(err)
		}
	}
	resp, body := postForm(t, s.Handler(), "/watch/meter/delete", url.Values{})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete status = %d: %s", resp.StatusCode, body)
	}
	if rows, err := store.LastN("meter", 10); err != nil || len(rows) != 0 {
		t.Errorf("after the delete the readings are still there: %d rows, %v", len(rows), err)
	}
	if rows, err := store.LastN("other", 10); err != nil || len(rows) != 5 {
		t.Errorf("another watch's readings went with it: %d rows, %v", len(rows), err)
	}
	resp, body = postForm(t, s.Handler(), "/watch/new", url.Values{"name": {"meter"}, "source": {"http://cam2.invalid/snap.jpg"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create status = %d: %s", resp.StatusCode, body)
	}
	s.sup.Stop("meter") // no new readings while we look
	_, body = get(t, s.Handler(), "/watch/meter/history.csv")
	recs := readCSV(t, body)
	if len(recs) != 1 {
		t.Fatalf("the new watch's history.csv has %d rows besides the header, want none:\n%s", len(recs)-1, body)
	}
}

// A watch removed or renamed by hand in config.yaml keeps its rows, but a
// watch created in the web UI under that name doesn't inherit them: the
// create drops what an older namesake left before the new watch starts.
func TestCreateDropsAnOldNamesakesReadings(t *testing.T) {
	s, store := newMeterServer(t)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := store.Record("ghost", base.Add(time.Duration(i)*time.Minute), "OLD", false); err != nil {
			t.Fatal(err)
		}
	}
	resp, body := postForm(t, s.Handler(), "/watch/new", url.Values{"name": {"ghost"}, "source": {"http://cam2.invalid/snap.jpg"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create status = %d: %s", resp.StatusCode, body)
	}
	s.sup.Stop("ghost")
	rows, err := store.LastN("ghost", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Reading == "OLD" {
			t.Fatalf("the old namesake's readings are under the new watch: %+v", rows)
		}
	}
}
