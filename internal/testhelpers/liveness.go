package testhelpers

import "time"

// LivenessTimeout bounds a wait for something that must eventually happen
// (a stop, a launch, an exit). It is not a latency requirement: a test
// that asserts a latency keeps its own budget. A loaded CI runner was observed
// to take 4–6× longer than an idle one, so the bound is generous; a hang
// still fails.
const LivenessTimeout = 60 * time.Second
