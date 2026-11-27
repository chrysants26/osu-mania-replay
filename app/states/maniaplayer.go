package states

import (
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/wieku/rplpa"

	"github.com/wieku/danser-go/app/audio"
	"github.com/wieku/danser-go/app/beatmap"
	"github.com/wieku/danser-go/app/beatmap/difficulty"
	"github.com/wieku/danser-go/app/bmath"
	camera2 "github.com/wieku/danser-go/app/bmath/camera"
	"github.com/wieku/danser-go/app/discord"
	"github.com/wieku/danser-go/app/graphics"
	"github.com/wieku/danser-go/app/rulesets/mania"
	"github.com/wieku/danser-go/app/settings"
	"github.com/wieku/danser-go/app/states/components/common"
	"github.com/wieku/danser-go/app/utils"
	"github.com/wieku/danser-go/framework/bass"
	"github.com/wieku/danser-go/framework/frame"
	"github.com/wieku/danser-go/framework/goroutines"
	batch2 "github.com/wieku/danser-go/framework/graphics/batch"
	"github.com/wieku/danser-go/framework/graphics/font"
	"github.com/wieku/danser-go/framework/graphics/texture"
	"github.com/wieku/danser-go/framework/math/animation"
	"github.com/wieku/danser-go/framework/math/animation/easing"
	color2 "github.com/wieku/danser-go/framework/math/color"
	"github.com/wieku/danser-go/framework/math/mutils"
	"github.com/wieku/danser-go/framework/math/scaling"
	"github.com/wieku/danser-go/framework/math/vector"
	"github.com/wieku/danser-go/framework/platform/gcontext"
	"github.com/wieku/danser-go/framework/qpc"
)

// Playable is implemented by both the osu!standard and osu!mania players, used by the record/screenshot loops.
type Playable interface {
	State
	Update(delta float64) bool
	GetTime() float64
	GetTimeOffset() float64
	GetRunningTime() float64
}

type maniaHitError struct {
	time   float64
	offset float64
	result mania.HitResult
}

// ManiaPlayer renders osu!mania replays and autoplay.
type ManiaPlayer struct {
	mutex sync.Mutex

	bMap *beatmap.BeatMap
	mMap *mania.Map

	judge  *mania.Judge
	scroll *mania.ScrollMap
	info   mania.PlayInfo

	replay     *rplpa.Replay
	playerName string

	batch      *batch2.QuadBatch
	font       *font.Font
	background *common.Background
	bgCamera   *camera2.Camera
	uiCamera   *camera2.Camera
	pixel      texture.TextureRegion

	musicPlayer bass.ITrack

	lastMusicPos float64
	progressMsF  float64
	rawPositionF float64

	startPoint  float64
	startPointE float64
	startOffset float64
	start       bool

	MapEnd      float64
	RunningTime float64
	mapEndL     float64

	realTime float64

	dimGlider    *bmath.DimGlider
	blurGlider   *bmath.DimGlider
	hudGlider    *animation.Glider
	volumeGlider *animation.Glider
	speedGlider  *animation.Glider
	pitchGlider  *animation.Glider
	epiGlider    *animation.Glider
	resultGlider *animation.Glider
	Epi          *texture.TextureRegion

	updateLimiter *frame.Limiter

	ScaledWidth  float64
	ScaledHeight float64

	// visual state, guarded by mutex
	lastResult     mania.HitResult
	lastResultTime float64
	lastComboTime  float64
	hitErrors      []maniaHitError
	keyCounts      []int
	drawStart      []int

	muteSounds  bool
	sampleCache map[string]*bass.Sample

	mapFirstNote float64
	mapLastEnd   float64
}

