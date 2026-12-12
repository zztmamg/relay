package engine

import "testing"

// Must stay identical to the runtime's key('relay', project, inputId); the
// expected value was produced by that function in Node.
func TestTriggerKeyMatchesRuntime(t *testing.T) {
	if got := triggerKey("p-1", "draft-input-ab12"); got != "dcd28dd6bd14cfef7799caabc0371e73" {
		t.Fatal(got)
	}
}
