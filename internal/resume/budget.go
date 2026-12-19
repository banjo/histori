package resume

// fit builds the preamble and the size estimate.
func fit(t *Transcript, _ Options) {
	t.Preamble = preamble(*t)
	t.EstTokens = estimate(*t)
}

// estimate is the transcript's size in tokens, roughly bytes/4.
func estimate(t Transcript) int {
	n := len(t.Preamble)
	for _, tu := range t.Turns {
		n += turnBytes(tu)
	}
	return (n + 3) / 4
}

func turnBytes(t Turn) int { return len(RenderTurn(t)) + 16 }
