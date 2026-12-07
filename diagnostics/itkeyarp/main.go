package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	itfile "github.com/gotracker/goaudiofile/music/tracked/it"
	"github.com/heucuva/optional"

	"github.com/gotracker/playback/format/common"
	_ "github.com/gotracker/playback/format/it"
	itchannel "github.com/gotracker/playback/format/it/channel"
	itlayout "github.com/gotracker/playback/format/it/layout"
	itpanning "github.com/gotracker/playback/format/it/panning"
	itperiod "github.com/gotracker/playback/format/it/period"
	itsettings "github.com/gotracker/playback/format/it/settings"
	itsystem "github.com/gotracker/playback/format/it/system"
	itvolume "github.com/gotracker/playback/format/it/volume"
	"github.com/gotracker/playback/index"
	"github.com/gotracker/playback/instrument"
	"github.com/gotracker/playback/mixing/volume"
	"github.com/gotracker/playback/note"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/period"
	"github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/render"
	"github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/song"
	"github.com/gotracker/playback/tracing"
	"github.com/gotracker/playback/voice/autovibrato"
	"github.com/gotracker/playback/voice/loop"
	"github.com/gotracker/playback/voice/pcm"
)

const (
	outputRate       = 1000
	sourceRate       = 8363.0
	bpm              = 125
	ticksPerRow      = 3
	tickSamples      = 20 // 1000 Hz * (2500 ms / 125) = 20 samples/tick
	baseSemitoneC5   = 60 // IT linear converter's 8363 Hz reference
	phaseAdvanceBase = tickSamples * sourceRate / outputRate
)

var posRegexp = regexp.MustCompile(`pos\{\{(-?\d+)\s+([-+0-9.eE]+)\}\}`)

type TraceEvent struct {
	Tick        tracing.Tick `json:"tick"`
	Channel     int          `json:"channel"`
	Op          string       `json:"op"`
	Comment     string       `json:"comment,omitempty"`
	NewSemitone int          `json:"new_semitone,omitempty"`
}

type Recorder struct {
	mu     sync.Mutex
	tick   tracing.Tick
	events []TraceEvent
}

func (r *Recorder) SetTracingTick(order index.Order, row index.Row, tick int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tick = tracing.Tick{Order: order, Row: row, Tick: tick}
}

func (r *Recorder) add(ch index.Channel, op, comment string, newValue any) {
	ev := TraceEvent{Tick: r.tick, Channel: int(ch), Op: op, Comment: comment}
	if p, ok := newValue.(period.Linear); ok {
		ev.NewSemitone = int(p.Finetune) / 64
	}
	r.events = append(r.events, ev)
}

func (r *Recorder) Trace(string)                                                 {}
func (r *Recorder) TraceWithComment(string, string, ...any)                      {}
func (r *Recorder) TraceValueChange(string, any, any)                            {}
func (r *Recorder) TraceValueChangeWithComment(string, any, any, string, ...any) {}

func (r *Recorder) TraceChannel(ch index.Channel, op string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(ch, op, "", nil)
}

func (r *Recorder) TraceChannelWithComment(ch index.Channel, op, comment string, _ ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(ch, op, comment, nil)
}

func (r *Recorder) TraceChannelValueChange(ch index.Channel, op string, _, newValue any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(ch, op, "", newValue)
}

func (r *Recorder) TraceChannelValueChangeWithComment(ch index.Channel, op string, _, newValue any, comment string, _ ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(ch, op, comment, newValue)
}

func (r *Recorder) OutputTraces() {}
func (r *Recorder) Close() error  { return nil }

func (r *Recorder) Drain() []TraceEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := r.events
	r.events = nil
	return events
}

type Cell struct {
	Label      string `json:"label"`
	Note       *uint8 `json:"note,omitempty"`
	Instrument *uint8 `json:"instrument,omitempty"`
	ArpParam   *uint8 `json:"arp_param,omitempty"`
}

func noteCell(n uint8) Cell {
	return Cell{Label: fmt.Sprintf("note%02d", n), Note: &n}
}

