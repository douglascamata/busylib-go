package statestream

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"github.com/douglascamata/busylib-go/statestream/pb"
)

const testTimeout = 3 * time.Second

type wsServer struct {
	*httptest.Server
	accepts atomic.Int32
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// newWSServer runs handler for every accepted WebSocket connection.
func newWSServer(t *testing.T, handler func(conn *websocket.Conn, n int32)) *wsServer {
	t.Helper()
	s := &wsServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		handler(conn, s.accepts.Add(1))
	}))
	t.Cleanup(s.Close)
	return s
}

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(testTimeout):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func inputState(t *testing.T) []byte {
	t.Helper()
	b, err := proto.Marshal(&pb.State{Timestamp: 7, Updates: []*pb.StateUpdate{
		{State: &pb.StateUpdate_Input{Input: &pb.InputEvent{Event: &pb.InputEvent_ButtonEvent{ButtonEvent: &pb.ButtonEvent{Button: pb.Button_BACK}}}}},
		{State: &pb.StateUpdate_Frame{Frame: &pb.Frame{Width: 72, Height: 16, Encoding: pb.Encoding_RUN_LENGTH, PixelFormat: pb.PixelFormat_RGB888, Data: append(append([]byte{0x81, 1, 2, 3}, bytes.Repeat([]byte{127, 9, 9, 9}, 9)...), 8, 9, 9, 9)}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func inputStateAt(t *testing.T, timestamp uint64) []byte {
	t.Helper()
	var state pb.State
	if err := proto.Unmarshal(inputState(t), &state); err != nil {
		t.Fatal(err)
	}
	state.Timestamp = timestamp
	b, err := proto.Marshal(&state)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func waitStatus(t *testing.T, s *Stream, ok func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		if st := s.Status(); ok(st) {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("status never matched: %+v", s.Status())
	panic("unreachable")
}

func runAsync(s *Stream, cb Callbacks) (context.CancelFunc, <-chan error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, cb) }()
	return cancel, done
}

func cancelAndWait(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	if err := recv(t, done, "Run to stop"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v", err)
	}
}

func TestStreamPathPrefix(t *testing.T) {
	local, err := NewLocal(Options{Addr: "https://bar.local/custom?channel=1"})
	if err != nil || local.URL() != "wss://bar.local/custom?channel=1" {
		t.Fatal("explicit local endpoint changed")
	}
	remote, err := NewRemote(Options{Addr: "https://cloud.example/custom", UsePathPrefix: true})
	if err != nil || remote.URL() != "wss://cloud.example/custom" {
		t.Fatal("remote endpoint changed")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/bars/a%2Fb/api/status/ws" || r.URL.RawQuery != "x-api-token=aB12" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected WebSocket handshake")
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		conn.Read(r.Context())
		conn.Read(r.Context())
	}))
	defer server.Close()
	addr := strings.Replace(server.URL, "://", "://user:pass@", 1) + "/bars/a%2Fb///?token=ignored#fragment"
	s, err := NewLocal(Options{Addr: addr, UsePathPrefix: true, HTTPAccessPassword: "aB12"})
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	cancel, done := runAsync(s, Callbacks{Ready: func() { close(ready) }})
	defer cancelAndWait(t, cancel, done)
	recv(t, ready, "prefixed WebSocket handshake")
}

func TestLocalDialErrorOmitsKey(t *testing.T) {
	cause := errors.New("dial failed")
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, cause
	})}
	s, err := NewLocal(Options{HTTPClient: client, HTTPAccessPassword: "Test1234"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Run(t.Context(), Callbacks{})
	if !errors.Is(err, cause) || strings.Contains(err.Error(), "Test1234") {
		t.Fatal("expected a dial error without the access key")
	}
}

func TestLocalDialDoesNotForwardKeyOnRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status/ws" {
			t.Error("followed a redirect with a local access key")
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer server.Close()
	s, err := NewLocal(Options{Addr: server.URL, HTTPAccessPassword: "Test1234"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Run(t.Context(), Callbacks{}); err == nil || strings.Contains(err.Error(), "Test1234") {
		t.Fatal("expected a handshake error without the access key")
	}
}

func TestLocalStreamDeliversDecodedUpdatesAndStopsCleanly(t *testing.T) {
	handshake := make(chan string, 1)
	closed := make(chan websocket.StatusCode, 1)
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		ctx := context.Background()
		_, msg, err := conn.Read(ctx)
		if err != nil {
			return
		}
		handshake <- string(msg)
		conn.Write(ctx, websocket.MessageBinary, inputState(t))
		_, _, err = conn.Read(ctx)
		closed <- websocket.CloseStatus(err)
	})
	s, err := NewLocal(Options{Addr: srv.URL, HTTPAccessPassword: "1234"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "ws" + srv.URL[len("http"):] + "/api/status/ws?x-api-token=1234"; s.URL() != want {
		t.Fatalf("url %q want %q", s.URL(), want)
	}

	data := make(chan *State, 4)
	raw := make(chan []byte, 4)
	cancel, done := runAsync(s, Callbacks{
		Data:    func(st *State) { data <- st },
		RawData: func(b []byte) { raw <- b },
		Error:   func(e *Error) { t.Errorf("unexpected error %v", e) },
	})
	if got := recv(t, handshake, "handshake"); got != `{"enable":true}` {
		t.Fatalf("handshake %q", got)
	}
	st := recv(t, data, "state")
	if st.Timestamp != 7 || len(st.Updates) != 2 || st.Updates[0].Kind != KindInput || st.Updates[1].Kind != KindFrame {
		t.Fatalf("state %+v", st)
	}
	if st.Updates[0].GetInput().GetButtonEvent().GetButton() != pb.Button_BACK {
		t.Fatalf("button %v", st.Updates[0].GetInput())
	}
	if f := st.Updates[1].Frame; f == nil || f.RGBA[0] != 3 || f.RGBA[4] != 9 || len(f.RGBA) != 72*16*4 {
		t.Fatalf("frame %+v", st.Updates[1].Frame)
	}
	if len(recv(t, raw, "raw")) == 0 {
		t.Fatal("raw callback got empty message")
	}
	if got := s.Status(); got.Main != Running || got.Connection != Connected || got.Auth != Authenticated || got.Data != DataActive {
		t.Fatalf("status %+v", got)
	}

	cancelAndWait(t, cancel, done)
	if code := recv(t, closed, "server close"); code != websocket.StatusNormalClosure {
		t.Fatalf("server saw close code %d", code)
	}
	if got := s.Status(); got.Main != Stopped || got.Connection != Disconnected || got.Data != DataNone {
		t.Fatalf("status after stop %+v", got)
	}
}

func TestMalformedFrameReportsErrorAndStreamContinues(t *testing.T) {
	valid := inputState(t)
	var state pb.State
	if err := proto.Unmarshal(valid, &state); err != nil {
		t.Fatal(err)
	}
	state.Updates[1].GetFrame().Width = ^uint32(0)
	malformed, err := proto.Marshal(&state)
	if err != nil {
		t.Fatal(err)
	}
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		ctx := context.Background()
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
		conn.Write(ctx, websocket.MessageBinary, malformed)
		conn.Write(ctx, websocket.MessageBinary, valid)
		conn.Read(ctx)
	})
	s, err := NewLocal(Options{Addr: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	failures := make(chan *Error, 2)
	states := make(chan *State, 2)
	cancel, done := runAsync(s, Callbacks{Error: func(e *Error) { failures <- e }, Data: func(st *State) { states <- st }})
	defer cancelAndWait(t, cancel, done)
	if e := recv(t, failures, "frame error"); e.Code != CodeFrameProcessError || e.Unwrap() == nil {
		t.Fatalf("unexpected error %+v", e)
	}
	first := recv(t, states, "state with malformed frame")
	if first.Updates[0].GetInput() == nil || first.Updates[1].Frame != nil {
		t.Fatal("malformed frame affected another update or was delivered as an image")
	}
	next := recv(t, states, "next valid state")
	if next.Updates[1].Frame == nil || len(next.Updates[1].Frame.RGBA) != 72*16*4 {
		t.Fatal("stream did not deliver the next valid frame")
	}
}

func TestRunRejectsWhileRunning(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) { conn.Read(context.Background()); conn.Read(context.Background()) })
	s, _ := NewLocal(Options{Addr: srv.URL})
	cancel, done := runAsync(s, Callbacks{})
	waitStatus(t, s, func(st Status) bool { return st.Main == Running })
	defer cancelAndWait(t, cancel, done)
	var e *Error
	if err := s.Run(context.Background(), Callbacks{}); !errors.As(err, &e) || e.Code != CodeStreamAlreadyStarted {
		t.Fatalf("got %v", err)
	}
}

func TestRunFailsWhenUnreachable(t *testing.T) {
	s, _ := NewLocal(Options{Addr: "127.0.0.1:1", ConnectTimeout: time.Second})
	errs := make(chan *Error, 1)
	err := s.Run(context.Background(), Callbacks{Error: func(e *Error) { errs <- e }})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeConnectionFailed {
		t.Fatalf("got %v", err)
	}
	if recv(t, errs, "error callback").Code != CodeConnectionFailed {
		t.Fatal("error callback code")
	}
	if st := s.Status(); st.Main != Failed || st.MainError != e {
		t.Fatalf("status %+v", st)
	}
}

func TestRunTimesOutWhenRemoteNeverAuthenticates(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) { conn.Read(context.Background()); conn.Read(context.Background()) })
	s, _ := NewRemote(Options{Addr: srv.URL, Token: "t", ConnectTimeout: 100 * time.Millisecond})
	err := s.Run(context.Background(), Callbacks{})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeConnectionTimeout {
		t.Fatalf("got %v", err)
	}
	if s.Status().Main != Failed {
		t.Fatalf("status %+v", s.Status())
	}
}

