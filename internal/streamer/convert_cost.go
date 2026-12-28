package streamer

// ConvertCost is what encoding this file takes on a node with conversion slots:
// 8-bit H.264 up to 1080p was measured to run two at a time on the ARM edge, HEVC
// 1080p only alone. Up to 480 lines any format counts as cheap (measured with
// MPEG-4 only); above that, whatever was not measured counts as expensive.
func ConvertCost(m *ProbeResult) int {
	const cheap, expensive = 1, 2
	if m == nil || m.VideoHeight <= 0 || m.VideoFrameRate <= 0 || m.VideoFrameRate > 31 {
		return expensive
	}
	if m.VideoHeight <= 480 && m.VideoWidth <= 1024 {
		return cheap
	}
	if m.VideoCodec == "h264" && m.VideoPixelFormat == "yuv420p" && m.VideoHeight <= 1088 && m.VideoWidth <= 1920 {
		return cheap
	}
	return expensive
}
