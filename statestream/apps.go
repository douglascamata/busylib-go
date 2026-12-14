package statestream

import (
	"sync"

	"github.com/douglascamata/busylib-go/statestream/pb/apps"
)

// AppQueueUpdate holds the latest progress or the final result of one
// operation. Treat the protobuf messages as read-only.
type AppQueueUpdate struct {
	Detail *apps.QueueOperationDetail
	Result *apps.QueueOperationResult
}

// AppQueueTracker records updates for one bar during a batch of operations.
// Set BarID for remote streams. Leave it empty for a local stream.
// Start a new tracker for each batch: it retains all observed IDs, including
// events received before the HTTP reply. IDs can repeat after a device reset
// or counter wrap. A lost connection can leave an outcome unknown.
type AppQueueTracker struct {
	BarID string

	mu    sync.Mutex
	items map[uint32]AppQueueUpdate
}

// Observe can be used as Callbacks.Data. Completion is final, even if a
// delayed progress update arrives later in the same message or another one.
func (t *AppQueueTracker) Observe(s *State) {
	if s.BarID != t.BarID {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.items == nil {
		t.items = make(map[uint32]AppQueueUpdate)
	}
	for _, u := range s.Updates {
		if detail := u.GetAppsState().GetQueueOperationDetail(); detail != nil {
			id := detail.GetItemId()
			if t.items[id].Result == nil {
				t.items[id] = AppQueueUpdate{Detail: detail}
			}
		}
		if result := u.GetAppsEvent().GetQueueOperationResult(); result != nil {
			id := result.GetItemId()
			if t.items[id].Result == nil {
				t.items[id] = AppQueueUpdate{Result: result}
			}
		}
	}
}

// Lookup returns the last update for itemID and whether one was received.
// It is safe to call while Observe is running.
func (t *AppQueueTracker) Lookup(itemID uint32) (AppQueueUpdate, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	update, ok := t.items[itemID]
	return update, ok
}
