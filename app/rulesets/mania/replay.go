package mania

import (
	"strings"

	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/rplpa"
)

// PlayInfo describes how a replay should be judged.
type PlayInfo struct {
	Lazer            bool
	Mods             difficulty.Modifier
	ModString        string
	Speed            float64
	WindowMultiplier float64
	Mirror           bool
	Rules            Rules
}

// IsLazer reports whether the replay was made in osu!lazer.
func IsLazer(rp *rplpa.Replay) bool {
	return rp.OsuVersion >= 30000000
}

func DefaultRules(lazer bool) Rules {
	if lazer {
		return Rules{Lazer: true, SingleHoldJudgement: false, HoldPastEndIsPerfect: false}
	}

	return Rules{Lazer: false, SingleHoldJudgement: true, HoldPastEndIsPerfect: false, HoldTickInterval: 100}
}

// NewPlayInfo builds judging parameters from already parsed mods.
func NewPlayInfo(diff *difficulty.Difficulty, lazer bool) PlayInfo {
	info := PlayInfo{
		Lazer:            lazer,
		Mods:             diff.Mods,
		Speed:            diff.GetSpeed(),
		WindowMultiplier: 1,
		Mirror:           diff.CheckModActive(difficulty.Mirror),
		Rules:            DefaultRules(lazer),
	}

	if diff.CheckModActive(difficulty.HardRock) {
		info.WindowMultiplier = 1 / 1.4
	} else if diff.CheckModActive(difficulty.Easy) {
		info.WindowMultiplier = 1.4
	}

	info.ModString = strings.TrimSpace(diff.GetModString())

	return info
}

// GetPlayInfo extracts judging parameters from a replay.
func GetPlayInfo(rp *rplpa.Replay) PlayInfo {
	lazer := IsLazer(rp)

	diff := difficulty.NewDifficulty(5, 5, 5, 5)

	if rp.ScoreInfo != nil && len(rp.ScoreInfo.Mods) > 0 {
		mods := make([]rplpa.ModInfo, 0, len(rp.ScoreInfo.Mods))
		for _, m := range rp.ScoreInfo.Mods {
			mods = append(mods, *m)
		}

		diff.SetMods2(mods)
	} else {
		diff.SetMods(difficulty.Modifier(rp.Mods))
	}

	return NewPlayInfo(diff, lazer)
}

// ReplayCounts returns the hit counts saved in the replay.
func ReplayCounts(rp *rplpa.Replay) (c [Perfect + 1]int) {
	if rp.ScoreInfo != nil && len(rp.ScoreInfo.Statistics) > 0 {
		s := rp.ScoreInfo.Statistics

		c[Perfect] = int(s[rplpa.LazerPerfect])
		c[Great] = int(s[rplpa.LazerGreat])
		c[Good] = int(s[rplpa.LazerGood])
		c[Ok] = int(s[rplpa.LazerOk])
		c[Meh] = int(s[rplpa.LazerMeh])
		c[Miss] = int(s[rplpa.LazerMiss])

		return
	}

	c[Perfect] = int(rp.CountGeki)
	c[Great] = int(rp.Count300)
	c[Good] = int(rp.CountKatu)
	c[Ok] = int(rp.Count100)
	c[Meh] = int(rp.Count50)
	c[Miss] = int(rp.CountMiss)

	return
}
