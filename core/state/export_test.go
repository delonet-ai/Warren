package state

// ObserveWritesForNativeTest is linked only into the test executable. Native
// power tests use the actual Coordinator/backend without a production fault API.
func ObserveWritesForNativeTest(s *Store, observe func(string, Record) error) {
	s.writeStep = observe
}
