package settings

var Mania = initMania()

func initMania() *mania {
	return &mania{
		ScrollSpeed:          25,
		UseScrollVelocity:    true,
		DownScroll:           true,
		ColumnWidth:          85,
		NoteHeight:           32,
		HitPosition:          0.86,
		PlayfieldX:           0.5,
		StageDim:             0.85,
		ShowHitError:         true,
		ShowJudgementCounter: true,
		ShowKeyOverlay:       true,
	}
}

type mania struct {
	// Same scale as osu!lazer: a note takes 11485/ScrollSpeed ms (real time) to travel the whole stage
	ScrollSpeed float64 `min:"1" max:"40" format:"%.0f" tooltip:"Same scale as osu!lazer. Higher = faster notes"`

	// Apply beatmap's scroll velocity and BPM changes
	UseScrollVelocity bool `label:"Use beatmap scroll velocity" tooltip:"Applies SV and BPM changes like osu!stable does by default"`

	DownScroll bool `label:"Down scroll" tooltip:"Notes fall from the top. Disable for up scroll"`

	// Column width in pixels at 1080p
	ColumnWidth float64 `min:"20" max:"200" format:"%.0fpx"`

	// Note height in pixels at 1080p
	NoteHeight float64 `min:"4" max:"100" format:"%.0fpx"`

	// Judgement line position as a fraction of screen height (measured from the top in down scroll)
	HitPosition float64 `label:"Judgement line position" min:"0.5" max:"1" format:"%.2f"`

	// Horizontal stage position, 0.5 = centre
	PlayfieldX float64 `label:"Stage position" min:"0" max:"1" format:"%.2f"`

	// Opacity of the stage background
	StageDim float64 `label:"Stage background opacity" min:"0" max:"1" format:"%.2f"`

	ShowHitError         bool `label:"Show hit error meter"`
	ShowJudgementCounter bool `label:"Show judgement counter"`
	ShowKeyOverlay       bool `label:"Show key press counter"`
}
