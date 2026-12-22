package gateway

// setOutcomeForTest puts an action in any state. Only tests may do this; the state machine
// in Transition does not allow it.
func (s *ActionStore) setOutcomeForTest(id, outcome string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.actions {
		if s.actions[i].ID == id {
			s.actions[i].Outcome = outcome
			s.actions[i].OverrideBy = ""
		}
	}
}
