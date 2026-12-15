package httpapi

// SetDraining switches the answer 503 UNAVAILABLE on or off, as the start of a stop does.
func (s *Server) SetDraining(on bool) { s.draining.Store(on) }
