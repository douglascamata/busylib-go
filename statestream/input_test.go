package statestream

import (
	"slices"
	"testing"

	"github.com/douglascamata/busylib-go/busybar"
	"github.com/douglascamata/busylib-go/statestream/pb"
	"google.golang.org/protobuf/proto"
)

func TestInputEvents(t *testing.T) {
	input := func(event *pb.InputEvent) *pb.StateUpdate {
		return &pb.StateUpdate{State: &pb.StateUpdate_Input{Input: event}}
	}
	button := func(key pb.Button, action pb.ButtonAction) *pb.StateUpdate {
		return input(&pb.InputEvent{Event: &pb.InputEvent_ButtonEvent{
			ButtonEvent: &pb.ButtonEvent{Button: key, Action: action},
		}})
	}
	selector := func(position pb.SwitchPosition) *pb.StateUpdate {
		return input(&pb.InputEvent{Event: &pb.InputEvent_SwitchEvent{
			SwitchEvent: &pb.SwitchEvent{Position: position},
		}})
	}
	encoder := func(delta int32) *pb.StateUpdate {
		return input(&pb.InputEvent{Event: &pb.InputEvent_EncoderEvent{
			EncoderEvent: &pb.EncoderEvent{Delta: delta},
		}})
	}
	raw := &pb.State{Updates: []*pb.StateUpdate{
		button(pb.Button_OK, pb.ButtonAction_PRESS),
		{State: &pb.StateUpdate_Power{Power: &pb.Power{}}},
		selector(pb.SwitchPosition_BUSY),
		encoder(0),
		button(pb.Button_OK, pb.ButtonAction_RELEASE),
		button(99, pb.ButtonAction_PRESS),
		button(pb.Button_BACK, 99),
		selector(99),
		input(&pb.InputEvent{}),
		encoder(-42),
		button(pb.Button_BACK, pb.ButtonAction_PRESS),
		selector(pb.SwitchPosition_CUSTOM),
		selector(pb.SwitchPosition_OFF),
		selector(pb.SwitchPosition_APPS),
		selector(pb.SwitchPosition_SETTINGS),
		button(pb.Button_START, pb.ButtonAction_RELEASE),
		encoder(3),
	}}
	// Round-trip to exercise proto3 omission of zero-valued fields.
	wire, err := proto.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var decoded pb.State
	if err := proto.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	st := processState(&decoded, "", func(err *Error) { t.Error(err) })
	want := []InputEvent{
		{Kind: InputPress, Key: busybar.KeyOK},
		{Kind: InputSelector, Key: busybar.KeyBusy},
		{Kind: InputEncoder, Delta: 0},
		{Kind: InputRelease, Key: busybar.KeyOK},
		{Kind: InputEncoder, Delta: -42},
		{Kind: InputPress, Key: busybar.KeyBack},
		{Kind: InputSelector, Key: busybar.KeyCustom},
		{Kind: InputSelector, Key: busybar.KeyOff},
		{Kind: InputSelector, Key: busybar.KeyApps},
		{Kind: InputSelector, Key: busybar.KeySettings},
		{Kind: InputRelease, Key: busybar.KeyStart},
		{Kind: InputEncoder, Delta: 3},
	}
	if got := st.InputEvents(); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if !proto.Equal(st.Raw, raw) || st.Updates[5].GetInput().GetButtonEvent().GetButton() != 99 {
		t.Fatal("raw input changed")
	}
}

func TestNoInputEvents(t *testing.T) {
	st := State{Updates: []Update{{}, {Kind: KindFrame}}}
	if got := st.InputEvents(); len(got) != 0 {
		t.Fatalf("unexpected events %v", got)
	}
}
