package mania

import (
	"math"
)

type HitResult int

const (
	None HitResult = iota
	Miss
	Meh     // 50
	Ok      // 100
	Good    // 200
	Great   // 300
	Perfect // MAX / 320
)

func (r HitResult) String() string {
	switch r {
	case Miss:
		return "Miss"
	case Meh:
		return "50"
	case Ok:
		return "100"
	case Good:
		return "200"
	case Great:
		return "300"
	case Perfect:
		return "MAX"
	}

	return ""
}

// Judgement is emitted every time a note head/tail is judged, or when combo is broken by an early release.
type Judgement struct {
	Time       float64
	Column     int
	Note       *Note
	Result     HitResult // None for combo-break-only events
	Offset     float64   // hit error in ms (negative = early). NaN for misses caused by timeout.
	IsTail     bool
	ComboBreak bool
}

// Rules describes judging behaviour that differs between osu!stable and osu!lazer.
type Rules struct {
	Lazer bool

	// osu!stable judges the whole hold note once, on release, combining head and tail offsets.
	// osu!lazer judges head and tail separately.
	SingleHoldJudgement bool

	// Hold notes held past their end are judged as if released perfectly at the end.
	HoldPastEndIsPerfect bool

	// osu!stable gives +1 combo every HoldTickInterval ms (map time) while a hold note is held. 0 disables ticks.
	HoldTickInterval float64
}

type HitWindows struct {
	// indexed by HitResult: Perfect..Meh are the hit windows, Miss is the earliest press that can still miss
	w [Perfect + 1]float64
}

func (hw HitWindows) Get(r HitResult) float64 { return hw.w[r] }

func (hw HitWindows) ResultFor(offset float64) HitResult {
	offset = math.Abs(offset)

	for r := Perfect; r >= Meh; r-- {
		if offset <= hw.w[r] {
			return r
		}
	}

	return Miss
}

func difficultyRange(d, atMin, atMid, atMax float64) float64 {
	if d > 5 {
		return atMid + (atMax-atMid)*(d-5)/5
	}

	if d < 5 {
		return atMid - (atMid-atMin)*(5-d)/5
	}

	return atMid
}

// NewHitWindows computes map-time hit windows. multiplier is 1/1.4 for HR and 1.4 for EZ,
// speed is the playback rate (osu!mania hit windows stay constant in real time).
func NewHitWindows(od float64, lazer bool, multiplier, speed float64) HitWindows {
	var hw HitWindows

	base := [Perfect + 1]float64{
		Miss:  188 - 3*od,
		Meh:   151 - 3*od,
		Ok:    127 - 3*od,
		Good:  97 - 3*od,
		Great: 64 - 3*od,
	}

	if lazer {
		base[Perfect] = difficultyRange(od, 22.4, 19.4, 13.9)
	} else {
		base[Perfect] = 16
	}

	for r := Miss; r <= Perfect; r++ {
		hw.w[r] = math.Floor(base[r]*multiplier) * speed
	}

	return hw
}

type noteState struct {
	headDone   bool
	headResult HitResult
	headOffset float64
	holding    bool
	broken     bool
	tailDone   bool
	nextTick   float64

	// times for drawing: when the head was judged, when the note broke and when it was fully judged
	headTime   float64
	brokenTime float64
	doneTime   float64
}

// Judge replays key events against a map and produces judgements. Time must only move forward.
type Judge struct {
	m     *Map
	rules Rules
	hw    HitWindows

	events []KeyEvent
	evIdx  int

	states  []noteState
	colIdx  []int
	KeyDown []bool

	// LastPress is the time of the last press of each column (for key lighting)
	LastPress   []float64
	LastRelease []float64

	time float64

	Score *ScoreProcessor

	listeners      []func(Judgement)
	pressListeners []func(time float64, column int, note *Note)
	tickListeners  []func(time float64, column int)
}

func NewJudge(m *Map, events []KeyEvent, rules Rules, hw HitWindows) *Judge {
	j := &Judge{
		m:           m,
		rules:       rules,
		hw:          hw,
		events:      events,
		states:      make([]noteState, len(m.Notes)),
		colIdx:      make([]int, m.Keys),
		KeyDown:     make([]bool, m.Keys),
		LastPress:   make([]float64, m.Keys),
		LastRelease: make([]float64, m.Keys),
		time:        math.Inf(-1),
	}

	for i := range j.LastPress {
		j.LastPress[i] = math.Inf(-1)
		j.LastRelease[i] = math.Inf(-1)
	}

	for i := range j.states {
		j.states[i].headTime = math.Inf(1)
		j.states[i].brokenTime = math.Inf(1)
		j.states[i].doneTime = math.Inf(1)
	}

	j.Score = NewScoreProcessor(m, rules)

	return j
}

// NoteTimes returns when the note's head was judged, when it broke (hold notes) and when it was fully judged.
// Each is +Inf if it hasn't happened (yet).
func (j *Judge) NoteTimes(n *Note) (head, broken, done float64) {
	s := j.states[n.ID]
	return s.headTime, s.brokenTime, s.doneTime
}

