package deals

// ReliabilityInput captures the structured historical & corroboration signals
// used to compute a business's deterministic Veterans Day reliability grade.
type ReliabilityInput struct {
	CurrentYear       int
	ActiveYears       []int
	ConfirmedThisYear bool
	DistinctSources   int
	HasConflict       bool
}

// ReliabilityResult is the computed 0-100 score and 4-tier grade.
type ReliabilityResult struct {
	Score      int   `json:"reliability_score"`
	Grade      Grade `json:"reliability_grade"`
	Streak     int   `json:"streak_years"`
	YearsCount int   `json:"years_active"`
}

// ComputeReliability calculates a deterministic 0-100 score and 4-tier grade:
//   - Confirmed: verified active for CurrentYear without unresolved conflict
//   - Likely:    participated >= 3 years without unresolved conflict
//   - Possible:  participated 1-2 years without unresolved conflict
//   - Unsure:    unresolved conflict or 0 active years
func ComputeReliability(in ReliabilityInput) ReliabilityResult {
	yearSet := make(map[int]struct{}, len(in.ActiveYears))
	lastYear := 0
	for _, y := range in.ActiveYears {
		yearSet[y] = struct{}{}
		if y > lastYear {
			lastYear = y
		}
	}
	yearsCount := len(yearSet)

	// Consecutive streak ending at CurrentYear (or CurrentYear-1 if not yet confirmed this year).
	streakAnchor := in.CurrentYear
	if _, ok := yearSet[streakAnchor]; !ok {
		streakAnchor = in.CurrentYear - 1
	}
	streak := 0
	for y := streakAnchor; ; y-- {
		if _, ok := yearSet[y]; !ok {
			break
		}
		streak++
	}

	// Weighted score (0-100):
	//   - Streak/history consistency: up to 45 pts (9 pts/yr capped at 5 yrs)
	//   - Recency: up to 25 pts (active this year or last year = 25, 2 yrs ago = 15, older = 5)
	//   - Source diversity: up to 20 pts (7 pts per distinct source, capped at 20)
	//   - Confirmed current-year bonus: +10 pts
	//   - Conflict penalty: -25 pts
	streakPts := yearsCount * 9
	if streak > yearsCount {
		streakPts = streak * 9
	}
	if streakPts > 45 {
		streakPts = 45
	}

	recencyPts := 0
	if lastYear > 0 {
		age := in.CurrentYear - lastYear
		switch {
		case age <= 1:
			recencyPts = 25
		case age == 2:
			recencyPts = 15
		default:
			recencyPts = 5
		}
	}

	diversityPts := in.DistinctSources * 7
	if diversityPts > 20 {
		diversityPts = 20
	}

	score := streakPts + recencyPts + diversityPts
	if in.ConfirmedThisYear {
		score += 10
	}
	if in.HasConflict {
		score -= 25
	}
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}

	// 4-tier grade assignment.
	grade := GradeUnsure
	switch {
	case in.HasConflict:
		grade = GradeUnsure
	case in.ConfirmedThisYear:
		grade = GradeConfirmed
	case yearsCount >= 3:
		grade = GradeLikely
	case yearsCount >= 1:
		grade = GradePossible
	default:
		grade = GradeUnsure
	}

	return ReliabilityResult{
		Score:      score,
		Grade:      grade,
		Streak:     streak,
		YearsCount: yearsCount,
	}
}
