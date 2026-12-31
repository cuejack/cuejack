package devrelay

// InFlight is the number of requests that hold a slot of ingress id.
func (s *Server) InFlight(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.ingress[id]; m != nil {
		return len(m.pending)
	}
	return 0
}
