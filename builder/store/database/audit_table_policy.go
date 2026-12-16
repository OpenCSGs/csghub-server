package database

import "strings"

// Audit/history families are excluded even when a maintenance process has a
// typed model for an archive. Never decide this from the presence of an actor.
func auditExcludedTable(table string) bool {
	name := normalizeTableName(table)
	if strings.Contains(name, "auditlog") || strings.HasPrefix(name, "bunmigration") || strings.HasPrefix(name, "river") {
		return true
	}
	switch name {
	case "accounteventidempotencies", "accountmeteringidempotencies", "croncheckpoints", "historyarchivecheckpoints",
		"aigatewaymetricscheckpoints", "aigatewaymetricsminute", "aigatewaymetricsevents", "aigatewaymodeldailystats",
		"aigatewayupstreamhealthstates", "aigatewayupstreamcircuitstates", "repositorydownloads", "repositorystatistics",
		"organizationunitclosure", "agentcapacitycounters", "edgenodesessions", "edgeservingstats", "lfslocks":
		return true
	default:
		return false
	}
}

func normalizeTableName(table string) string {
	return strings.ToLower(strings.ReplaceAll(table, "_", ""))
}