// NewManiaPlayer creates the mania player. replayPath may be empty for autoplay.
func NewManiaPlayer(beatMap *beatmap.BeatMap, replayPath string) *ManiaPlayer {
	player := &ManiaPlayer{
		bMap:        beatMap,
		sampleCache: make(map[string]*bass.Sample),
	}

	graphics.LoadTextures()

	player.pixel = graphics.Pixel.GetRegion()

	if settings.Graphics.Experimental.UsePersistentBuffers {
		player.batch = batch2.NewQuadBatchPersistent()
	} else {
		player.batch = batch2.NewQuadBatch()
	}

	player.font = font.GetFont("Quicksand Bold")

	mMap, err := mania.ParseFile(filepath.Join(settings.General.GetSongsDir(), beatMap.Dir, beatMap.File))
	if err != nil {
		panic(fmt.Sprintf("Failed to load osu!mania beatmap: %s", err))
	}

	player.mMap = mMap

	var events []mania.KeyEvent

	lazer := beatMap.Diff.CheckModActive(difficulty.Lazer)

	if replayPath != "" {
		data, err := os.ReadFile(replayPath)
		if err != nil {
			panic(err)
		}

		player.replay, err = rplpa.ParseReplay(data)
		if err != nil {
			panic(err)
		}

		lazer = mania.IsLazer(player.replay)
		player.playerName = player.replay.Username
	} else {
		player.playerName = "Autoplay"
	}

	player.info = mania.NewPlayInfo(beatMap.Diff, lazer)

	if player.info.Mirror {
		mMap.Mirror()
	}

	if player.replay != nil {
		events = mania.EventsFromReplay(player.replay.ReplayData, mMap.Keys)
	} else {
		events = mania.AutoEvents(mMap)
	}

	hw := mania.NewHitWindows(mMap.OD, player.info.Rules.Lazer, player.info.WindowMultiplier, player.info.Speed)

	player.judge = mania.NewJudge(mMap, events, player.info.Rules, hw)
	player.judge.AddListener(player.onJudgement)
	player.judge.AddPressListener(player.onPress)

	player.calibrateScore(events, hw)

	player.scroll = mania.NewScrollMap(mMap, settings.Mania.UseScrollVelocity)

	player.keyCounts = make([]int, mMap.Keys)
	player.drawStart = make([]int, mMap.Keys)

	player.mapFirstNote = mMap.Notes[0].Start
	player.mapLastEnd = mMap.EndTime()

	discord.SetMap(beatMap.Artist, beatMap.Name, beatMap.Difficulty)

	log.Println(fmt.Sprintf("Playing (osu!mania %dK): %s - %s [%s] | player: %s | mods: %s | lazer: %v",
		mMap.Keys, beatMap.Artist, beatMap.Name, beatMap.Difficulty, player.playerName, player.info.ModString, lazer))

	var track *bass.TrackBass
	if fPath, err2 := beatMap.GetAudioFile(); err2 == nil {
		track = bass.NewTrack(fPath)
	}

	if track == nil {
		log.Println("Failed to create music stream, creating a dummy stream...")
		player.musicPlayer = bass.NewTrackVirtual(player.mapLastEnd/1000 + 1)
	} else {
		player.musicPlayer = track
	}

	player.Epi, err = utils.LoadTextureToAtlas(graphics.Atlas, "assets/textures/warning.png")
	if err != nil {
		log.Println(err)
	}

	player.background = common.NewBackground(true)
	player.background.SetBeatmap(beatMap, true, true)

	player.bgCamera = camera2.NewCamera()
	player.bgCamera.SetOsuViewport(int(settings.Graphics.GetWidth()), int(settings.Graphics.GetHeight()), 1, false, false)
	player.bgCamera.Update()

	player.ScaledHeight = 1080.0
	player.ScaledWidth = player.ScaledHeight * settings.Graphics.GetAspectRatio()

	player.uiCamera = camera2.NewCamera()
	player.uiCamera.SetViewport(int(player.ScaledWidth), int(player.ScaledHeight), true)
	player.uiCamera.SetViewportF(0, int(player.ScaledHeight), int(player.ScaledWidth), 0)
	player.uiCamera.Update()

	player.setupTimeline()

	if settings.RECORD {
		return player
	}

	goroutines.RunOS(func() {
		var lastTimeNano = qpc.GetNanoTime()

		for !gcontext.ShouldClose() {
			currentTimeNano := qpc.GetNanoTime()

			delta := float64(currentTimeNano-lastTimeNano) / 1000000.0

			musicState := player.musicPlayer.GetState()

			speed := 1.0

			if musicState == bass.MusicStopped {
				if player.rawPositionF < player.startPointE || player.start {
					player.rawPositionF += delta
				} else {
					speed = settings.SPEED * player.bMap.Diff.GetSpeed()
					player.rawPositionF += delta * speed
				}
			} else {
				musicPos := player.musicPlayer.GetPosition() * 1000
				speed = player.musicPlayer.GetSpeed()

				if musicPos != player.lastMusicPos || musicState == bass.MusicPaused {
					player.rawPositionF = musicPos
					player.lastMusicPos = musicPos
				} else if musicPos > 1 {
					player.rawPositionF += delta * speed
				}
			}

			platformOffset := 0.0
			if runtime.GOOS == "windows" {
				platformOffset = windowsOffset
			}

			player.progressMsF = player.rawPositionF + (platformOffset+float64(settings.Audio.Offset))*speed - player.versionOffset() - float64(settings.LOCALOFFSET)

			player.updateMain(delta)

			lastTimeNano = currentTimeNano

			player.updateLimiter.Sync()
		}

		player.musicPlayer.Stop()
		bass.StopLoops()
	})

	return player
}

func (player *ManiaPlayer) versionOffset() float64 {
	if player.bMap.Version < 5 {
		return 24
	}

	return 0
}

// calibrateScore runs the whole play once to scale the live score so it ends exactly at the replay's score.
// This compensates for mod multipliers and small scoring differences between game versions.
func (player *ManiaPlayer) calibrateScore(events []mania.KeyEvent, hw mania.HitWindows) {
	if player.replay == nil || player.replay.Score <= 0 {
		return
	}

	sim := mania.NewJudge(player.mMap.Clone(), events, player.info.Rules, hw)
	sim.Update(player.mMap.EndTime() + 100000)

	want := mania.ReplayCounts(player.replay)
	got := sim.Score.Counts

	matched := want == got
	log.Println(fmt.Sprintf("osu!mania judgement check: replay %v, danser %v (match: %v)", want[mania.Miss:], got[mania.Miss:], matched))

	if sim.Score.Score > 0 {
		mult := float64(player.replay.Score) / sim.Score.Score
		if mult > 0.05 && mult < 5 {
			player.judge.Score.SetMultiplier(mult)
		}
	}
}

func (player *ManiaPlayer) visibleSpan() float64 {
	return 11485 / mutils.Clamp(settings.Mania.ScrollSpeed, 1, 40) * player.bMap.Diff.GetSpeed()
}

