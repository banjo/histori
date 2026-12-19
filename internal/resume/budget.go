package resume

// fit applies --last and the token budget by whole user turns, oldest
// first, then builds the preamble and the size estimate. The last user
// turn (and what follows it) is always kept.
func fit(t *Transcript, o Options) {
	groups := group(t.Turns)
	drop := 0 // groups dropped from the front
	if o.Last > 0 {
		users := 0
		for i := len(groups) - 1; i >= 0; i-- {
			if groups[i][0].Role == User {
				users++
				if users == o.Last {
					drop = i
					break
				}
			}
		}
	}
	if o.MaxTokens > 0 {
		sizes := make([]int, len(groups))
		total := 0
		for i, g := range groups {
			for _, tu := range g {
				sizes[i] += turnBytes(tu)
			}
			if i >= drop {
				total += sizes[i]
			}
		}
		// The preamble grows by one line once something is omitted.
		pre := len(preamble(*t)) + 64
		for drop < len(groups)-1 && (pre+total+3)/4 > o.MaxTokens {
			total -= sizes[drop]
			drop++
		}
	}
	for _, g := range groups[:drop] {
		t.Omitted += len(g)
	}
	t.Turns = t.Turns[:0:0]
	for _, g := range groups[drop:] {
		t.Turns = append(t.Turns, g...)
	}
	t.Preamble = preamble(*t)
	t.EstTokens = estimate(*t)
}

// group splits turns into user turns: each group starts with a user turn
// and holds what follows it; turns before the first user turn form a
// group of their own.
func group(turns []Turn) [][]Turn {
	var out [][]Turn
	for i, tu := range turns {
		if i == 0 || tu.Role == User {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], tu)
	}
	return out
}

// estimate is the transcript's size in tokens, roughly bytes/4.
func estimate(t Transcript) int {
	n := len(t.Preamble)
	for _, tu := range t.Turns {
		n += turnBytes(tu)
	}
	return (n + 3) / 4
}

// turnBytes is a turn's serialized size: its text form plus framing.
func turnBytes(t Turn) int { return len(RenderTurn(t)) + 16 }
