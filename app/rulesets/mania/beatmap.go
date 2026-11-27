// Package mania implements osu!mania note parsing, replay input decoding, judgement and scoring.
// It deliberately has no rendering dependencies so it can be validated headlessly.
package mania

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
)

const (
	typeCircle   = 1
	typeLongNote = 128
)

// Note is a single osu!mania note. Normal notes have End == Start.
type Note struct {
	ID     int
	Column int
	Start  float64
	End    float64
	IsHold bool

	// Hitsound data straight from the .osu file
	HitSound    int // bitmask: 2 whistle, 4 finish, 8 clap
	SampleSet   int
	AdditionSet int
	CustomIndex int
	Volume      float64 // 0 means "use timing point volume"
	Filename    string  // keysound file, may be empty
}

// Map holds everything mania-specific needed for judging and drawing.
type Map struct {
	Keys  int
	OD    float64
	HP    float64
	Notes []*Note

	// Columns[c] holds notes of column c ordered by start time
	Columns [][]*Note

	NoteCount int
	HoldCount int

	// TimingPoints are all timing points sorted by time (used for scroll speed and hold ticks)
	TimingPoints []TimingPoint
}

// TimingPoint is a minimal timing point representation.
type TimingPoint struct {
	Time       float64
	BeatLength float64 // uninherited: ms per beat
	SV         float64 // inherited: scroll velocity multiplier, 1 for uninherited
	Inherited  bool

	SampleSet   int     // 0 default, 1 normal, 2 soft, 3 drum
	SampleIndex int     // custom sample index, 0 = skin samples
	Volume      float64 // 0..1
}

// TimingPointAt returns the last timing point (inherited or not) at or before time, or the first one.
func (m *Map) TimingPointAt(time float64) TimingPoint {
	if len(m.TimingPoints) == 0 {
		return TimingPoint{SampleSet: 1, Volume: 1}
	}

	tp := m.TimingPoints[0]

	for _, p := range m.TimingPoints {
		if p.Time > time+1 { // stable applies points up to 1ms late for hitsounds
			break
		}

		tp = p
	}

	return tp
}

// BeatLengthAt returns the ms per beat of the uninherited point active at time.
func (m *Map) BeatLengthAt(time float64) float64 {
	bl := 0.0

	for _, tp := range m.TimingPoints {
		if tp.Inherited {
			continue
		}

		if bl != 0 && tp.Time > time {
			break
		}

		bl = tp.BeatLength
	}

	if bl <= 0 {
		return 500
	}

	return bl
}

// ParseFile reads the mania-relevant data of an .osu file.
func ParseFile(path string) (*Map, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	return ParseReader(f)
}

// ParseReader reads the mania-relevant data of an .osu file.
// Only native osu!mania maps (Mode: 3) are supported; converts need lazer's pattern generator.
func ParseReader(f io.Reader) (*Map, error) {
	m := &Map{OD: 5, HP: 5}

	mode := 0
	keysF := -1.0
	section := ""

	var rawObjects [][]string

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}

		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line[1 : len(line)-1]
			continue
		}

		switch section {
		case "General", "Difficulty":
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}

			k, v = strings.TrimSpace(k), strings.TrimSpace(v)

			switch k {
			case "Mode":
				mode, _ = strconv.Atoi(v)
			case "CircleSize":
				keysF, _ = strconv.ParseFloat(v, 64)
			case "OverallDifficulty":
				m.OD, _ = strconv.ParseFloat(v, 64)
			case "HPDrainRate":
				m.HP, _ = strconv.ParseFloat(v, 64)
			}
		case "TimingPoints":
			if tp, ok := parseTimingPoint(line); ok {
				m.TimingPoints = append(m.TimingPoints, tp)
			}
		case "HitObjects":
			rawObjects = append(rawObjects, strings.Split(line, ","))
		}
	}

	if err := sc.Err(); err != nil {
		return nil, err
	}

	if mode != 3 {
		return nil, fmt.Errorf("beatmap is not an osu!mania map (mode %d); converted maps are not supported", mode)
	}

	m.Keys = int(math.Round(keysF))
	if m.Keys < 1 || m.Keys > 18 {
		return nil, fmt.Errorf("unsupported key count: %v", keysF)
	}

	m.OD = min(max(m.OD, 0), 10)
	m.HP = min(max(m.HP, 0), 10)

	for _, data := range rawObjects {
		if n := parseNote(data, m.Keys); n != nil {
			m.Notes = append(m.Notes, n)
		}
	}

	if len(m.Notes) == 0 {
		return nil, fmt.Errorf("beatmap has no notes")
	}

	slices.SortStableFunc(m.TimingPoints, func(a, b TimingPoint) int {
		return cmp.Compare(a.Time, b.Time)
	})

	m.finalize()

	return m, nil
}

