package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"

	itfile "github.com/gotracker/goaudiofile/music/tracked/it"
	itformat "github.com/gotracker/playback/format/it"
	itlayout "github.com/gotracker/playback/format/it/layout"
	itpanning "github.com/gotracker/playback/format/it/panning"
	itsystem "github.com/gotracker/playback/format/it/system"
	itvolume "github.com/gotracker/playback/format/it/volume"
	"github.com/gotracker/playback/frequency"
	"github.com/gotracker/playback/instrument"
	"github.com/gotracker/playback/note"
	"github.com/gotracker/playback/period"
)

type ParserStage struct {
	HeaderLength        uint32 `json:"header_length"`
	Flags               uint8  `json:"flags"`
	ConvertFlags        uint8  `json:"convert_flags"`
	C5Speed             uint32 `json:"c5_speed"`
	SamplePointer       uint32 `json:"sample_pointer"`
	ParsedDataLength    int    `json:"parsed_data_length"`
	BuiltPayloadLength  int    `json:"built_payload_length"`
	ParsedPrefixMatches bool   `json:"parsed_prefix_matches_built_payload"`
	ParsedDataSHA256    string `json:"parsed_data_sha256"`
	BuiltPayloadSHA256  string `json:"built_payload_sha256"`
}

type ConverterStage struct {
	SongType       string  `json:"song_type"`
	InstrumentNum  int     `json:"instrument_index"`
	InstrumentType string  `json:"instrument_type"`
	SampleRateHz   float64 `json:"converted_sample_rate_hz"`
	SampleLength   int     `json:"internal_sample_length_frames"`
	SampleChannels int     `json:"internal_sample_channels"`
	SampleFormat   string  `json:"internal_sample_format"`
}

type RateCheck struct {
	OutputRateHz    float64 `json:"output_rate_hz"`
	SamplerAdd      float64 `json:"sampler_add_per_output_frame"`
	ExpectedAdd     float64 `json:"expected_sampler_add_per_output_frame"`
	EffectiveRateHz float64 `json:"effective_source_rate_hz"`
	RateRatio       float64 `json:"rate_ratio_vs_c5speed"`
	CentsDeviation  float64 `json:"cents_deviation"`
}

type RateStage struct {
	TriggerNote     int         `json:"trigger_note"`
	PeriodFinetune  int         `json:"period_finetune"`
	LinearFrequency float64     `json:"linear_converter_frequency_multiplier"`
	Checks          []RateCheck `json:"checks"`
}

type NormalizationReport struct {
	Feature          string     `json:"feature"`
	SampleFormat     string     `json:"sample_format"`
	SampleLength     int        `json:"sample_length_frames"`
	SampleChannels   int        `json:"sample_channels"`
	MaxAbsError      float64    `json:"max_abs_error_vs_canonical_normalized"`
	MismatchedFrames int        `json:"mismatched_frames"`
	FirstMismatch    *FrameDiff `json:"first_mismatch,omitempty"`
	Error            string     `json:"error,omitempty"`
}

type RenderReport struct {
	OutputRateHz                int    `json:"output_rate_hz"`
	OutputFramesInFirstTick     int    `json:"output_frames_in_first_tick"`
	RenderCompletedWithoutPanic bool   `json:"render_completed_without_panic"`
	Error                       string `json:"error,omitempty"`
}

type FrameDiff struct {
	N    int       `json:"n"`
	Want []float64 `json:"want_normalized"`
	Got  []float64 `json:"got_normalized"`
	Abs  []float64 `json:"abs_error"`
}

type BoundaryPoint struct {
	N      int       `json:"n"`
	Want   []float64 `json:"want_normalized"`
	Got    []float64 `json:"got_normalized"`
	MaxAbs float64   `json:"max_abs_error"`
}

type ComparisonReport struct {
	BlockBoundary     int             `json:"block_boundary_frame"`
	Frames            int             `json:"frames"`
	Channels          int             `json:"channels"`
	MaxAbsError       float64         `json:"max_abs_error"`
	MismatchedFrames  int             `json:"mismatched_frames"`
	MismatchedSamples int             `json:"mismatched_channel_samples"`
	FirstMismatch     *FrameDiff      `json:"first_mismatch,omitempty"`
	BoundaryWindow    []BoundaryPoint `json:"boundary_window"`
	TraceCSV          string          `json:"trace_csv"`
}

