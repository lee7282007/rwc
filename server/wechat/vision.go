package wechat

import "github.com/lee7282007/rwc/server/vision"

// The Vision helper moved to package vision, shared with the photo library.
type (
	Label         = vision.Label
	ImageFindings = vision.Findings
	ImageAnalyzer = vision.Analyzer
	VisionTool    = vision.Tool
)

// FindVisionTool looks for rwc-vision next to the running server, then
// on PATH.
func FindVisionTool() string { return vision.Find() }
