package dataset

import "io"

// ReadIvecs reads a whole .ivecs stream (int32 vectors, e.g. SIFT ground
// truth: for query i, row i lists the IDs of its true nearest neighbours,
// closest first). Row i is data[i*dim : (i+1)*dim].
func ReadIvecs(r io.Reader) (data []int32, dim int, err error) {
	return readVecs[int32](r, 0)
}

// ReadIvecsFile reads an .ivecs file from disk, allocating the result once.
func ReadIvecsFile(path string) (data []int32, dim int, err error) {
	return readVecsFile[int32](path)
}