func TestCancelStopsDial(t *testing.T) {
	dialing := make(chan struct{})
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		close(dialing)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	s, _ := NewLocal(Options{Addr: "ws://example.invalid", HTTPClient: client})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, Callbacks{}) }()
	recv(t, dialing, "dial to start")
	cancel()
	if err := recv(t, done, "Run to return"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v", err)
	}
}

func TestReconnectsAfterAbnormalClose(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, n int32) {
		ctx := context.Background()
		conn.Read(ctx)
		if n == 1 {
			conn.Close(websocket.StatusInternalError, "boom")
			return
		}
		conn.Write(ctx, websocket.MessageBinary, inputState(t))
		conn.Read(ctx)
	})
	s, _ := NewLocal(Options{Addr: srv.URL, ReconnectDelay: 10 * time.Millisecond})
	data := make(chan *State, 1)
	statuses := make(chan Status, 64)
	cancel, done := runAsync(s, Callbacks{Data: func(st *State) { data <- st }, Status: func(st Status) { statuses <- st }})
	defer cancelAndWait(t, cancel, done)
	recv(t, data, "data from second connection")
	if srv.accepts.Load() != 2 {
		t.Fatalf("accepts %d", srv.accepts.Load())
	}
	sawReconnecting := false
	for len(statuses) > 0 {
		if st := <-statuses; st.Connection == Reconnecting && st.ConnectionAttempts == 1 {
			sawReconnecting = true
		}
	}
	if !sawReconnecting {
		t.Fatal("never reported RECONNECTING with attempt 1")
	}
	if st := s.Status(); st.Main != Running || st.Connection != Connected || st.ConnectionAttempts != 0 {
		t.Fatalf("status %+v", st)
	}
}

