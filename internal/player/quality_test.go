package player

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/miukyo/innertubex/extraction"
	"github.com/miukyo/innertubex/sabr"

	"takt/internal/domain"
	"takt/internal/lossless"
)

func makeFLACHeader(sampleRate, channels, bitDepth int) []byte {
	var streamInfo [34]byte
	// Pack 20-bit sampleRate, 3-bit (channels-1), 5-bit (bitDepth-1) into bytes 10..13.
	ch := channels - 1
	bps := bitDepth - 1
	streamInfo[10] = byte(sampleRate >> 12)
	streamInfo[11] = byte(sampleRate >> 4)
	streamInfo[12] = byte((sampleRate<<4)&0xf0) | byte((ch&0x07)<<1) | byte((bps>>4)&0x01)
	streamInfo[13] = byte((bps & 0x0f) << 4)

	var buf bytes.Buffer
	buf.WriteString("fLaC")
	buf.Write([]byte{0x80, 0x00, 0x00, 34}) // last metadata block, STREAMINFO, length 34
	buf.Write(streamInfo[:])
	return buf.Bytes()
}

func makeID3v2Prefix(payloadLen int) []byte {
	head := make([]byte, 10+payloadLen)
	copy(head[0:3], "ID3")
	head[3] = 3
	head[6] = byte((payloadLen >> 21) & 0x7f)
	head[7] = byte((payloadLen >> 14) & 0x7f)
	head[8] = byte((payloadLen >> 7) & 0x7f)
	head[9] = byte(payloadLen & 0x7f)
	return head
}

func makePCMWAV(sampleRate, channels, bitDepth, numFrames int) []byte {
	bytesPerSample := bitDepth / 8
	dataLen := numFrames * channels * bytesPerSample
	byteRate := sampleRate * channels * bytesPerSample
	blockAlign := channels * bytesPerSample

	buf := make([]byte, 44+dataLen)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataLen))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(buf[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(buf[34:36], uint16(bitDepth))
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataLen))
	return buf
}

func TestProbeStreamHeader(t *testing.T) {
	tests := []struct {
		name     string
		data     []byte
		wantSR   int
		wantCh   int
		wantBits int
	}{
		{
			name:     "FLAC 16/44.1 stereo",
			data:     makeFLACHeader(44100, 2, 16),
			wantSR:   44100,
			wantCh:   2,
			wantBits: 16,
		},
		{
			name:     "FLAC 24/96 stereo",
			data:     makeFLACHeader(96000, 2, 24),
			wantSR:   96000,
			wantCh:   2,
			wantBits: 24,
		},
		{
			name:     "ID3v2 + FLAC 24/192 mono",
			data:     append(makeID3v2Prefix(128), makeFLACHeader(192000, 1, 24)...),
			wantSR:   192000,
			wantCh:   1,
			wantBits: 24,
		},
		{
			name:     "WAV 16/48 stereo",
			data:     makePCMWAV(48000, 2, 16, 480),
			wantSR:   48000,
			wantCh:   2,
			wantBits: 16,
		},
		{
			name: "MP4 ftyp fast exit",
			data: []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'M', '4', 'A', ' '},
		},
		{
			name: "truncated bytes",
			data: []byte{'f', 'L'},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rs := bytes.NewReader(tc.data)
			got := probeStreamHeader(rs)
			if got.sampleRateHz != tc.wantSR || got.channels != tc.wantCh || got.bitDepth != tc.wantBits {
				t.Fatalf("probeStreamHeader = %+v, want sr=%d ch=%d bits=%d", got, tc.wantSR, tc.wantCh, tc.wantBits)
			}
			pos, err := rs.Seek(0, io.SeekCurrent)
			if err != nil || pos != 0 {
				t.Fatalf("cursor after probe = %d (err=%v), want 0", pos, err)
			}
		})
	}
}

