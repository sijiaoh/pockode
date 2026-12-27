package claude

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/pockode/server/agent"
)

// recordImages is the imageStore of one line of a record. It keeps none of the
// line's images but the one wanted, and names each by where it is: the line's
// place in the file, and the image's among those of the line.
type recordImages struct {
	line int64
	seen int
	// want is the name of the image to keep; empty for none.
	want string
	data []byte
}

func (r *recordImages) Put(data []byte, _ string) (string, error) {
	name := fmt.Sprintf("%d-%d", r.line, r.seen)
	r.seen++
	if name == r.want {
		r.data = data
	}
	return name, errImageNotLoaded
}

// readRecordImage reads the image called name out of a record of size bytes. The
// name comes from a client: whatever it says, one whole line is read, no longer
// than a part's lines can be, and only what a part would describe as an image is
// found in it.
func readRecordImage(ctx context.Context, file io.ReaderAt, size int64, name string) ([]byte, error) {
	var start int64
	var n int
	if _, err := fmt.Sscanf(name, "%d-%d", &start, &n); err != nil || fmt.Sprintf("%d-%d", start, n) != name {
		return nil, ErrRecordImage
	}
	w := &recordWindow{ctx: ctx, file: file}
	tail, err := w.lineStart(size + 1)
	if err != nil {
		return nil, err
	}
	if start >= tail {
		return nil, ErrRecordImage
	}
	if err := w.checkCursor(start, tail); errors.Is(err, ErrRecordCursor) {
		return nil, ErrRecordImage
	} else if err != nil {
		return nil, err
	}
	end, err := w.lineEnd(start)
	if err != nil {
		return nil, err
	}
	if end-start-1 > agent.MaxLineBytes {
		return nil, ErrRecordImage
	}
	raw := make([]byte, end-start-1)
	if err := w.readAt(raw, start); err != nil {
		return nil, err
	}
	images := &recordImages{line: start, want: name}
	decodeRecordLine(start, raw, images)
	if images.data == nil {
		return nil, ErrRecordImage
	}
	return images.data, nil
}
