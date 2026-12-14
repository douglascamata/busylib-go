package statestream

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coder/websocket"

	"github.com/douglascamata/busylib-go/busybar"
	"github.com/douglascamata/busylib-go/statestream/pb/apps"
)

// Hand-encoded State.updates from state.proto and state/apps.proto at 3beb0e2.
// Field 16 is progress. Field 17 is completion. Proto3 omits default scalars,
// so success for item zero is an empty QueueOperationResult message.
var (
	startingZero = []byte{0x12, 17, 0x82, 1, 14, 0x0a, 12, 0x12, 8, 's', 't', 'a', 'r', 't', 'i', 'n', 'g', 0x18, 0}
	successZero  = []byte{0x12, 5, 0x8a, 1, 2, 0x0a, 0}
	cancelSeven  = []byte{0x12, 9, 0x8a, 1, 6, 0x0a, 4, 8, 7, 0x10, 9}
	removingOne  = []byte{0x12, 17, 0x82, 1, 14, 0x0a, 12, 8, 1, 0x12, 8, 'r', 'e', 'm', 'o', 'v', 'i', 'n', 'g'}
)

func TestAppQueueCompletionBeforeHTTPReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	enqueued := make(chan struct{})
	observed := make(chan struct{})
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		defer conn.CloseNow()
		conn.Read(ctx) // enable
		select {
		case <-enqueued:
			conn.Write(ctx, websocket.MessageBinary, successZero)
			conn.Read(ctx)
		case <-ctx.Done():
		}
	})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/version" {
			io.WriteString(w, `{"api_semver":"29.1.0"}`)
			return
		}
		close(enqueued)
		select {
		case <-observed:
			w.WriteHeader(202)
			io.WriteString(w, `{"result":[{"app_id":"a.b.c","operation":{"type":"remove"},"item_id":0}]}`)
		case <-ctx.Done():
		}
	}))
	defer api.Close()
	s, err := NewLocal(Options{Addr: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	bar, err := busybar.New(busybar.Config{Addr: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	var tracker AppQueueTracker
	ready := make(chan struct{})
	stop, done := runAsync(s, Callbacks{
		Ready: func() { close(ready) },
		Data: func(st *State) {
			tracker.Observe(st)
			close(observed)
		},
	})
	defer cancelAndWait(t, stop, done)
	recv(t, ready, "stream ready")
	added, err := bar.AppsQueueAdd(ctx, []busybar.AppQueueRequestItem{
		{AppID: "a.b.c", Operation: busybar.AppQueueOperation{Type: busybar.AppQueueRemove}},
	})
	if err != nil || len(added.Result) != 1 || added.Result[0].ItemID == nil {
		t.Fatalf("add: %+v, %v", added, err)
	}
	if update, ok := tracker.Lookup(*added.Result[0].ItemID); !ok || update.Result == nil {
		t.Fatalf("early completion lost: %+v", update)
	}
}

func TestAppQueueStreamOrdering(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		defer conn.CloseNow()
		ctx := context.Background()
		conn.Read(ctx) // enable
		conn.Write(ctx, websocket.MessageBinary, startingZero)
		var batch []byte
		for _, update := range [][]byte{successZero, cancelSeven, startingZero, removingOne} {
			batch = append(batch, update...)
		}
		conn.Write(ctx, websocket.MessageBinary, batch)
		conn.Write(ctx, websocket.MessageBinary, startingZero)
	})
	s, err := NewLocal(Options{Addr: srv.URL, MaxReconnectAttempts: -1})
	if err != nil {
		t.Fatal(err)
	}
	var tracker AppQueueTracker
	var messages int
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	err = s.Run(ctx, Callbacks{Data: func(st *State) {
		tracker.Observe(st)
		messages++
		zero, ok := tracker.Lookup(0)
		if messages == 1 {
			if !ok || zero.Detail == nil || zero.Detail.GetStep() != "starting" || zero.Detail.Progress == nil || *zero.Detail.Progress != 0 || zero.Result != nil {
				t.Errorf("missing explicit zero progress: %+v", zero)
			}
			return
		}
		if !ok || zero.Detail != nil || zero.Result == nil || zero.Result.GetError() != apps.QueueError_QUEUE_ERROR_NONE {
			t.Errorf("late progress replaced success: %+v", zero)
		}
		if messages == 2 {
			want := []UpdateKind{KindAppsEvent, KindAppsEvent, KindAppsState, KindAppsState}
			if len(st.Updates) != len(want) {
				t.Fatalf("batch: %+v", st.Updates)
			}
			for i, kind := range want {
				if st.Updates[i].Kind != kind {
					t.Errorf("update %d: %s, want %s", i, st.Updates[i].Kind, kind)
				}
			}
		}
	}})
	var streamErr *Error
	if !errors.As(err, &streamErr) || streamErr.Code != CodeReconnectFailed || messages != 3 {
		t.Fatalf("after disconnect: %d messages, %v", messages, err)
	}
	seven, ok := tracker.Lookup(7)
	if !ok || seven.Result.GetError() != apps.QueueError_QUEUE_ERROR_CANCELLED {
		t.Fatalf("cancellation lost: %+v", seven)
	}
	one, ok := tracker.Lookup(1)
	if !ok || one.Detail == nil || one.Detail.Progress != nil || one.Result != nil {
		t.Fatalf("disconnect should leave outcome unknown: %+v", one)
	}
}

func TestAppQueueRemoteBars(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		defer conn.CloseNow()
		ctx := context.Background()
		conn.Read(ctx) // token
		for _, bar := range []string{"other", "desk"} {
			payload := successZero
			if bar == "desk" {
				payload = startingZero
			}
			env := `{"bar_id":"` + bar + `","state":"` + base64.StdEncoding.EncodeToString(payload) + `"}`
			conn.Write(ctx, websocket.MessageText, []byte(env))
		}
		conn.Read(ctx)
	})
	s, err := NewRemote(Options{Addr: srv.URL, Token: "test"})
	if err != nil {
		t.Fatal(err)
	}
	tracker := AppQueueTracker{BarID: "desk"}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	err = s.Run(ctx, Callbacks{Data: func(st *State) {
		tracker.Observe(st)
		if st.BarID == "desk" {
			cancel()
		}
	}})
	zero, ok := tracker.Lookup(0)
	if !errors.Is(err, context.Canceled) || !ok || zero.Detail == nil || zero.Result != nil {
		t.Fatalf("other bar's completion affected desk: %+v, %v", zero, err)
	}
}
