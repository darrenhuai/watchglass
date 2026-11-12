package state

// SetSlow records a watch's slow-poll warning, as the runner words it
// ("polls take 3.4 s, longer than the 2 s interval; ..."); "" clears it.
func (r *Registry) SetSlow(watch, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if msg == "" {
		delete(r.slow, watch)
		return
	}
	r.slow[watch] = msg
}

// Slow returns a watch's slow-poll warning, "" when its polls fit its
// interval (or it isn't running).
func (r *Registry) Slow(watch string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.slow[watch]
}
