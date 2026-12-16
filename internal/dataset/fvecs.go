package dataset

import "io"

// ReadFvecs reads a whole .fvecs stream (float32 vectors, e.g. SIFT base and
// query files). Vector i is data[i*dim : (i+1)*dim].
func ReadFvecs(r io.Reader) (data []float32, dim int, err error) {
	return readVecs[float32](r, 0)
}

// ReadFvecsFile reads a .fvecs file from disk, allocating the result once.
func ReadFvecsFile(path string) (data []float32, dim int, err error) {
	return readVecsFile[float32](path)
}
