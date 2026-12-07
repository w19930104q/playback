package main

import (
	"bytes"
	"encoding/binary"
	"fmt"

	itfile "github.com/gotracker/goaudiofile/music/tracked/it"
)

const (
	headerSize       = 192
	orderListOffset  = headerSize
	instPtrOffset    = orderListOffset + 1
	samplePtrOffset  = instPtrOffset + 4
	patternPtrOffset = samplePtrOffset + 4
	tableEndOffset   = patternPtrOffset + 4
)

func putU32At(buf []byte, offset int, value uint32) {
	binary.LittleEndian.PutUint32(buf[offset:offset+4], value)
}

// buildITFile writes a minimal but structurally complete IT module containing
// one new-format IMPI instrument, one IMPS sample, and one one-row pattern that
// plays note 60 (C-5) on instrument 1.
func buildITFile(spec CaseSpec, payload []byte) ([]byte, error) {
	var headBuf bytes.Buffer
	head := itfile.ModuleHeader{
		OrderCount:           1,
		InstrumentCount:      1,
		SampleCount:          1,
		PatternCount:         1,
		TrackerVersion:       spec.TrackerVersion,
		TrackerCompatVersion: spec.TrackerVersion,
		Flags: itfile.IMPMFlagStereo |
			itfile.IMPMFlagUseInstruments |
			itfile.IMPMFlagLinearSlides,
		GlobalVolume:      itfile.FineVolume(128),
		MixingVolume:      itfile.FineVolume(128),
		InitialSpeed:      6,
		InitialTempo:      125,
		PanningSeparation: 128,
	}
	copy(head.IMPM[:], "IMPM")
	copy(head.Name[:], "IT PCM AUDIT")
	head.ChannelPan[0] = 32 // IT 0..64 center position
	head.ChannelVol[0] = 64
	if err := binary.Write(&headBuf, binary.LittleEndian, &head); err != nil {
		return nil, err
	}
	if headBuf.Len() != headerSize {
		return nil, fmt.Errorf("IT header size = %d, want %d", headBuf.Len(), headerSize)
	}

	var f bytes.Buffer
	f.Write(headBuf.Bytes())
	f.WriteByte(0)            // order list: pattern 0
	f.Write(make([]byte, 12)) // instrument/sample/pattern pointers, patched below
	if f.Len() != tableEndOffset {
		return nil, fmt.Errorf("pointer table end = %d, want %d", f.Len(), tableEndOffset)
	}

	instOff := f.Len()
	inst := itfile.IMPIInstrument{
		NewNoteAction:  itfile.NewNoteActionCut,
		Fadeout:        0,
		GlobalVolume:   itfile.FineVolume(128),
		DefaultPan:     itfile.PanValue(32),
		TrackerVersion: spec.TrackerVersion,
		SampleCount:    1,
	}
	copy(inst.IMPI[:], "IMPI")
	copy(inst.Name[:], spec.ID)
	inst.NoteSampleKeyboard[60] = itfile.NoteSample{Note: 60, Sample: 1}
	if err := binary.Write(&f, binary.LittleEndian, &inst); err != nil {
		return nil, err
	}

	// Channel 0, flags=note+instrument, note C-5=60, instrument 1, row end.
	patternData := []byte{
		0x81,
		byte(itfile.ChannelDataFlagNote | itfile.ChannelDataFlagInstrument),
		60,
		1,
		0x00,
	}
	patOff := f.Len()
	if err := binary.Write(&f, binary.LittleEndian, uint16(len(patternData))); err != nil {
		return nil, err
	}
	if err := binary.Write(&f, binary.LittleEndian, uint16(1)); err != nil { // one row
		return nil, err
	}
	f.Write(make([]byte, 4)) // reserved
	f.Write(patternData)

	sampleOff := f.Len()
	sample := itfile.Sample{
		GlobalVolume:  itfile.Volume(64),
		Flags:         itfile.SampleFlagSampleExists,
		Volume:        itfile.Volume(64),
		ConvertFlags:  itfile.ConvertFlagSignedSamples,
		Length:        uint32(spec.Frames),
		C5Speed:       spec.C5Speed,
		SamplePointer: itfile.ParaPointer32(0),
	}
	copy(sample.IMPS[:], "IMPS")
	copy(sample.Name[:], spec.ID)
	if spec.BitDepth == 16 {
		sample.Flags |= itfile.SampleFlag16Bit
	}
	if spec.Channels == 2 {
		sample.Flags |= itfile.SampleFlagStereo
	}
	if spec.Encoding != EncodingRaw {
		sample.Flags |= itfile.SampleFlagCompressed
	}
	if spec.Encoding == EncodingIT215 {
		sample.ConvertFlags |= itfile.ConvertFlagSampleDelta
	}
	sampleHeaderSize := binary.Size(sample)
	payloadOff := sampleOff + sampleHeaderSize
	sample.SamplePointer = itfile.ParaPointer32(payloadOff)
	if err := binary.Write(&f, binary.LittleEndian, &sample); err != nil {
		return nil, err
	}
	if f.Len() != payloadOff {
		return nil, fmt.Errorf("sample header ends at %d, expected payload offset %d", f.Len(), payloadOff)
	}
	if _, err := f.Write(payload); err != nil {
		return nil, err
	}

	out := f.Bytes()
	putU32At(out, instPtrOffset, uint32(instOff))
	putU32At(out, samplePtrOffset, uint32(sampleOff))
	putU32At(out, patternPtrOffset, uint32(patOff))
	return out, nil
}
