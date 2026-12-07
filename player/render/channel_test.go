package render

import (
	"testing"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/frequency"
	"github.com/gotracker/playback/index"
	"github.com/gotracker/playback/mixing/volume"
	"github.com/gotracker/playback/period"
	"github.com/gotracker/playback/tracing"
	"github.com/gotracker/playback/voice"
)

type stubFilter struct {
	factor       float32
	playbackRate float32
}

func (s *stubFilter) Filter(m volume.Matrix) volume.Matrix {
	for i := 0; i < m.Channels; i++ {
		m.StaticMatrix[i] = volume.Volume(float32(m.StaticMatrix[i]) * s.factor)
	}
	return m
}
func (s *stubFilter) SetPlaybackRate(pr frequency.Frequency) { s.playbackRate = float32(pr) }
func (s *stubFilter) UpdateEnv(uint8)                        {}
func (s *stubFilter) Clone() filter.Filter                   { c := *s; return &c }

func TestChannelApplyFilterPipeline(t *testing.T) {
	plugin := &stubFilter{factor: 2}
	output := &stubFilter{factor: 0.5}
	ch := Channel[period.Linear]{
		PluginFilter: plugin,
		OutputFilter: output,
		GlobalVolume: 0.5,
	}

	dry := volume.Matrix{StaticMatrix: volume.StaticMatrix{1}, Channels: 1}
	wet := ch.ApplyFilter(dry)
	// dry -> plugin *2 -> 2; apply GlobalVolume 0.5 -> 1; output *0.5 -> 0.5
	if wet.StaticMatrix[0] != 0.5 {
		t.Fatalf("unexpected filtered value: %v", wet.StaticMatrix[0])
	}
}

type stopTrackingVoice struct {
	stopped bool
}

func (v *stopTrackingVoice) Clone(bool) voice.Voice                    { return &stopTrackingVoice{} }
func (v *stopTrackingVoice) DumpState(index.Channel, tracing.Tracer)   {}
func (v *stopTrackingVoice) Reset() error                              { return nil }
func (v *stopTrackingVoice) SetPlaybackRate(frequency.Frequency) error { return nil }
func (v *stopTrackingVoice) Attack()                                   {}
func (v *stopTrackingVoice) Release()                                  {}
func (v *stopTrackingVoice) Fadeout()                                  {}
func (v *stopTrackingVoice) Stop()                                     { v.stopped = true }
func (v *stopTrackingVoice) Tick() error                               { return nil }
func (v *stopTrackingVoice) RowEnd() error                             { return nil }
func (v *stopTrackingVoice) IsDone() bool                              { return v.stopped }
func (v *stopTrackingVoice) SetMuted(bool) error                       { return nil }
func (v *stopTrackingVoice) IsMuted() bool                             { return false }
func (v *stopTrackingVoice) GetSampleRate() frequency.Frequency        { return 0 }

func TestChannelStopVoiceReleasesSlotAndRemovalCallbackOnce(t *testing.T) {
	ch := Channel[period.Linear]{}
	v := &stopTrackingVoice{}
	removals := 0

	ch.StartVoice(v, func() { removals++ })
	if ch.GetVoice() != v {
		t.Fatalf("expected started voice to be assigned")
	}

	ch.StopVoice()
	if !v.stopped {
		t.Fatalf("expected voice Stop to be called")
	}
	if ch.GetVoice() != nil {
		t.Fatalf("expected stopped channel slot to be cleared")
	}
	if removals != 1 {
		t.Fatalf("expected removal callback once, got %d", removals)
	}

	ch.StopVoice()
	if removals != 1 {
		t.Fatalf("expected repeated StopVoice to be a no-op, got removal count %d", removals)
	}
}
