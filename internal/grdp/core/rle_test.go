// rle_test.go
package core

import (
	"bytes"
	"fmt"
	"testing"
)

func BenchmarkDecompress3(b *testing.B) {
	input := []byte{
		192, 44, 200, 8, 132, 200, 8, 200, 8, 200, 8, 200, 8, 0, 19, 132, 232, 8, 12, 50, 142, 66, 77, 58, 208, 59, 225, 25, 1, 0, 0, 0, 0, 0, 0, 0, 132, 139, 33, 142, 66, 142, 66, 142, 66, 208, 59, 4, 43, 1, 0, 0, 0, 0, 0, 0, 0, 132, 203, 41, 142, 66, 142, 66, 142, 66, 208, 59, 96, 0, 1, 0, 0, 0, 0, 0, 0, 0, 132, 9, 17, 142, 66, 142, 66, 142, 66, 208, 59, 230, 27, 1, 0, 0, 0, 0, 0, 0, 0, 132, 200, 8, 9, 17, 139, 33, 74, 25, 243, 133, 14, 200, 8, 132, 200, 8, 200, 8, 200, 8, 200, 8,
	}
	dst := make([]uint8, 64*64*3)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		DecompressInto(input, dst, 64, 64, 3)
	}
}

func TestSum(t *testing.T) {
	input := []byte{
		192, 44, 200, 8, 132, 200, 8, 200, 8, 200, 8, 200, 8, 0, 19, 132, 232, 8, 12, 50, 142, 66, 77, 58, 208, 59, 225, 25, 1, 0, 0, 0, 0, 0, 0, 0, 132, 139, 33, 142, 66, 142, 66, 142, 66, 208, 59, 4, 43, 1, 0, 0, 0, 0, 0, 0, 0, 132, 203, 41, 142, 66, 142, 66, 142, 66, 208, 59, 96, 0, 1, 0, 0, 0, 0, 0, 0, 0, 132, 9, 17, 142, 66, 142, 66, 142, 66, 208, 59, 230, 27, 1, 0, 0, 0, 0, 0, 0, 0, 132, 200, 8, 9, 17, 139, 33, 74, 25, 243, 133, 14, 200, 8, 132, 200, 8, 200, 8, 200, 8, 200, 8,
	}
	out := Decompress(input, 64, 64, 3)
	fmt.Println(out)
}

const (
	rleCopy    = 4 << 5
	rleSetMix  = 0xC0
	rleCopyRun = 31
)

func TestDecompress2ReadsPixelsInLittleEndianOrder(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		input         []byte
		want          []byte
		ok            bool
	}{
		{"copy", 3, 1, []byte{rleCopy | 3, 1, 2, 3, 4, 5, 6}, []byte{2, 1, 4, 3, 6, 5}, true},
		{"copy over two rows, bottom first", 2, 2, []byte{rleCopy | 4, 1, 2, 3, 4, 5, 6, 7, 8}, []byte{6, 5, 8, 7, 2, 1, 4, 3}, true},
		{"mix colour", 2, 1, []byte{rleSetMix | 2, 1, 2}, []byte{2, 1, 2, 1}, true},
		{"copy cut short", 3, 1, []byte{rleCopy | 3, 1, 2, 3, 4, 5}, make([]byte, 6), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := make([]byte, 2*tc.width*tc.height)
			if ok := decompress2(&got, tc.width, tc.height, tc.input, len(tc.input)); ok != tc.ok || !bytes.Equal(got, tc.want) {
				t.Errorf("decompress2 = %v, %v; want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func BenchmarkDecompress2Copy(b *testing.B) {
	const width, height = rleCopyRun, 64
	row := append([]byte{rleCopy | rleCopyRun}, make([]byte, 2*rleCopyRun)...)
	input := bytes.Repeat(row, height)
	out := make([]byte, 2*width*height)
	for b.Loop() {
		decompress2(&out, width, height, input, len(input))
	}
}