func parseTimingPoint(line string) (TimingPoint, bool) {
	parts := strings.Split(line, ",")
	if len(parts) < 2 {
		return TimingPoint{}, false
	}

	t, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	bl, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)

	if err1 != nil || err2 != nil || math.IsNaN(bl) || math.IsInf(bl, 0) {
		return TimingPoint{}, false
	}

	inherited := bl < 0
	if len(parts) > 6 {
		if v, err := strconv.Atoi(strings.TrimSpace(parts[6])); err == nil {
			inherited = v == 0
		}
	}

	tp := TimingPoint{Time: t, BeatLength: bl, SV: 1, Inherited: inherited, SampleSet: 1, Volume: 1}

	if len(parts) > 3 {
		tp.SampleSet, _ = strconv.Atoi(strings.TrimSpace(parts[3]))
	}

	if len(parts) > 4 {
		tp.SampleIndex, _ = strconv.Atoi(strings.TrimSpace(parts[4]))
	}

	if len(parts) > 5 {
		if v, err := strconv.Atoi(strings.TrimSpace(parts[5])); err == nil {
			tp.Volume = float64(v) / 100
		}
	}

	if inherited {
		if bl < 0 {
			tp.SV = 100 / min(max(-bl, 10), 1000)
		}
	} else if bl <= 0 {
		return TimingPoint{}, false
	}

	return tp, true
}

func parseNote(data []string, keys int) *Note {
	if len(data) < 5 {
		return nil
	}

	x, err1 := strconv.ParseFloat(data[0], 64)
	t, err2 := strconv.ParseFloat(data[2], 64)
	objType, err3 := strconv.Atoi(data[3])

	if err1 != nil || err2 != nil || err3 != nil {
		return nil
	}

	hs, _ := strconv.Atoi(data[4])

	n := &Note{
		Column:   min(max(int(math.Floor(x*float64(keys)/512)), 0), keys-1),
		Start:    t,
		End:      t,
		HitSound: hs,
	}

	var extras []string
	if len(data) > 5 {
		extras = strings.Split(data[5], ":")
	}

	if objType&typeLongNote > 0 {
		if len(extras) == 0 {
			return nil
		}

		end, err := strconv.ParseFloat(extras[0], 64)
		if err != nil {
			return nil
		}

		extras = extras[1:]

		if end > t {
			n.End = end
			n.IsHold = true
		}
	} else if objType&typeCircle == 0 {
		return nil // sliders / spinners don't exist in native mania maps
	}

	if len(extras) > 0 {
		n.SampleSet, _ = strconv.Atoi(extras[0])
	}

	if len(extras) > 1 {
		n.AdditionSet, _ = strconv.Atoi(extras[1])
	}

	if len(extras) > 2 {
		n.CustomIndex, _ = strconv.Atoi(extras[2])
	}

	if len(extras) > 3 {
		v, _ := strconv.Atoi(extras[3])
		n.Volume = float64(v) / 100
	}

	if len(extras) > 4 {
		n.Filename = strings.TrimSpace(extras[4])
	}

	return n
}

func (m *Map) finalize() {
	slices.SortStableFunc(m.Notes, func(a, b *Note) int {
		if c := cmp.Compare(a.Start, b.Start); c != 0 {
			return c
		}

		return cmp.Compare(a.Column, b.Column)
	})

	m.Columns = make([][]*Note, m.Keys)
	m.NoteCount, m.HoldCount = 0, 0

	for i, n := range m.Notes {
		n.ID = i
		m.Columns[n.Column] = append(m.Columns[n.Column], n)

		if n.IsHold {
			m.HoldCount++
		} else {
			m.NoteCount++
		}
	}
}

// Mirror flips the columns horizontally (MR mod).
func (m *Map) Mirror() {
	for _, n := range m.Notes {
		n.Column = m.Keys - 1 - n.Column
	}

	m.finalize()
}

// Clone returns a deep copy, so several judges can't interfere with each other.
func (m *Map) Clone() *Map {
	c := &Map{Keys: m.Keys, OD: m.OD, HP: m.HP, TimingPoints: m.TimingPoints}

	for _, n := range m.Notes {
		nc := *n
		c.Notes = append(c.Notes, &nc)
	}

	c.finalize()

	return c
}

// EndTime is the time of the last note end.
func (m *Map) EndTime() float64 {
	end := 0.0
	for _, n := range m.Notes {
		end = max(end, n.End)
	}

	return end
}
