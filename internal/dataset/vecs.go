package dataset

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// value is the element type of a .fvecs (float32) or .ivecs (int32) file.
// Both are 4 bytes, so the file layout is identical.
type value interface {
	float32 | int32
}

// readVecsFile opens path and reads it with readVecs, using the file size
// to allocate the result once.
func readVecsFile[T value](path string) (data []T, dim int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	data, dim, err = readVecs[T](f, info.Size())
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", path, err)
	}
	return data, dim, nil
}

// readVecs reads a whole *vecs stream: each record is a little-endian int32
// dimension followed by that many 4-byte values. All records are returned in
// one contiguous slice: record i is data[i*dim : (i+1)*dim].
//
// sizeHint is the total input size in bytes, or 0 if unknown. It returns an
// error if a record is cut short or if records disagree on their dimension.
func readVecs[T value](r io.Reader, sizeHint int64) (data []T, dim int, err error) {
	br := bufio.NewReader(r) // many small reads: buffer them
	var row []T              // reused for every record

	for n := 0; ; n++ {
		var d int32
		err := binary.Read(br, binary.LittleEndian, &d)
		if err == io.EOF {
			// Clean end: no bytes at all where the next record would start.
			return data, dim, nil
		}
		if err != nil {
			// io.ErrUnexpectedEOF here means 1-3 bytes of a dimension.
			return nil, 0, fmt.Errorf("vector %d: reading dimension: %w", n, err)
		}
		if d <= 0 {
			return nil, 0, fmt.Errorf("vector %d: invalid dimension %d", n, d)
		}

		if n == 0 {
			dim = int(d)
			row = make([]T, dim)
			if sizeHint > 0 {
				// Each record is 4 bytes of dimension + 4 bytes per value.
				numVectors := sizeHint / int64(4+4*dim)
				data = make([]T, 0, numVectors*int64(dim))
			}
		} else if int(d) != dim {
			return nil, 0, fmt.Errorf("vector %d: dimension %d, expected %d", n, d, dim)
		}

		if err := binary.Read(br, binary.LittleEndian, row); err != nil {
			// A dimension with no values after it is also a truncated file,
			// so plain io.EOF is not a clean end here.
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return nil, 0, fmt.Errorf("vector %d: reading values: %w", n, err)
		}
		data = append(data, row...)
	}
}