func (player *ManiaPlayer) setupTimeline() {
	player.volumeGlider = animation.NewGlider(1)
	player.speedGlider = animation.NewGlider(1)
	player.pitchGlider = animation.NewGlider(1)

	player.hudGlider = animation.NewGlider(0)
	player.hudGlider.SetEasing(easing.OutQuad)

	player.dimGlider = bmath.NewDimGlider(0)
	player.dimGlider.SetEasing(easing.OutQuad)

	player.blurGlider = bmath.NewDimGlider(0)
	player.blurGlider.SetEasing(easing.OutQuad)

	player.epiGlider = animation.NewGlider(0)
	player.resultGlider = animation.NewGlider(0)

	settings.SKIP = settings.SKIP || settings.Gameplay.AlwaysSkipIntro

	preempt := min(1800, player.visibleSpan())

	settings.START = min(settings.START, (player.mMap.Notes[len(player.mMap.Notes)-1].Start-1)/1000)

	skipTime := 0.0
	if settings.SKIP {
		skipTime = player.mapFirstNote
	}

	skipTime = max(skipTime, settings.START*1000) - preempt

	beatmapStart := max(player.mapFirstNote, settings.START*1000) - preempt
	beatmapEnd := player.mapLastEnd + player.judge.Windows().Get(mania.Meh)*1.5 + 100

	if !math.IsInf(settings.END, 1) {
		beatmapEnd = min(settings.END*1000, beatmapEnd)
	}

	startOffset := 0.0

	if max(0, skipTime) > 0.01 {
		startOffset = skipTime
		player.startPoint = max(0, startOffset)

		player.volumeGlider.SetValue(0.0)
		player.volumeGlider.AddEvent(skipTime, skipTime+player.bMap.Diff.TimeFadeIn, 1.0)

		player.muteSounds = true
		player.judge.Update(startOffset)
		player.muteSounds = false

		player.hitErrors = player.hitErrors[:0]
		player.lastResult = mania.None
	} else {
		startOffset = -preempt
	}

	player.startPointE = startOffset

	startOffset += -settings.Playfield.LeadInHold * 1000

	player.dimGlider.AddEvent(startOffset-500, startOffset, bmath.Intro)
	player.blurGlider.AddEvent(startOffset-500, startOffset, bmath.Intro)
	player.hudGlider.AddEvent(startOffset-500, startOffset, 1.0)

	player.dimGlider.AddEvent(beatmapStart, beatmapStart+1000, bmath.Normal)
	player.blurGlider.AddEvent(beatmapStart, beatmapStart+1000, bmath.Normal)

	fadeOut := settings.Playfield.FadeOutTime * 1000

	if settings.Gameplay.ShowResultsScreen {
		beatmapEnd += 1000
		fadeOut = 250
	}

	player.dimGlider.AddEventV(beatmapEnd, beatmapEnd+fadeOut, 0.0, bmath.Absolute)
	player.hudGlider.AddEvent(beatmapEnd, beatmapEnd+fadeOut, 0.0)

	player.mapEndL = beatmapEnd + fadeOut
	player.MapEnd = beatmapEnd + fadeOut

	if settings.Gameplay.ShowResultsScreen {
		player.resultGlider.AddEvent(player.mapEndL, player.mapEndL+500, 1.0)

		player.MapEnd += (settings.Gameplay.ResultsScreenTime + 1) * 1000
		if player.MapEnd < player.musicPlayer.GetLength()*1000 {
			player.volumeGlider.AddEvent(player.MapEnd-settings.Gameplay.ResultsScreenTime*1000-500, player.MapEnd, 0.0)
		}
	} else {
		player.volumeGlider.AddEvent(beatmapEnd, beatmapEnd+fadeOut, 0.0)
	}

	player.MapEnd += 100

	player.musicPlayer.AddSilence(max(0, player.MapEnd/1000-player.musicPlayer.GetLength()))

	if settings.Playfield.SeizureWarning.Enabled {
		am := max(1000, settings.Playfield.SeizureWarning.Duration*1000)
		startOffset -= am
		player.epiGlider.AddEvent(startOffset, startOffset+500, 1.0)
		player.epiGlider.AddEvent(startOffset+am-500, startOffset+am, 0.0)
	}

	startOffset -= max(settings.Playfield.LeadInTime*1000, 1000)

	player.startOffset = startOffset
	player.progressMsF = startOffset
	player.rawPositionF = startOffset

	player.RunningTime = player.MapEnd - startOffset

	for _, p := range player.bMap.Pauses {
		startTime := p.GetStartTime()
		endTime := p.GetEndTime()

		speed := settings.SPEED * player.bMap.Diff.GetSpeed()

		if endTime-startTime < 1000*speed || endTime < player.startPoint || startTime > player.MapEnd {
			continue
		}

		player.dimGlider.AddEvent(startTime, startTime+1000*speed, bmath.Break)
		player.blurGlider.AddEvent(startTime, startTime+1000*speed, bmath.Break)
		player.dimGlider.AddEvent(endTime, endTime+1000*speed, bmath.Normal)
		player.blurGlider.AddEvent(endTime, endTime+1000*speed, bmath.Normal)
	}

	player.background.SetTrack(player.musicPlayer)
	player.background.Update(player.progressMsF, settings.Graphics.GetWidthF()/2, settings.Graphics.GetHeightF()/2)

	player.updateLimiter = frame.NewLimiter(1000)
}

