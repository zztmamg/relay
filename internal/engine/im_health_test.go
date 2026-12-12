package engine

import (
	"relay/internal/model"
	"testing"
)

func TestIMHealthChangesNotifyClientsWithoutTaskMutation(t *testing.T) {
	e := &Engine{subs: map[int]chan int64{}, data: model.Data{Revision: 7}}
	ch, unsubscribe := e.Subscribe()
	defer unsubscribe()
	status := model.IMHealth{Configured: true, Started: true, Connected: true}
	e.SetIMStatus(status)
	select {
	case revision := <-ch:
		if revision != 7 {
			t.Fatal("health mutated task revision")
		}
	default:
		t.Fatal("health change did not notify UI")
	}
	e.SetIMStatus(status)
	select {
	case <-ch:
		t.Fatal("unchanged health caused redundant refresh")
	default:
	}
	status.LastReplyAt = "2026-09-28T00:00:00Z"
	e.SetIMStatus(status)
	select {
	case <-ch:
	default:
		t.Fatal("reply verification did not notify UI")
	}
}
