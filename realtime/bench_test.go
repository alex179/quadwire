package realtime

import (
	"encoding/base64"
	"encoding/binary"
	"testing"

	qw "github.com/alex179/quadwire"
)

func makePCM16Frame(samples int) []byte {
	out := make([]byte, samples*2)
	for i := range samples {
		v := int16((i * 137) % 16000)
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out
}

func BenchmarkResamplePCM16_20ms(b *testing.B) {
	pcm24 := makePCM16Frame(480) // 20ms @ 24kHz
	pcm16 := makePCM16Frame(320) // 20ms @ 16kHz
	b64_24 := base64.StdEncoding.EncodeToString(pcm24)
	b64_16 := base64.StdEncoding.EncodeToString(pcm16)

	b.Run("24kTo16k_Raw", func(b *testing.B) {
		b.SetBytes(int64(len(pcm24)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			out := ResamplePCM16(pcm24, 24000, 16000)
			if len(out) != 640 {
				b.Fatalf("unexpected len: %d", len(out))
			}
		}
		b.StopTimer()
		if nsPerOp := float64(b.Elapsed().Nanoseconds()) / float64(b.N); nsPerOp > 0 {
			b.ReportMetric(20_000_000.0/nsPerOp, "streams/core")
		}
	})

	b.Run("16kTo24k_Raw", func(b *testing.B) {
		b.SetBytes(int64(len(pcm16)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			out := ResamplePCM16(pcm16, 16000, 24000)
			if len(out) != 960 {
				b.Fatalf("unexpected len: %d", len(out))
			}
		}
		b.StopTimer()
		if nsPerOp := float64(b.Elapsed().Nanoseconds()) / float64(b.N); nsPerOp > 0 {
			b.ReportMetric(20_000_000.0/nsPerOp, "streams/core")
		}
	})

	b.Run("24kTo16k_Base64", func(b *testing.B) {
		b.SetBytes(int64(len(b64_24)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			out := ResamplePCM16Base64(b64_24, 24000, 16000)
			if len(out) == 0 {
				b.Fatal("empty base64")
			}
		}
		b.StopTimer()
		if nsPerOp := float64(b.Elapsed().Nanoseconds()) / float64(b.N); nsPerOp > 0 {
			b.ReportMetric(20_000_000.0/nsPerOp, "streams/core")
		}
	})

	b.Run("16kTo24k_Base64", func(b *testing.B) {
		b.SetBytes(int64(len(b64_16)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			out := ResamplePCM16Base64(b64_16, 16000, 24000)
			if len(out) == 0 {
				b.Fatal("empty base64")
			}
		}
		b.StopTimer()
		if nsPerOp := float64(b.Elapsed().Nanoseconds()) / float64(b.N); nsPerOp > 0 {
			b.ReportMetric(20_000_000.0/nsPerOp, "streams/core")
		}
	})
}

func BenchmarkWSTranslator(b *testing.B) {
	trO2G := newTranslator(qw.PResponses, qw.PGemini, "gemini-2.5-flash")
	pcm24B64 := base64.StdEncoding.EncodeToString(makePCM16Frame(480))
	pcm16B64 := base64.StdEncoding.EncodeToString(makePCM16Frame(320))

	openAIAudioFrame := []byte(`{"type":"input_audio_buffer.append","audio":"` + pcm24B64 + `"}`)
	geminiAudioFrame := []byte(`{"serverContent":{"modelTurn":{"parts":[{"inlineData":{"mimeType":"audio/pcm;rate=24000","data":"` + pcm16B64 + `"}}]}}}`)
	openAITextFrame := []byte(`{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"Check the latency budget and report p99 in milliseconds."}]}}`)
	usageFrame := []byte(`{"type":"response.done","response":{"usage":{"input_tokens":1400,"output_tokens":320,"input_tokens_details":{"cached_tokens":400}}}}`)

	b.Run("OpenAIToGemini_AudioChunk", func(b *testing.B) {
		b.SetBytes(int64(len(openAIAudioFrame)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			out := trO2G.ClientToUpstream(openAIAudioFrame)
			if len(out) != 1 {
				b.Fatalf("expected 1 frame, got %d", len(out))
			}
		}
	})

	b.Run("GeminiToOpenAI_AudioChunk", func(b *testing.B) {
		b.SetBytes(int64(len(geminiAudioFrame)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			out := trO2G.UpstreamToClient(geminiAudioFrame)
			if len(out) != 1 {
				b.Fatalf("expected 1 frame, got %d", len(out))
			}
		}
	})

	b.Run("OpenAIToGemini_TextTurn", func(b *testing.B) {
		b.SetBytes(int64(len(openAITextFrame)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			out := trO2G.ClientToUpstream(openAITextFrame)
			if len(out) != 1 {
				b.Fatalf("expected 1 frame, got %d", len(out))
			}
		}
	})

	b.Run("SniffRealtimeUsage", func(b *testing.B) {
		b.SetBytes(int64(len(usageFrame)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			u := sniffRealtimeUsage(qw.PResponses, usageFrame)
			if u == nil || u.Completion != 320 {
				b.Fatalf("unexpected usage: %+v", u)
			}
		}
	})
}
