package native

import "strings"

// CapabilityMode describes where a control is implemented.  The values are
// intentionally the same vocabulary used by the runtime specification so a
// caller can persist the result without knowing which adapter produced it.
type CapabilityMode string

const (
	CapabilityNative        CapabilityMode = "native"
	CapabilityPlatformQueue CapabilityMode = "platform_queue"
	CapabilityBridge        CapabilityMode = "bridge"
	CapabilityUnsupported   CapabilityMode = "unsupported"
)

// Capability records both the advertised control and the evidence behind it.
// A capability whose version is unknown is never marked as verified, even if
// the adapter has a code path for it.
type Capability struct {
	Mode            CapabilityMode `json:"mode"`
	Support         CapabilityMode `json:"support"`
	WrapperExposed  bool           `json:"wrapper_exposed"`
	Verified        bool           `json:"verified"`
	VerifiedVersion string         `json:"verified_version,omitempty"`
	Source          string         `json:"source,omitempty"`
}

// CapabilityReport is returned by the optional capability query on a native
// runtime.  It does not change Runner, so existing callers can continue to
// depend on the small common interface.
type CapabilityReport struct {
	Runtime           string                `json:"runtime"`
	Version           string                `json:"version"`
	RuntimeProfile    string                `json:"runtime_profile"`
	Available         bool                  `json:"available"`
	Runnable          bool                  `json:"runnable"`
	UnavailableReason string                `json:"unavailable_reason,omitempty"`
	Verified          bool                  `json:"verified"`
	Error             string                `json:"error,omitempty"`
	Features          map[string]Capability `json:"features"`
}

// RuntimeCapabilities is an alias kept for callers that use the terminology
// from the runtime specification.
type RuntimeCapabilities = CapabilityReport

// CapabilityQuerier is optional; Runner remains source-compatible with older
// integrations that only need Run, Steer, Interrupt and Active.
type CapabilityQuerier interface {
	Capabilities() CapabilityReport
}

func (c CapabilityReport) Capability(name string) (Capability, bool) {
	item, ok := c.Features[strings.TrimSpace(name)]
	return item, ok
}