func (player *ManiaPlayer) onJudgement(j mania.Judgement) {
	if j.ComboBreak {
		return
	}

	player.lastResult = j.Result
	player.lastResultTime = j.Time

	if j.Result > mania.Miss {
		player.lastComboTime = j.Time
	}

	if !math.IsNaN(j.Offset) && j.Result > mania.Miss {
		player.hitErrors = append(player.hitErrors, maniaHitError{time: j.Time, offset: j.Offset, result: j.Result})
	}
}

func (player *ManiaPlayer) onPress(time float64, column int, note *mania.Note) {
	player.keyCounts[column]++

	if player.muteSounds || note == nil || time > player.mapEndL {
		return
	}

	point := player.bMap.Timings.GetPointAt(note.Start)

	volume := point.SampleVolume
	if note.Volume > 0 {
		volume = note.Volume
	}

	if note.Filename != "" && !settings.Audio.IgnoreBeatmapSamples {
		if sample := player.getKeysound(note.Filename); sample != nil {
			if settings.Audio.IgnoreBeatmapSampleVolume {
				volume = 1
			}

			sample.PlayRVPos(max(volume, 0.08), 0)

			return
		}
	}

	index := note.CustomIndex
	if index == 0 {
		index = point.SampleIndex
	}

	sampleSet := note.SampleSet
	if sampleSet == 0 {
		sampleSet = point.SampleSet
	}

	audio.PlaySample(sampleSet, note.AdditionSet, note.HitSound, index, volume, int64(note.ID), 256)
}

func (player *ManiaPlayer) getKeysound(name string) *bass.Sample {
	if s, ok := player.sampleCache[name]; ok {
		return s
	}

	var sample *bass.Sample

	if path, err := player.bMap.GetRelatedFile(name); err == nil {
		sample = bass.NewSample(path)
	}

	player.sampleCache[name] = sample

	return sample
}

func (player *ManiaPlayer) Update(delta float64) bool {
	speed := 1.0

	if player.musicPlayer.GetState() == bass.MusicPlaying {
		speed = player.musicPlayer.GetSpeed()
	} else if !(player.progressMsF < player.startPointE || player.start) {
		speed = settings.SPEED * player.bMap.Diff.GetSpeed()
	}

	player.rawPositionF += delta * speed

	player.progressMsF = player.rawPositionF - player.versionOffset() - float64(settings.LOCALOFFSET)

	player.updateMain(delta)

	if player.progressMsF >= player.MapEnd {
		player.musicPlayer.Stop()
		bass.StopLoops()

		return true
	}

	return false
}

func (player *ManiaPlayer) GetTime() float64 {
	return player.progressMsF
}

func (player *ManiaPlayer) GetTimeOffset() float64 {
	return player.progressMsF - player.startOffset
}

func (player *ManiaPlayer) GetRunningTime() float64 {
	return player.RunningTime
}

func (player *ManiaPlayer) updateMain(delta float64) {
	player.realTime += delta

	if player.rawPositionF >= player.startPoint && !player.start {
		player.musicPlayer.Play()
		player.musicPlayer.SetPosition(player.startPoint / 1000)

		discord.SetDuration(int64((player.mapEndL-player.musicPlayer.GetPosition()*1000)/(settings.SPEED*player.bMap.Diff.GetSpeed()) + (player.MapEnd - player.mapEndL)))

		player.start = true
	}

	player.speedGlider.Update(player.progressMsF)
	player.pitchGlider.Update(player.progressMsF)

	speedAdjust := mutils.Lerp(1, settings.SPEED, player.speedGlider.GetValue())
	freqAdjust := 1.0

	speedVal := mutils.Lerp(1, player.bMap.Diff.GetSpeed(), player.speedGlider.GetValue())
	if player.bMap.Diff.AdjustsPitch() {
		freqAdjust = speedVal
	} else {
		speedAdjust *= speedVal
	}

	player.musicPlayer.SetTempo(speedAdjust)
	player.musicPlayer.SetPitch(mutils.Lerp(1, settings.PITCH, player.pitchGlider.GetValue()))
	player.musicPlayer.SetRelativeFrequency(freqAdjust)

	player.mutex.Lock()
	player.judge.Update(player.progressMsF)
	player.mutex.Unlock()

	player.musicPlayer.Update()

	player.background.Update(player.progressMsF, 0, 0)

	bgDim := settings.Playfield.Background.Dim
	blurDim := settings.Playfield.Background.Blur.Values

	player.dimGlider.Update(player.progressMsF, 1-bgDim.Intro, 1-bgDim.Normal, 1-bgDim.Breaks)
	player.blurGlider.Update(player.progressMsF, blurDim.Intro, blurDim.Normal, blurDim.Breaks)

	player.epiGlider.Update(player.progressMsF)
	player.hudGlider.Update(player.progressMsF)
	player.volumeGlider.Update(player.progressMsF)
	player.resultGlider.Update(player.progressMsF)

	if player.musicPlayer.GetState() == bass.MusicPlaying {
		player.musicPlayer.SetVolumeRelative(player.volumeGlider.GetValue())
	}
}

