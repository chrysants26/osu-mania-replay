package mania

import (
	"math"
)

// ScoreProcessor tracks counts, combo, accuracy and score. osu!stable plays use ScoreV1 rules,
// osu!lazer plays use lazer's standardised scoring.
type ScoreProcessor struct {
	rules Rules

	Counts        [Perfect + 1]int
	Combo         int
	MaxCombo      int
	Judged        int
	MaxJudgements int

	Score float64

	multiplier float64

	// ScoreV1
	bonus float64

	// lazer
	comboPortion    float64
	maxComboPortion float64
	baseScore       float64
	maxBaseScore    float64
}

func NewScoreProcessor(m *Map, rules Rules) *ScoreProcessor {
	sp := &ScoreProcessor{rules: rules, multiplier: 1, bonus: 100}

	sp.MaxJudgements = m.NoteCount + m.HoldCount
	if !rules.SingleHoldJudgement {
		sp.MaxJudgements += m.HoldCount
	}

	if rules.Lazer {
		for k := 1; k <= sp.MaxJudgements; k++ {
			sp.maxComboPortion += 305 * lazerComboFactor(k)
		}
	}

	return sp
}

// SetMultiplier sets the mod score multiplier.
func (sp *ScoreProcessor) SetMultiplier(mult float64) {
	sp.multiplier = mult
	sp.recalculate()
}

func lazerComboFactor(combo int) float64 {
	return math.Min(math.Max(0.5, math.Log(float64(combo))/math.Log(4)), math.Log(400)/math.Log(4))
}

func lazerBase(r HitResult) float64 {
	switch r {
	case Perfect:
		return 305
	case Great:
		return 300
	case Good:
		return 200
	case Ok:
		return 100
	case Meh:
		return 50
	}

	return 0
}

func (sp *ScoreProcessor) Add(j Judgement) {
	if j.ComboBreak {
		sp.Combo = 0
		return
	}

	sp.Counts[j.Result]++
	sp.Judged++

	if j.Result == Miss {
		sp.Combo = 0
	} else {
		sp.Combo++
		sp.MaxCombo = max(sp.MaxCombo, sp.Combo)
	}

	if sp.rules.Lazer {
		sp.baseScore += lazerBase(j.Result)
		sp.maxBaseScore += 305

		if j.Result > Miss {
			sp.comboPortion += lazerBase(j.Result) * lazerComboFactor(sp.Combo)
		}
	} else {
		sp.addV1(j.Result)
	}

	sp.recalculate()
}

func (sp *ScoreProcessor) addV1(r HitResult) {
	var hitValue, bonusValue, bonusAdd, punish float64

	switch r {
	case Perfect:
		hitValue, bonusValue, bonusAdd = 320, 32, 2
	case Great:
		hitValue, bonusValue, bonusAdd = 300, 32, 1
	case Good:
		hitValue, bonusValue, punish = 200, 16, 8
	case Ok:
		hitValue, bonusValue, punish = 100, 8, 24
	case Meh:
		hitValue, bonusValue, punish = 50, 4, 44
	case Miss:
		punish = math.Inf(1)
	}

	sp.bonus = min(max(sp.bonus+bonusAdd-punish, 0), 100)

	perNote := 1000000.0 * 0.5 / float64(max(sp.MaxJudgements, 1))

	sp.baseScore += perNote * hitValue / 320
	sp.comboPortion += perNote * bonusValue * math.Sqrt(sp.bonus) / 320
}

func (sp *ScoreProcessor) recalculate() {
	if sp.rules.Lazer {
		if sp.MaxJudgements == 0 || sp.maxComboPortion == 0 {
			sp.Score = 0
			return
		}

		acc := sp.Accuracy()
		progress := float64(sp.Judged) / float64(sp.MaxJudgements)

		sp.Score = sp.multiplier * (150000*sp.comboPortion/sp.maxComboPortion + 850000*math.Pow(acc, 2+2*acc)*progress)
	} else {
		sp.Score = sp.multiplier * (sp.baseScore + sp.comboPortion)
	}
}

// Accuracy is in 0..1 range.
func (sp *ScoreProcessor) Accuracy() float64 {
	if sp.Judged == 0 {
		return 1
	}

	c := sp.Counts

	if sp.rules.Lazer {
		return sp.baseScore / sp.maxBaseScore
	}

	return float64(50*c[Meh]+100*c[Ok]+200*c[Good]+300*(c[Great]+c[Perfect])) / float64(300*sp.Judged)
}

// CountsAccuracy computes accuracy from final judgement counts (e.g. the ones saved in a replay).
func CountsAccuracy(c [Perfect + 1]int, lazer bool) float64 {
	total := 0
	for r := Miss; r <= Perfect; r++ {
		total += c[r]
	}

	if total == 0 {
		return 1
	}

	if lazer {
		base := 0.0
		for r := Miss; r <= Perfect; r++ {
			base += lazerBase(r) * float64(c[r])
		}

		return base / float64(305*total)
	}

	return float64(50*c[Meh]+100*c[Ok]+200*c[Good]+300*(c[Great]+c[Perfect])) / float64(300*total)
}

// Grade returns the osu! rank letter.
func (sp *ScoreProcessor) Grade() string {
	acc := sp.Accuracy()

	switch {
	case acc >= 1:
		return "SS"
	case acc > 0.95:
		return "S"
	case acc > 0.9:
		return "A"
	case acc > 0.8:
		return "B"
	case acc > 0.7:
		return "C"
	}

	return "D"
}

// AddTick adds combo from an osu!stable hold note tick.
func (sp *ScoreProcessor) AddTick() {
	sp.Combo++
	sp.MaxCombo = max(sp.MaxCombo, sp.Combo)
}
