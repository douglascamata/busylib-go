package statestream

import (
	"github.com/douglascamata/busylib-go/busybar"
	"github.com/douglascamata/busylib-go/statestream/pb"
)

// InputKind identifies the physical control and action reported by the bar.
type InputKind string

const (
	InputPress    InputKind = "press"
	InputRelease  InputKind = "release"
	InputSelector InputKind = "selector"
	InputEncoder  InputKind = "encoder"
)

// InputEvent reports one button action, selector move or wheel turn.
type InputEvent struct {
	Kind  InputKind
	Key   busybar.InputKey // Button or selector position.
	Delta int32            // Signed wheel steps for InputEncoder.
}

var buttonKeys = map[pb.Button]busybar.InputKey{
	pb.Button_OK:    busybar.KeyOK,
	pb.Button_BACK:  busybar.KeyBack,
	pb.Button_START: busybar.KeyStart,
}

var selectorKeys = map[pb.SwitchPosition]busybar.InputKey{
	pb.SwitchPosition_BUSY:     busybar.KeyBusy,
	pb.SwitchPosition_CUSTOM:   busybar.KeyCustom,
	pb.SwitchPosition_OFF:      busybar.KeyOff,
	pb.SwitchPosition_APPS:     busybar.KeyApps,
	pb.SwitchPosition_SETTINGS: busybar.KeySettings,
}

// InputEvents returns the known physical input events in update order.
// The bar reports the selector position only when it moves. Unknown events
// remain available through each update's GetInput method.
func (s *State) InputEvents() []InputEvent {
	var events []InputEvent
	for _, u := range s.Updates {
		input := u.GetInput()
		if b := input.GetButtonEvent(); b != nil {
			key, ok := buttonKeys[b.GetButton()]
			if !ok {
				continue
			}
			switch b.GetAction() {
			case pb.ButtonAction_PRESS:
				events = append(events, InputEvent{Kind: InputPress, Key: key})
			case pb.ButtonAction_RELEASE:
				events = append(events, InputEvent{Kind: InputRelease, Key: key})
			}
		} else if sw := input.GetSwitchEvent(); sw != nil {
			if key, ok := selectorKeys[sw.GetPosition()]; ok {
				events = append(events, InputEvent{Kind: InputSelector, Key: key})
			}
		} else if enc := input.GetEncoderEvent(); enc != nil {
			events = append(events, InputEvent{Kind: InputEncoder, Delta: enc.GetDelta()})
		}
	}
	return events
}
