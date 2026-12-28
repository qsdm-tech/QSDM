package enrollment

// OwnsActiveEnrollment reports whether owner holds at least one active (not revoked) enrollment record. The
// producer's PULSE join policy uses it: a pool member must be an enrolled miner (chain.SetPulseAdmissionEnrollment).
// O(records), like OwesDeferredBond; it reads only.
func (s *InMemoryState) OwnsActiveEnrollment(owner string) bool {
	if s == nil || owner == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range s.byNodeID {
		if rec != nil && rec.Active() && rec.Owner == owner {
			return true
		}
	}
	return false
}