func TestGivesUpAfterMaxReconnectAttempts(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		conn.Read(context.Background())
		conn.Close(websocket.StatusInternalError, "boom")
	})
	s, _ := NewLocal(Options{Addr: srv.URL, ReconnectDelay: 200 * time.Millisecond, MaxReconnectAttempts: 2})
	errs := make(chan *Error, 8)
	_, done := runAsync(s, Callbacks{Error: func(e *Error) { errs <- e }})
	// Once the client is waiting to reconnect, take the server away so every
	// further dial fails and the attempt budget runs out.
	waitStatus(t, s, func(st Status) bool { return st.Connection == Reconnecting && st.ConnectionAttempts == 1 })
	srv.Close()
	var codes []ErrorCode
	for {
		e := recv(t, errs, "reconnect failed")
		codes = append(codes, e.Code)
		if e.Code == CodeReconnectFailed {
			break
		}
	}
	want := []ErrorCode{CodeConnectionFailed, CodeConnectionFailed, CodeReconnectFailed}
	if len(codes) != len(want) {
		t.Fatalf("errors %v want %v", codes, want)
	}
	for i := range want {
		if codes[i] != want[i] {
			t.Fatalf("errors %v want %v", codes, want)
		}
	}
	var runErr *Error
	if err := recv(t, done, "Run to fail"); !errors.As(err, &runErr) || runErr.Code != CodeReconnectFailed {
		t.Fatalf("Run returned %v", err)
	}
	waitStatus(t, s, func(st Status) bool { return st.Main == Failed && st.Connection == Disconnected })
	if srv.accepts.Load() != 1 {
		t.Fatalf("accepts %d", srv.accepts.Load())
	}
}

