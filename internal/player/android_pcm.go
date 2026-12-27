package player

import (
	"encoding/binary"
	"math"

	"takt/modules/androidaudio"
)

func bytesPerSampleForFormat(format androidaudio.SampleFormat) int {
	switch format {
	case androidaudio.FormatPCM16:
		return 2
	case androidaudio.FormatPCM24:
		return 3
	case androidaudio.FormatPCM32, androidaudio.FormatFloat32:
		return 4
	default:
		return 2
	}
}

// packFloat32ToPCM converts interleaved float32 samples into little-endian PCM matching format.
// When srcChannels == 1 and dstChannels == 2, mono samples are duplicated to left and right.
// Returns the number of bytes written to dst.
func packFloat32ToPCM(dst []byte, src []float32, format androidaudio.SampleFormat, srcChannels, dstChannels int) int {
	if len(src) == 0 || len(dst) == 0 || srcChannels <= 0 || dstChannels <= 0 {
		return 0
	}
	bps := bytesPerSampleForFormat(format)
	frameBytes := dstChannels * bps
	frames := min(len(src)/srcChannels, len(dst)/frameBytes)
	if frames <= 0 {
		return 0
	}

	off := 0
	for f := range frames {
		srcBase := f * srcChannels
		for c := range dstChannels {
			var sample float32
			if c < srcChannels {
				sample = src[srcBase+c]
			} else if srcChannels == 1 {
				sample = src[srcBase]
			}
			if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) {
				sample = 0
			}
			switch format {
			case androidaudio.FormatPCM16:
				v := math.Round(float64(sample) * 32768.0)
				if v > 32767.0 {
					v = 32767.0
				} else if v < -32768.0 {
					v = -32768.0
				}
				binary.LittleEndian.PutUint16(dst[off:], uint16(int16(v)))
				off += 2
			case androidaudio.FormatPCM24:
				v := math.Round(float64(sample) * 8388608.0)
				if v > 8388607.0 {
					v = 8388607.0
				} else if v < -8388608.0 {
					v = -8388608.0
				}
				iv := int32(v)
				dst[off] = byte(iv)
				dst[off+1] = byte(iv >> 8)
				dst[off+2] = byte(iv >> 16)
				off += 3
			case androidaudio.FormatPCM32:
				v := math.Round(float64(sample) * 2147483648.0)
				if v > 2147483647.0 {
					v = 2147483647.0
				} else if v < -2147483648.0 {
					v = -2147483648.0
				}
				binary.LittleEndian.PutUint32(dst[off:], uint32(int32(v)))
				off += 4
			case androidaudio.FormatFloat32:
				if sample > 1 {
					sample = 1
				} else if sample < -1 {
					sample = -1
				}
				binary.LittleEndian.PutUint32(dst[off:], math.Float32bits(sample))
				off += 4
			default:
				v := math.Round(float64(sample) * 32768.0)
				if v > 32767.0 {
					v = 32767.0
				} else if v < -32768.0 {
					v = -32768.0
				}
				binary.LittleEndian.PutUint16(dst[off:], uint16(int16(v)))
				off += 2
			}
		}
	}
	return off
}