// HeadResult returns the result of the note's head (Miss for a missed hold head, None if not judged yet).
func (j *Judge) HeadResult(n *Note) HitResult {
	s := j.states[n.ID]
	if !s.headDone {
		return None
	}

	return s.headResult
}

// AddTickListener is called for every osu!stable hold note combo tick.
func (j *Judge) AddTickListener(f func(time float64, column int)) {
	j.tickListeners = append(j.tickListeners, f)
}

func (j *Judge) markBroken(s *noteState, time float64) {
	s.broken = true
	s.brokenTime = min(s.brokenTime, time)
}

func (j *Judge) AddListener(f func(Judgement)) {
	j.listeners = append(j.listeners, f)
}

// AddPressListener is called on every key press with the note the press is closest to (may be nil).
func (j *Judge) AddPressListener(f func(time float64, column int, note *Note)) {
	j.pressListeners = append(j.pressListeners, f)
}

func (j *Judge) Windows() HitWindows { return j.hw }

func (j *Judge) Rules() Rules { return j.rules }

func (j *Judge) Map() *Map { return j.m }

// IsHolding reports whether the hold note is currently held (for drawing).
func (j *Judge) IsHolding(n *Note) bool { return j.states[n.ID].holding }

// IsBroken reports whether the hold note was released early or its head was missed.
func (j *Judge) IsBroken(n *Note) bool { return j.states[n.ID].broken }

// IsHeadHit reports whether the note head was hit (not missed).
func (j *Judge) IsHeadHit(n *Note) bool {
	s := j.states[n.ID]
	return s.headDone && s.headResult > Miss
}

// IsDone reports whether the note is fully judged.
func (j *Judge) IsDone(n *Note) bool {
	s := j.states[n.ID]
	return s.headDone && (!n.IsHold || s.tailDone)
}

// Finished reports whether every note has been judged.
func (j *Judge) Finished() bool {
	for c, col := range j.m.Columns {
		if j.colIdx[c] < len(col) {
			return false
		}
	}

	return true
}

func (j *Judge) emit(jd Judgement) {
	j.Score.Add(jd)

	for _, l := range j.listeners {
		l(jd)
	}
}

// Update processes all input and timeouts up to time.
func (j *Judge) Update(time float64) {
	if time < j.time {
		return
	}

	for j.evIdx < len(j.events) && j.events[j.evIdx].Time <= time {
		e := j.events[j.evIdx]

		j.processTimeouts(e.Time)

		if e.Press {
			j.press(e)
		} else {
			j.release(e)
		}

		j.evIdx++
	}

	j.processTimeouts(time)

	j.time = time
}

func (j *Judge) current(c int) *Note {
	if j.colIdx[c] < len(j.m.Columns[c]) {
		return j.m.Columns[c][j.colIdx[c]]
	}

	return nil
}

func (j *Judge) advance(c int) {
	j.colIdx[c]++
}

func (j *Judge) tailLenience() float64 {
	if j.rules.Lazer {
		return 1.5
	}

	return 1
}

// processTimeouts misses notes whose windows have passed and awards hold ticks.
func (j *Judge) processTimeouts(time float64) {
	passed := func(limit float64) bool {
		return time > limit
	}

	for c := range j.colIdx {
		for {
			n := j.current(c)
			if n == nil {
				break
			}

			s := &j.states[n.ID]

			if !s.headDone {
				limit := n.Start + j.hw.Get(Meh)
				if !passed(limit) {
					break
				}

				s.headDone = true
				s.headResult = Miss
				s.headTime = limit

				if !n.IsHold {
					s.doneTime = limit
					j.emit(Judgement{Time: limit, Column: c, Note: n, Result: Miss, Offset: math.NaN()})
					j.advance(c)

					continue
				}

				j.markBroken(s, limit)

				if !j.rules.SingleHoldJudgement {
					j.emit(Judgement{Time: limit, Column: c, Note: n, Result: Miss, Offset: math.NaN()})
				}

				// A key still held from earlier counts as holding the body (but it's broken already)
				s.holding = j.KeyDown[c]
			}

			if !n.IsHold || s.tailDone {
				j.advance(c)
				continue
			}

			j.processTicks(n, s, time)

			tailLimit := n.End + j.hw.Get(Meh)*j.tailLenience()

			if s.holding && j.rules.HoldPastEndIsPerfect && time >= n.End {
				j.judgeTail(n, s, n.End, 0)
				j.advance(c)

				continue
			}

			if !passed(tailLimit) {
				break
			}

			if s.holding {
				// held way past the end
				j.judgeTail(n, s, tailLimit, tailLimit-n.End)
			} else {
				s.tailDone = true
				s.doneTime = tailLimit
				j.emit(Judgement{Time: tailLimit, Column: c, Note: n, Result: Miss, Offset: math.NaN(), IsTail: true})
			}

			j.advance(c)
		}
	}
}

