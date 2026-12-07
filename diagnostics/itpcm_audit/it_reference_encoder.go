package main

import (
	"encoding/binary"
	"fmt"
)

type itWidthParams struct {
	defWidth int
	lower    []int64
	upper    []int64
	fetchA   int
	lowerB   int
	upperB   int
	mask     uint32
	is16     bool
}

var it8Params = itWidthParams{
	defWidth: 9,
	lower:    []int64{0, -1, -3, -7, -15, -31, -60, -124, -128},
	upper:    []int64{0, 1, 3, 7, 15, 31, 59, 123, 127},
	fetchA:   3,
	lowerB:   -4,
	upperB:   3,
	mask:     0xFF,
	is16:     false,
}

var it16Params = itWidthParams{
	defWidth: 17,
	lower:    []int64{0, -1, -3, -7, -15, -31, -56, -120, -248, -504, -1016, -2040, -4088, -8184, -16376, -32760, -32768},
	upper:    []int64{0, 1, 3, 7, 15, 31, 55, 119, 247, 503, 1015, 2039, 4087, 8183, 16375, 32759, 32767},
	fetchA:   4,
	lowerB:   -8,
	upperB:   7,
	mask:     0xFFFF,
	is16:     true,
}

var itWidthChangeSize = []int{4, 5, 6, 7, 8, 9, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17}

func itGetWidthChangeSize(w int, is16 bool) int {
	size := itWidthChangeSize[w-1]
	if w <= 6 && is16 {
		size++
	}
	return size
}

func itConvertWidth(curWidth, newWidth int) int {
	curWidth--
	newWidth--
	if newWidth != curWidth && newWidth > curWidth {
		newWidth--
	}
	return newWidth
}

func itSquishRecurse[T ~int8 | ~int16](p itWidthParams, bwt []int8, sWidth, lWidth, rWidth int, width, offset, length, total int, data []T) {
	if width+1 < 1 {
		for i := offset; i < offset+length; i++ {
			bwt[i] = int8(sWidth)
		}
		return
	}

	i := offset
	end := offset + length
	for i < end {
		value := int64(data[i])
		if value >= p.lower[width] && value <= p.upper[width] {
			start := i
			for i < end && int64(data[i]) >= p.lower[width] && int64(data[i]) <= p.upper[width] {
				i++
			}
			blockLength := i - start
			xlWidth := sWidth
			if start == offset {
				xlWidth = lWidth
			}
			xrWidth := sWidth
			if i == end {
				xrWidth = rWidth
			}

			wcsl := itGetWidthChangeSize(xlWidth, p.is16)
			wcss := itGetWidthChangeSize(sWidth, p.is16)
			wcsw := itGetWidthChangeSize(width+1, p.is16)

			var keepDown, levelLeft int
			if i == total {
				keepDown = wcsl + (width+1)*blockLength
				levelLeft = wcsl + sWidth*blockLength
				if xlWidth == sWidth {
					levelLeft -= wcsl
				}
			} else {
				keepDown = wcsl + (width+1)*blockLength + wcsw
				levelLeft = wcsl + sWidth*blockLength + wcss
				if xlWidth == sWidth {
					levelLeft -= wcsl
				}
				if xrWidth == sWidth {
					levelLeft -= wcss
				}
			}

			nextS := sWidth
			if keepDown <= levelLeft {
				nextS = width + 1
			}
			itSquishRecurse(p, bwt, nextS, xlWidth, xrWidth, width-1, start, blockLength, total, data)
		} else {
			bwt[i] = int8(sWidth)
			i++
		}
	}
}

func encodeITBlockReference[T ~int8 | ~int16](p itWidthParams, deltas []T) ([]byte, error) {
	if len(deltas) == 0 {
		return nil, fmt.Errorf("empty IT compression block")
	}
	bwt := make([]int8, len(deltas))
	for i := range bwt {
		bwt[i] = int8(p.defWidth)
	}
	itSquishRecurse(p, bwt, p.defWidth, p.defWidth, p.defWidth, p.defWidth-2, 0, len(deltas), len(deltas), deltas)

	bw := bitWriter{}
	width := p.defWidth
	for i, delta := range deltas {
		targetWidth := int(bwt[i])
		if targetWidth != width {
			if width <= 6 {
				bw.write(width, uint32(1<<(width-1)))
				bw.write(p.fetchA, uint32(itConvertWidth(width, targetWidth)))
			} else if width < p.defWidth {
				xv := uint32(1<<(width-1) + p.lowerB + itConvertWidth(width, targetWidth))
				bw.write(width, xv)
			} else {
				xv := uint32(1<<(width-1) + targetWidth - 1)
				bw.write(width, xv)
			}
			width = targetWidth
		}
		bw.write(width, uint32(int64(delta))&p.mask)
	}
	packed := bw.flush()
	if len(packed) > 0xFFFF {
		return nil, fmt.Errorf("IT block compressed size %d exceeds uint16", len(packed))
	}
	out := make([]byte, 2+len(packed))
	binary.LittleEndian.PutUint16(out[:2], uint16(len(packed)))
	copy(out[2:], packed)
	return out, nil
}

func encodeCompressedPlane8Reference(values []int8, it215 bool) ([]byte, error) {
	var out []byte
	const blockSamples = 0x8000
	for start := 0; start < len(values); start += blockSamples {
		end := min(start+blockSamples, len(values))
		block := values[start:end]
		deltas := deltaOnce8(block)
		if it215 {
			deltas = deltaOnce8(deltas)
		}
		encoded, err := encodeITBlockReference(it8Params, deltas)
		if err != nil {
			return nil, err
		}
		out = append(out, encoded...)
	}
	return out, nil
}

func encodeCompressedPlane16Reference(values []int16, it215 bool) ([]byte, error) {
	var out []byte
	const blockSamples = 0x4000
	for start := 0; start < len(values); start += blockSamples {
		end := min(start+blockSamples, len(values))
		block := values[start:end]
		deltas := deltaOnce16(block)
		if it215 {
			deltas = deltaOnce16(deltas)
		}
		encoded, err := encodeITBlockReference(it16Params, deltas)
		if err != nil {
			return nil, err
		}
		out = append(out, encoded...)
	}
	return out, nil
}