func noteInstCell(n, instrument uint8) Cell {
	return Cell{Label: fmt.Sprintf("(%d,%d)", n, instrument), Note: &n, Instrument: &instrument}
}

func instrumentCell(instrument uint8) Cell {
	return Cell{Label: fmt.Sprintf("inst%d", instrument), Instrument: &instrument}
}

func arpCell(n, instrument, param uint8) Cell {
	c := noteInstCell(n, instrument)
	c.Label = fmt.Sprintf("(%d,%d) J%02X", n, instrument, param)
	c.ArpParam = &param
	return c
}

func emptyCell() Cell { return Cell{Label: "..."} }

func (c Cell) Data() itchannel.Data[period.Linear] {
	d := itchannel.Data[period.Linear]{}
	var flags itfile.ChannelDataFlags
	if c.Note != nil {
		flags |= itfile.ChannelDataFlagNote
		d.Note = itfile.Note(*c.Note)
	}
	if c.Instrument != nil {
		flags |= itfile.ChannelDataFlagInstrument
		d.Instrument = *c.Instrument
	}
	if c.ArpParam != nil {
		flags |= itfile.ChannelDataFlagCommand
		// IT command byte 10 is 'J' because the factory adds '@' (64).
		d.Effect = itchannel.Command(10)
		d.EffectParameter = itchannel.DataEffect(*c.ArpParam)
	}
	d.What = flags
	return d
}

type Row struct {
	Label string `json:"label"`
	Cell  Cell   `json:"cell"`
}

type RowOracle struct {
	Sample       int     `json:"sample"`
	Amplitude    float64 `json:"amplitude"`
	BaseSemitone int     `json:"base_semitone"`
	Arpeggio     bool    `json:"arpeggio"`
}

type Scenario struct {
	ID          string      `json:"id"`
	Title       string      `json:"title"`
	Description string      `json:"description"`
	Rows        []Row       `json:"rows"`
	Oracle      []RowOracle `json:"oracle"`
}

func scenarios() []Scenario {
	return []Scenario{
		{
			ID:          "explicit_pair",
			Title:       "显式 (48,1) -> (60,1) 对照",
			Description: "两次都带乐器号；验证键盘映射、样本选择和映射基音。",
			Rows: []Row{
				{Label: "row0", Cell: noteInstCell(48, 1)},
				{Label: "row1", Cell: noteInstCell(60, 1)},
				{Label: "row2", Cell: emptyCell()},
			},
			Oracle: []RowOracle{
				{Sample: 0, Amplitude: 0.25, BaseSemitone: 60},
				{Sample: 1, Amplitude: -0.5, BaseSemitone: 72},
				{Sample: 1, Amplitude: -0.5, BaseSemitone: 72},
			},
		},
		{
			ID:          "omitted_instrument_then_inst_only",
			Title:       "第二行省略乐器号，第三行仅乐器 1",
			Description: "省略乐器的新音必须沿用最近乐器并重新解析键位映射；纯乐器列保持既有续奏状态语义。",
			Rows: []Row{
				{Label: "row0", Cell: noteInstCell(48, 1)},
				{Label: "row1", Cell: noteCell(60)},
				{Label: "row2", Cell: instrumentCell(1)},
			},
			Oracle: []RowOracle{
				{Sample: 0, Amplitude: 0.25, BaseSemitone: 60},
				{Sample: 1, Amplitude: -0.5, BaseSemitone: 72},
				{Sample: 1, Amplitude: -0.5, BaseSemitone: 72},
			},
		},
		{
			ID:          "arp_j37_then_empty",
			Title:       "显式第二行 J37，随后空行",
			Description: "J37 的 0/+3/+7 必须相对 60 键映射后的基音 72；行后空行恢复基音 72。",
			Rows: []Row{
				{Label: "row0", Cell: noteInstCell(48, 1)},
				{Label: "row1", Cell: arpCell(60, 1, 0x37)},
				{Label: "row2", Cell: emptyCell()},
			},
			Oracle: []RowOracle{
				{Sample: 0, Amplitude: 0.25, BaseSemitone: 60},
				{Sample: 1, Amplitude: -0.5, BaseSemitone: 72, Arpeggio: true},
				{Sample: 1, Amplitude: -0.5, BaseSemitone: 72},
			},
		},
		{
			ID:          "arp_j37_then_instrument_only",
			Title:       "显式第二行 J37，随后仅乐器 1",
			Description: "琶音结束后，纯乐器列用最近按键 60 重新解析到样本 1/基音 72，不额外改变触发模型。",
			Rows: []Row{
				{Label: "row0", Cell: noteInstCell(48, 1)},
				{Label: "row1", Cell: arpCell(60, 1, 0x37)},
				{Label: "row2", Cell: instrumentCell(1)},
			},
			Oracle: []RowOracle{
				{Sample: 0, Amplitude: 0.25, BaseSemitone: 60},
				{Sample: 1, Amplitude: -0.5, BaseSemitone: 72, Arpeggio: true},
				{Sample: 1, Amplitude: -0.5, BaseSemitone: 72},
			},
		},
		{
			ID:          "third_sample_mapping",
			Title:       "(48,1) -> (72,1) 校验第三样本",
			Description: "键 72 必须选择样本 2（+0.75）并使用映射音高 48，即 8363 Hz 的半速重采样。",
			Rows: []Row{
				{Label: "row0", Cell: noteInstCell(48, 1)},
				{Label: "row1", Cell: noteInstCell(72, 1)},
				{Label: "row2", Cell: emptyCell()},
			},
			Oracle: []RowOracle{
				{Sample: 0, Amplitude: 0.25, BaseSemitone: 60},
				{Sample: 2, Amplitude: 0.75, BaseSemitone: 48},
				{Sample: 2, Amplitude: 0.75, BaseSemitone: 48},
			},
		},
	}
}

