package xentropy

import "math"

// Shannon returns the Shannon entropy in bits, the average amount of
// information per symbol: H(X) = -sum(P(x) * log2(P(x))).
//
// The result is between 0 (no entropy) and log2(n) for n unique symbols, so at
// most 8 for byte data.
func Shannon(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}

	freq := make(map[byte]int, 256)
	for _, b := range data {
		freq[b]++
	}

	var entropy float64
	length := float64(len(data))

	for _, count := range freq {
		if count > 0 {
			probability := float64(count) / length
			entropy -= probability * math.Log2(probability)
		}
	}

	return entropy
}

// Normalized divides the Shannon entropy by its maximum for the number of
// unique symbols in data. The result is between 0 (all symbols are the same)
// and 1 (uniform distribution).
func Normalized(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}

	entropy := Shannon(data)

	unique := make(map[byte]struct{}, 256)
	for _, b := range data {
		unique[b] = struct{}{}
	}

	maxEntropy := math.Log2(float64(len(unique)))
	if maxEntropy == 0 {
		return 0
	}

	return entropy / maxEntropy
}

// Metric scales Normalized to 0-100: below 25 is low, 25-50 moderate, 50-75
// good, and above 75 excellent.
func Metric(data []byte) float64 {
	return Normalized(data) * 100
}

// IsRandom reports whether Normalized reaches threshold; zero or negative means
// 0.9.
func IsRandom(data []byte, threshold float64) bool {
	if threshold <= 0 {
		threshold = 0.9
	}
	return Normalized(data) >= threshold
}
