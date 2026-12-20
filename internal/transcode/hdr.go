package transcode

// Bit depth and BT.2020 primaries alone do not distinguish SDR from HDR.
type hdrInfo struct {
	name  string
	input string
}

func detectHDR(transfer, matrix, primaries, colorRange string) hdrInfo {
	var h hdrInfo
	switch transfer {
	case "smpte2084":
		h.name = "PQ"
	case "arib-std-b67":
		h.name = "HLG"
	default:
		return h
	}
	// Use the frame's own tags when available. Only use common HDR defaults
	// for incomplete metadata. No unvalidated metadata enters a filter graph.
	h.input = "transferin=" + transfer
	missing := func(tag string) bool { return tag == "" || tag == "unknown" || tag == "unspecified" }
	if missing(matrix) {
		h.input += ":matrixin=bt2020nc"
	}
	if missing(primaries) {
		h.input += ":primariesin=bt2020"
	}
	if missing(colorRange) {
		h.input += ":rangein=limited"
	}
	return h
}

// Work in linear RGB before compressing highlights. Drop HDR frame metadata
// after the conversion so it cannot trigger a second tone map on the client.
func (h hdrInfo) toSDR() string {
	// With 100-nit reference white, use a fixed peak per transfer function
	// (10,000 nits for PQ, 1,000 for HLG). This keeps independently encoded
	// segments consistent, including streams with no mastering metadata.
	peak := "100"
	if h.name == "HLG" {
		peak = "10"
	}
	return "zscale=" + h.input + ":transfer=linear:primaries=bt709:npl=100,format=gbrpf32le," +
		"tonemap=tonemap=reinhard:param=0.5:desat=0:peak=" + peak + "," +
		"zscale=transfer=bt709:primaries=bt709:matrix=bt709:range=limited:dither=ordered," +
		"format=yuv420p,sidedata=mode=delete"
}