func buildSong(sc Scenario) (song.Data, *Recorder, error) {
	recorder := &Recorder{}
	constantValues := []float32{0.25, -0.5, 0.75}
	instruments := make([]*instrument.Instrument[period.Linear, itvolume.FineVolume, itvolume.Volume, itpanning.Panning], 3)

	var noteMap itlayout.SemitoneSamples
	mappings := []struct{ Key, Sample, MappedPitch uint8 }{
		{Key: 48, Sample: 0, MappedPitch: 60},
		{Key: 60, Sample: 1, MappedPitch: 72},
		{Key: 72, Sample: 2, MappedPitch: 48},
	}
	for _, m := range mappings {
		noteMap[m.Key] = itlayout.NewSemitoneSample(int(m.Sample), note.Semitone(m.MappedPitch))
	}

	for sampleIndex, value := range constantValues {
		matrices := make([]volume.Matrix, 8)
		for i := range matrices {
			matrices[i] = volume.Matrix{
				StaticMatrix: volume.StaticMatrix{volume.Volume(value)},
				Channels:     1,
			}
		}
		sample := pcm.NewSampleNative(matrices, 8, 1)
		pcmInstrument := &instrument.PCM[itvolume.FineVolume, itvolume.Volume, itpanning.Panning]{
			Sample:       sample,
			Loop:         loop.NewLoop(loop.ModeNormal, loop.Settings{Begin: 0, End: 8}),
			SustainLoop:  loop.NewLoop(loop.ModeDisabled, loop.Settings{}),
			MixingVolume: optional.NewValue(itvolume.FineVolume(0x80)),
		}
		instruments[sampleIndex] = &instrument.Instrument[period.Linear, itvolume.FineVolume, itvolume.Volume, itpanning.Panning]{
			Static: instrument.StaticValues[period.Linear, itvolume.FineVolume, itvolume.Volume, itpanning.Panning]{
				PC:          itperiod.LinearConverter,
				ID:          itchannel.SampleID{InstID: 1, SampID: uint8(sampleIndex)},
				Volume:      itvolume.Volume(0x40),
				AutoVibrato: autovibrato.AutoVibratoConfig[period.Linear]{PC: itperiod.LinearConverter, FactoryName: "vibrato"},
			},
			Inst:       pcmInstrument,
			SampleRate: sourceRate,
		}
	}

	pattern := make(song.Pattern, len(sc.Rows))
	for rowIndex, row := range sc.Rows {
		patternRow := make(itlayout.Row[period.Linear], 1)
		patternRow[0] = row.Cell.Data()
		pattern[rowIndex] = patternRow
	}

	songData := &itlayout.Song[period.Linear]{
		BaseSong: common.BaseSong[period.Linear, itvolume.FineVolume, itvolume.FineVolume, itvolume.Volume, itpanning.Panning]{
			System:       itsystem.ITSystem,
			MS:           itsettings.GetMachineSettings[period.Linear](),
			Name:         sc.ID,
			InitialBPM:   bpm,
			InitialTempo: ticksPerRow,
			GlobalVolume: itvolume.FineVolume(0x80),
			MixingVolume: itvolume.FineVolume(0x80),
			InitialOrder: 0,
			Instruments:  instruments,
			Patterns:     []song.Pattern{pattern},
			OrderList:    []index.Pattern{0},
		},
		InstrumentNoteMap: map[uint8]itlayout.SemitoneSamples{1: noteMap},
		ChannelSettings: []itlayout.ChannelSetting{{
			Enabled:        true,
			InitialVolume:  itvolume.Volume(0x40),
			ChannelVolume:  itvolume.FineVolume(0x80),
			PanEnabled:     false,
			InitialPanning: itpanning.DefaultPanning,
			Memory: itchannel.Memory{Shared: &itchannel.SharedMemory{
				OldEffectMode:              false,
				EFGLinkMode:                false,
				ResetMemoryAtStartOfOrder0: true,
			}},
		}},
	}
	return songData, recorder, nil
}