func (j *Judge) press(e KeyEvent) {
	c := e.Column

	j.KeyDown[c] = true
	j.LastPress[c] = e.Time

	n := j.current(c)

	j.notifyPress(e.Time, c, n)
	if n == nil {
		return
	}

	s := &j.states[n.ID]

	if s.headDone {
		// re-pressing a hold note body after breaking it
		if n.IsHold && !s.tailDone && !s.holding {
			s.holding = true
		}

		return
	}

	offset := e.Time - n.Start

	if offset < -j.hw.Get(Miss) {
		return // too early, ghost tap
	}

	result := Miss
	if offset >= -j.hw.Get(Meh) {
		result = j.hw.ResultFor(offset)
	}

	s.headDone = true
	s.headResult = result
	s.headOffset = offset
	s.headTime = e.Time

	if !n.IsHold {
		s.doneTime = e.Time
		j.emit(Judgement{Time: e.Time, Column: c, Note: n, Result: result, Offset: offset})
		j.advance(c)

		return
	}

	s.holding = true

	if result == Miss {
		j.markBroken(s, e.Time)
	}

	if j.rules.HoldTickInterval > 0 {
		s.nextTick = n.Start + j.tickSpacing(n)
	}

	if !j.rules.SingleHoldJudgement {
		j.emit(Judgement{Time: e.Time, Column: c, Note: n, Result: result, Offset: offset})
	}
}

func (j *Judge) release(e KeyEvent) {
	c := e.Column

	j.KeyDown[c] = false
	j.LastRelease[c] = e.Time

	n := j.current(c)
	if n == nil || !n.IsHold {
		return
	}

	s := &j.states[n.ID]

	if !s.headDone || s.tailDone || !s.holding {
		return
	}

	s.holding = false

	offset := e.Time - n.End

	if offset < -j.hw.Get(Meh)*j.tailLenience() {
		// released too early, the body is broken. The tail can still be hit by re-pressing.
		if !s.broken {
			j.markBroken(s, e.Time)
			j.emit(Judgement{Time: e.Time, Column: c, Note: n, ComboBreak: true})
		}

		return
	}

	j.judgeTail(n, s, e.Time, offset)
	j.advance(c)
}

func (j *Judge) judgeTail(n *Note, s *noteState, time, offset float64) {
	s.tailDone = true
	s.holding = false
	s.doneTime = time

	var result HitResult

	if j.rules.SingleHoldJudgement {
		result = j.stableHoldResult(s, offset)
	} else {
		result = j.hw.ResultFor(offset / j.tailLenience())

		if s.broken || s.headResult <= Miss {
			result = min(result, Meh)
		}
	}

	j.emit(Judgement{Time: time, Column: n.Column, Note: n, Result: result, Offset: offset, IsTail: true})
}

// stableHoldResult reproduces osu!stable's combined hold note judgement.
func (j *Judge) stableHoldResult(s *noteState, tailOffset float64) HitResult {
	if s.headResult <= Miss || s.broken {
		return Meh
	}

	h := math.Abs(s.headOffset)
	t := math.Abs(tailOffset)

	switch {
	case h <= j.hw.Get(Perfect)*1.2 && h+t <= j.hw.Get(Perfect)*2.4:
		return Perfect
	case h <= j.hw.Get(Great)*1.1 && h+t <= j.hw.Get(Great)*2.2:
		return Great
	case h <= j.hw.Get(Good) && h+t <= j.hw.Get(Good)*2:
		return Good
	case h <= j.hw.Get(Ok) && h+t <= j.hw.Get(Ok)*2:
		return Ok
	}

	return Meh
}

func (j *Judge) tickSpacing(n *Note) float64 {
	return j.rules.HoldTickInterval
}

// processTicks awards osu!stable's hold note combo ticks.
func (j *Judge) processTicks(n *Note, s *noteState, time float64) {
	if j.rules.HoldTickInterval <= 0 || s.nextTick == 0 {
		return
	}

	spacing := j.tickSpacing(n)

	for s.nextTick < n.End && time >= s.nextTick {
		if s.holding && !s.broken {
			j.Score.AddTick()

			for _, l := range j.tickListeners {
				l(s.nextTick, n.Column)
			}
		}

		s.nextTick += spacing
	}
}
func (j *Judge) notifyPress(time float64, c int, n *Note) {
	if len(j.pressListeners) == 0 {
		return
	}

	if n == nil && len(j.m.Columns[c]) > 0 {
		n = j.m.Columns[c][len(j.m.Columns[c])-1]
	} else if n != nil && j.colIdx[c] > 0 && j.states[n.ID].headDone {
		// pressing a broken hold note body: use its sound
	} else if n != nil && j.colIdx[c] > 0 {
		// if the previous note is closer in time, use its sound (stable plays the nearest note's hitsound)
		prev := j.m.Columns[c][j.colIdx[c]-1]
		if time-prev.End < n.Start-time {
			n = prev
		}
	}

	for _, l := range j.pressListeners {
		l(time, c, n)
	}
}
