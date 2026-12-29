package compliance

import (
	"fmt"

	"github.com/TED-H-com/AI-Intune/internal/installstate"
)

func (r Rule) evaluateSoftware(f Facts) RuleResult {
	result := RuleResult{Rule: r, Outcome: OutcomeUnmeasured}
	if !f.SoftwareLoaded {
		result.Finding = FindingSoftwareUnmeasured
		result.Detail = "Assigned software is not measured"
		return result
	}

	var assigned, failed, unmeasured int64
	for _, row := range f.Software {
		switch installstate.State(row.State) {
		case installstate.Unassigned:
			continue
		case installstate.Removed, installstate.Matches, installstate.AssignedNoVersion:
			// A versionless assignment only reaches this state when present.
		case installstate.RemovalPending, installstate.AssignedNewer, installstate.AssignedOlder,
			installstate.Incomparable, installstate.Absent:
			failed++
		case installstate.ObservedNoVersion, installstate.Unobserved, installstate.Unreported:
			unmeasured++
		default:
			// Unknown evidence cannot establish a match.
			unmeasured++
		}
		assigned++
	}

	switch {
	case failed > 0:
		result.Outcome, result.Finding = OutcomeFail, FindingSoftwareDiffers
		result.Observed, result.SoftwareTotal = failed, assigned
		switch {
		case assigned == 1:
			result.Detail = "1 assigned software item differs"
		case failed == 1:
			result.Detail = fmt.Sprintf("1 of %d assigned software items differs", assigned)
		default:
			result.Detail = fmt.Sprintf("%d of %d assigned software items differ", failed, assigned)
		}
	case unmeasured > 0:
		result.Finding, result.Observed = FindingSoftwareUnmeasured, unmeasured
		result.Detail = fmt.Sprintf("%d assigned software items are not measured", unmeasured)
		if unmeasured == 1 {
			result.Detail = "1 assigned software item is not measured"
		}
	case assigned > 0:
		result.Outcome, result.Finding, result.Observed = OutcomePass, FindingSoftwareMatches, assigned
		result.Detail = fmt.Sprintf("All %d assigned software items match", assigned)
		if assigned == 1 {
			result.Detail = "1 assigned software item matches"
		}
	default:
		result.Finding = FindingSoftwareUnassigned
		result.Detail = "No software is assigned"
	}
	return result
}
