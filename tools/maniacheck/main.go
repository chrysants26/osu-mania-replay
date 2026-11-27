// maniacheck validates danser's osu!mania judging against the hit counts stored in replay files.
//
// Usage: go run ./tools/maniacheck -songs "F:/osu!/Songs" replay1.osr replay2.osr ...
package main

import (
	"crypto/md5"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wieku/danser-go/app/rulesets/mania"
	"github.com/wieku/rplpa"
)

func main() {
	songs := flag.String("songs", "", "osu! Songs directory")
	flag.Parse()

	index := map[string]string{}

	_ = filepath.WalkDir(*songs, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".osu") {
			return nil
		}

		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()

		h := md5.New()
		_, _ = io.Copy(h, f)
		index[hex.EncodeToString(h.Sum(nil))] = path

		return nil
	})

	for _, rPath := range flag.Args() {
		check(rPath, index)
	}
}

func check(rPath string, index map[string]string) {
	fmt.Println("==", filepath.Base(rPath))

	data, err := os.ReadFile(rPath)
	if err != nil {
		fmt.Println("  read error:", err)
		return
	}

	rp, err := rplpa.ParseReplay(data)
	if err != nil {
		fmt.Println("  parse error:", err)
		return
	}

	mapPath, ok := index[strings.ToLower(rp.BeatmapMD5)]
	if !ok {
		fmt.Println("  beatmap not found:", rp.BeatmapMD5)
		return
	}

	m, err := mania.ParseFile(mapPath)
	if err != nil {
		fmt.Println("  map error:", err)
		return
	}

	info := mania.GetPlayInfo(rp)

	fmt.Printf("  map: %s\n  keys=%d od=%.1f notes=%d holds=%d lazer=%v mods=%v speed=%.2f\n",
		filepath.Base(mapPath), m.Keys, m.OD, m.NoteCount, m.HoldCount, info.Lazer, info.ModString, info.Speed)

	want := mania.ReplayCounts(rp)
	fmt.Printf("  replay : %s  maxcombo=%d score=%d\n", fmtCounts(want), rp.MaxCombo, rp.Score)

	if info.Mirror {
		m.Mirror()
	}

	events := mania.EventsFromReplay(rp.ReplayData, m.Keys)

	type variant struct {
		name  string
		rules mania.Rules
	}

	variants := []variant{
		{"default", info.Rules},
	}

	alt := info.Rules
	alt.HoldPastEndIsPerfect = !alt.HoldPastEndIsPerfect
	variants = append(variants, variant{"holdPastEnd flipped", alt})

	alt2 := info.Rules
	alt2.SingleHoldJudgement = !alt2.SingleHoldJudgement
	variants = append(variants, variant{"singleHold flipped", alt2})

	for _, v := range variants {
		mc := m.Clone()
		j := mania.NewJudge(mc, events, v.rules, mania.NewHitWindows(mc.OD, v.rules.Lazer, info.WindowMultiplier, info.Speed))
		j.Update(mc.EndTime() + 10000)

		got := j.Score.Counts
		fmt.Printf("  %-20s: %s  maxcombo=%d acc=%.2f%% score=%.0f  diff=%d\n", v.name, fmtCounts(got), j.Score.MaxCombo, j.Score.Accuracy()*100, j.Score.Score, countDiff(got, want))
	}
}

func fmtCounts(c [mania.Perfect + 1]int) string {
	return fmt.Sprintf("MAX=%d 300=%d 200=%d 100=%d 50=%d miss=%d", c[mania.Perfect], c[mania.Great], c[mania.Good], c[mania.Ok], c[mania.Meh], c[mania.Miss])
}

func countDiff(a, b [mania.Perfect + 1]int) int {
	d := 0

	for i := range a {
		x := a[i] - b[i]
		if x < 0 {
			x = -x
		}

		d += x
	}

	return d
}
