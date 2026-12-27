package player

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/audio"
	"github.com/miukyo/innertubex/extraction"

	"takt/internal/domain"
	"takt/internal/lossless"
)

type streamSizer interface {
	Size() int64
}

type streamProbe struct {
	formatName       string
	sampleRateHz     int
	bitDepth         int
	channels         int
	audioStartOffset int64
}

// ownedStreamReader mirrors audio.OpenStream's io.Closer ownership wrapper so closing
// the audio.Player closes the underlying reader once without losing io.ReaderAt.
type ownedStreamReader struct {
	io.ReadSeekCloser
	once sync.Once
}

func (r *ownedStreamReader) Close() (err error) {
	r.once.Do(func() { err = r.ReadSeekCloser.Close() })
	return err
}

type closingAudioDecoder struct {
	audio.Decoder
	owner io.Closer
}

func (d closingAudioDecoder) Close() error {
	if c, ok := d.Decoder.(io.Closer); ok {
		return errors.Join(c.Close(), d.owner.Close())
	}
	return d.owner.Close()
}

// probeStreamHeader reads lossless container headers (FLAC STREAMINFO or WAV fmt chunk)
// to extract source bit depth, sample rate, and channel count, always rewinding r to 0.
func probeStreamHeader(r io.ReadSeeker) streamProbe {
	if r == nil {
		return streamProbe{}
	}
	defer func() {
		_, _ = r.Seek(0, io.SeekStart)
	}()

	var p streamProbe
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return p
	}
	var head [12]byte
	n, err := io.ReadFull(r, head[:])
	if err != nil && err != io.ErrUnexpectedEOF {
		return p
	}
	if n < 4 {
		return p
	}

	// Skip optional leading ID3v2 tag before checking for FLAC header.
	from := int64(0)
	if n >= 10 && string(head[:3]) == "ID3" {
		size := int64(head[6]&0x7f)<<21 | int64(head[7]&0x7f)<<14 | int64(head[8]&0x7f)<<7 | int64(head[9]&0x7f)
		from = 10 + size
		if _, err := r.Seek(from, io.SeekStart); err != nil {
			return p
		}
		n, err = io.ReadFull(r, head[:])
		if err != nil && err != io.ErrUnexpectedEOF {
			return p
		}
		if n < 4 {
			return p
		}
	}

	// Fast exit for MP4 containers (ftyp) so MP4/SABR probing adds zero extra reads.
	if n >= 8 && string(head[4:8]) == "ftyp" {
		return p
	}

	// FLAC STREAMINFO metadata block immediately follows "fLaC".
	if string(head[:4]) == "fLaC" {
		if _, err := r.Seek(from+4, io.SeekStart); err != nil {
			return p
		}
		var blkHead [4]byte
		if _, err := io.ReadFull(r, blkHead[:]); err != nil {
			return p
		}
		blockType := blkHead[0] & 0x7f
		length := int(blkHead[1])<<16 | int(blkHead[2])<<8 | int(blkHead[3])
		if blockType == 0 && length == 34 {
			var b [34]byte
			if _, err := io.ReadFull(r, b[:]); err == nil {
				sr := int(uint32(b[10])<<12 | uint32(b[11])<<4 | uint32(b[12])>>4)
				ch := int((b[12]>>1)&0x07) + 1
				bps := int(((b[12]&0x01)<<4)|(b[13]>>4)) + 1
				if sr > 0 {
					p.sampleRateHz = sr
				}
				if ch > 0 {
					p.channels = ch
				}
				if bps > 0 {
					p.bitDepth = bps
				}
			}
		}
		return p
	}

	// RIFF/WAVE chunk scan for "fmt ", capped at 16 chunks and 1 MiB.
	if n >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WAVE" {
		const (
			maxChunks = 16
			maxOffset = 1 << 20
		)
		off := from + 12
		for range maxChunks {
			if off >= maxOffset {
				break
			}
			if _, err := r.Seek(off, io.SeekStart); err != nil {
				break
			}
			var chHead [8]byte
			if _, err := io.ReadFull(r, chHead[:]); err != nil {
				break
			}
			chunkID := string(chHead[:4])
			chunkSize := int64(binary.LittleEndian.Uint32(chHead[4:8]))
			off += 8
			if chunkID == "fmt " && chunkSize >= 16 {
				var fmtBuf [16]byte
				if _, err := io.ReadFull(r, fmtBuf[:]); err == nil {
					ch := int(binary.LittleEndian.Uint16(fmtBuf[2:4]))
					sr := int(binary.LittleEndian.Uint32(fmtBuf[4:8]))
					bps := int(binary.LittleEndian.Uint16(fmtBuf[14:16]))
					if sr > 0 {
						p.sampleRateHz = sr
					}
					if ch > 0 {
						p.channels = ch
					}
					if bps > 0 {
						p.bitDepth = bps
					}
				}
				break
			}
			step := chunkSize
			if step%2 == 1 {
				step++
			}
			if step < 0 || off+step < off {
				break
			}
			off += step
		}
	}
	return p
}

