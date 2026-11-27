package mania

import (
	"math"
	"sort"
)

// ScrollMap converts map time into a scroll position, applying SV and BPM changes the way osu!stable does:
// speed is relative to the beatmap's most common BPM.
type ScrollMap struct {
	times     []float64
	positions []float64
	speeds    []float64
}

// NewScrollMap creates a scroll mapping. If useSV is false, the position equals time.
func NewScrollMap(m *Map, useSV bool) *ScrollMap {
	sm := &ScrollMap{}

	if !useSV || len(m.TimingPoints) == 0 {
		sm.times = []float64{0}
		sm.positions = []float64{0}
		sm.speeds = []float64{1}

		return sm
	}

	dominant := dominantBeatLength(m)

	type seg struct{ time, speed float64 }

	var segs []seg

	beatLength := 0.0
	for _, tp := range m.TimingPoints {
		if !tp.Inherited {
			beatLength = tp.BeatLength
			break
		}
	}

	sv := 1.0

	for _, tp := range m.TimingPoints {
		if tp.Inherited {
			sv = tp.SV
		} else {
			beatLength = tp.BeatLength
			sv = 1
		}

		speed := sv * dominant / beatLength
		if math.IsNaN(speed) || math.IsInf(speed, 0) {
			speed = 1
		}

		speed = min(max(speed, 0.0001), 50)

		if len(segs) > 0 && segs[len(segs)-1].time == tp.Time {
			segs[len(segs)-1].speed = speed
		} else {
			segs = append(segs, seg{tp.Time, speed})
		}
	}

	pos := segs[0].time * segs[0].speed

	for i, s := range segs {
		if i > 0 {
			pos += (s.time - segs[i-1].time) * segs[i-1].speed
		}

		sm.times = append(sm.times, s.time)
		sm.positions = append(sm.positions, pos)
		sm.speeds = append(sm.speeds, s.speed)
	}

	return sm
}

func dominantBeatLength(m *Map) float64 {
	end := m.EndTime()

	durations := map[float64]float64{}

	var uninherited []TimingPoint
	for _, tp := range m.TimingPoints {
		if !tp.Inherited {
			uninherited = append(uninherited, tp)
		}
	}

	if len(uninherited) == 0 {
		return 500
	}

	for i, tp := range uninherited {
		if tp.Time > end {
			break
		}

		next := end
		if i+1 < len(uninherited) {
			next = uninherited[i+1].Time
		}

		if i == 0 {
			tp.Time = 0
		}

		bl := math.Round(tp.BeatLength*1000) / 1000
		durations[bl] += max(0, next-tp.Time)
	}

	best, bestDur := uninherited[0].BeatLength, -1.0

	for bl, d := range durations {
		if d > bestDur {
			best, bestDur = bl, d
		}
	}

	return best
}

// PositionAt returns the scroll position at the given time.
func (sm *ScrollMap) PositionAt(time float64) float64 {
	i := sort.SearchFloat64s(sm.times, time)
	if i < len(sm.times) && sm.times[i] == time {
		return sm.positions[i]
	}

	i--

	if i < 0 {
		return sm.positions[0] - (sm.times[0]-time)*sm.speeds[0]
	}

	return sm.positions[i] + (time-sm.times[i])*sm.speeds[i]
}

// Segments returns the piecewise-linear scroll mapping: at times[i] the position is positions[i]
// and it grows with speeds[i] per ms until the next segment.
func (sm *ScrollMap) Segments() (times, positions, speeds []float64) {
	return sm.times, sm.positions, sm.speeds
}
