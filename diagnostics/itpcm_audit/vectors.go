package main

import (
	"fmt"
	"math"
)

type Encoding string

const (
	EncodingRaw   Encoding = "raw"
	EncodingIT214 Encoding = "it214"
	EncodingIT215 Encoding = "it215"
)

type CaseSpec struct {
	ID             string
	BitDepth       int
	Frames         int
	Channels       int
	Encoding       Encoding
	C5Speed        uint32
	TrackerVersion uint16
}

type CanonicalVector struct {
	L8  []int8
	R8  []int8
	L16 []int16
	R16 []int16
}

func lFormula(n int) int { return n%19 - 9 }
func rFormula(n int) int { return 7 - n%13 }

func buildCanonical() CanonicalVector {
	cv := CanonicalVector{
		L8:  make([]int8, 33000),
		R8:  make([]int8, 33000),
		L16: make([]int16, 17000),
		R16: make([]int16, 17000),
	}
	for n := 0; n < 33000; n++ {
		cv.L8[n] = int8(lFormula(n))
		cv.R8[n] = int8(rFormula(n))
	}
	for n := 0; n < 17000; n++ {
		cv.L16[n] = int16(lFormula(n) * 1024)
		cv.R16[n] = int16(rFormula(n) * 1024)
	}
	return cv
}

func allSpecs() []CaseSpec {
	specs := make([]CaseSpec, 0, 12)
	for _, bits := range []int{8, 16} {
		frames := 33000
		if bits == 16 {
			frames = 17000
		}
		for _, enc := range []Encoding{EncodingRaw, EncodingIT214, EncodingIT215} {
			version := uint16(0x0214)
			if enc == EncodingIT215 {
				version = 0x0215
			}
			for _, ch := range []int{1, 2} {
				id := fmt.Sprintf("%dbit-%df-%s-%dch", bits, frames, enc, ch)
				specs = append(specs, CaseSpec{
					ID:             id,
					BitDepth:       bits,
					Frames:         frames,
					Channels:       ch,
					Encoding:       enc,
					C5Speed:        8363,
					TrackerVersion: version,
				})
			}
		}
	}
	return specs
}

func expectedNormalized(spec CaseSpec, cv CanonicalVector) [][]float64 {
	out := make([][]float64, spec.Frames)
	for n := 0; n < spec.Frames; n++ {
		frame := make([]float64, spec.Channels)
		if spec.BitDepth == 8 {
			frame[0] = float64(cv.L8[n]) / 128.0
			if spec.Channels == 2 {
				frame[1] = float64(cv.R8[n]) / 128.0
			}
		} else {
			frame[0] = float64(cv.L16[n]) / 32768.0
			if spec.Channels == 2 {
				frame[1] = float64(cv.R16[n]) / 32768.0
			}
		}
		out[n] = frame
	}
	return out
}

func boundaryIndex(spec CaseSpec) int {
	if spec.BitDepth == 8 {
		return 0x8000 // 32768 8-bit samples per IT block
	}
	return 0x4000 // 16384 16-bit samples per IT block
}

func centsRatio(actual, expected float64) float64 {
	if actual <= 0 || expected <= 0 {
		return math.NaN()
	}
	return 1200 * math.Log2(actual/expected)
}
