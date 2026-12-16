package dataset

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"os"
)

// WriteFvecsFile writes data (n vectors of length dim, back to back) as a
// .fvecs file.
func WriteFvecsFile(path string, data []float32, dim int) error {
	return writeVecsFile(path, data, dim)
}

// WriteIvecsFile writes data (n rows of length dim, back to back) as an
// .ivecs file.
func WriteIvecsFile(path string, data []int32, dim int) error {
	return writeVecsFile(path, data, dim)
}

func writeVecsFile[T value](path string, data []T, dim int) error {
	if dim <= 0 || len(data)%dim != 0 {
		return fmt.Errorf("write %s: %d values is not a multiple of dim %d", path, len(data), dim)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(f)
	for i := 0; i < len(data); i += dim {
		if err := binary.Write(bw, binary.LittleEndian, int32(dim)); err != nil {
			f.Close()
			return err
		}
		if err := binary.Write(bw, binary.LittleEndian, data[i:i+dim]); err != nil {
			f.Close()
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
