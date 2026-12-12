// Package keylock serializes operations on one resource without blocking others.
package keylock

import "sync"

type entry struct {
	mu   sync.Mutex
	refs int
}
type Map struct {
	mu      sync.Mutex
	entries map[string]*entry
}

func (m *Map) Lock(key string) func() {
	m.mu.Lock()
	if m.entries == nil {
		m.entries = map[string]*entry{}
	}
	e := m.entries[key]
	if e == nil {
		e = &entry{}
		m.entries[key] = e
	}
	e.refs++
	m.mu.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		m.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(m.entries, key)
		}
		m.mu.Unlock()
	}
}
