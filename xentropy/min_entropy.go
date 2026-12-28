package xentropy

import "math"

// MinEntropy returns the min-entropy (Renyi entropy with alpha=infinity) in
// bits: H_inf(X) = -log2(max(P(x))).
//
// Unlike Shannon entropy, which measures average unpredictability, it measures
// the worst case: what an attacker exploiting the most common symbol could
// achieve. The result is between 0 (completely predictable) and log2(n) for n
// unique symbols, so at most 8 for byte data.
func MinEntropy(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}

	freq := make(map[byte]int, 256)
	for _, b := range data {
		freq[b]++
	}

	maxCount := 0
	for _, count := range freq {
		if count > maxCount {
			maxCount = count
		}
	}

	maxProb := float64(maxCount) / float64(len(data))
	return -math.Log2(maxProb)
}

// MinNormalized divides the min-entropy by its maximum for the number of unique
// symbols in data. The result is between 0 (all symbols are the same) and 1
// (uniform distribution).
func MinNormalized(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}

	entropy := MinEntropy(data)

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

// MinMetric scales MinNormalized to 0-100: below 25 is low, 25-50 moderate,
// 50-75 good, and above 75 excellent.
func MinMetric(data []byte) float64 {
	return MinNormalized(data) * 100
}

// IsSecure reports whether MinNormalized reaches threshold; zero or negative
// means 0.8. It is more conservative than IsRandom and better suited for
// cryptographic applications.
func IsSecure(data []byte, threshold float64) bool {
	if threshold <= 0 {
		threshold = 0.8
	}
	return MinNormalized(data) >= threshold
}