func TestBuildAudioQuality(t *testing.T) {
	intPtr := func(v int) *int { return &v }

	// Monochrome CD-quality FLAC (16-bit/44.1 kHz).
	qCD := buildAudioQuality(&extraction.ExtractedStream{
		MimeType:   "audio/flac",
		Codecs:     "flac",
		ProfileID:  lossless.ProfileID,
		ClientName: lossless.ClientName,
	}, streamProbe{
		formatName:       "flac",
		sampleRateHz:     44100,
		bitDepth:         16,
		channels:         2,
		audioStartOffset: 1000,
	}, streamResponseMeta{}, 1000+11400000, 100*time.Second)
	if qCD.Tier != domain.AudioQualityLossless || !qCD.Lossless || qCD.Codec != "FLAC" || qCD.Container != "FLAC" {
		t.Fatalf("qCD classification unexpected: %+v", qCD)
	}
	if qCD.BitDepth != 16 || qCD.SampleRateHz != 44100 || qCD.Channels != 2 {
		t.Fatalf("qCD format specs unexpected: %+v", qCD)
	}
	if qCD.BitrateKbps != 912 {
		t.Fatalf("qCD BitrateKbps = %d, want 912", qCD.BitrateKbps)
	}
	if qCD.Source != "Monochrome" || qCD.Transport != "Direct" {
		t.Fatalf("qCD source/transport unexpected: %+v", qCD)
	}

	// Hi-Res FLAC 24/96 with large embedded cover art offset excluded from bitrate calculation.
	artOffset := int64(2_000_000)
	audioBytes := int64(35_500_000) // 35.5 MB over 100s = 2840 kbps
	qHiRes := buildAudioQuality(&extraction.ExtractedStream{
		MimeType:   "audio/flac",
		Codecs:     "flac",
		ProfileID:  lossless.ProfileID,
		ClientName: lossless.ClientName,
	}, streamProbe{
		formatName:       "flac",
		sampleRateHz:     96000,
		bitDepth:         24,
		channels:         2,
		audioStartOffset: artOffset,
	}, streamResponseMeta{}, artOffset+audioBytes, 100*time.Second)
	if qHiRes.Tier != domain.AudioQualityHiRes || qHiRes.BitrateKbps != 2840 {
		t.Fatalf("qHiRes unexpected: %+v", qHiRes)
	}

	// YouTube Music AAC-LC 256 kbps (itag 141).
	qAACHigh := buildAudioQuality(&extraction.ExtractedStream{
		MimeType:   "audio/mp4",
		Codecs:     "mp4a.40.2",
		Bitrate:    intPtr(256100),
		SampleRate: intPtr(44100),
		Itag:       141,
		ClientName: "WEB_REMIX",
	}, streamProbe{
		formatName: "mp4",
		channels:   2,
	}, streamResponseMeta{}, 0, 0)
	if qAACHigh.Tier != domain.AudioQualityHigh || qAACHigh.Lossless || qAACHigh.BitDepth != 0 {
		t.Fatalf("qAACHigh unexpected: %+v", qAACHigh)
	}
	if qAACHigh.Codec != "AAC-LC" || qAACHigh.Container != "MP4" || qAACHigh.BitrateKbps != 256 || qAACHigh.SampleRateHz != 44100 {
		t.Fatalf("qAACHigh specs unexpected: %+v", qAACHigh)
	}
	if qAACHigh.Source != "YouTube Music" || qAACHigh.Transport != "Direct" || qAACHigh.Itag != 141 {
		t.Fatalf("qAACHigh source/itag unexpected: %+v", qAACHigh)
	}

	// YouTube Music SABR AAC-LC 128 kbps (itag 140).
	qSabr := buildAudioQuality(&extraction.ExtractedStream{
		MimeType:      "audio/mp4",
		Codecs:        "mp4a.40.2",
		Bitrate:       intPtr(128400),
		SampleRate:    intPtr(44100),
		Itag:          140,
		SabrBootstrap: &sabr.Bootstrap{},
	}, streamProbe{
		formatName: "mp4",
		channels:   2,
	}, streamResponseMeta{}, 0, 0)
	if qSabr.Tier != domain.AudioQualityStandard || qSabr.BitrateKbps != 128 || qSabr.Transport != "SABR" || qSabr.Source != "YouTube Music" {
		t.Fatalf("qSabr unexpected: %+v", qSabr)
	}

	// Decoded MP4 with empty stream metadata must classify as lossy AAC (never FLAC),
	// and fall back to X-Bitrate response header.
	qMP4Fallback := buildAudioQuality(&extraction.ExtractedStream{
		ProfileID:  lossless.ProfileID,
		ClientName: lossless.ClientName,
	}, streamProbe{
		formatName: "mp4",
		channels:   2,
	}, streamResponseMeta{
		ContentType: "audio/mp4",
		Source:      "cdn-aac",
		BitrateKbps: 256,
	}, 0, 0)
	if qMP4Fallback.Lossless || qMP4Fallback.Codec != "AAC" || qMP4Fallback.Container != "MP4" || qMP4Fallback.BitrateKbps != 256 {
		t.Fatalf("qMP4Fallback unexpected: %+v", qMP4Fallback)
	}
	if qMP4Fallback.Tier != domain.AudioQualityHigh {
		t.Fatalf("qMP4Fallback.Tier = %v, want AudioQualityHigh", qMP4Fallback.Tier)
	}

	// Missing/zero fields remain empty and invalid.
	qEmpty := buildAudioQuality(nil, streamProbe{}, streamResponseMeta{}, 0, 0)
	if qEmpty.Valid() {
		t.Fatalf("qEmpty should be invalid: %+v", qEmpty)
	}
}