func (player *ManiaPlayer) Draw(float64) {
	time := player.progressMsF

	bgAlpha := player.dimGlider.GetValue()

	player.background.Draw(time, player.batch, player.blurGlider.GetValue(), bgAlpha, player.bgCamera.GetProjectionView())

	player.drawEpilepsyWarning()

	player.mutex.Lock()
	defer player.mutex.Unlock()

	player.batch.Begin()
	player.batch.ResetTransform()
	player.batch.SetAdditive(false)
	player.batch.SetCamera(player.uiCamera.GetProjectionView())

	hud := player.hudGlider.GetValue() * (1 - player.resultGlider.GetValue())

	if hud > 0.001 {
		player.drawStage(time, hud)
		player.drawHUD(time, hud)
	}

	if player.resultGlider.GetValue() > 0.001 {
		player.drawResults(player.resultGlider.GetValue())
	}

	player.batch.ResetTransform()
	player.batch.SetColor(1, 1, 1, 1)
	player.batch.End()

	player.background.DrawOverlay(time, player.batch, bgAlpha, player.bgCamera.GetProjectionView())
}

func (player *ManiaPlayer) drawEpilepsyWarning() {
	if player.epiGlider.GetValue() < 0.01 || player.Epi == nil {
		return
	}

	player.batch.Begin()
	player.batch.ResetTransform()
	player.batch.SetColor(1, 1, 1, player.epiGlider.GetValue())
	player.batch.SetCamera(mgl32.Ortho(float32(-settings.Graphics.GetWidthF()/2), float32(settings.Graphics.GetWidthF()/2), float32(settings.Graphics.GetHeightF()/2), float32(-settings.Graphics.GetHeightF()/2), 1, -1))

	scl := scaling.Fit.Apply(player.Epi.Width, player.Epi.Height, float32(settings.Graphics.GetWidthF()), float32(settings.Graphics.GetHeightF()))
	scl = scl.Scl(0.5).Scl(0.66)
	player.batch.SetScale(scl.X64(), scl.Y64())
	player.batch.DrawUnit(*player.Epi)

	player.batch.ResetTransform()
	player.batch.End()
	player.batch.SetColor(1, 1, 1, 1)
}

// rect draws a solid rectangle with its top-left corner at x, y.
func (player *ManiaPlayer) rect(x, y, w, h float64, col color2.Color) {
	if w <= 0 || h <= 0 || col.A < 0.001 {
		return
	}

	player.batch.SetColorM(col)
	player.batch.SetTranslation(vector.NewVec2d(x+w/2, y+h/2))
	player.batch.SetScale(w/2, h/2)
	player.batch.DrawUnit(player.pixel)
	player.batch.SetScale(1, 1)
}

func (player *ManiaPlayer) text(x, y float64, origin vector.Vector2d, size float64, col color2.Color, monospaced bool, txt string) {
	if col.A < 0.001 {
		return
	}

	player.batch.ResetTransform()
	player.batch.SetColor(1, 1, 1, 1)
	player.font.DrawOriginRotationColor(player.batch, x, y, origin, size, 0, monospaced, col, txt)
}

var (
	maniaColA       = color2.NewRGB(0.92, 0.93, 0.96)
	maniaColB       = color2.NewRGB(0.36, 0.72, 1.0)
	maniaColSpecial = color2.NewRGB(1.0, 0.78, 0.25)
)

func (player *ManiaPlayer) columnColor(c int) color2.Color {
	keys := player.mMap.Keys

	if keys%2 == 1 && c == keys/2 {
		return maniaColSpecial
	}

	d := min(c, keys-1-c)
	if d%2 == 0 {
		return maniaColA
	}

	return maniaColB
}

func resultColor(r mania.HitResult) color2.Color {
	switch r {
	case mania.Perfect:
		return color2.NewRGB(0.75, 0.95, 1.0)
	case mania.Great:
		return color2.NewRGB(1.0, 0.85, 0.3)
	case mania.Good:
		return color2.NewRGB(0.45, 0.9, 0.35)
	case mania.Ok:
		return color2.NewRGB(0.35, 0.6, 1.0)
	case mania.Meh:
		return color2.NewRGB(0.7, 0.7, 0.7)
	case mania.Miss:
		return color2.NewRGB(1.0, 0.3, 0.3)
	}

	return color2.NewL(1)
}

func withAlpha(c color2.Color, a float64) color2.Color {
	c.A = float32(mutils.Clamp(a, 0, 1))
	return c
}

type maniaLayout struct {
	stageX, stageW, colW float64
	hitY                 float64
	travel               float64 // distance in px a note travels from appearing to the judgement line
	dir                  float64 // -1 down scroll (notes come from the top), 1 up scroll
	pxPerPos             float64
	noteH                float64
}

func (player *ManiaPlayer) layout() maniaLayout {
	keys := float64(player.mMap.Keys)

	var l maniaLayout

	l.colW = min(settings.Mania.ColumnWidth, player.ScaledWidth*0.9/keys)
	l.stageW = l.colW * keys
	l.stageX = mutils.Clamp(player.ScaledWidth*settings.Mania.PlayfieldX-l.stageW/2, 0, player.ScaledWidth-l.stageW)
	l.noteH = settings.Mania.NoteHeight

	hitPos := mutils.Clamp(settings.Mania.HitPosition, 0.5, 1)

	if settings.Mania.DownScroll {
		l.hitY = player.ScaledHeight * hitPos
		l.travel = l.hitY
		l.dir = -1
	} else {
		l.hitY = player.ScaledHeight * (1 - hitPos)
		l.travel = player.ScaledHeight - l.hitY
		l.dir = 1
	}

	l.pxPerPos = l.travel / player.visibleSpan()

	return l
}

