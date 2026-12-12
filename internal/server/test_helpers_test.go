package server_test

import (
	"testing"
	"time"
)

const (
	testConditionTimeout  = 20 * time.Second
	testConditionInterval = 50 * time.Millisecond
)

// waitForTestCondition polls observable test state instead of assuming that an
// asynchronous operation completes within a short fixed delay.
func waitForTestCondition(t *testing.T, description string, condition func() (bool, string)) {
	t.Helper()

	deadline := time.Now().Add(testConditionTimeout)
	lastState := "not checked"
	for {
		if ready, state := condition(); ready {
			return
		} else {
			lastState = state
		}

		if time.Until(deadline) <= 0 {
			t.Fatalf("timed out waiting for %s after %s; last state: %s", description, testConditionTimeout, lastState)
		}
		time.Sleep(testConditionInterval)
	}
}
