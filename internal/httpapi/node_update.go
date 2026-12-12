package httpapi

import (
	"context"
	"sync"
	"time"

	"relay/internal/execnode"
	"relay/internal/localconfig"
)

// nodeUpdate is one node's component update as the page sees it. Moving the
// program takes longer than a web request is allowed to (the gateway in front
// gives up after about 100 seconds), so the update runs in the background and
// the page asks how it is going.
type nodeUpdate struct {
	State   string    `json:"state"` // running, done, failed
	Step    string    `json:"step,omitempty"`
	Error   string    `json:"error,omitempty"`
	Started time.Time `json:"startedAt"`
	Ended   time.Time `json:"endedAt,omitempty"`
}

type nodeUpdates struct {
	mu   sync.Mutex
	jobs map[string]*nodeUpdate
}

func (u *nodeUpdates) get(id string) (nodeUpdate, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if job := u.jobs[id]; job != nil {
		return *job, true
	}
	return nodeUpdate{}, false
}

// start begins an update unless one is already running for this node, and
// reports whether it did.
func (u *nodeUpdates) start(node localconfig.Node, artifacts, origin string) (nodeUpdate, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.jobs == nil {
		u.jobs = map[string]*nodeUpdate{}
	}
	if job := u.jobs[node.ID]; job != nil && job.State == "running" {
		return *job, false
	}
	job := &nodeUpdate{State: "running", Step: "正在连接节点", Started: time.Now().UTC()}
	u.jobs[node.ID] = job
	go func() {
		_, err := (execnode.Client{Node: node}).UpdateComponent(context.Background(), artifacts, origin, func(step string) {
			u.mu.Lock()
			job.Step = step
			u.mu.Unlock()
		})
		u.mu.Lock()
		defer u.mu.Unlock()
		job.Ended, job.Step = time.Now().UTC(), ""
		if err != nil {
			job.State, job.Error = "failed", err.Error()
			return
		}
		job.State = "done"
	}()
	return *job, true
}
