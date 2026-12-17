package httpapi

import "time"

// SetDraining switches the answer 503 UNAVAILABLE on or off, as the start of a stop does.
func (s *Server) SetDraining(on bool) { s.draining.Store(on) }

// SetPingEvery changes how often events connections are pinged and their tokens checked.
func (s *Server) SetPingEvery(d time.Duration) { s.pingEvery.Store(int64(d)) }