type Position struct {
	Pos        int     `json:"pos"`
	Frac       float64 `json:"frac"`
	Continuous float64 `json:"continuous"`
}

type Window struct {
	Call                  int          `json:"call"`
	LogicalRow            int          `json:"logical_row"`
	LogicalTick           int          `json:"logical_tick"`
	MetaRow               int          `json:"meta_row"`
	MetaTick              int          `json:"meta_tick"`
	SampleCount           int          `json:"sample_count"`
	PCM                   []float64    `json:"-"`
	PCMFirst              float64      `json:"pcm_first"`
	PCMMean               float64      `json:"pcm_mean"`
	PCMMin                float64      `json:"pcm_min"`
	PCMMax                float64      `json:"pcm_max"`
	Amplitude             float64      `json:"amplitude"`
	SelectedSample        int          `json:"selected_sample"`
	StartPosition         *Position    `json:"start_position,omitempty"`
	RequestedSemitone     *int         `json:"requested_semitone,omitempty"`
	ActualAdvance         float64      `json:"actual_source_advance_frames,omitempty"`
	ActualSemitone        float64      `json:"actual_semitone_observed,omitempty"`
	ActualSemitoneRounded int          `json:"actual_semitone_rounded,omitempty"`
	HasActualPitch        bool         `json:"has_actual_pitch"`
	Events                []TraceEvent `json:"events,omitempty"`
}

type Finding struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Scenario string `json:"scenario"`
	Call     int    `json:"call"`
	Row      int    `json:"row"`
	Tick     int    `json:"tick"`
	Message  string `json:"message"`
	Expected any    `json:"expected,omitempty"`
	Actual   any    `json:"actual,omitempty"`
}

type Result struct {
	Scenario  Scenario  `json:"scenario"`
	Windows   []Window  `json:"windows"`
	Findings  []Finding `json:"findings"`
	WAVPath   string    `json:"wav_path,omitempty"`
	TracePath string    `json:"trace_path,omitempty"`
}

func extractMono(premix *output.PremixData) []float64 {
	if premix == nil || len(premix.Data) == 0 || len(premix.Data[0]) == 0 {
		return nil
	}
	mixData := premix.Data[0][0]
	out := make([]float64, len(mixData.Data))
	for i, matrix := range mixData.Data {
		out[i] = float64(matrix.StaticMatrix[0])
	}
	return out
}