// openAudioStreamWithProbe probes container metadata, opens the decoder via audio.NewDecoder,
// preserves io.Closer and io.ReaderAt behavior identical to audio.OpenStream, and returns the player.
func openAudioStreamWithProbe(r io.ReadSeeker) (*audio.Player, streamProbe, error) {
	return openAudioStreamWithProbeAndDSP(r, nil)
}

func openAudioStreamWithProbeAndDSP(r io.ReadSeeker, dsp *dspController) (*audio.Player, streamProbe, error) {
	d, probe, err := openAudioDecoderWithProbeAndDSP(r, dsp)
	if err != nil {
		return nil, probe, err
	}
	return audio.NewPlayer(d), probe, nil
}

func openAudioDecoderWithProbeAndDSP(r io.ReadSeeker, dsp *dspController) (audio.Decoder, streamProbe, error) {
	probe := probeStreamHeader(r)
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, probe, err
	}

	var owner *ownedStreamReader
	decReader := r
	if c, ok := r.(io.ReadSeekCloser); ok {
		owner = &ownedStreamReader{ReadSeekCloser: c}
		decReader = owner
		if at, ok := c.(io.ReaderAt); ok {
			// MP4 reads packets at offsets without seeking.
			decReader = struct {
				*ownedStreamReader
				io.ReaderAt
			}{owner, at}
		}
	}

	d, formatName, err := audio.NewDecoder(decReader)
	if err != nil {
		return nil, probe, err
	}
	probe.formatName = formatName
	if probe.sampleRateHz <= 0 && d.SampleRate() > 0 {
		probe.sampleRateHz = d.SampleRate()
	}
	if probe.channels <= 0 && d.Channels() > 0 {
		probe.channels = d.Channels()
	}
	if formatName == "flac" {
		if off, err := decReader.Seek(0, io.SeekCurrent); err == nil && off > 0 {
			probe.audioStartOffset = off
		}
	}

	if dsp != nil {
		d = newDSPAudioDecoder(d, dsp)
	}
	if owner != nil {
		d = closingAudioDecoder{Decoder: d, owner: owner}
	}
	return d, probe, nil
}

func buildAudioQuality(stream *extraction.ExtractedStream, probe streamProbe, meta streamResponseMeta, totalBytes int64, dur time.Duration) domain.AudioQuality {
	var q domain.AudioQuality
	var rawCodecs, rawMime string
	if stream != nil {
		rawCodecs = strings.ToLower(strings.TrimSpace(stream.Codecs))
		rawMime = baseAudioMime(stream.MimeType)
		q.Itag = stream.Itag
		if stream.SabrBootstrap != nil {
			q.Transport = "SABR"
		} else {
			q.Transport = "Direct"
		}
		if stream.ProfileID == lossless.ProfileID || strings.EqualFold(stream.ClientName, lossless.ClientName) {
			q.Source = "Monochrome"
		} else {
			q.Source = "YouTube Music"
		}
	}
	if rawMime == "" && meta.ContentType != "" {
		rawMime = baseAudioMime(meta.ContentType)
	}

	q.Codec, q.Container, q.Lossless = classifyAudioFormat(probe.formatName, rawCodecs, rawMime)

	if probe.sampleRateHz > 0 {
		q.SampleRateHz = probe.sampleRateHz
	} else if stream != nil && stream.SampleRate != nil && *stream.SampleRate > 0 {
		q.SampleRateHz = *stream.SampleRate
	}
	if q.Lossless && probe.bitDepth > 0 {
		q.BitDepth = probe.bitDepth
	}
	if probe.channels > 0 {
		q.Channels = probe.channels
	}

	if stream != nil && stream.Bitrate != nil && *stream.Bitrate > 0 {
		q.BitrateKbps = (*stream.Bitrate + 500) / 1000
	} else if totalBytes > 0 && dur > 0 {
		payloadBytes := totalBytes - probe.audioStartOffset
		if payloadBytes <= 0 {
			payloadBytes = totalBytes
		}
		kbps := int(math.Round((float64(payloadBytes) * 8.0 / dur.Seconds()) / 1000.0))
		if kbps > 0 && kbps < 50000 {
			q.BitrateKbps = kbps
		}
	}
	if q.BitrateKbps == 0 && !q.Lossless && meta.BitrateKbps > 0 {
		q.BitrateKbps = meta.BitrateKbps
	}

	switch {
	case q.Lossless && q.SampleRateHz > 48000:
		q.Tier = domain.AudioQualityHiRes
	case q.Lossless:
		q.Tier = domain.AudioQualityLossless
	case q.Codec != "" && q.BitrateKbps >= 192:
		q.Tier = domain.AudioQualityHigh
	case q.Codec != "":
		q.Tier = domain.AudioQualityStandard
	}
	return q
}