func (player *ManiaPlayer) drawStage(time, alpha float64) {
	l := player.layout()
	keys := player.mMap.Keys

	// stage background
	player.rect(l.stageX, 0, l.stageW, player.ScaledHeight, color2.NewRGBA(0, 0, 0, float32(settings.Mania.StageDim*alpha)))

	// column lighting
	for c := 0; c < keys; c++ {
		col := player.columnColor(c)

		intensity := 0.0
		if player.judge.KeyDown[c] {
			intensity = 1
		} else if t := time - player.judge.LastRelease[c]; t >= 0 && t < 150 {
			intensity = 1 - t/150
		}

		if intensity <= 0 {
			continue
		}

		const slices = 12
		lightH := 320.0

		for i := 0; i < slices; i++ {
			f := float64(i) / slices
			sliceH := lightH / slices

			y := l.hitY + l.dir*(f*lightH)
			if l.dir < 0 {
				y -= sliceH
			}

			player.rect(l.stageX+float64(c)*l.colW, y, l.colW, sliceH, withAlpha(col, 0.3*(1-f)*(1-f)*intensity*alpha))
		}
	}

	// column separators and borders
	for c := 1; c < keys; c++ {
		player.rect(l.stageX+float64(c)*l.colW-1, 0, 2, player.ScaledHeight, color2.NewLA(1, float32(0.08*alpha)))
	}

	player.rect(l.stageX-3, 0, 3, player.ScaledHeight, color2.NewLA(1, float32(0.5*alpha)))
	player.rect(l.stageX+l.stageW, 0, 3, player.ScaledHeight, color2.NewLA(1, float32(0.5*alpha)))

	player.drawNotes(time, l, alpha)

	// judgement line
	player.rect(l.stageX, l.hitY-2, l.stageW, 4, color2.NewLA(1, float32(0.85*alpha)))

	player.drawKeys(time, l, alpha)
	player.drawJudgement(time, l, alpha)

	if settings.Mania.ShowHitError {
		player.drawHitError(time, l, alpha)
	}
}

func (player *ManiaPlayer) drawKeys(time float64, l maniaLayout, alpha float64) {
	var keyY, keyH float64

	if l.dir < 0 {
		keyY = l.hitY + 4
		keyH = player.ScaledHeight - keyY
	} else {
		keyY = 0
		keyH = l.hitY - 4
	}

	player.rect(l.stageX, keyY, l.stageW, keyH, color2.NewRGBA(0.05, 0.05, 0.07, float32(0.9*alpha)))

	inset := max(3, l.colW*0.08)

	for c := 0; c < player.mMap.Keys; c++ {
		col := player.columnColor(c)
		x := l.stageX + float64(c)*l.colW

		a := 0.18
		if player.judge.KeyDown[c] {
			a = 0.9
		} else if t := time - player.judge.LastRelease[c]; t >= 0 && t < 100 {
			a = 0.18 + 0.72*(1-t/100)
		}

		player.rect(x+inset, keyY+inset, l.colW-inset*2, keyH-inset*2, withAlpha(col, a*alpha))

		if settings.Mania.ShowKeyOverlay && keyH > 40 {
			txtCol := color2.NewLA(1, float32(alpha))
			if player.judge.KeyDown[c] {
				txtCol = color2.NewLA(0.1, float32(alpha))
			}

			size := min(28, l.colW*0.32)
			player.text(x+l.colW/2, keyY+keyH/2, vector.Centre, size, txtCol, true, fmt.Sprintf("%d", player.keyCounts[c]))
		}
	}
}

func (player *ManiaPlayer) noteAlpha(dist float64, l maniaLayout) float64 {
	f := dist / l.travel // 0 at judgement line, 1 at the far edge

	a := 1.0

	if player.bMap.Diff.CheckModActive(difficulty.Hidden) {
		a = min(a, mutils.Clamp((f-0.3)/0.2, 0, 1))
	}

	if player.bMap.Diff.CheckModActive(difficulty.FadeIn) {
		a = min(a, mutils.Clamp((0.7-f)/0.2, 0, 1))
	}

	return a
}

func (player *ManiaPlayer) drawNotes(time float64, l maniaLayout, alpha float64) {
	nowPos := player.scroll.PositionAt(time)

	maxDist := l.travel + l.noteH
	// how far past the judgement line notes stay visible
	minDist := -(player.ScaledHeight - l.travel) - l.noteH

	grey := color2.NewRGB(0.45, 0.45, 0.45)

	for c := 0; c < player.mMap.Keys; c++ {
		notes := player.mMap.Columns[c]
		colCol := player.columnColor(c)
		x := l.stageX + float64(c)*l.colW

		for i := player.drawStart[c]; i < len(notes); i++ {
			n := notes[i]

			headDist := (player.scroll.PositionAt(n.Start) - nowPos) * l.pxPerPos
			tailDist := headDist

			if n.IsHold {
				tailDist = (player.scroll.PositionAt(n.End) - nowPos) * l.pxPerPos
			}

			if headDist > maxDist {
				break
			}

			done := player.judge.IsDone(n)
			hit := player.judge.IsHeadHit(n)
			broken := player.judge.IsBroken(n)

			if i == player.drawStart[c] && done && (hit && !broken || tailDist < minDist) {
				player.drawStart[c]++
				continue
			}

			if done && hit && !broken {
				continue
			}

			if !n.IsHold {
				if hit {
					continue
				}

				col := colCol
				if done {
					col = grey
				}

				a := alpha * player.noteAlpha(headDist, l)
				y := l.hitY + l.dir*headDist

				player.rect(x+2, y-l.noteH/2, l.colW-4, l.noteH, withAlpha(col, a))
				player.rect(x+2, y-l.noteH/2, l.colW-4, 3, withAlpha(color2.NewL(1), a*0.5))

				continue
			}

			holding := player.judge.IsHolding(n)

			if holding {
				headDist = max(headDist, 0)
			}

			if tailDist < headDist {
				tailDist = headDist
			}

			bodyCol := colCol
			headCol := colCol
			bodyA := 0.55

			switch {
			case broken:
				bodyCol, headCol = grey, grey
				bodyA = 0.4
			case holding:
				bodyA = 0.85
			}

			a := alpha * player.noteAlpha(max(headDist, 0), l)

			yHead := l.hitY + l.dir*headDist
			yTail := l.hitY + l.dir*tailDist

			top, bottom := min(yHead, yTail), max(yHead, yTail)
			bodyW := l.colW * 0.72

			player.rect(x+(l.colW-bodyW)/2, top, bodyW, bottom-top, withAlpha(bodyCol, a*bodyA))

			// tail cap
			player.rect(x+(l.colW-bodyW)/2, yTail-l.noteH*0.2, bodyW, l.noteH*0.4, withAlpha(bodyCol, a*0.9))

			// head
			player.rect(x+2, yHead-l.noteH/2, l.colW-4, l.noteH, withAlpha(headCol, a))
			player.rect(x+2, yHead-l.noteH/2, l.colW-4, 3, withAlpha(color2.NewL(1), a*0.5))
		}
	}
}