func TestNegativeMaxReconnectAttemptsFailsOnFirstDrop(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		conn.Read(context.Background())
		conn.Close(websocket.StatusInternalError, "boom")
	})
	s, _ := NewLocal(Options{Addr: srv.URL, ReconnectDelay: 10 * time.Millisecond, MaxReconnectAttempts: -1})
	if s.opts.MaxReconnectAttempts != 0 {
		t.Fatalf("MaxReconnectAttempts %d, want a negative value normalized to 0", s.opts.MaxReconnectAttempts)
	}
	errs := make(chan *Error, 8)
	_, done := runAsync(s, Callbacks{Error: func(e *Error) { errs <- e }})
	if e := recv(t, errs, "reconnect failed"); e.Code != CodeReconnectFailed {
		t.Fatalf("first error %v, want %v", e.Code, CodeReconnectFailed)
	}
	var runErr *Error
	if err := recv(t, done, "Run to fail"); !errors.As(err, &runErr) || runErr.Code != CodeReconnectFailed {
		t.Fatalf("Run returned %v", err)
	}
	waitStatus(t, s, func(st Status) bool { return st.Main == Failed && st.Connection == Disconnected })
	if srv.accepts.Load() != 1 {
		t.Fatalf("accepts %d, want 1: the stream must not redial", srv.accepts.Load())
	}
}

func TestDataGoesStaleWithoutMessages(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		ctx := context.Background()
		conn.Read(ctx)
		conn.Write(ctx, websocket.MessageBinary, inputState(t))
		conn.Read(ctx)
	})
	s, _ := NewLocal(Options{Addr: srv.URL, DataTimeout: 30 * time.Millisecond})
	cancel, done := runAsync(s, Callbacks{})
	defer cancelAndWait(t, cancel, done)
	waitStatus(t, s, func(st Status) bool { return st.Data == DataActive })
	waitStatus(t, s, func(st Status) bool { return st.Data == DataStale })
}

func TestReadyFiresOncePerRunNotPerReconnect(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, n int32) {
		ctx := context.Background()
		conn.Read(ctx)
		if n == 1 {
			conn.Close(websocket.StatusInternalError, "boom")
			return
		}
		conn.Write(ctx, websocket.MessageBinary, inputState(t))
		conn.Read(ctx)
	})
	s, _ := NewLocal(Options{Addr: srv.URL, ReconnectDelay: 10 * time.Millisecond})
	var readyCalls atomic.Int32
	readyStatus := make(chan Status, 1)
	data := make(chan *State, 1)
	cancel, done := runAsync(s, Callbacks{
		Ready: func() {
			if readyCalls.Add(1) == 1 {
				readyStatus <- s.Status()
			}
		},
		Data: func(st *State) { data <- st },
	})
	if st := recv(t, readyStatus, "Ready"); st.Main != Running || st.Connection != Connected {
		t.Fatalf("status inside Ready %+v", st)
	}
	recv(t, data, "data from the second connection")
	cancelAndWait(t, cancel, done)
	if n := readyCalls.Load(); n != 1 {
		t.Fatalf("Ready called %d times across a reconnect, want 1", n)
	}
}

