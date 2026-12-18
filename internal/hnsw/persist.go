package hnsw

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// The graph file is a benchmark convenience (building 1M nodes takes
// minutes), not database persistence: it stores the graph structure only and
// must be loaded against the same vectors it was built on.

const fileMagic = "WPHNSW01"

// WriteTo writes the graph structure to w.
func (g *Graph) WriteTo(w io.Writer) (int64, error) {
	bw := bufio.NewWriterSize(w, 1<<20)
	hdr := []int64{
		int64(g.cfg.M), int64(g.cfg.EfConstruction), int64(g.cfg.Seed),
		int64(len(g.levels)), int64(g.entry), int64(g.maxLevel), boolInt(g.hasEntry),
	}
	write := func(v any) error { return binary.Write(bw, binary.LittleEndian, v) }
	if _, err := bw.WriteString(fileMagic); err != nil {
		return 0, err
	}
	for _, v := range []any{hdr, g.levels, g.count0, g.layer0} {
		if err := write(v); err != nil {
			return 0, err
		}
	}
	for r, lvl := range g.levels {
		if lvl == 0 {
			continue
		}
		if err := write(g.countU[r]); err != nil {
			return 0, err
		}
		if err := write(g.upper[r]); err != nil {
			return 0, err
		}
	}
	return 0, bw.Flush()
}

// ReadFrom loads a graph written by WriteTo into g, which must have been
// created with New over the same store. The stored M must match g's.
func (g *Graph) ReadFrom(r io.Reader) (int64, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	magic := make([]byte, len(fileMagic))
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != fileMagic {
		return 0, errors.New("hnsw: not a graph file")
	}
	read := func(v any) error { return binary.Read(br, binary.LittleEndian, v) }
	hdr := make([]int64, 7)
	if err := read(hdr); err != nil {
		return 0, err
	}
	if int(hdr[0]) != g.cfg.M || int(hdr[1]) != g.cfg.EfConstruction {
		return 0, fmt.Errorf("hnsw: file has M=%d efConstruction=%d, graph has M=%d efConstruction=%d",
			hdr[0], hdr[1], g.cfg.M, g.cfg.EfConstruction)
	}
	n := int(hdr[3])
	if n != g.store.Len() {
		return 0, fmt.Errorf("hnsw: file has %d nodes, store has %d rows", n, g.store.Len())
	}
	g.levels, g.count0, g.layer0, g.upper, g.countU = nil, nil, nil, nil, nil
	g.Grow(n)
	for _, v := range []any{g.levels, g.count0, g.layer0} {
		if err := read(v); err != nil {
			return 0, err
		}
	}
	for r, lvl := range g.levels {
		if lvl == 0 {
			continue
		}
		g.countU[r] = make([]uint8, lvl)
		g.upper[r] = make([]uint32, int(lvl)*g.cfg.M)
		if err := read(g.countU[r]); err != nil {
			return 0, err
		}
		if err := read(g.upper[r]); err != nil {
			return 0, err
		}
	}
	g.entry, g.maxLevel, g.hasEntry = uint32(hdr[4]), int(hdr[5]), hdr[6] == 1
	return 0, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
