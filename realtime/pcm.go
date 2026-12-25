package realtime

import (
	"encoding/base64"
	"encoding/binary"
)

// ResamplePCM16 resamples little-endian signed 16-bit mono PCM bytes from
// inRate Hz to outRate Hz using linear interpolation.
func ResamplePCM16(pcm []byte, inRate, outRate int) []byte {
	if inRate <= 0 || outRate <= 0 || inRate == outRate || len(pcm) < 4 {
		return pcm
	}
	inSamples := len(pcm) / 2
	if inSamples < 2 {
		return pcm
	}
	outSamples := (inSamples*outRate + inRate/2) / inRate
	if outSamples <= 0 {
		return nil
	}
	out := make([]byte, outSamples*2)
	const shift = 16
	const one = 1 << shift
	const mask = one - 1
	stepFP := (uint64(inRate) << shift) / uint64(outRate)
	lastSample := int16(binary.LittleEndian.Uint16(pcm[(inSamples-1)*2:]))
	var posFP uint64
	for i := range outSamples {
		cur := posFP
		posFP += stepFP
		idx := int(cur >> shift)
		if idx >= inSamples-1 {
			binary.LittleEndian.PutUint16(out[i*2:], uint16(lastSample))
			continue
		}
		f := int64(cur & mask)
		s0 := int64(int16(binary.LittleEndian.Uint16(pcm[idx*2:])))
		s1 := int64(int16(binary.LittleEndian.Uint16(pcm[(idx+1)*2:])))
		interp := (s0*(one-f) + s1*f) >> shift
		if interp > 32767 {
			interp = 32767
		} else if interp < -32768 {
			interp = -32768
		}
		binary.LittleEndian.PutUint16(out[i*2:], uint16(int16(interp)))
	}
	return out
}

// ResamplePCM16Base64 decodes base64 PCM16 audio, resamples from inRate to
// outRate, and re-encodes as base64. Invalid base64 or matching rates return
// the original string.
func ResamplePCM16Base64(b64 string, inRate, outRate int) string {
	if b64 == "" || inRate <= 0 || outRate <= 0 || inRate == outRate {
		return b64
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) < 4 {
		return b64
	}
	res := ResamplePCM16(raw, inRate, outRate)
	return base64.StdEncoding.EncodeToString(res)
}
