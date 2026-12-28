package parse

import "math"

// tree returns the head of each word in the best tree with one root
// (Chu-Liu/Edmonds). A row of the scores is a word and a column its head. Row
// and column 0 are the root.
func tree(scores [][]float64) []int {
	heads := bestTree(scores)
	var roots []int
	for i := 1; i < len(heads); i++ {
		if heads[i] == 0 {
			roots = append(roots, i)
		}
	}
	if len(roots) <= 1 {
		return heads
	}
	best, top := heads, math.Inf(-1)
	for _, root := range roots {
		only := make([][]float64, len(scores))
		for i := range scores {
			only[i] = append([]float64(nil), scores[i]...)
			if i > 0 && i != root {
				only[i][0] = math.Inf(-1)
			}
		}
		got := bestTree(only)
		sum := 0.0
		for i := 1; i < len(got); i++ {
			sum += only[i][got[i]]
		}
		if sum > top {
			best, top = got, sum
		}
	}
	return best
}

// bestTree is the best tree with any number of words at the root.
func bestTree(scores [][]float64) []int {
	n := len(scores)
	heads := make([]int, n)
	heads[0] = -1
	for i := 1; i < n; i++ {
		for j := range scores[i] {
			if scores[i][j] > scores[i][heads[i]] {
				heads[i] = j
			}
		}
	}
	cycle := findCycle(heads)
	if cycle == nil {
		return heads
	}
	// The cycle becomes one word, the smaller problem is solved, and the edge
	// into the cycle replaces one edge of it.
	in := map[int]bool{}
	for _, c := range cycle {
		in[c] = true
	}
	var rest []int
	for i := range n {
		if !in[i] {
			rest = append(rest, i)
		}
	}
	k := len(rest)
	small := make([][]float64, k+1)
	for i := range small {
		small[i] = make([]float64, k+1)
		for j := range small[i] {
			small[i][j] = math.Inf(-1)
		}
	}
	enter, leave := make([]int, k), make([]int, k)
	for i, d := range rest {
		for j, h := range rest {
			if i != j {
				small[i][j] = scores[d][h]
			}
		}
		for x, c := range cycle {
			if v := scores[c][d] - scores[c][heads[c]]; v > small[k][i] || x == 0 {
				small[k][i], enter[i] = v, c
			}
			if v := scores[d][c]; v > small[i][k] || x == 0 {
				small[i][k], leave[i] = v, c
			}
		}
	}
	sub := bestTree(small)
	out := append([]int(nil), heads...)
	for i, d := range rest {
		switch {
		case d == 0:
		case sub[i] == k:
			out[d] = leave[i]
		default:
			out[d] = rest[sub[i]]
		}
	}
	out[enter[sub[k]]] = rest[sub[k]]
	return out
}

// findCycle returns the words of a cycle in heads, or nil.
func findCycle(heads []int) []int {
	const (
		open = iota + 1
		done
	)
	state := make([]int, len(heads))
	for i := 1; i < len(heads); i++ {
		var path []int
		j := i
		for j > 0 && state[j] == 0 {
			state[j] = open
			path = append(path, j)
			j = heads[j]
		}
		if j > 0 && state[j] == open {
			for at, w := range path {
				if w == j {
					return path[at:]
				}
			}
		}
		for _, w := range path {
			state[w] = done
		}
	}
	return nil
}
