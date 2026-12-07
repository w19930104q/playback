package main

import (
	"bytes"
	"fmt"

	itformat "github.com/gotracker/playback/format/it"
	itlayout "github.com/gotracker/playback/format/it/layout"
	itpanning "github.com/gotracker/playback/format/it/panning"
	itvolume "github.com/gotracker/playback/format/it/volume"
	"github.com/gotracker/playback/instrument"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/period"
	"github.com/gotracker/playback/player/feature"
	playermachine "github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/player/machine/settings"
	playersampler "github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/song"
)

func auditNativeNormalization(spec CaseSpec, fileBytes []byte, want [][]float64) *NormalizationReport {
	rep := &NormalizationReport{Feature: "feature.UseNativeSampleFormat(true)"}
	sd, err := itformat.IT.LoadFromReader(bytes.NewReader(fileBytes), []feature.Feature{feature.UseNativeSampleFormat(true)})
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	songData, ok := sd.(*itlayout.Song[period.Linear])
	if !ok {
		rep.Error = fmt.Sprintf("native song type %T", sd)
		return rep
	}
	if len(songData.Instruments) != 1 {
		rep.Error = fmt.Sprintf("native instrument count %d", len(songData.Instruments))
		return rep
	}
	pcmInst, ok := songData.Instruments[0].Inst.(*instrument.PCM[itvolume.FineVolume, itvolume.Volume, itpanning.Panning])
	if !ok {
		rep.Error = fmt.Sprintf("native instrument type %T", songData.Instruments[0].Inst)
		return rep
	}
	sample := pcmInst.Sample
	rep.SampleFormat = fmt.Sprintf("%d", sample.Format())
	rep.SampleLength = sample.Length()
	rep.SampleChannels = sample.Channels()
	sample.Seek(0)
	for n := 0; n < spec.Frames; n++ {
		matrix, err := sample.Read()
		if err != nil {
			rep.Error = fmt.Sprintf("native read frame %d: %v", n, err)
			return rep
		}
		rowErr := make([]float64, spec.Channels)
		rowMismatch := false
		for c := 0; c < spec.Channels; c++ {
			got := 0.0
			if c < matrix.Channels {
				got = float64(matrix.StaticMatrix[c])
			}
			diff := absFloat(got - want[n][c])
			rowErr[c] = diff
			rep.MaxAbsError = max(rep.MaxAbsError, diff)
			if diff > 1e-6 {
				rowMismatch = true
			}
		}
		if rowMismatch {
			rep.MismatchedFrames++
			if rep.FirstMismatch == nil {
				got := make([]float64, spec.Channels)
				for c := range got {
					if c < matrix.Channels {
						got[c] = float64(matrix.StaticMatrix[c])
					}
				}
				rep.FirstMismatch = &FrameDiff{N: n, Want: append([]float64(nil), want[n]...), Got: got, Abs: rowErr}
			}
		}
	}
	return rep
}

func auditRenderSmoke(sd song.Data) *RenderReport {
	const outputRate = 8363
	rep := &RenderReport{
		OutputRateHz: outputRate,
	}
	player, err := playermachine.NewMachine(sd, settings.UserSettings{})
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	if err := player.Advance(); err != nil {
		rep.Error = fmt.Sprintf("Advance: %v", err)
		return rep
	}
	var tickFrames int
	out := playersampler.NewSampler(outputRate, 2, 1.0, func(premix *output.PremixData) {
		tickFrames = premix.SamplesLen
	})
	if err := player.Render(out); err != nil {
		rep.Error = fmt.Sprintf("Render: %v", err)
		return rep
	}
	rep.OutputFramesInFirstTick = tickFrames
	rep.RenderCompletedWithoutPanic = tickFrames > 0
	return rep
}
