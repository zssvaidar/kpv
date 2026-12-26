package predeploy

import "github.com/zssvaidar/kpv/agent/internal/connectionenv"

// connectionFindings turns what connectionenv.Mapping.Check answered into
// connection findings, one each, in the order given. A refusal's
// connection name and value are never carried: only its block, and for
// two kinds the KPV_ variable it is about.
func connectionFindings(problems []*connectionenv.Error) []Finding {
	findings := make([]Finding, 0, len(problems))
	for _, problem := range problems {
		if problem == nil {
			continue
		}
		finding := Finding{Level: LevelError, Kind: KindConnection, BlockID: optionalID(problem.BlockID)}
		variable, named := connectionVariable(problem.Variable)
		switch {
		case problem.Kind == connectionenv.KindConnectionNotFound:
			finding.Message = messageConnectionNotFound
		case problem.Kind == connectionenv.KindInvalidValue && named:
			finding.Message = messageInvalidValuePrefix + variable
		case problem.Kind == connectionenv.KindReservedName && named:
			// The name is the pipeline's runtime configuration, not the
			// block's, although the error carries the block it is
			// reserved for.
			finding.BlockID = nil
			finding.Message = messageReservedNamePrefix + variable + messageReservedNameSuffix
		default:
			finding.Message = messageConnectionUnchecked
		}
		findings = append(findings, finding)
	}
	return findings
}

// connectionVariable answers name when it has the shape of a variable of
// #89's table, KPV_ followed by capitals, digits and underscores: the only
// value a finding message may carry. connectionenv sets Variable from that
// table only; anything else is not repeated.
func connectionVariable(name string) (string, bool) {
	const prefix = "KPV_"
	if len(name) <= len(prefix) || name[:len(prefix)] != prefix {
		return "", false
	}
	for _, r := range name[len(prefix):] {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return "", false
		}
	}
	return name, true
}

// optionalID is id as a block id, nil when it is empty.
func optionalID(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}
