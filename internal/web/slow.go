package web

// slowText is the watch's slow-poll warning (runner slow.go) as the Live
// panel shows it, or "" when its polls fit the interval or it isn't
// polling at all.
func (s *Server) slowText(name string, st watchStatus) string {
	if st.State == "stopped" {
		return ""
	}
	if msg := s.reg.Slow(name); msg != "" {
		return upperFirst(msg) + "."
	}
	return ""
}
