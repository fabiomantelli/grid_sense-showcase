package edmd

import "math"

// HankelEmbed builds the Hankel delay-embedded matrix from X [nRows x nCols].
// Returns Psi [nRows*d x (nCols-d+1)].
func HankelEmbed(X [][]float64, d int) [][]float64 {
	nRows := len(X)
	if nRows == 0 {
		return nil
	}
	nCols := len(X[0])
	N_H := nCols - d + 1
	if N_H < 1 {
		return nil
	}
	dimDict := nRows * d
	Psi := make([][]float64, dimDict)
	for i := range Psi {
		Psi[i] = make([]float64, N_H)
	}
	for k := 0; k < nRows; k++ {
		for delay := 0; delay < d; delay++ {
			row := k*d + delay
			for col := 0; col < N_H; col++ {
				Psi[row][col] = X[k][delay+col]
			}
		}
	}
	return Psi
}

// PolyAugment augments X [n x N] with powers x^2, ..., x^p per channel.
// Returns X_out [(n*p) x N].
func PolyAugment(X [][]float64, p int) [][]float64 {
	n := len(X)
	if n == 0 {
		return X
	}
	N := len(X[0])
	out := make([][]float64, n*p)
	for i := range out {
		out[i] = make([]float64, N)
	}
	for k := 0; k < n; k++ {
		for pp := 1; pp <= p; pp++ {
			row := k*p + (pp - 1)
			for j := 0; j < N; j++ {
				out[row][j] = pow(X[k][j], pp)
			}
		}
	}
	return out
}

func pow(base float64, exp int) float64 {
	result := 1.0
	for i := 0; i < exp; i++ {
		result *= base
	}
	return result
}

// AutoDelays computes the auto delay count d given sampling rate, fMax, nAug, and nWin.
func AutoDelays(fs, fMax float64, nAug, nWin, dParam int) int {
	const maxDims = 600
	fMinApprox := fMax / 8.0
	if fMinApprox < 0.05 {
		fMinApprox = 0.05
	}
	if dParam > 0 {
		dMem := maxDims / nAug
		if dMem < 2 {
			dMem = 2
		}
		d := dParam
		if d > dMem {
			d = dMem
		}
		if d > nWin/3 {
			d = nWin / 3
		}
		if d < 2 {
			d = 2
		}
		return d
	}
	dIdeal := int(math.Round(fs / (2 * fMinApprox)))
	dMem := maxDims / nAug
	if dMem < 2 {
		dMem = 2
	}
	dWin := nWin / 4
	d := dIdeal
	if dMem < d {
		d = dMem
	}
	if dWin < d {
		d = dWin
	}
	if d < 4 {
		d = 4
	}
	return d
}