func baseAudioMime(mime string) string {
	base, _, _ := strings.Cut(mime, ";")
	return strings.ToLower(strings.TrimSpace(base))
}

func classifyAudioFormat(formatName, codecs, mime string) (codec, container string, isLossless bool) {
	fmtLower := strings.ToLower(strings.TrimSpace(formatName))
	switch {
	case fmtLower == "flac":
		return "FLAC", "FLAC", true
	case fmtLower == "wav":
		return "WAV", "WAV", true
	case fmtLower == "mp4":
		switch {
		case strings.Contains(codecs, "flac"):
			return "FLAC", "MP4", true
		case strings.Contains(codecs, "alac"):
			return "ALAC", "MP4", true
		case strings.Contains(codecs, "mp4a.40.29"):
			return "HE-AAC v2", "MP4", false
		case strings.Contains(codecs, "mp4a.40.5"):
			return "HE-AAC", "MP4", false
		case strings.Contains(codecs, "mp4a.40.2"):
			return "AAC-LC", "MP4", false
		default:
			return "AAC", "MP4", false
		}
	case strings.Contains(codecs, "flac") || mime == "audio/flac" || mime == "audio/x-flac":
		container = "FLAC"
		if mime == "audio/mp4" || mime == "audio/m4a" || mime == "audio/x-m4a" {
			container = "MP4"
		}
		return "FLAC", container, true
	case strings.Contains(codecs, "alac"):
		return "ALAC", "MP4", true
	case mime == "audio/wav" || mime == "audio/x-wav" || mime == "audio/wave":
		return "WAV", "WAV", true
	case strings.Contains(codecs, "mp4a.40.29"):
		return "HE-AAC v2", containerOrDefault(fmtLower, mime, "MP4"), false
	case strings.Contains(codecs, "mp4a.40.5"):
		return "HE-AAC", containerOrDefault(fmtLower, mime, "MP4"), false
	case strings.Contains(codecs, "mp4a.40.2"):
		return "AAC-LC", containerOrDefault(fmtLower, mime, "MP4"), false
	case strings.Contains(codecs, "mp4a") || fmtLower == "aac" || mime == "audio/aac":
		return "AAC", containerOrDefault(fmtLower, mime, "ADTS"), false
	case strings.Contains(codecs, "opus") || mime == "audio/opus":
		container = "WebM"
		if mime == "audio/ogg" {
			container = "Ogg"
		}
		return "Opus", container, false
	case fmtLower == "mp3" || mime == "audio/mpeg" || mime == "audio/mp3":
		return "MP3", "MP3", false
	case fmtLower == "vorbis" || strings.Contains(codecs, "vorbis") || mime == "audio/ogg":
		return "Vorbis", "Ogg", false
	case mime == "audio/mp4" || mime == "audio/m4a" || mime == "audio/x-m4a":
		return "AAC", "MP4", false
	default:
		return "", "", false
	}
}

func containerOrDefault(fmtLower, mime, fallback string) string {
	switch {
	case fmtLower == "mp4" || mime == "audio/mp4" || mime == "audio/m4a" || mime == "audio/x-m4a":
		return "MP4"
	case fmtLower == "aac" || mime == "audio/aac":
		return "ADTS"
	default:
		return fallback
	}
}
