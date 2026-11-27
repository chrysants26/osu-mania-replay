//go:build js && wasm

// Command wasm exposes danser's osu!mania judging to the browser replay viewer (web/).
// Every judgement, score and combo value is computed up front, the page only draws it.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"syscall/js"
	"time"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/rulesets/mania"
	"github.com/wieku/rplpa"
)

// never is used instead of +Inf, which JSON can't encode
const never = 1e12

var (
	files  = map[string][]byte{} // lowercase path -> data
	names  = map[string]string{} // lowercase path -> original path
	replay *rplpa.Replay
)

func key(name string) string {
	return strings.ToLower(path.Clean(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")))
}

func addFile(name string, data []byte) error {
	if strings.HasSuffix(strings.ToLower(name), ".osz") || strings.HasSuffix(strings.ToLower(name), ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}

		for _, f := range zr.File {
			if f.FileInfo().IsDir() {
				continue
			}

			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("%s/%s: %w", name, f.Name, err)
			}

			d, err := io.ReadAll(rc)
			rc.Close()

			if err != nil {
				return fmt.Errorf("%s/%s: %w", name, f.Name, err)
			}

			storeFile(f.Name, d)
		}

		return nil
	}

	storeFile(name, data)

	return nil
}

func storeFile(name string, data []byte) {
	// folder uploads come as "Folder/file.ext", keep only the part after the song folder
	k := key(name)
	files[k] = data
	names[k] = name
}

// findFile resolves a file referenced by an .osu (relative to its folder).
func findFile(osuName, ref string) ([]byte, string) {
	dir := path.Dir(key(osuName))

	for _, k := range []string{key(path.Join(dir, ref)), key(ref)} {
		if d, ok := files[k]; ok {
			return d, k
		}
	}

	// fall back to matching only the file name
	base := path.Base(key(ref))
	for k, d := range files {
		if path.Base(k) == base {
			return d, k
		}
	}

	return nil, ""
}

type osuMeta struct {
	File    string  `json:"file"`
	MD5     string  `json:"md5"`
	Mode    int     `json:"mode"`
	Keys    float64 `json:"keys"`
	Title   string  `json:"title"`
	Artist  string  `json:"artist"`
	Version string  `json:"version"`
	Creator string  `json:"creator"`
	Audio   string  `json:"audio"`
	BG      string  `json:"bg"`
}

func parseMeta(name string, data []byte) osuMeta {
	sum := md5.Sum(data)

	m := osuMeta{File: name, MD5: hex.EncodeToString(sum[:])}

	section := ""

	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}

		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line[1 : len(line)-1]
			continue
		}

		if section == "Events" {
			// background: 0,0,"file.jpg",0,0
			parts := strings.Split(line, ",")
			if len(parts) >= 3 && parts[0] == "0" && m.BG == "" {
				m.BG = strings.Trim(parts[2], "\"")
			}

			continue
		}

		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}

		k, v = strings.TrimSpace(k), strings.TrimSpace(v)

		switch k {
		case "Mode":
			m.Mode, _ = strconv.Atoi(v)
		case "CircleSize":
			m.Keys, _ = strconv.ParseFloat(v, 64)
		case "Title":
			m.Title = v
		case "Artist":
			m.Artist = v
		case "Version":
			m.Version = v
		case "Creator":
			m.Creator = v
		case "AudioFilename":
			m.Audio = v
		}
	}

	return m
}

func listMaps() []osuMeta {
	var out []osuMeta

	for k, d := range files {
		if strings.HasSuffix(k, ".osu") {
			out = append(out, parseMeta(names[k], d))
		}
	}

	return out
}

type replayInfo struct {
	MD5       string `json:"md5"`
	Player    string `json:"player"`
	Mode      int    `json:"mode"`
	Lazer     bool   `json:"lazer"`
	Mods      string `json:"mods"`
	Score     int64  `json:"score"`
	MaxCombo  int    `json:"maxCombo"`
	Counts    [7]int `json:"counts"`
	Timestamp string `json:"timestamp"`
}

func replaySummary(rp *rplpa.Replay) replayInfo {
	info := mania.GetPlayInfo(rp)

	ri := replayInfo{
		MD5:      rp.BeatmapMD5,
		Player:   rp.Username,
		Mode:     int(rp.PlayMode),
		Lazer:    info.Lazer,
		Mods:     info.ModString,
		Score:    int64(rp.Score),
		MaxCombo: int(rp.MaxCombo),
		Counts:   mania.ReplayCounts(rp),
	}

	if !rp.Timestamp.IsZero() {
		ri.Timestamp = rp.Timestamp.UTC().Format(time.RFC3339)
	}

	return ri
}

