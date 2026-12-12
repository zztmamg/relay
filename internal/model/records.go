package model

import "encoding/json"

// StoredRecord is a platform persistence change staged with the same revision
// as its product event. It is never returned as part of a product response.
type StoredRecord struct {
	Collection  string
	Key         string
	Scope       string
	Actor       string
	Sequence    int
	Order       int
	Body        json.RawMessage
	Delete      bool
	DeleteScope bool
}
