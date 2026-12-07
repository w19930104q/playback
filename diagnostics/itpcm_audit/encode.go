package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

var encoderProfile = "reference"

type bitWriter struct {
	buf []byte
	cur byte
	n   int
}

func (w *bitWriter) write(width int, value uint32) {
	for width > 0 {
		room := 8 - w.n
		take := min(width, room)
		mask := uint32(1<<take - 1)
		w.cur |= byte(value&mask) << w.n
		value >>= take
		width -= take
		w.n += take
		if w.n == 8 {
			w.buf = append(w.buf, w.cur)
			w.cur = 0
			w.n = 0
		}
	}
}

func (w *bitWriter) flush() []byte {
	if w.n > 0 {
		w.buf = append(w.buf, w.cur)
		w.cur = 0
		w.n = 0
	}
	return w.buf
}

func deltaBlock8(block []int8, double bool) []int8 {
	d := deltaOnce8(block)
	if double {
		d = deltaOnce8(d)
	}
	return d
}

func deltaOnce8(in []int8) []int8 {
	out := make([]int8, len(in))
	old := int32(0)
	for i, v := range in {
		cur := int32(v)
		out[i] = int8(cur - old)
		old = cur
	}
	return out
}

func deltaBlock16(block []int16, double bool) []int16 {
	d := deltaOnce16(block)
	if double {
		d = deltaOnce16(d)
	}
	return d
}

func deltaOnce16(in []int16) []int16 {
	out := make([]int16, len(in))
	old := int32(0)
	for i, v := range in {
		cur := int32(v)
		out[i] = int16(cur - old)
		old = cur
	}
	return out
}

func encodeITBlock8(deltas []int8) ([]byte, error) {
	const width = 6
	for _, d := range deltas {
		if d < -32 || d > 31 {
			return nil, fmt.Errorf("8-bit block delta %d does not fit fixed width %d", d, width)
		}
	}

	bw := bitWriter{}
	defWidth := 9
	escape := uint32(1<<(defWidth-1)) | uint32(width-1)
	bw.write(defWidth, escape)
	for _, d := range deltas {
		code := uint32(int32(d)) & uint32(1<<width-1)
		bw.write(width, code)
	}
	packed := bw.flush()

	out := make([]byte, 2+len(packed))
	binary.LittleEndian.PutUint16(out[:2], uint16(len(packed)))
	copy(out[2:], packed)
	return out, nil
}

func encodeITBlock16(deltas []int16) ([]byte, error) {
	const width = 16
	for _, d := range deltas {
		if d < -32768 || d > 32767 {
			return nil, fmt.Errorf("16-bit block delta %d does not fit fixed width %d", d, width)
		}
		// Width 16 uses IT mode B's escape window for signed codes -8..7.
		// Our scaled vectors are multiples of 1024, so only zero can be in
		// that window and its encoded bit pattern is 0, not the escape range.
		code := uint32(int32(d)) & 0xFFFF
		if code >= 32760 && code <= 32775 {
			return nil, fmt.Errorf("16-bit delta %d collides with mode-B width escape", d)
		}
	}

	bw := bitWriter{}
	defWidth := 17
	escape := uint32(1<<(defWidth-1)) | uint32(width-1)
	bw.write(defWidth, escape)
	for _, d := range deltas {
		code := uint32(int32(d)) & uint32(1<<width-1)
		bw.write(width, code)
	}
	packed := bw.flush()

	out := make([]byte, 2+len(packed))
	binary.LittleEndian.PutUint16(out[:2], uint16(len(packed)))
	copy(out[2:], packed)
	return out, nil
}

func encodeCompressedPlane8(values []int8, it215 bool) ([]byte, error) {
	var out bytes.Buffer
	const blockSamples = 0x8000
	for start := 0; start < len(values); start += blockSamples {
		end := min(start+blockSamples, len(values))
		deltas := deltaBlock8(values[start:end], it215)
		block, err := encodeITBlock8(deltas)
		if err != nil {
			return nil, err
		}
		out.Write(block)
	}
	return out.Bytes(), nil
}

func encodeCompressedPlane16(values []int16, it215 bool) ([]byte, error) {
	var out bytes.Buffer
	const blockSamples = 0x4000
	for start := 0; start < len(values); start += blockSamples {
		end := min(start+blockSamples, len(values))
		deltas := deltaBlock16(values[start:end], it215)
		block, err := encodeITBlock16(deltas)
		if err != nil {
			return nil, err
		}
		out.Write(block)
	}
	return out.Bytes(), nil
}

// encodeSamplePayload returns the exact bytes placed at IMPS.SamplePointer.
// Stereo IT >= 2.14 uses stereoSplit: every left frame is stored first and
// every right frame follows; it is not LRLR interleaving.
func encodeSamplePayload(spec CaseSpec, cv CanonicalVector) ([]byte, error) {
	if spec.Encoding == EncodingRaw {
		var out bytes.Buffer
		if spec.BitDepth == 8 {
			if err := binary.Write(&out, binary.LittleEndian, cv.L8[:spec.Frames]); err != nil {
				return nil, err
			}
			if spec.Channels == 2 {
				if err := binary.Write(&out, binary.LittleEndian, cv.R8[:spec.Frames]); err != nil {
					return nil, err
				}
			}
		} else {
			if err := binary.Write(&out, binary.LittleEndian, cv.L16[:spec.Frames]); err != nil {
				return nil, err
			}
			if spec.Channels == 2 {
				if err := binary.Write(&out, binary.LittleEndian, cv.R16[:spec.Frames]); err != nil {
					return nil, err
				}
			}
		}
		return out.Bytes(), nil
	}

	it215 := spec.Encoding == EncodingIT215
	var out bytes.Buffer
	if spec.BitDepth == 8 {
		var left []byte
		var err error
		if encoderProfile == "fixed" {
			left, err = encodeCompressedPlane8(cv.L8[:spec.Frames], it215)
		} else {
			left, err = encodeCompressedPlane8Reference(cv.L8[:spec.Frames], it215)
		}
		if err != nil {
			return nil, err
		}
		out.Write(left)
		if spec.Channels == 2 {
			var right []byte
			if encoderProfile == "fixed" {
				right, err = encodeCompressedPlane8(cv.R8[:spec.Frames], it215)
			} else {
				right, err = encodeCompressedPlane8Reference(cv.R8[:spec.Frames], it215)
			}
			if err != nil {
				return nil, err
			}
			out.Write(right)
		}
	} else {
		var left []byte
		var err error
		if encoderProfile == "fixed" {
			left, err = encodeCompressedPlane16(cv.L16[:spec.Frames], it215)
		} else {
			left, err = encodeCompressedPlane16Reference(cv.L16[:spec.Frames], it215)
		}
		if err != nil {
			return nil, err
		}
		out.Write(left)
		if spec.Channels == 2 {
			var right []byte
			if encoderProfile == "fixed" {
				right, err = encodeCompressedPlane16(cv.R16[:spec.Frames], it215)
			} else {
				right, err = encodeCompressedPlane16Reference(cv.R16[:spec.Frames], it215)
			}
			if err != nil {
				return nil, err
			}
			out.Write(right)
		}
	}
	return out.Bytes(), nil
}