func pcmStats(pcm []float64) (first, mean, min, max, dominant float64, selected int) {
	if len(pcm) == 0 {
		return 0, 0, 0, 0, 0, -1
	}
	min = math.Inf(1)
	max = math.Inf(-1)
	sum := 0.0
	for _, v := range pcm {
		sum += v
		min = math.Min(min, v)
		max = math.Max(max, v)
	}
	first = pcm[0]
	mean = sum / float64(len(pcm))
	dominant = mean
	candidates := []struct {
		sample    int
		amplitude float64
	}{{0, 0.25}, {1, -0.5}, {2, 0.75}}
	bestDistance := math.Inf(1)
	for _, c := range candidates {
		if d := math.Abs(mean - c.amplitude); d < bestDistance {
			bestDistance = d
			selected = c.sample
			dominant = c.amplitude
		}
	}
	return first, mean, min, max, dominant, selected
}

func parseStartPosition(events []TraceEvent) *Position {
	for _, ev := range events {
		if ev.Comment != "itVoice.voicer" || !strings.Contains(ev.Op, "pos{") {
			continue
		}
		match := posRegexp.FindStringSubmatch(ev.Op)
		if len(match) != 3 {
			continue
		}
		var pos int
		var frac float64
		fmt.Sscanf(match[1], "%d", &pos)
		fmt.Sscanf(match[2], "%g", &frac)
		return &Position{Pos: pos, Frac: frac, Continuous: float64(pos) + frac}
	}
	return nil
}

func requestedArpSemitone(events []TraceEvent) *int {
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev.Op == "target.Period" && strings.Contains(ev.Comment, "Arpeggio") && ev.NewSemitone != 0 {
			st := ev.NewSemitone
			return &st
		}
	}
	return nil
}

func buildWindow(call int, meta render.RowRender, pcm []float64, events []TraceEvent) Window {
	first, mean, min, max, amplitude, selected := pcmStats(pcm)
	w := Window{
		Call:              call,
		LogicalRow:        call / ticksPerRow,
		LogicalTick:       call % ticksPerRow,
		MetaRow:           meta.Row,
		MetaTick:          meta.Tick,
		SampleCount:       len(pcm),
		PCM:               append([]float64(nil), pcm...),
		PCMFirst:          first,
		PCMMean:           mean,
		PCMMin:            min,
		PCMMax:            max,
		Amplitude:         amplitude,
		SelectedSample:    selected,
		StartPosition:     parseStartPosition(events),
		RequestedSemitone: requestedArpSemitone(events),
		Events:            append([]TraceEvent(nil), events...),
	}
	return w
}

func deriveActualPitch(windows []Window) {
	for i := 0; i+1 < len(windows); i++ {
		cur := &windows[i]
		next := &windows[i+1]
		if cur.StartPosition == nil || next.StartPosition == nil {
			continue
		}
		advance := next.StartPosition.Continuous - cur.StartPosition.Continuous
		if advance <= 1 {
			// The next call triggered a new note and reset the phase, so this
			// boundary cannot be inferred from the next Dump position.
			continue
		}
		cur.ActualAdvance = advance
		observed := baseSemitoneC5 + 12*math.Log2(advance/phaseAdvanceBase)
		rounded := int(math.Round(observed))
		cur.ActualSemitone = observed
		cur.ActualSemitoneRounded = rounded
		cur.HasActualPitch = true
	}
}

func expectedSemitone(sc Scenario, w Window) int {
	oracle := sc.Oracle[w.LogicalRow]
	if !oracle.Arpeggio {
		return oracle.BaseSemitone
	}
	offsets := [ticksPerRow]int{0, 3, 7}
	return oracle.BaseSemitone + offsets[w.LogicalTick]
}

