// Package distance implements the distance metrics. Every metric is expressed
// so that a smaller value means "closer":
//
//	L2      squared Euclidean distance
//	IP      negative inner product
//	Cosine  1 - inner product, on vectors normalised to unit length at insert
//
// The loops are unrolled by four with separate accumulators: Go does not
// vectorise loops, and independent accumulators let the CPU overlap the
// floating-point additions instead of waiting on one running sum.
package distance

import (
	"fmt"
	"math"
)

// Metric selects a distance function.
type Metric uint8

const (
	L2 Metric = iota
	IP
	Cosine
)

// Func computes the distance between two vectors of equal length.
type Func func(a, b []float32) float32

// Parse converts "l2", "ip" or "cosine" to a Metric.
func Parse(s string) (Metric, error) {
	switch s {
	case "l2":
		return L2, nil
	case "ip":
		return IP, nil
	case "cosine":
		return Cosine, nil
	}
	return 0, fmt.Errorf("unknown metric %q (want l2, ip or cosine)", s)
}

func (m Metric) String() string {
	switch m {
	case L2:
		return "l2"
	case IP:
		return "ip"
	case Cosine:
		return "cosine"
	}
	return fmt.Sprintf("Metric(%d)", m)
}

// Func returns the distance function for m.
func (m Metric) Func() Func {
	switch m {
	case IP:
		return NegDot
	case Cosine:
		return CosineDist
	}
	return L2Sq
}

// Normalizes reports whether vectors must be normalised at insert (and
// queries at search time) for this metric.
func (m Metric) Normalizes() bool { return m == Cosine }

// L2Sq returns the squared Euclidean distance.
func L2Sq(a, b []float32) float32 {
	b = b[:len(a)]
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+4 <= len(a); i += 4 {
		a4, b4 := a[i:i+4:i+4], b[i:i+4:i+4] // lets the compiler drop bounds checks
		d0, d1, d2, d3 := a4[0]-b4[0], a4[1]-b4[1], a4[2]-b4[2], a4[3]-b4[3]
		s0 += d0 * d0
		s1 += d1 * d1
		s2 += d2 * d2
		s3 += d3 * d3
	}
	for ; i < len(a); i++ {
		d := a[i] - b[i]
		s0 += d * d
	}
	return (s0 + s1) + (s2 + s3)
}

// Dot returns the inner product.
func Dot(a, b []float32) float32 {
	b = b[:len(a)]
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+4 <= len(a); i += 4 {
		a4, b4 := a[i:i+4:i+4], b[i:i+4:i+4]
		s0 += a4[0] * b4[0]
		s1 += a4[1] * b4[1]
		s2 += a4[2] * b4[2]
		s3 += a4[3] * b4[3]
	}
	for ; i < len(a); i++ {
		s0 += a[i] * b[i]
	}
	return (s0 + s1) + (s2 + s3)
}

// NegDot is the inner-product distance: larger inner product, smaller distance.
func NegDot(a, b []float32) float32 { return -Dot(a, b) }

// CosineDist is 1 - cos(a, b) for unit-length a and b.
func CosineDist(a, b []float32) float32 { return 1 - Dot(a, b) }

// Normalize scales v to unit length in place. It returns false (and leaves v
// unchanged) if v is all zeros.
func Normalize(v []float32) bool {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return false
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
	return true
}