type analysis struct {
	Meta osuMeta `json:"meta"`

	Keys int     `json:"keys"`
	OD   float64 `json:"od"`
	HP   float64 `json:"hp"`

	HasReplay bool       `json:"hasReplay"`
	Replay    replayInfo `json:"replay"`

	Lazer     bool    `json:"lazer"`
	Player    string  `json:"player"`
	Mods      string  `json:"mods"`
	Speed     float64 `json:"speed"`
	Hidden    bool    `json:"hidden"`
	FadeIn    bool    `json:"fadeIn"`
	Nightcore bool    `json:"nightcore"`

	Windows [7]float64 `json:"windows"`

	// notes: col, start, end, hold, headTime, brokenTime, doneTime, headResult, tailResult
	Notes []float64 `json:"notes"`

	ScrollTimes     []float64 `json:"scrollTimes"`
	ScrollPositions []float64 `json:"scrollPositions"`
	ScrollSpeeds    []float64 `json:"scrollSpeeds"`

	// events: time, column, press
	Events []float64 `json:"events"`

	// judgements: time, column, result, offset (never for timeouts), isTail, comboBreak
	Judgements []float64 `json:"judgements"`

	// presses: time, column, note index the hitsound comes from (-1 for none)
	Presses []float64 `json:"presses"`

	// sounds per note: volume (0..1) followed by sample names. Names starting with "@" are skin samples
	// (the page synthesizes those), others are files in the beatmap folder (without extension if no "." in them).
	Sounds [][]any `json:"sounds"`

	// timeline: time, score, combo, maxCombo, accuracy, then counts Miss..Perfect (6)
	Timeline []float64 `json:"timeline"`

	FirstNote float64 `json:"firstNote"`
	LastEnd   float64 `json:"lastEnd"`

	FinalCounts [7]int  `json:"finalCounts"`
	FinalCombo  int     `json:"finalCombo"`
	FinalScore  int64   `json:"finalScore"`
	FinalAcc    float64 `json:"finalAcc"`
	Match       bool    `json:"match"`
}

func finite(v float64) float64 {
	if math.IsInf(v, 1) || math.IsNaN(v) {
		return never
	}

	if math.IsInf(v, -1) {
		return -never
	}

	return v
}

func b2f(b bool) float64 {
	if b {
		return 1
	}

	return 0
}

func analyze(osuName string) (*analysis, error) {
	data, ok := files[key(osuName)]
	if !ok {
		return nil, fmt.Errorf("file not found: %s", osuName)
	}

	m, err := mania.ParseReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	a := &analysis{Meta: parseMeta(osuName, data), Keys: m.Keys, OD: m.OD, HP: m.HP}

	var info mania.PlayInfo
	var events []mania.KeyEvent

	if replay != nil {
		info = mania.GetPlayInfo(replay)

		a.HasReplay = true
		a.Replay = replaySummary(replay)
		a.Player = replay.Username
	} else {
		info = mania.NewPlayInfo(difficulty.NewDifficulty(5, 5, 5, 5), false)
		a.Player = "Autoplay"
	}

	if info.Mirror {
		m.Mirror()
	}

	if replay != nil {
		events = mania.EventsFromReplay(replay.ReplayData, m.Keys)
	} else {
		events = mania.AutoEvents(m)
	}

	a.Lazer = info.Lazer
	a.Mods = info.ModString
	a.Speed = info.Speed

	mods := " " + strings.ToUpper(info.ModString) + " "
	a.Hidden = strings.Contains(info.ModString, "HD")
	a.FadeIn = strings.Contains(info.ModString, "FI")
	a.Nightcore = strings.Contains(mods, "NC")

	hw := mania.NewHitWindows(m.OD, info.Lazer, info.WindowMultiplier, info.Speed)
	for r := mania.Miss; r <= mania.Perfect; r++ {
		a.Windows[r] = hw.Get(r)
	}

	endTime := m.EndTime() + hw.Get(mania.Meh)*2 + 1000

	// first pass: final score, used to calibrate the live score to the one saved in the replay
	multiplier := 1.0

	if replay != nil && replay.Score > 0 {
		j := mania.NewJudge(m, events, info.Rules, hw)
		j.Update(endTime)

		if j.Score.Score > 0 {
			multiplier = float64(replay.Score) / j.Score.Score
		}
	}

	j := mania.NewJudge(m, events, info.Rules, hw)
	sp := j.Score

	snapshot := func(t float64) {
		a.Timeline = append(a.Timeline, t, sp.Score*multiplier, float64(sp.Combo), float64(sp.MaxCombo), sp.Accuracy())
		for r := mania.Miss; r <= mania.Perfect; r++ {
			a.Timeline = append(a.Timeline, float64(sp.Counts[r]))
		}
	}

	snapshot(-never)

	tailResults := make([]mania.HitResult, len(m.Notes))

	j.AddListener(func(jd mania.Judgement) {
		if jd.IsTail && jd.Note != nil {
			tailResults[jd.Note.ID] = jd.Result
		}

		a.Judgements = append(a.Judgements, jd.Time, float64(jd.Column), float64(jd.Result), finite(jd.Offset), b2f(jd.IsTail), b2f(jd.ComboBreak))
		snapshot(jd.Time)
	})

	j.AddPressListener(func(t float64, c int, n *mania.Note) {
		id := -1.0
		if n != nil {
			id = float64(n.ID)
		}

		a.Presses = append(a.Presses, t, float64(c), id)
	})

	j.AddTickListener(func(t float64, _ int) {
		snapshot(t)
	})

	j.Update(endTime)

	for _, n := range m.Notes {
		h, b, d := j.NoteTimes(n)
		a.Notes = append(a.Notes, float64(n.Column), n.Start, n.End, b2f(n.IsHold), finite(h), finite(b), finite(d), float64(j.HeadResult(n)), float64(tailResults[n.ID]))
	}

	for _, n := range m.Notes {
		a.Sounds = append(a.Sounds, noteSounds(m, n))
	}

	for _, e := range events {
		a.Events = append(a.Events, e.Time, float64(e.Column), b2f(e.Press))
	}

	sm := mania.NewScrollMap(m, true)
	a.ScrollTimes, a.ScrollPositions, a.ScrollSpeeds = sm.Segments()

	a.FirstNote = m.Notes[0].Start
	for _, n := range m.Notes {
		a.FirstNote = min(a.FirstNote, n.Start)
	}

	a.LastEnd = m.EndTime()

	a.FinalCounts = sp.Counts
	a.FinalCombo = sp.MaxCombo
	a.FinalScore = int64(math.Round(sp.Score * multiplier))
	a.FinalAcc = sp.Accuracy()

	if replay != nil {
		a.Match = a.FinalCounts == a.Replay.Counts
	}

	return a, nil
}