func evaluate(sc Scenario, windows []Window) []Finding {
	var findings []Finding
	add := func(code string, w Window, expected, actual any, message string) {
		findings = append(findings, Finding{
			Code: code, Severity: "error", Scenario: sc.ID, Call: w.Call,
			Row: w.LogicalRow, Tick: w.LogicalTick, Message: message,
			Expected: expected, Actual: actual,
		})
	}
	for _, w := range windows {
		if w.LogicalRow >= len(sc.Oracle) {
			continue
		}
		oracle := sc.Oracle[w.LogicalRow]
		if math.Abs(w.PCMMean-oracle.Amplitude) > 1e-4 {
			add("PCM_SAMPLE_SELECTION", w, oracle.Amplitude, w.PCMMean,
				fmt.Sprintf("PCM 均值 %.6f 接近样本 %d(%+.2f)，期望样本 %d(%+.2f)",
					w.PCMMean, w.SelectedSample, pcmAmplitude(w.SelectedSample), oracle.Sample, oracle.Amplitude))
		}
		wantST := expectedSemitone(sc, w)
		if w.HasActualPitch && math.Abs(float64(w.ActualSemitoneRounded-wantST)) > 0.5 {
			add("ACTUAL_PHASE_PERIOD", w, wantST, w.ActualSemitoneRounded,
				fmt.Sprintf("由相位增量反推实际重采样半音为 %d（观测 %.2f，前进 %.2f 源帧），期望 %d",
					w.ActualSemitoneRounded, w.ActualSemitone, w.ActualAdvance, wantST))
		}
		if oracle.Arpeggio && w.LogicalRow == 1 && w.RequestedSemitone != nil {
			if *w.RequestedSemitone != wantST {
				add("ARP_BASE_OR_STATE", w, wantST, *w.RequestedSemitone,
					fmt.Sprintf("J37 当前 tick 请求的绝对半音为 %d；应基于映射基音 %d 加偏移，得到 %d",
						*w.RequestedSemitone, oracle.BaseSemitone, wantST))
			}
			if w.HasActualPitch && math.Abs(float64(w.ActualSemitoneRounded-*w.RequestedSemitone)) > 0.5 {
				add("PERIOD_APPLY_LAG", w, *w.RequestedSemitone, w.ActualSemitoneRounded,
					fmt.Sprintf("效果请求半音 %d，但本缓冲相位增量反推实际使用 %d；IT voice 缓存 finalPeriod 在渲染后 Tick 才刷新，形成一拍滞后",
						*w.RequestedSemitone, w.ActualSemitoneRounded))
			}
		}
	}
	return findings
}

func pcmAmplitude(sample int) float64 {
	switch sample {
	case 0:
		return 0.25
	case 1:
		return -0.5
	case 2:
		return 0.75
	default:
		return math.NaN()
	}
}

func runScenario(sc Scenario, outDir string, writeWAV bool) (*Result, error) {
	songData, recorder, err := buildSong(sc)
	if err != nil {
		return nil, err
	}
	userSettings := settings.UserSettings{Tracer: recorder, SongLoopCount: -1}
	player, err := machine.NewMachine(songData, userSettings)
	if err != nil {
		return nil, err
	}

	var latestPCM []float64
	var latestMeta render.RowRender
	samplerInstance := sampler.NewSampler(outputRate, 1, 0, func(premix *output.PremixData) {
		latestPCM = extractMono(premix)
		if rr, ok := premix.Userdata.(*render.RowRender); ok {
			latestMeta = *rr
		}
	})

	calls := len(sc.Rows) * ticksPerRow
	windows := make([]Window, 0, calls)
	for call := 0; call < calls; call++ {
		recorder.Drain()
		latestPCM = nil
		latestMeta = render.RowRender{}
		if err := player.Advance(); err != nil && !errors.Is(err, song.ErrStopSong) {
			return nil, err
		}
		if err := player.Render(samplerInstance); err != nil {
			return nil, err
		}
		events := recorder.Drain()
		windows = append(windows, buildWindow(call, latestMeta, latestPCM, events))
	}
	deriveActualPitch(windows)
	findings := evaluate(sc, windows)

	result := &Result{Scenario: sc, Windows: windows, Findings: findings}
	wavPath := filepath.Join(outDir, sc.ID+".wav")
	if writeWAV {
		if err := writeWindowsWAV(wavPath, windows); err != nil {
			return nil, err
		}
		result.WAVPath = wavPath
	}
	tracePath := filepath.Join(outDir, sc.ID+".trace.txt")
	if err := writeTrace(tracePath, sc, windows, findings); err != nil {
		return nil, err
	}
	result.TracePath = tracePath
	return result, nil
}

