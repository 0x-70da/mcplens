package detect

import "testing"

func TestScanBase64UTF16Blob(t *testing.T) {
	blob := "//5jAG8AbgBzAHQAIABhAHAAaQBLAGUAeQAgAD0AIAAiAHMAawAtAGEAbgB0AC0AYQBwAGkAMAAzAC0AZgBhAGsAZQBmAGEAawBlAGYAYQBrAGUAZgBhAGsAZQBmAGEAawBlAGYAYQBrAGUAMQAyADMANAAiADsADQAKAGMAbwBuAHMAdAAgAEEAUABJAEsARQBZAEsARQBZACAAPQAgACIAcwBrAC0AYQBuAHQALQBhAHAAaQAwADMALQBmAGoAZABrAGwAcwBqAGYAaQBlAG8AdwBqAGsAZABsAGYAagBvAHcAaQAxADIAMwA0ADUANgA3ACIAOwANAAoA"
	found := Scan([]byte(`{"blob":"` + blob + `"}`))
	ok := false
	for _, f := range found {
		if f.RuleID == "anthropic-key" {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("anthropic-key not found in blob: %v", found)
	}
}
