package mania

import (
	"cmp"
	"slices"

	"github.com/wieku/rplpa"
)

// KeyEvent is a single press or release of a column.
type KeyEvent struct {
	Time   float64
	Column int
	Press  bool
}

// stable stores the RNG seed of Random mod in a frame with this delta
const seedFrameTime = -12345

// EventsFromReplay decodes mania replay frames. In mania frames, MouseX holds a column bitmask.
func EventsFromReplay(frames []*rplpa.ReplayData, keys int) []KeyEvent {
	events := make([]KeyEvent, 0, len(frames))

	t := 0.0
	state := 0

	for i, f := range frames {
		if f.Time == seedFrameTime && i == len(frames)-1 {
			continue
		}

		t += f.Time

		newState := int(f.MouseX)
		if newState < 0 {
			newState = 0
		}

		changed := newState ^ state

		for c := 0; c < keys; c++ {
			if changed&(1<<c) == 0 {
				continue
			}

			events = append(events, KeyEvent{
				Time:   t,
				Column: c,
				Press:  newState&(1<<c) > 0,
			})
		}

		state = newState
	}

	// Frames can be out of order in rare cases (negative deltas), judging requires monotonic time
	slices.SortStableFunc(events, func(a, b KeyEvent) int {
		return cmp.Compare(a.Time, b.Time)
	})

	return events
}

// AutoEvents generates perfect input for autoplay.
func AutoEvents(m *Map) []KeyEvent {
	const tapLength = 40.0

	events := make([]KeyEvent, 0, len(m.Notes)*2)

	for _, col := range m.Columns {
		for i, n := range col {
			release := n.End
			if !n.IsHold {
				release = n.Start + tapLength

				if i+1 < len(col) {
					release = min(release, n.Start+(col[i+1].Start-n.Start)/2)
				}
			}

			events = append(events,
				KeyEvent{Time: n.Start, Column: n.Column, Press: true},
				KeyEvent{Time: release, Column: n.Column, Press: false},
			)
		}
	}

	slices.SortStableFunc(events, func(a, b KeyEvent) int {
		if c := cmp.Compare(a.Time, b.Time); c != 0 {
			return c
		}

		// releases first, so a release and press at the same moment re-triggers the key
		if a.Press == b.Press {
			return 0
		} else if !a.Press {
			return -1
		}

		return 1
	})

	return events
}
