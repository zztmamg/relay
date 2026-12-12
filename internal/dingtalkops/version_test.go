package dingtalkops

import "testing"

func TestSupportedVersionAcceptsTheVerifiedOneAndLater(t *testing.T) {
	for out, want := range map[string]bool{
		"dws version v1.0.59":  true,
		"dws version 1.0.59\n": true,
		"dws version v1.0.60":  true,
		"dws version v1.1.0":   true,
		"dws version v2.0.0":   true,
		"dws version v1.0.58":  false,
		"dws version v0.9.99":  false,
		"dws version v1.0.590": true,
		"dws version":          false,
		"":                     false,
	} {
		if got := supportedVersion([]byte(out)); got != want {
			t.Errorf("%q: got %v, want %v", out, got, want)
		}
	}
}
