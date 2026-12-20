package harness

// OutputTail retains the last Limit bytes, using at most twice that much
// backing storage. It is owned by a single writer (or guarded by its caller).
type OutputTail struct {
	Limit     int
	data      []byte
	Truncated bool
}

func (b *OutputTail) Add(s string) {
	if len(s) == 0 {
		return
	}
	if b.data == nil {
		b.data = make([]byte, 0, b.Limit*2)
	}
	if len(s) >= b.Limit {
		b.Truncated = b.Truncated || len(s) > b.Limit || len(b.data) != 0
		b.data = append(b.data[:0], s[len(s)-b.Limit:]...)
		return
	}
	if len(s)+len(b.data) > b.Limit {
		b.Truncated = true
	}
	if len(s)+len(b.data) > cap(b.data) {
		keep := b.Limit - len(s)
		copy(b.data, b.data[len(b.data)-keep:])
		b.data = b.data[:keep]
	}
	b.data = append(b.data, s...)
}

const truncationNotice = "[output truncated]\n"

func (b *OutputTail) String() string {
	if !b.Truncated {
		return string(b.data)
	}
	start := max(0, len(b.data)-max(0, b.Limit-len(truncationNotice)))
	return truncationNotice + string(b.data[start:])
}
