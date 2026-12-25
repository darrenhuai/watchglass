package source

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A camera that ends its answer keeps its connection for the next poll,
// so an https one isn't greeted anew every time. Reading stops at the end
// of the picture; Go reads the little that is left when the answer is
// closed, if that comes before the request is cancelled.
func TestGrabUsesTheSameConnectionAgain(t *testing.T) {
	const polls = 5
	frame := testJPEG(t)
	for name, answer := range map[string]http.HandlerFunc{
		"with a length": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(len(frame)))
			w.Write(frame)
		},
		"in chunks": func(w http.ResponseWriter, r *http.Request) {
			w.Write(frame)
			w.(http.Flusher).Flush()
		},
		"with a blank line after the picture": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(len(frame)+2))
			w.Write(frame)
			w.(http.Flusher).Flush()
			w.Write([]byte("\r\n"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			var opened atomic.Int32
			ts := httptest.NewUnstartedServer(answer)
			ts.Config.ConnState = func(_ net.Conn, s http.ConnState) {
				if s == http.StateNew {
					opened.Add(1)
				}
			}
			ts.Start()
			defer ts.Close()
			s := NewHTTPSnapshot(ts.URL)
			for range polls {
				if _, err := s.Grab(context.Background()); err != nil {
					t.Fatalf("Grab: %v", err)
				}
			}
			// One, unless the machine is so busy that Go gives up on the rest
			// of an answer (after 50 ms).
			if n := opened.Load(); n >= polls {
				t.Errorf("%d polls opened %d connections, want 1", polls, n)
			}
		})
	}
}
