package native

import (
	"bytes"
	"encoding/json"
)

// JSON null survives RawMessage transport as four nonempty bytes. It is not a
// schema and must never become a structured-output instruction.
func hasOutputSchema(raw json.RawMessage) bool {
	value := bytes.TrimSpace(raw)
	return len(value) != 0 && !bytes.Equal(value, []byte("null"))
}
