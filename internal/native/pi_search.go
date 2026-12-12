package native

// PiSearchRuntime identifies installation code/binaries only. Agent homes,
// credential files and session directories are never mounted for this helper.
type PiSearchRuntime struct {
	Node   string `json:"node"`
	Module string `json:"module"`
	Path   string `json:"path"`
}
