package cli

const (
	defaultTailOnFailLines = 80
	minTailOnFailLines     = 1
	maxTailOnFailLines     = 1000
	maxTailBufferBytes     = 256 << 10
)

// tailBuffer は子プロセスの出力を固定バイト上限で保持し、失敗時だけ末尾の指定行数を返す。
type tailBuffer struct {
	maxLines       int
	maxBytes       int
	buf            []byte
	start          int
	size           int
	truncatedBytes bool
}

func newTailBuffer(maxLines, maxBytes int) *tailBuffer {
	return &tailBuffer{maxLines: maxLines, maxBytes: maxBytes}
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if !t.truncatedBytes && len(t.buf)+len(p) <= t.maxBytes {
		t.buf = append(t.buf, p...)
		t.size = len(t.buf)
		return len(p), nil
	}
	t.truncatedBytes = true
	if len(p) >= t.maxBytes {
		if len(t.buf) < t.maxBytes {
			t.buf = make([]byte, t.maxBytes)
		}
		copy(t.buf, p[len(p)-t.maxBytes:])
		t.start = 0
		t.size = t.maxBytes
		return len(p), nil
	}
	if len(t.buf) < t.maxBytes {
		next := make([]byte, t.maxBytes)
		copy(next, t.buf[:t.size])
		t.buf = next
	}
	writePos := (t.start + t.size) % t.maxBytes
	first := min(len(p), t.maxBytes-writePos)
	copy(t.buf[writePos:], p[:first])
	copy(t.buf[0:], p[first:])
	overflow := t.size + len(p) - t.maxBytes
	t.start = (t.start + overflow) % t.maxBytes
	t.size = t.maxBytes
	return len(p), nil
}

// Tail は保持した末尾の最大 maxLines 行と、出力の一部が省略されたかを返す。
func (t *tailBuffer) Tail() ([]byte, bool) {
	if t.size == 0 {
		return nil, false
	}
	var data []byte
	if t.start == 0 {
		data = t.buf[:t.size]
	} else {
		data = make([]byte, t.size)
		n := copy(data, t.buf[t.start:])
		copy(data[n:], t.buf[:t.start])
	}
	end := len(data)
	if data[end-1] == '\n' {
		end--
	}
	lines := 0
	for i := end - 1; i >= 0; i-- {
		if data[i] == '\n' {
			lines++
			if lines == t.maxLines {
				return data[i+1:], true
			}
		}
	}
	if t.truncatedBytes {
		cut := 0
		for cut < len(data) && cut < 3 && data[cut]&0xc0 == 0x80 {
			cut++
		}
		if cut < len(data) {
			data = data[cut:]
		}
		return data, true
	}
	return data, false
}
