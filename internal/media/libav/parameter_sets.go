package libav

// The parameter sets a MediaCodec needs before it can be opened. No build tag,
// so that the host tests can drive it.

/*
#include <libavcodec/avcodec.h>
*/
import "C"
import mediacore "github.com/czz/movian-go/internal/media/core"

const codecIDH264 = mediacore.CodecID(C.AV_CODEC_ID_H264)

// parameterSets collects them from the buffers of a stream that carries them
// only in-band.
type parameterSets struct {
	ps map[int][]byte // NAL type -> Annex-B unit collected
}

// harvest takes the sets of one buffer and reports the extradata once every
// required set is there.
func (p *parameterSets) harvest(id mediacore.CodecID, data []byte) ([]byte, bool) {
	if p.ps == nil {
		p.ps = make(map[int][]byte)
	}
	ffmcHarvestNALs(id, data, p.ps)
	if !ffmcExtradataReady(id, p.ps) {
		return nil, false
	}
	return ffmcBuildExtradata(id, p.ps), true
}

// forget drops the sets. A flush discards the buffers they came from, and what
// follows it may belong to another configuration.
func (p *parameterSets) forget() { p.ps = nil }

// ffmcRequiredNALs — the parameter-set NAL types *_set_extradata
// needs in extradata, per codec. H.264 wants SPS+PPS, HEVC
// VPS+SPS+PPS; other mediacodec decoders tolerate empty extradata
// (common_set_extradata only sets csd-0 when present).
func ffmcRequiredNALs(id mediacore.CodecID) []int {
	switch id {
	case codecIDH264:
		return []int{7, 8}
	case mediacore.CodecID(C.AV_CODEC_ID_HEVC):
		return []int{32, 33, 34}
	}
	return nil
}

// ffmcNALType — NAL unit type from its header byte: H.264 keeps it in
// the low 5 bits, HEVC in bits 1-6 (2-byte header).
func ffmcNALType(id mediacore.CodecID, b byte) int {
	if id == mediacore.CodecID(C.AV_CODEC_ID_HEVC) {
		return int(b>>1) & 0x3f
	}
	return int(b) & 0x1f
}

// ffmcHarvestNALs scans an Annex-B buffer for parameter-set NALs and
// stores the first unit of each type in ps.
func ffmcHarvestNALs(id mediacore.CodecID, data []byte,
	ps map[int][]byte) {
	required := ffmcRequiredNALs(id)
	if len(required) == 0 {
		return
	}
	i := 0
	for i+4 <= len(data) {
		var nalStart int
		switch {
		case data[i] == 0 && data[i+1] == 0 && data[i+2] == 1:
			nalStart = i + 3
		case data[i] == 0 && data[i+1] == 0 && data[i+2] == 0 &&
			data[i+3] == 1:
			nalStart = i + 4
		default:
			i++
			continue
		}
		if nalStart >= len(data) {
			break
		}
		nalType := ffmcNALType(id, data[nalStart])
		// Unit ends at the next start code (or end of buffer).
		j := nalStart + 1
		for j+3 <= len(data) {
			if data[j] == 0 && data[j+1] == 0 &&
				(data[j+2] == 1 ||
					(j+4 <= len(data) && data[j+2] == 0 &&
						data[j+3] == 1)) {
				break
			}
			j++
		}
		if j+3 > len(data) { // no further start code
			j = len(data)
		}
		for _, want := range required {
			if nalType == want {
				if _, have := ps[nalType]; !have {
					unit := make([]byte, j-nalStart)
					copy(unit, data[nalStart:j])
					ps[nalType] = unit
				}
				break
			}
		}
		i = j
	}
}

// ffmcExtradataReady reports whether every required parameter set has
// been harvested.
func ffmcExtradataReady(id mediacore.CodecID, ps map[int][]byte) bool {
	for _, want := range ffmcRequiredNALs(id) {
		if ps[want] == nil {
			return false
		}
	}
	return true
}

// ffmcBuildExtradata concatenates the harvested units as Annex-B
// extradata (4-byte start codes). ff_h264/hevc_decode_extradata parse
// the non-avcC form and the decoder wraps each set into csd-0/1.
func ffmcBuildExtradata(id mediacore.CodecID, ps map[int][]byte) []byte {
	var out []byte
	for _, want := range ffmcRequiredNALs(id) {
		if unit := ps[want]; len(unit) > 0 {
			out = append(out, 0, 0, 0, 1)
			out = append(out, unit...)
		}
	}
	return out
}
