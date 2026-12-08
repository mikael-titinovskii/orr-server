package loop

import "github.com/mikael-titinovskii/orr-server/internal/sse"

// sseFrameReader reassembles the SSE frames a streaming body is split into. It
// owns the pending byte buffer and the reassembly bound, so the inspector, the
// continuation reframer and the block tracker share one copy of the framing
// rules instead of each re-walking the buffer. The zero value is usable: its
// bound defaults to loopPendingBytes.
type sseFrameReader struct {
	pending []byte
	// limit caps the retained partial frame; zero means loopPendingBytes.
	limit int
}

func (r *sseFrameReader) bound() int {
	if r.limit > 0 {
		return r.limit
	}
	return loopPendingBytes
}

// Push appends chunk and returns every complete frame it now holds, keeping the
// trailing partial frame buffered for the next call. The returned slices alias
// the reader's buffer and are valid until the next Push.
func (r *sseFrameReader) Push(chunk []byte) [][]byte {
	r.pending = append(r.pending, chunk...)
	var frames [][]byte
	for {
		n := sse.CutFrame(r.pending)
		if n <= 0 {
			break
		}
		frames = append(frames, r.pending[:n])
		r.pending = r.pending[n:]
	}
	return frames
}

// Flush returns and clears the still-incomplete trailing frame.
func (r *sseFrameReader) Flush() []byte {
	out := r.pending
	r.pending = nil
	return out
}

// Over reports that the trailing partial frame has grown past the bound.
func (r *sseFrameReader) Over() bool {
	return len(r.pending) > r.bound()
}

// Reset drops the trailing partial frame without returning it.
func (r *sseFrameReader) Reset() {
	r.pending = nil
}
