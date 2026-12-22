package cli

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTailBuffer(t *testing.T) {
	t.Run("空と行数以内", func(t *testing.T) {
		tb := newTailBuffer(3, 64)
		if data, truncated := tb.Tail(); len(data) != 0 || truncated {
			t.Fatalf("空バッファの返却が想定外です: %q, %v", data, truncated)
		}
		_, _ = tb.Write([]byte("a\r\nb\r\nc\r\n"))
		data, truncated := tb.Tail()
		if string(data) != "a\r\nb\r\nc\r\n" || truncated {
			t.Fatalf("行数以内の返却が一致しません: %q, %v", data, truncated)
		}
	})

	t.Run("行数超過で末尾だけ返す", func(t *testing.T) {
		tb := newTailBuffer(2, 1024)
		_, _ = tb.Write([]byte("line1\nline2\nline3\nline4\n"))
		data, truncated := tb.Tail()
		if string(data) != "line3\nline4\n" || !truncated {
			t.Fatalf("末尾2行が一致しません: %q, %v", data, truncated)
		}

		tbNoLF := newTailBuffer(2, 1024)
		_, _ = tbNoLF.Write([]byte("line1\nline2\nline3"))
		data, truncated = tbNoLF.Tail()
		if string(data) != "line2\nline3" || !truncated {
			t.Fatalf("末尾改行なしの末尾2行が一致しません: %q, %v", data, truncated)
		}
	})

	t.Run("リングバッファ折り返しとバイト上限", func(t *testing.T) {
		tb := newTailBuffer(10, 20)
		for i := 1; i <= 10; i++ {
			_, _ = tb.Write([]byte(fmt.Sprintf("L%02d\n", i)))
		}
		data, truncated := tb.Tail()
		// 1行4バイト×5行 = 20バイトなので L06..L10 が残る。
		if string(data) != "L06\nL07\nL08\nL09\nL10\n" || !truncated {
			t.Fatalf("リングバッファの内容が一致しません: %q, %v", data, truncated)
		}
		if len(tb.buf) != 20 {
			t.Fatalf("保持バッファが上限を超えています: %d", len(tb.buf))
		}
	})

	t.Run("1回の書き込みが上限超過とUTF-8境界", func(t *testing.T) {
		tb := newTailBuffer(5, 10)
		_, _ = tb.Write([]byte("あいうえおかきくけこ"))
		data, truncated := tb.Tail()
		if !truncated || len(data) == 0 || len(data) > 10 || !utf8.Valid(data) {
			t.Fatalf("UTF-8境界での切り詰めが不正です: %q (%v)", data, truncated)
		}
	})

	t.Run("大量出力でも固定メモリー上限を維持する", func(t *testing.T) {
		tb := newTailBuffer(3, maxTailBufferBytes)
		chunk := []byte(strings.Repeat("a", 32*1024))
		for range 512 {
			_, _ = tb.Write(chunk)
		}
		_, _ = tb.Write([]byte("\nlast-1\nlast-2\nlast-3\n"))
		data, truncated := tb.Tail()
		if !truncated || string(data) != "last-1\nlast-2\nlast-3\n" {
			t.Fatalf("大量出力後の末尾3行が一致しません: %q, %v", data, truncated)
		}
		if len(tb.buf) > maxTailBufferBytes {
			t.Fatalf("保持メモリーが上限を超えました: %d", len(tb.buf))
		}
	})
}