func writeWindowsWAV(path string, windows []Window) error {
	var pcm []float64
	for _, w := range windows {
		pcm = append(pcm, w.PCM...)
	}
	return writeWAV(path, pcm, outputRate)
}

func writeWAV(path string, pcm []float64, rate int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dataBytes := len(pcm) * 2
	if err := binary.Write(f, binary.LittleEndian, []byte("RIFF")); err != nil {
		return err
	}
	if err := binary.Write(f, binary.LittleEndian, uint32(36+dataBytes)); err != nil {
		return err
	}
	if _, err := f.Write([]byte("WAVEfmt ")); err != nil {
		return err
	}
	if err := binary.Write(f, binary.LittleEndian, uint32(16)); err != nil {
		return err
	}
	if err := binary.Write(f, binary.LittleEndian, uint16(1)); err != nil {
		return err
	}
	if err := binary.Write(f, binary.LittleEndian, uint16(1)); err != nil {
		return err
	}
	if err := binary.Write(f, binary.LittleEndian, uint32(rate)); err != nil {
		return err
	}
	if err := binary.Write(f, binary.LittleEndian, uint32(rate*2)); err != nil {
		return err
	}
	if err := binary.Write(f, binary.LittleEndian, uint16(2)); err != nil {
		return err
	}
	if err := binary.Write(f, binary.LittleEndian, uint16(16)); err != nil {
		return err
	}
	if _, err := f.Write([]byte("data")); err != nil {
		return err
	}
	if err := binary.Write(f, binary.LittleEndian, uint32(dataBytes)); err != nil {
		return err
	}
	for _, v := range pcm {
		v = math.Max(-1, math.Min(1, v))
		if err := binary.Write(f, binary.LittleEndian, int16(math.Round(v*32767))); err != nil {
			return err
		}
	}
	return nil
}