// --- JS glue ---

func bytesFromJS(v js.Value) []byte {
	b := make([]byte, v.Get("length").Int())
	js.CopyBytesToGo(b, v)

	return b
}

func result(v any, err error) any {
	if err != nil {
		return js.ValueOf(map[string]any{"error": err.Error()})
	}

	data, err := json.Marshal(v)
	if err != nil {
		return js.ValueOf(map[string]any{"error": err.Error()})
	}

	return js.ValueOf(string(data))
}

func safe(f func(args []js.Value) any) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) (ret any) {
		defer func() {
			if r := recover(); r != nil {
				ret = js.ValueOf(map[string]any{"error": fmt.Sprint(r)})
			}
		}()

		return f(args)
	})
}

func main() {
	api := js.Global().Get("Object").New()

	api.Set("reset", safe(func(args []js.Value) any {
		files = map[string][]byte{}
		names = map[string]string{}
		replay = nil

		return nil
	}))

	api.Set("addFile", safe(func(args []js.Value) any {
		return result(nil, addFile(args[0].String(), bytesFromJS(args[1])))
	}))

	api.Set("setReplay", safe(func(args []js.Value) any {
		if args[0].IsNull() || args[0].IsUndefined() {
			replay = nil
			return result(nil, nil)
		}

		rp, err := rplpa.ParseReplay(bytesFromJS(args[0]))
		if err != nil {
			return result(nil, fmt.Errorf("can't read replay: %w", err))
		}

		if rp.PlayMode != 3 {
			return result(nil, fmt.Errorf("this is not an osu!mania replay (mode %d)", rp.PlayMode))
		}

		replay = rp

		return result(replaySummary(rp), nil)
	}))

	api.Set("listMaps", safe(func(args []js.Value) any {
		return result(listMaps(), nil)
	}))

	api.Set("analyze", safe(func(args []js.Value) any {
		return result(analyze(args[0].String()))
	}))

	api.Set("getFile", safe(func(args []js.Value) any {
		d, _ := findFile(args[0].String(), args[1].String())
		if d == nil {
			return js.Null()
		}

		arr := js.Global().Get("Uint8Array").New(len(d))
		js.CopyBytesToJS(arr, d)

		return arr
	}))

	js.Global().Set("maniaCore", api)
	js.Global().Call("dispatchEvent", js.Global().Get("Event").New("maniacoreready"))

	select {}
}

var sampleSets = [...]string{"normal", "normal", "soft", "drum"}

// noteSounds resolves which samples a note plays, following osu!stable's rules.
func noteSounds(m *mania.Map, n *mania.Note) []any {
	tp := m.TimingPointAt(n.Start)

	vol := n.Volume
	if vol <= 0 {
		vol = tp.Volume
	}

	if vol <= 0 {
		vol = 1
	}

	if n.Filename != "" {
		return []any{vol, n.Filename}
	}

	set := n.SampleSet
	if set <= 0 || set > 3 {
		set = tp.SampleSet
	}

	if set <= 0 || set > 3 {
		set = 1
	}

	add := n.AdditionSet
	if add <= 0 || add > 3 {
		add = set
	}

	idx := n.CustomIndex
	if idx <= 0 {
		idx = tp.SampleIndex
	}

	prefix, suffix := "", ""

	switch {
	case idx <= 0:
		prefix = "@" // skin sample
	case idx > 1:
		suffix = strconv.Itoa(idx)
	}

	out := []any{vol, prefix + sampleSets[set] + "-hitnormal" + suffix}

	for _, h := range []struct {
		bit  int
		name string
	}{{2, "whistle"}, {4, "finish"}, {8, "clap"}} {
		if n.HitSound&h.bit > 0 {
			out = append(out, prefix+sampleSets[add]+"-hit"+h.name+suffix)
		}
	}

	return out
}
