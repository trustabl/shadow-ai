package safefs

import (
	"errors"
	"io"
	"sync"
)

// ReadParts opens a file and hands it to read, which takes from it only the
// parts it needs: an archive lists its entries at its end, so one entry can be
// read without the rest. The file may be larger than MaxFileBytes, but read
// may take no more than most bytes from it, and no more than the account has
// left; asking for more is counted as skipped_cap. What read hands back counts
// too, because a part can unpack to far more than was read. The time limit of
// one file covers the whole of read. An error of read's own comes back
// unchanged, and counts nothing.
//
// After a timeout read is left running with a closed file, so it must hand
// its result back only by returning it.
func (r *Reader) ReadParts(p, class string, most int64, read func(f io.ReaderAt, size int64) ([]byte, error)) ([]byte, error) {
	op, m, remaining, err := r.open(p, class)
	if err != nil {
		return nil, err
	}
	d, byDeadline, err := r.callBudget()
	if err != nil {
		op.f.Close()
		return nil, err
	}
	part := &partReader{f: op.f, left: min(most, remaining)}
	data, err := closeAfter(op.f, d, func() ([]byte, error) { return read(part, op.size) })
	// What was read is spent whether or not it was of use: a folder full of
	// broken archives must not cost more than the account's budget.
	used, over := part.stop()
	if err == nil {
		used = max(used, int64(len(data)))
	}
	r.spend(used)
	switch {
	case errors.Is(err, errTimeout):
		return nil, r.readFailed(err, byDeadline, m, class)
	case over:
		return nil, r.skipCap()
	case err != nil:
		return nil, err
	}
	return data, nil
}

var errPartLimit = errors.New("safefs: read past the limit of this file")

// partReader reads from f until left bytes are used up.
type partReader struct {
	f io.ReaderAt

	mu         sync.Mutex
	left, used int64
	over       bool
}

func (p *partReader) ReadAt(b []byte, off int64) (int, error) {
	n := int64(len(b))
	p.mu.Lock()
	if n > p.left {
		p.left, p.over = 0, true
		p.mu.Unlock()
		return 0, errPartLimit
	}
	p.left -= n
	p.used += n
	p.mu.Unlock()
	return p.f.ReadAt(b, off)
}

// stop ends reading and returns what was used, and whether the limit was hit.
func (p *partReader) stop() (used int64, over bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.left = 0
	return p.used, p.over
}