func writeTrace(path string, sc Scenario, windows []Window, findings []Finding) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s - %s\n", sc.ID, sc.Title)
	fmt.Fprintf(&b, "%s\n\n", sc.Description)
	for _, w := range windows {
		fmt.Fprintf(&b, "call=%02d logical=r%d/t%d meta=row%d/tick%d samples=%d pcm[first=%.6f mean=%.6f min=%.6f max=%.6f] selected=%d",
			w.Call, w.LogicalRow, w.LogicalTick, w.MetaRow, w.MetaTick, w.SampleCount,
			w.PCMFirst, w.PCMMean, w.PCMMin, w.PCMMax, w.SelectedSample)
		if w.StartPosition != nil {
			fmt.Fprintf(&b, " start={%d %.8g continuous=%.6f}", w.StartPosition.Pos, w.StartPosition.Frac, w.StartPosition.Continuous)
		}
		if w.RequestedSemitone != nil {
			fmt.Fprintf(&b, " requestedSt=%d", *w.RequestedSemitone)
		}
		if w.HasActualPitch {
			fmt.Fprintf(&b, " advance=%.3f actualSt=%.2f rounded=%d", w.ActualAdvance, w.ActualSemitone, w.ActualSemitoneRounded)
		}
		b.WriteByte('\n')
		for _, ev := range w.Events {
			if ev.Comment == "itVoice.freq" || ev.Comment == "itVoice.voicer" || ev.Comment == "itVoice.amp" || ev.Op == "target.Period" {
				fmt.Fprintf(&b, "  %-16s %s", ev.Comment, ev.Op)
				if ev.NewSemitone != 0 && ev.Op == "target.Period" {
					fmt.Fprintf(&b, " [st=%d]", ev.NewSemitone)
				}
				if ev.Comment != "" && ev.Op != "" {
					fmt.Fprintf(&b, " // %s", ev.Comment)
				}
				b.WriteByte('\n')
			}
		}
	}
	if len(findings) > 0 {
		b.WriteString("\nFINDINGS\n")
		for _, f := range findings {
			fmt.Fprintf(&b, "[%s] call=%d r%d t%d: %s (expected=%v actual=%v)\n", f.Code, f.Call, f.Row, f.Tick, f.Message, f.Expected, f.Actual)
		}
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

type report struct {
	GeneratedAt   string         `json:"generated_at"`
	Constants     map[string]any `json:"constants"`
	Results       []*Result      `json:"results"`
	TotalFindings int            `json:"total_findings"`
}

func main() {
	outDir := flag.String("out", "diagnostics/itkeyarp/out", "directory for JSON, traces and WAV evidence")
	writeWAV := flag.Bool("wav", true, "write reconstructed 1 kHz mono WAV evidence")
	strict := flag.Bool("strict", false, "exit with status 1 when oracle mismatches are found")
	flag.Parse()
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create output directory: %v\n", err)
		os.Exit(2)
	}

	results := make([]*Result, 0, len(scenarios()))
	totalFindings := 0
	for _, sc := range scenarios() {
		result, err := runScenario(sc, *outDir, *writeWAV)
		if err != nil {
			fmt.Fprintf(os.Stderr, "scenario %s failed: %v\n", sc.ID, err)
			os.Exit(2)
		}
		results = append(results, result)
		totalFindings += len(result.Findings)
		fmt.Printf("\n=== %s: %s ===\n", sc.ID, sc.Title)
		for _, w := range result.Windows {
			pitch := "-"
			if w.HasActualPitch {
				pitch = fmt.Sprintf("st~%d(%.1f,Δ%.1f)", w.ActualSemitoneRounded, w.ActualSemitone, w.ActualAdvance)
			}
			req := "-"
			if w.RequestedSemitone != nil {
				req = fmt.Sprintf("%d", *w.RequestedSemitone)
			}
			fmt.Printf("call %02d r%d t%d PCM=%+.6f sample=%d reqSt=%s actual=%s start=",
				w.Call, w.LogicalRow, w.LogicalTick, w.PCMMean, w.SelectedSample, req, pitch)
			if w.StartPosition != nil {
				fmt.Printf("%.2f", w.StartPosition.Continuous)
			} else {
				fmt.Print("-")
			}
			fmt.Println()
		}
		for _, f := range result.Findings {
			fmt.Printf("  FAIL [%s] call=%d r%d t%d: %s\n", f.Code, f.Call, f.Row, f.Tick, f.Message)
		}
		if len(result.Findings) == 0 {
			fmt.Println("  PASS: all diagnostic invariants matched")
		}
		fmt.Printf("  artifacts: %s\n", result.TracePath)
		if result.WAVPath != "" {
			fmt.Printf("  wav:       %s\n", result.WAVPath)
		}
	}

	rep := report{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Constants: map[string]any{
			"output_sample_rate_hz": outputRate,
			"source_sample_rate_hz": sourceRate,
			"bpm":                   bpm,
			"ticks_per_row":         ticksPerRow,
			"tick_samples":          tickSamples,
			"reference_semitone":    baseSemitoneC5,
			"sample_frames":         8,
			"loop":                  "forward normal 0..8",
		},
		Results:       results,
		TotalFindings: totalFindings,
	}
	reportBytes, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal report: %v\n", err)
		os.Exit(2)
	}
	reportPath := filepath.Join(*outDir, "report.json")
	if err := os.WriteFile(reportPath, reportBytes, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write report: %v\n", err)
		os.Exit(2)
	}
	fmt.Printf("\nReport: %s\n", reportPath)
	fmt.Printf("Total oracle findings: %d\n", totalFindings)
	if *strict && totalFindings > 0 {
		os.Exit(1)
	}
}