func (player *ManiaPlayer) drawJudgement(time float64, l maniaLayout, alpha float64) {
	centerX := l.stageX + l.stageW/2

	judgeY := player.ScaledHeight * 0.42
	comboY := player.ScaledHeight * 0.30

	if l.dir > 0 {
		judgeY = player.ScaledHeight - judgeY
		comboY = player.ScaledHeight - comboY
	}

	// combo
	combo := player.judge.Score.Combo
	if combo > 0 {
		bump := 0.0
		if t := time - player.lastComboTime; t >= 0 && t < 120 {
			bump = 1 - t/120
		}

		size := 72 * (1 + 0.15*bump)
		player.text(centerX, comboY, vector.Centre, size, color2.NewLA(1, float32(alpha*0.9)), true, fmt.Sprintf("%d", combo))
	}

	// judgement
	if player.lastResult == mania.None {
		return
	}

	t := time - player.lastResultTime
	if t < 0 || t > 450 {
		return
	}

	scale := 1.0
	if t < 80 {
		scale = 1.25 - 0.25*easing.OutQuad(t/80)
	}

	a := 1.0
	if t > 250 {
		a = 1 - (t-250)/200
	}

	txt := strings.ToUpper(player.lastResult.String())
	player.text(centerX, judgeY, vector.Centre, 64*scale, withAlpha(resultColor(player.lastResult), a*alpha), false, txt)
}

func (player *ManiaPlayer) drawHitError(time float64, l maniaLayout, alpha float64) {
	hw := player.judge.Windows()

	width := min(l.stageW*0.9, 360)
	scale := width / 2 / hw.Get(mania.Meh)

	centerX := l.stageX + l.stageW/2

	y := l.hitY - 60
	if l.dir > 0 {
		y = l.hitY + 60
	}

	for r := mania.Meh; r <= mania.Perfect; r++ {
		w := hw.Get(r) * scale
		player.rect(centerX-w, y-3, w*2, 6, withAlpha(resultColor(r), 0.6*alpha))
	}

	player.rect(centerX-1.5, y-12, 3, 24, color2.NewLA(1, float32(alpha)))

	cut := 0
	for cut < len(player.hitErrors) && time-player.hitErrors[cut].time > 4000 {
		cut++
	}

	if cut > 0 {
		player.hitErrors = player.hitErrors[cut:]
	}

	for _, e := range player.hitErrors {
		age := time - e.time
		if age < 0 {
			continue
		}

		a := 1 - age/4000
		x := centerX + mutils.Clamp(e.offset*scale, -width/2, width/2)

		player.rect(x-1.5, y-10, 3, 20, withAlpha(resultColor(e.result), a*alpha*0.8))
	}
}

func (player *ManiaPlayer) drawHUD(time, alpha float64) {
	sp := player.judge.Score

	// progress bar
	progress := mutils.Clamp((time-player.mapFirstNote)/(player.mapLastEnd-player.mapFirstNote), 0, 1)
	player.rect(0, 0, player.ScaledWidth, 6, color2.NewLA(0, float32(0.5*alpha)))
	player.rect(0, 0, player.ScaledWidth*progress, 6, color2.NewLA(1, float32(0.8*alpha)))

	white := color2.NewLA(1, float32(alpha))
	dim := color2.NewLA(0.8, float32(alpha*0.85))

	right := player.ScaledWidth - 24

	player.text(right, 20, vector.TopRight, 72, white, true, fmt.Sprintf("%08d", int64(math.Round(sp.Score))))
	player.text(right, 100, vector.TopRight, 40, white, true, fmt.Sprintf("%.2f%%", sp.Accuracy()*100))

	// map and player info
	mods := player.info.ModString
	if mods == "" || mods == "NM" {
		mods = ""
	} else {
		mods = " +" + mods
	}

	player.text(24, 20, vector.TopLeft, 36, white, false, player.playerName+mods)
	player.text(24, 62, vector.TopLeft, 24, dim, false, fmt.Sprintf("%s - %s [%s]", player.bMap.Artist, player.bMap.Name, player.bMap.Difficulty))
	player.text(24, 92, vector.TopLeft, 24, dim, false, fmt.Sprintf("%dK  OD %.1f", player.mMap.Keys, player.mMap.OD))

	if settings.Mania.ShowJudgementCounter {
		y := player.ScaledHeight*0.5 - 120

		for r := mania.Perfect; r >= mania.Miss; r-- {
			col := withAlpha(resultColor(r), alpha)

			player.rect(right-190, y, 190, 38, color2.NewLA(0, float32(0.45*alpha)))
			player.text(right-180, y+19, vector.CentreLeft, 26, col, false, r.String())
			player.text(right-10, y+19, vector.CentreRight, 26, white, true, fmt.Sprintf("%d", sp.Counts[r]))

			y += 42
		}

		player.rect(right-190, y, 190, 38, color2.NewLA(0, float32(0.45*alpha)))
		player.text(right-180, y+19, vector.CentreLeft, 26, white, false, "Combo")
		player.text(right-10, y+19, vector.CentreRight, 26, white, true, fmt.Sprintf("%dx", sp.MaxCombo))
	}
}