func TestDataClearsWhileReconnecting(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, n int32) {
		ctx := context.Background()
		conn.Read(ctx)
		if n == 1 {
			conn.Write(ctx, websocket.MessageBinary, inputState(t))
			conn.Close(websocket.StatusInternalError, "boom")
			return
		}
		conn.Read(ctx)
	})
	s, _ := NewLocal(Options{Addr: srv.URL, ReconnectDelay: 200 * time.Millisecond})
	data := make(chan struct{}, 1)
	cancel, done := runAsync(s, Callbacks{Data: func(*State) { data <- struct{}{} }})
	defer cancelAndWait(t, cancel, done)
	recv(t, data, "data from the first connection")
	waitStatus(t, s, func(st Status) bool { return st.Connection == Reconnecting && st.Data == DataNone })
}

func TestDialTimeoutReportsConnectionTimeout(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	s, _ := NewLocal(Options{Addr: "ws://example.invalid", HTTPClient: client, ConnectTimeout: 50 * time.Millisecond})
	errs := make(chan *Error, 1)
	err := s.Run(context.Background(), Callbacks{Error: func(e *Error) { errs <- e }})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeConnectionTimeout {
		t.Fatalf("got %v", err)
	}
	if recv(t, errs, "error callback").Code != CodeConnectionTimeout {
		t.Fatal("error callback code")
	}
	if st := s.Status(); st.Main != Failed || st.MainError != e {
		t.Fatalf("status %+v", st)
	}
}

func TestCallbacksDoNotOverlap(t *testing.T) {
	sendSecond := make(chan struct{})
	secondSent := make(chan struct{})
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		ctx := context.Background()
		conn.Read(ctx)
		conn.Write(ctx, websocket.MessageBinary, inputStateAt(t, 1))
		<-sendSecond
		conn.Write(ctx, websocket.MessageBinary, inputStateAt(t, 2))
		close(secondSent)
		conn.Read(ctx)
	})
	s, _ := NewLocal(Options{Addr: srv.URL, DataTimeout: 20 * time.Millisecond})
	staleStarted := make(chan struct{})
	releaseStale := make(chan struct{})
	data := make(chan uint64, 2)
	var staleReported atomic.Bool
	cancel, done := runAsync(s, Callbacks{
		Status: func(st Status) {
			if st.Data == DataStale && staleReported.CompareAndSwap(false, true) {
				close(staleStarted)
				<-releaseStale
			}
		},
		Data: func(st *State) { data <- st.Timestamp },
	})
	defer cancelAndWait(t, cancel, done)
	if timestamp := recv(t, data, "first state"); timestamp != 1 {
		t.Fatalf("first timestamp %d", timestamp)
	}
	recv(t, staleStarted, "stale callback")
	close(sendSecond)
	recv(t, secondSent, "second message")
	select {
	case timestamp := <-data:
		t.Fatalf("data callback overlapped stale callback for timestamp %d", timestamp)
	case <-time.After(50 * time.Millisecond):
	}
	close(releaseStale)
	if timestamp := recv(t, data, "second state"); timestamp != 2 {
		t.Fatalf("second timestamp %d", timestamp)
	}
}

func TestFatalDeviceErrorEndsStream(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		ctx := context.Background()
		conn.Read(ctx)
		b, _ := proto.Marshal(&pb.State{Error: &pb.Error{Cause: pb.Cause_RESOURCE_LIMIT, Severity: pb.Severity_FATAL}})
		conn.Write(ctx, websocket.MessageBinary, b)
		conn.Read(ctx)
	})
	s, _ := NewLocal(Options{Addr: srv.URL})
	errs := make(chan *Error, 1)
	_, done := runAsync(s, Callbacks{Error: func(e *Error) { errs <- e }})
	e := recv(t, errs, "device error")
	if e.Code != CodeDeviceError || e.Data.(*pb.Error).GetCause() != pb.Cause_RESOURCE_LIMIT {
		t.Fatalf("%+v", e)
	}
	var runErr *Error
	if err := recv(t, done, "Run to fail"); !errors.As(err, &runErr) || runErr.Code != CodeDeviceError {
		t.Fatalf("Run returned %v", err)
	}
	waitStatus(t, s, func(st Status) bool { return st.Main == Failed })
	if srv.accepts.Load() != 1 {
		t.Fatal("stream must not reconnect after a fatal device error")
	}
}

