package logging

// Index record kinds written to pty.idx.
const (
	// RecordData points at a run of raw PTY bytes: seq is the stream
	// sequence of the first byte, seg/off locate it in a raw segment.
	RecordData = "data"
	// RecordResize records a terminal resize.
	RecordResize = "resize"
	// RecordDropped records bytes lost because the writer could not keep up.
	RecordDropped = "dropped"
	// RecordResync marks a boundary where a full redraw was observed.
	RecordResync = "resync"
)

// IndexRecord is one line of pty.idx. The zero fields depend on Kind; every
// record carries TS (unix milliseconds).
type IndexRecord struct {
	Kind string `json:"kind"`
	TS   int64  `json:"ts"`

	// RecordData
	Seq uint64 `json:"seq,omitempty"`
	Seg uint64 `json:"seg,omitempty"`
	Off int64  `json:"off,omitempty"`
	N   int64  `json:"n,omitempty"`

	// RecordResize
	Cols int `json:"cols,omitempty"`
	Rows int `json:"rows,omitempty"`
}
