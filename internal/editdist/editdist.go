// Package editdist measures how far apart two strings are, for "did you
// mean" suggestions.
package editdist

// Distance returns the Levenshtein distance between a and b: the minimum
// number of single-byte insertions, deletions or substitutions that turn
// one into the other.
func Distance(a, b string) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}

	// Create a matrix to store distances
	// We only need two rows at a time, so we optimize space
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)

	// Initialize the first row
	for j := 0; j <= len(b); j++ {
		prev[j] = j
	}

	// Fill in the rest of the matrix
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			curr[j] = min(
				curr[j-1]+1,    // insertion
				prev[j]+1,      // deletion
				prev[j-1]+cost, // substitution
			)
		}
		// Swap rows
		prev, curr = curr, prev
	}

	return prev[len(b)]
}