func TestCallbackCanCancelRun(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		ctx := context.Background()
		conn.Read(ctx)
		conn.Write(ctx, websocket.MessageBinary, inputState(t))
		conn.Read(ctx)
	})
	s, _ := NewLocal(Options{Addr: srv.URL})
	ctx, cancel := context.WithCancel(context.Background())
	callbackDone := make(chan struct{})
	var dataCalled atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx, Callbacks{
			RawData: func([]byte) {
				cancel()
				close(callbackDone)
			},
			Data: func(*State) { dataCalled.Store(true) },
		})
	}()
	recv(t, callbackDone, "callback to cancel Run")
	if err := recv(t, done, "Run to stop"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v", err)
	}
	if st := s.Status(); st.Main != Stopped || st.Connection != Disconnected {
		t.Fatalf("status %+v", st)
	}
	if dataCalled.Load() {
		t.Fatal("Data fired after RawData cancelled Run")
	}
}

func TestTerminalErrorWinsOverCallbackCancellation(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		ctx := context.Background()
		conn.Read(ctx)
		b, _ := proto.Marshal(&pb.State{Error: &pb.Error{Cause: pb.Cause_RESOURCE_LIMIT, Severity: pb.Severity_FATAL}})
		conn.Write(ctx, websocket.MessageBinary, b)
		conn.Read(ctx)
	})
	s, _ := NewLocal(Options{Addr: srv.URL})
	ctx, cancel := context.WithCancel(context.Background())
	err := s.Run(ctx, Callbacks{Error: func(*Error) { cancel() }})
	var streamErr *Error
	if !errors.As(err, &streamErr) || streamErr.Code != CodeDeviceError {
		t.Fatalf("Run returned %v", err)
	}
	if st := s.Status(); st.Main != Failed || st.Connection != Disconnected || st.Data != DataNone {
		t.Fatalf("status %+v", st)
	}
}

func TestStreamCanRunAgainAfterRunReturns(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, n int32) {
		ctx := context.Background()
		conn.Read(ctx)
		conn.Write(ctx, websocket.MessageBinary, inputStateAt(t, uint64(n)))
		conn.Read(ctx)
	})
	s, _ := NewLocal(Options{Addr: srv.URL})
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- s.Run(firstCtx, Callbacks{RawData: func([]byte) { cancelFirst() }})
	}()
	if err := recv(t, firstDone, "first Run to stop"); !errors.Is(err, context.Canceled) {
		t.Fatalf("first Run returned %v", err)
	}

	second := make(chan *State, 1)
	cancelSecond, secondDone := runAsync(s, Callbacks{Data: func(st *State) { second <- st }})
	defer cancelAndWait(t, cancelSecond, secondDone)
	if st := recv(t, second, "data from the second connection"); st.Timestamp != 2 {
		t.Fatalf("received timestamp %d, want 2", st.Timestamp)
	}
	if st := s.Status(); st.Main != Running || st.Connection != Connected {
		t.Fatalf("status %+v", st)
	}
	if srv.accepts.Load() != 2 {
		t.Fatalf("accepts %d", srv.accepts.Load())
	}
}