type CaseReport struct {
	Spec          CaseSpec             `json:"spec"`
	ITFile        string               `json:"it_file"`
	ITFileSHA     string               `json:"it_file_sha256"`
	PayloadFile   string               `json:"payload_file"`
	Parser        *ParserStage         `json:"parser_stage,omitempty"`
	Converter     *ConverterStage      `json:"converter_stage,omitempty"`
	Rate          *RateStage           `json:"rate_stage,omitempty"`
	Comparison    *ComparisonReport    `json:"comparison,omitempty"`
	Normalization *NormalizationReport `json:"normalization_native_feature,omitempty"`
	Render        *RenderReport        `json:"render_position_stage,omitempty"`
	Error         string               `json:"error,omitempty"`
	Panic         string               `json:"panic,omitempty"`
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func formatName(f any) string {
	return fmt.Sprintf("%T(%v)", f, f)
}

func runCaseSafe(spec CaseSpec, cv CanonicalVector, outDir string) (report *CaseReport) {
	defer func() {
		if r := recover(); r != nil {
			report = &CaseReport{
				Spec:  spec,
				Panic: fmt.Sprintf("%v\n%s", r, debug.Stack()),
			}
		}
	}()
	report, _ = runCase(spec, cv, outDir)
	return report
}

func runCase(spec CaseSpec, cv CanonicalVector, outDir string) (*CaseReport, error) {
	payload, err := encodeSamplePayload(spec, cv)
	if err != nil {
		return &CaseReport{Spec: spec, Error: err.Error()}, nil
	}
	fileBytes, err := buildITFile(spec, payload)
	if err != nil {
		return &CaseReport{Spec: spec, Error: err.Error()}, nil
	}

	filePath := filepath.Join(outDir, "files", spec.ID+".it")
	payloadPath := filepath.Join(outDir, "payloads", spec.ID+".bin")
	tracePath := filepath.Join(outDir, "traces", spec.ID+".csv")
	if err := os.WriteFile(filePath, fileBytes, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(payloadPath, payload, 0o644); err != nil {
		return nil, err
	}

	report := &CaseReport{
		Spec:        spec,
		ITFile:      filePath,
		ITFileSHA:   sha256Hex(fileBytes),
		PayloadFile: payloadPath,
	}

	parsedFile, err := itfile.Read(bytes.NewReader(fileBytes))
	if err != nil {
		report.Error = fmt.Sprintf("itfile.Read: %v", err)
		return report, nil
	}
	if len(parsedFile.Samples) != 1 {
		report.Error = fmt.Sprintf("parsed sample count = %d, want 1", len(parsedFile.Samples))
		return report, nil
	}
	fs := parsedFile.Samples[0]
	report.Parser = &ParserStage{
		HeaderLength:        fs.Header.Length,
		Flags:               uint8(fs.Header.Flags),
		ConvertFlags:        uint8(fs.Header.ConvertFlags),
		C5Speed:             fs.Header.C5Speed,
		SamplePointer:       uint32(fs.Header.SamplePointer),
		ParsedDataLength:    len(fs.Data),
		BuiltPayloadLength:  len(payload),
		ParsedPrefixMatches: bytes.HasPrefix(fs.Data, payload),
		ParsedDataSHA256:    sha256Hex(fs.Data),
		BuiltPayloadSHA256:  sha256Hex(payload),
	}

	songData, err := itformat.IT.LoadFromReader(bytes.NewReader(fileBytes), nil)
	if err != nil {
		report.Error = fmt.Sprintf("IT.LoadFromReader: %v", err)
		return report, nil
	}
	song, ok := songData.(*itlayout.Song[period.Linear])
	if !ok {
		report.Error = fmt.Sprintf("song type %T is not *layout.Song[period.Linear]", songData)
		return report, nil
	}
	if len(song.Instruments) != 1 {
		report.Error = fmt.Sprintf("converted instrument count = %d, want 1", len(song.Instruments))
		return report, nil
	}
	inst := song.Instruments[0]
	pcmInst, ok := inst.Inst.(*instrument.PCM[itvolume.FineVolume, itvolume.Volume, itpanning.Panning])
	if !ok {
		report.Error = fmt.Sprintf("instrument data type %T is not PCM", inst.Inst)
		return report, nil
	}
	sample := pcmInst.Sample
	report.Converter = &ConverterStage{
		SongType:       fmt.Sprintf("%T", song),
		InstrumentNum:  0,
		InstrumentType: fmt.Sprintf("%T", pcmInst),
		SampleRateHz:   float64(inst.GetSampleRate()),
		SampleLength:   sample.Length(),
		SampleChannels: sample.Channels(),
		SampleFormat:   fmt.Sprintf("%d", sample.Format()),
	}

	want := expectedNormalized(spec, cv)
	got := make([][]float64, spec.Frames)
	sample.Seek(0)
	for n := 0; n < spec.Frames; n++ {
		matrix, readErr := sample.Read()
		if readErr != nil {
			report.Error = fmt.Sprintf("sample.Read frame %d: %v", n, readErr)
			return report, nil
		}
		row := make([]float64, spec.Channels)
		for c := 0; c < spec.Channels; c++ {
			if c < matrix.Channels {
				row[c] = float64(matrix.StaticMatrix[c])
			}
		}
		got[n] = row
	}

	traceFile, err := os.Create(tracePath)
	if err != nil {
		return nil, err
	}
	tw := csv.NewWriter(traceFile)
	header := []string{"n", "want_l", "got_l", "abs_l"}
	if spec.Channels == 2 {
		header = append(header, "want_r", "got_r", "abs_r")
	}
	if err := tw.Write(header); err != nil {
		return nil, err
	}

	cmp := &ComparisonReport{
		BlockBoundary: boundaryIndex(spec),
		Frames:        spec.Frames,
		Channels:      spec.Channels,
		TraceCSV:      tracePath,
	}
	for n := 0; n < spec.Frames; n++ {
		rowErr := make([]float64, spec.Channels)
		rowMismatch := false
		record := []string{fmt.Sprintf("%d", n)}
		for c := 0; c < spec.Channels; c++ {
			diff := got[n][c] - want[n][c]
			if diff < 0 {
				diff = -diff
			}
			rowErr[c] = diff
			if diff > cmp.MaxAbsError {
				cmp.MaxAbsError = diff
			}
			if diff > 1e-6 {
				rowMismatch = true
				cmp.MismatchedSamples++
			}
			record = append(record,
				formatFloat(want[n][c]),
				formatFloat(got[n][c]),
				formatFloat(diff),
			)
		}
		if rowMismatch {
			cmp.MismatchedFrames++
			if cmp.FirstMismatch == nil {
				cmp.FirstMismatch = &FrameDiff{N: n, Want: append([]float64(nil), want[n]...), Got: append([]float64(nil), got[n]...), Abs: rowErr}
			}
		}
		if err := tw.Write(record); err != nil {
			return nil, err
		}
	}
	tw.Flush()
	if err := tw.Error(); err != nil {
		return nil, err
	}
	if err := traceFile.Close(); err != nil {
		return nil, err
	}

	b := cmp.BlockBoundary
	for n := max(0, b-4); n < min(spec.Frames, b+7); n++ {
		maxErr := 0.0
		for c := 0; c < spec.Channels; c++ {
			maxErr = max(maxErr, absFloat(got[n][c]-want[n][c]))
		}
		cmp.BoundaryWindow = append(cmp.BoundaryWindow, BoundaryPoint{
			N:      n,
			Want:   append([]float64(nil), want[n]...),
			Got:    append([]float64(nil), got[n]...),
			MaxAbs: maxErr,
		})
	}
	report.Comparison = cmp

	conv := period.LinearConverter{System: itsystem.ITSystem}
	p := conv.GetPeriod(note.Normal(60))
	freqMul := float64(conv.GetFrequency(p))
	rate := &RateStage{TriggerNote: 60, PeriodFinetune: int(p.Finetune), LinearFrequency: freqMul}
	for _, outRate := range []float64{8363, 44100} {
		actualRate := inst.GetSampleRate()
		add := conv.GetSamplerAdd(p, actualRate, frequency.Frequency(outRate))
		expectedAdd := conv.GetSamplerAdd(p, frequency.Frequency(spec.C5Speed), frequency.Frequency(outRate))
		ratio := float64(actualRate) / float64(spec.C5Speed)
		rate.Checks = append(rate.Checks, RateCheck{
			OutputRateHz:    outRate,
			SamplerAdd:      add,
			ExpectedAdd:     expectedAdd,
			EffectiveRateHz: add * outRate,
			RateRatio:       ratio,
			CentsDeviation:  centsRatio(float64(actualRate), float64(spec.C5Speed)),
		})
	}
	report.Rate = rate
	report.Normalization = auditNativeNormalization(spec, fileBytes, want)
	report.Render = auditRenderSmoke(songData)
	return report, nil
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func formatFloat(v float64) string {
	return fmt.Sprintf("%.12g", v)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
