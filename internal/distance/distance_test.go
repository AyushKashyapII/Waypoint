package distance

import (
	"math"
	"math/rand/v2"
	"testing"
)

func naiveL2(a, b []float32) float64 {
	var s float64
	for i := range a {
		d := float64(a[i]) - float64(b[i])
		s += d * d
	}
	return s
}

func naiveDot(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

func randVec(rng *rand.Rand, n int) []float32 {
	v := make([]float32, n)
	for i := range v {
		v[i] = rng.Float32()*2 - 1
	}
	return v
}

func close(got float32, want float64) bool {
	return math.Abs(float64(got)-want) <= 1e-4*math.Max(1, math.Abs(want))
}

func TestAgainstNaive(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	// Lengths around the unroll factor exercise the tail loop.
	for _, n := range []int{0, 1, 3, 4, 5, 7, 8, 128, 1536} {
		for range 20 {
			a, b := randVec(rng, n), randVec(rng, n)
			if got, want := L2Sq(a, b), naiveL2(a, b); !close(got, want) {
				t.Fatalf("L2Sq n=%d: %v, want %v", n, got, want)
			}
			if got, want := Dot(a, b), naiveDot(a, b); !close(got, want) {
				t.Fatalf("Dot n=%d: %v, want %v", n, got, want)
			}
		}
	}
}

func TestCosine(t *testing.T) {
	a, b := []float32{3, 4}, []float32{4, 3}
	Normalize(a)
	Normalize(b)
	// cos = (12 + 12) / 25 = 0.96
	if got := CosineDist(a, b); math.Abs(float64(got)-0.04) > 1e-6 {
		t.Errorf("CosineDist = %v, want 0.04", got)
	}
	if got := CosineDist(a, a); math.Abs(float64(got)) > 1e-6 {
		t.Errorf("CosineDist(a, a) = %v, want 0", got)
	}
	if Normalize([]float32{0, 0}) {
		t.Error("Normalize of a zero vector should return false")
	}
}

func TestSmallerIsCloser(t *testing.T) {
	q := []float32{1, 0}
	near, far := []float32{0.9, 0.1}, []float32{-1, 0}
	for _, m := range []Metric{L2, IP, Cosine} {
		f := m.Func()
		if f(q, near) >= f(q, far) {
			t.Errorf("%v: near vector is not closer", m)
		}
	}
}

func BenchmarkL2Sq128(b *testing.B) {
	rng := rand.New(rand.NewPCG(1, 1))
	x, y := randVec(rng, 128), randVec(rng, 128)
	for b.Loop() {
		L2Sq(x, y)
	}
}

// L2SqSimple is the straightforward one-accumulator version, used to compare
// against the unrolled implementation in benchmarks.
func L2SqSimple(a, b []float32) float32 {
	var sum float32
	for i := 0; i < len(a); i++ {
		d := a[i] - b[i]
		sum += d * d
	}
	return sum
}

func BenchmarkL2SqSimple128(b *testing.B) {
	rng := rand.New(rand.NewPCG(1, 1))
	x, y := randVec(rng, 128), randVec(rng, 128)
	for b.Loop() {
		L2SqSimple(x, y)
	}
}
