package engine

// check panics if cond is false; it guards internal invariants.
func check(cond bool) {
	if !cond {
		panic("assertion failure")
	}
}