func TestStreamSizeMethods(t *testing.T) {
	payload := make([]byte, 20000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if strings.HasPrefix(rng, "bytes=") {
			parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
			start, _ := strconv.ParseInt(parts[0], 10, 64)
			end, _ := strconv.ParseInt(parts[1], 10, 64)
			if end >= int64(len(payload)) {
				end = int64(len(payload)) - 1
			}
			w.Header().Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10)+"/"+strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start : end+1])
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	cl := int64(len(payload))
	rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), &extraction.ExtractedStream{
		AudioURL:           srv.URL + "/videoplayback",
		ContentLengthBytes: &cl,
	}, func(string) bool { return true })
	if err != nil {
		t.Fatalf("newRangeReaderWithPolicy: %v", err)
	}
	defer rr.Close()
	if got := rr.Size(); got != cl {
		t.Fatalf("RangeReader.Size() = %d, want %d", got, cl)
	}

	// Unknown StreamBuffer size must report 0 (never unknownStreamSize).
	pr, pw := io.Pipe()
	sbUnknown := NewStreamBuffer(context.Background(), pr, 0)
	if got := sbUnknown.Size(); got != 0 {
		_ = sbUnknown.Close()
		_ = pw.Close()
		t.Fatalf("StreamBuffer.Size() unknown = %d, want 0", got)
	}
	_, _ = pw.Write([]byte("123456"))
	_ = pw.Close()
	buf := make([]byte, 6)
	_, _ = sbUnknown.ReadAt(buf, 0)
	_, _ = sbUnknown.ReadAt(make([]byte, 1), 6)
	if got := sbUnknown.Size(); got != 6 {
		_ = sbUnknown.Close()
		t.Fatalf("StreamBuffer.Size() after EOF = %d, want 6", got)
	}
	_ = sbUnknown.Close()
}

