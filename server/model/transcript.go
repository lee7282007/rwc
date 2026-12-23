package model

import "time"

// Speech-to-text result kinds and statuses.
const (
	TranscriptVideo     = "video"
	TranscriptRecording = "recording"

	TranscriptDone     = "done"
	TranscriptNoAudio  = "no_audio"
	TranscriptNoSpeech = "no_speech"
	TranscriptFailed   = "failed"
)

// TranscriptSegment is one timed stretch of speech.
type TranscriptSegment struct {
	StartMs int64  `json:"start_ms"`
	EndMs   int64  `json:"end_ms"`
	Text    string `json:"text"`
}

// Transcript is the speech-to-text result for one video or recording.
type Transcript struct {
	Kind       string              `json:"kind"`
	MediaID    string              `json:"media_id"`
	Status     string              `json:"status"`
	Text       string              `json:"text"`
	Segments   []TranscriptSegment `json:"segments"`
	Model      string              `json:"model"`
	DurationMs int64               `json:"duration_ms"`
	Error      string              `json:"error,omitempty"`
	Attempts   int                 `json:"attempts"`
	UpdatedAt  time.Time           `json:"updated_at"`
}

// TranscriptEntry is a transcript together with the media it belongs to.
type TranscriptEntry struct {
	Transcript
	// MediaTime is when the video was shot (or backed up, if unknown) or the
	// recording began.
	MediaTime time.Time `json:"media_time"`
	// Name is the photo's filename or the recording's title.
	Name string `json:"name"`
}

// TranscribeJob names one item to transcribe.
type TranscribeJob struct {
	Kind string
	ID   string
}