func TestRemoteAuthSubscribeAndEnvelope(t *testing.T) {
	msgs := make(chan string, 4)
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		ctx := context.Background()
		for range 2 {
			_, m, err := conn.Read(ctx)
			if err != nil {
				return
			}
			msgs <- string(m)
		}
		conn.Write(ctx, websocket.MessageText, []byte(`{"type":"device.linked","device":{"id":"d1","hardware_id":"hw","name":"desk"}}`))
		env := `{"type":"protobuf","bar_id":"g1","state":"` + base64.StdEncoding.EncodeToString(inputState(t)) + `"}`
		conn.Write(ctx, websocket.MessageText, []byte(env))
		conn.Read(ctx)
	})
	s, err := NewRemote(Options{Addr: srv.URL, Token: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Subscribe(context.Background(), "g1"); err != nil {
		t.Fatal(err)
	}
	data := make(chan *State, 1)
	events := make(chan DeviceEvent, 1)
	var readyCalls atomic.Int32
	cancel, done := runAsync(s, Callbacks{
		Ready:       func() { readyCalls.Add(1) },
		Data:        func(st *State) { data <- st },
		DeviceEvent: func(e DeviceEvent) { events <- e },
	})
	defer cancelAndWait(t, cancel, done)
	if got := recv(t, msgs, "token"); got != `{"token":"abc"}` {
		t.Fatalf("first message %q", got)
	}
	if got := recv(t, msgs, "subscribe"); got != `{"subscribe":["g1"]}` {
		t.Fatalf("second message %q", got)
	}
	if ev := recv(t, events, "device event"); ev.Type != "device.linked" || ev.Device.Name != "desk" {
		t.Fatalf("event %+v", ev)
	}
	if st := recv(t, data, "state"); st.BarID != "g1" || len(st.Updates) != 2 {
		t.Fatalf("state %+v", st)
	}
	if st := s.Status(); st.Main != Running || st.Auth != Authenticated {
		t.Fatalf("status %+v", st)
	}
	if n := readyCalls.Load(); n != 1 {
		t.Fatalf("Ready called %d times before the first state, want 1", n)
	}
}

func TestRemoteRefreshesTokenOnAuthClose(t *testing.T) {
	tokens := make(chan string, 2)
	srv := newWSServer(t, func(conn *websocket.Conn, n int32) {
		ctx := context.Background()
		_, m, err := conn.Read(ctx)
		if err != nil {
			return
		}
		tokens <- string(m)
		if n == 1 {
			conn.Close(authCloseCode, "expired")
			return
		}
		env := `{"bar_id":"g1","state":"` + base64.StdEncoding.EncodeToString(inputState(t)) + `"}`
		conn.Write(ctx, websocket.MessageText, []byte(env))
		conn.Read(ctx)
	})
	var refreshes atomic.Int32
	s, _ := NewRemote(Options{Addr: srv.URL, Token: "old", TokenProvider: func(context.Context) (string, error) {
		refreshes.Add(1)
		return "new", nil
	}})
	statuses := make(chan Status, 64)
	cancel, done := runAsync(s, Callbacks{Status: func(st Status) { statuses <- st }})
	defer cancelAndWait(t, cancel, done)
	if got := recv(t, tokens, "old token"); got != `{"token":"old"}` {
		t.Fatalf("%q", got)
	}
	if got := recv(t, tokens, "new token"); got != `{"token":"new"}` {
		t.Fatalf("%q", got)
	}
	if refreshes.Load() != 1 {
		t.Fatalf("provider called %d times", refreshes.Load())
	}
	waitStatus(t, s, func(st Status) bool { return st.Main == Running })
	sawReauth := false
	for len(statuses) > 0 {
		if st := <-statuses; st.Auth == Reauthenticating && st.AuthAttempts == 1 {
			sawReauth = true
		}
	}
	if !sawReauth {
		t.Fatal("never reported REAUTHENTICATING")
	}
}

func TestRemoteFailsWithoutTokenProvider(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		conn.Read(context.Background())
		conn.Close(authCloseCode, "expired")
	})
	s, _ := NewRemote(Options{Addr: srv.URL, Token: "old"})
	err := s.Run(context.Background(), Callbacks{})
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeAuthFailed {
		t.Fatalf("got %v", err)
	}
	if st := s.Status(); st.Main != Failed || st.Auth != AuthFailed {
		t.Fatalf("status %+v", st)
	}
}

func TestTokenUpdateDuringOpenKeepsNewestToken(t *testing.T) {
	messages := make(chan string, 2)
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		defer conn.CloseNow()
		for range 2 {
			_, b, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			messages <- string(b)
		}
		conn.Read(context.Background())
	})
	s, err := NewRemote(Options{Addr: srv.URL, Token: "old"})
	if err != nil {
		t.Fatal(err)
	}
	changed := false
	cancel, done := runAsync(s, Callbacks{Status: func(st Status) {
		if st.Auth == Authenticating && !changed {
			changed = true
			if err := s.SetToken(context.Background(), "new"); err != nil {
				t.Error(err)
			}
		}
	}})
	first := recv(t, messages, "first token")
	last := recv(t, messages, "last token")
	cancelAndWait(t, cancel, done)
	if last != `{"token":"new"}` {
		t.Errorf("server received %s then %s; last token must be new", first, last)
	}
}