func TestEnginePopulatesAndClearsQualityOnPlay(t *testing.T) {
	wav := makePCMWAV(48000, 2, 16, 48000) // 1s stereo 16-bit/48 kHz PCM WAV
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Length", strconv.Itoa(len(wav)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(wav)
	}))
	defer srv.Close()

	// Point lossless URL check through a custom test server by letting RangeReader accept 200 OK
	// via stream.ProfileID != lossless.ProfileID won't bypass ytmusic.IsAllowedMediaURL, so
	// test openAudioStreamWithProbe + Engine activeQuality lifecycle cleanly via stopActiveLocked
	// and direct RangeReader fallback using openAudioStreamWithProbe.
	rr, err := newRangeReaderWithPolicy(context.Background(), srv.Client(), &extraction.ExtractedStream{
		AudioURL: srv.URL + "/track.wav",
	}, func(string) bool { return true })
	if err != nil {
		t.Fatalf("newRangeReaderWithPolicy: %v", err)
	}
	p, probe, err := openAudioStreamWithProbe(rr)
	if err != nil {
		_ = rr.Close()
		t.Fatalf("openAudioStreamWithProbe: %v", err)
	}
	defer p.Close()

	q := buildAudioQuality(&extraction.ExtractedStream{
		MimeType: "audio/wav",
	}, probe, rr.ResponseMeta(), rr.Size(), p.Duration())
	if !q.Valid() || q.Tier != domain.AudioQualityLossless || q.Codec != "WAV" || q.BitDepth != 16 || q.SampleRateHz != 48000 || q.Channels != 2 {
		t.Fatalf("WAV quality unexpected: %+v", q)
	}
	if q.BitrateKbps != 1536 {
		t.Fatalf("WAV BitrateKbps = %d, want 1536", q.BitrateKbps)
	}

	// Verify Engine exposes activeQuality in Snapshot and clears it when stopping/switching.
	eng := NewEngine(nil, nil, domain.LibrarySnapshot{Volume: 0.7})
	defer eng.Close()
	eng.mu.Lock()
	eng.activeQuality = q
	eng.mu.Unlock()

	if got := eng.Snapshot().Quality; got != q {
		t.Fatalf("Snapshot().Quality = %+v, want %+v", got, q)
	}
	eng.PlayTrack(domain.Track{ID: "next-1", Title: "Next"}, false)
	if got := eng.Snapshot().Quality; got.Valid() {
		t.Fatalf("expected Snapshot().Quality cleared on PlayTrack switch, got %+v", got)
	}
}

func TestRangeReaderRedirectPolicyAndResponseMeta(t *testing.T) {
	payload := make([]byte, 4096)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mp4")
		w.Header().Set("X-Source", "upstream-cdn")
		w.Header().Set("X-Bitrate", "320")
		w.Header().Set("Content-Range", "bytes 0-4095/4096")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload)
	}))
	defer cdn.Close()

	base := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, cdn.URL+"/audio.m4a", http.StatusFound)
	}))
	defer base.Close()

	stream := &extraction.ExtractedStream{AudioURL: base.URL + "/listen/x%3A1?q=lossless"}
	// Disallowed when redirect policy matches base host only.
	if rr, err := newRangeReaderWithPolicies(context.Background(), base.Client(), stream,
		func(u string) bool { return strings.HasPrefix(u, base.URL) },
		func(u string) bool { return strings.HasPrefix(u, base.URL) },
	); err == nil {
		_ = rr.Close()
		t.Fatal("expected cross-host redirect rejected when allowRedirect denies it")
	}

	// Allowed when allowRedirect permits CDN host, capturing response metadata.
	rr, err := newRangeReaderWithPolicies(context.Background(), base.Client(), stream,
		func(u string) bool { return strings.HasPrefix(u, base.URL) },
		func(u string) bool { return strings.HasPrefix(u, cdn.URL) },
	)
	if err != nil {
		t.Fatalf("expected redirect allowed, got err: %v", err)
	}
	defer rr.Close()
	meta := rr.ResponseMeta()
	if meta.ContentType != "audio/mp4" || meta.Source != "upstream-cdn" || meta.BitrateKbps != 320 {
		t.Fatalf("ResponseMeta = %+v", meta)
	}
}