func (player *ManiaPlayer) drawResults(alpha float64) {
	sp := player.judge.Score

	counts := sp.Counts
	score := int64(math.Round(sp.Score))
	maxCombo := sp.MaxCombo
	acc := sp.Accuracy()

	if player.replay != nil {
		// show the values the game saved
		counts = mania.ReplayCounts(player.replay)
		score = int64(player.replay.Score)
		maxCombo = int(player.replay.MaxCombo)
		acc = mania.CountsAccuracy(counts, player.info.Lazer)
	}

	player.rect(0, 0, player.ScaledWidth, player.ScaledHeight, color2.NewLA(0, float32(0.6*alpha)))

	w, h := 760.0, 640.0
	x := (player.ScaledWidth - w) / 2
	y := (player.ScaledHeight - h) / 2

	player.rect(x, y, w, h, color2.NewRGBA(0.08, 0.08, 0.11, float32(0.92*alpha)))
	player.rect(x, y, w, 6, withAlpha(maniaColB, alpha))

	white := color2.NewLA(1, float32(alpha))
	dim := color2.NewLA(0.75, float32(alpha))

	player.text(x+40, y+40, vector.TopLeft, 34, white, false, fmt.Sprintf("%s - %s", player.bMap.Artist, player.bMap.Name))
	player.text(x+40, y+82, vector.TopLeft, 26, dim, false, fmt.Sprintf("[%s]  %dK", player.bMap.Difficulty, player.mMap.Keys))

	played := "Played"
	if player.playerName != "" {
		played += " by " + player.playerName
	}

	if player.replay != nil && !player.replay.Timestamp.IsZero() {
		played += " on " + player.replay.Timestamp.Local().Format("2006-01-02 15:04")
	}

	player.text(x+40, y+116, vector.TopLeft, 22, dim, false, played)

	grade := gradeFor(acc, counts)
	player.text(x+w-60, y+200, vector.Centre, 150, withAlpha(gradeColor(grade), alpha), false, grade)

	player.text(x+40, y+170, vector.TopLeft, 80, white, true, fmt.Sprintf("%08d", score))

	rowY := y + 290

	for i, r := range []mania.HitResult{mania.Perfect, mania.Great, mania.Good, mania.Ok, mania.Meh, mania.Miss} {
		cx := x + 40 + float64(i%3)*230
		cy := rowY + float64(i/3)*80

		player.text(cx, cy, vector.TopLeft, 30, withAlpha(resultColor(r), alpha), false, r.String())
		player.text(cx+90, cy, vector.TopLeft, 30, white, true, fmt.Sprintf("%d", counts[r]))
	}

	player.text(x+40, y+h-110, vector.TopLeft, 30, dim, false, "Accuracy")
	player.text(x+40, y+h-70, vector.TopLeft, 40, white, true, fmt.Sprintf("%.2f%%", acc*100))

	player.text(x+300, y+h-110, vector.TopLeft, 30, dim, false, "Max Combo")
	player.text(x+300, y+h-70, vector.TopLeft, 40, white, true, fmt.Sprintf("%dx", maxCombo))

	mods := player.info.ModString
	if mods == "" {
		mods = "NM"
	}

	player.text(x+560, y+h-110, vector.TopLeft, 30, dim, false, "Mods")
	player.text(x+560, y+h-70, vector.TopLeft, 40, white, false, mods)
}

func gradeFor(acc float64, counts [mania.Perfect + 1]int) string {
	switch {
	case acc >= 1 || (counts[mania.Miss] == 0 && counts[mania.Meh] == 0 && counts[mania.Ok] == 0 && counts[mania.Good] == 0):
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

func gradeColor(g string) color2.Color {
	switch g {
	case "SS", "S":
		return color2.NewRGB(1.0, 0.85, 0.3)
	case "A":
		return color2.NewRGB(0.45, 0.9, 0.35)
	case "B":
		return color2.NewRGB(0.35, 0.6, 1.0)
	case "C":
		return color2.NewRGB(0.8, 0.45, 1.0)
	}

	return color2.NewRGB(1.0, 0.3, 0.3)
}

func (player *ManiaPlayer) Show() {}

func (player *ManiaPlayer) Hide() {}

func (player *ManiaPlayer) Dispose() {}