func TestUnsubscribeDuringOpenIsNotRestored(t *testing.T) {
	messages := make(chan string, 3)
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		defer conn.CloseNow()
		for range 3 {
			_, b, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			messages <- string(b)
		}
		conn.Read(context.Background())
	})
	s, err := NewRemote(Options{Addr: srv.URL, Token: "token"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Subscribe(context.Background(), "g1"); err != nil {
		t.Fatal(err)
	}
	changed := false
	cancel, done := runAsync(s, Callbacks{Status: func(st Status) {
		if st.Auth == Authenticating && !changed {
			changed = true
			if err := s.Unsubscribe(context.Background(), "g1"); err != nil {
				t.Error(err)
			}
		}
	}})
	defer cancelAndWait(t, cancel, done)
	first := recv(t, messages, "token")
	recv(t, messages, "subscription")
	last := recv(t, messages, "unsubscribe")
	if first != `{"token":"token"}` || last != `{"unsubscribe":["g1"]}` {
		t.Errorf("first command %s, last command %s; want token then unsubscribe", first, last)
	}
}

func TestReconnectAuthenticationTimeout(t *testing.T) {
	wire := inputState(t)
	srv := newWSServer(t, func(conn *websocket.Conn, n int32) {
		defer conn.CloseNow()
		conn.Read(context.Background())
		if n == 1 {
			conn.Write(context.Background(), websocket.MessageText,
				[]byte(`{"state":"`+base64.StdEncoding.EncodeToString(wire)+`"}`))
			conn.Close(websocket.StatusInternalError, "reconnect")
			return
		}
		conn.Read(context.Background())
	})
	s, err := NewRemote(Options{Addr: srv.URL, Token: "token",
		ConnectTimeout: 50 * time.Millisecond, ReconnectDelay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	err = s.Run(ctx, Callbacks{})
	var streamErr *Error
	if !errors.As(err, &streamErr) || streamErr.Code != CodeConnectionTimeout {
		t.Errorf("silent second connection returned %v after %d connections; want authentication timeout", err, srv.accepts.Load())
	}
}

func TestDialPreservesCause(t *testing.T) {
	cause := errors.New("transport unavailable")
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, cause
	})}
	s, _ := NewLocal(Options{Addr: "ws://example.invalid", HTTPClient: client})
	reported := make(chan *Error, 1)
	err := s.Run(context.Background(), Callbacks{Error: func(e *Error) { reported <- e }})
	if !errors.Is(err, cause) || !errors.Is(<-reported, cause) {
		t.Fatalf("dial cause lost: %v", err)
	}
}

func TestTokenProviderPreservesCause(t *testing.T) {
	cause := errors.New("refresh unavailable")
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		conn.Read(context.Background())
		conn.Close(authCloseCode, "expired")
	})
	s, _ := NewRemote(Options{Addr: srv.URL, Token: "old", TokenProvider: func(context.Context) (string, error) {
		return "", cause
	}})
	err := s.Run(context.Background(), Callbacks{})
	if !errors.Is(err, cause) {
		t.Fatalf("token provider cause lost: %v", err)
	}
}

func TestServerClosePreservesCause(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		conn.Read(context.Background())
		conn.Close(websocket.StatusNormalClosure, "maintenance")
	})
	s, _ := NewLocal(Options{Addr: srv.URL})
	err := s.Run(context.Background(), Callbacks{})
	var closeErr websocket.CloseError
	if !errors.As(err, &closeErr) || closeErr.Reason != "maintenance" {
		t.Fatalf("server close cause lost: %v", err)
	}
}

func TestRefreshErrorWinsOverCallbackCancellation(t *testing.T) {
	srv := newWSServer(t, func(conn *websocket.Conn, _ int32) {
		conn.Read(context.Background())
		conn.Close(authCloseCode, "expired")
	})
	s, _ := NewRemote(Options{Addr: srv.URL, Token: "old", TokenProvider: func(context.Context) (string, error) {
		return "", context.Canceled
	}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := s.Run(ctx, Callbacks{Error: func(*Error) { cancel() }})
	var streamErr *Error
	if !errors.As(err, &streamErr) || streamErr.Code != CodeAuthRefreshFailed {
		t.Fatalf("terminal refresh error lost after callback cancellation: %v", err)
	}
}
