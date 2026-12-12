package engine

import (
	"bytes"
	"encoding/json"
	"relay/internal/model"
	"relay/internal/store"
	"strconv"
)

// The aggregate ID and expected version identify the original mutation. A
// retry cannot change payload/actor or replay a snapshot across revoked access.
// Callers check current visibility before looking up this internal receipt.
func (e *Engine) productMutationLocked(actor model.Actor, resource string, version int, input any, result any) (bool, error) {
	var prior model.ProductMutationReceipt
	found, err := e.recordLocked("product_mutation_receipts", recordID(resource, strconv.Itoa(version)), &prior)
	if err != nil {
		return true, err
	}
	if !found {
		return false, nil
	}
	if prior.ActorID != actor.ID || !bytes.Equal(prior.Input, mustJSON(input)) {
		return true, ErrConflict
	}
	return true, json.Unmarshal(prior.Result, result)
}

func (e *Engine) recordProductMutationLocked(actor model.Actor, resource string, version int, input, result any) {
	receipt := model.ProductMutationReceipt{Resource: resource, Version: version, ActorID: actor.ID, Input: mustJSON(input), Result: mustJSON(result)}
	e.stageRecord(store.Record{Collection: "product_mutation_receipts", Key: recordID(resource, strconv.Itoa(version)), Scope: resource, Sequence: version, Actor: actor.ID, Body: mustJSON(receipt)})
}
