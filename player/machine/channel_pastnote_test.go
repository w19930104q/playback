package machine

import (
	"testing"

	"github.com/gotracker/playback/player/render"
)

func TestPastNoteSlotIsReusedAfterDoneCleanup(t *testing.T) {
	m := &machine[stubPeriod, stubGV, stubGV, stubGV, stubPan]{
		virtualOutputs: make([]render.Channel[stubPeriod], 2),
	}
	c := &channel[stubPeriod, stubGV, stubGV, stubGV, stubPan]{}

	first := &doneVoice{}
	c.addPastNote(m, first)

	if len(c.pastNotes) != 1 || c.pastNotes[0] != 0 {
		t.Fatalf("unexpected past notes after add: %+v", c.pastNotes)
	}
	if got := m.virtualOutputs[0].GetVoice(); got != first {
		t.Fatalf("expected first voice in virtual slot 0, got %T", got)
	}

	c.updatePastNotes(m)

	if len(c.pastNotes) != 0 {
		t.Fatalf("expected past note list to be cleared, got %+v", c.pastNotes)
	}
	if got := m.virtualOutputs[0].GetVoice(); got != nil {
		t.Fatalf("expected virtual slot 0 to be released, got %T", got)
	}

	second := &doneVoice{}
	c.addPastNote(m, second)

	if len(c.pastNotes) != 1 || c.pastNotes[0] != 0 {
		t.Fatalf("expected cleaned slot 0 to be reused, got %+v", c.pastNotes)
	}
	if got := m.virtualOutputs[0].GetVoice(); got != second {
		t.Fatalf("expected second voice in reused slot 0, got %T", got)
	}
}

func TestAddPastNoteStopsVoiceWhenNoVirtualSlots(t *testing.T) {
	m := &machine[stubPeriod, stubGV, stubGV, stubGV, stubPan]{}
	c := &channel[stubPeriod, stubGV, stubGV, stubGV, stubPan]{}
	v := &doneVoice{}

	c.addPastNote(m, v)

	if len(c.pastNotes) != 0 {
		t.Fatalf("expected no tracked past note without virtual outputs, got %+v", c.pastNotes)
	}
}
