package config

import (
	"fmt"
	"sort"
	"strings"
)

// checkSemantic runs the Go cross-field checks (docs/conventions.md §1,
// layer 3): objectives reference existing scenarios, lose selectors refer to
// known domains, the declared sections are internally consistent, and
// credentials never appear inline.
//
// An error means the policy is invalid (CLI exit code 3); the warnings are
// returned for the CLI to surface without blocking the run.
func checkSemantic(p *Policy) ([]string, error) {
	var (
		warnings []string
		errs     []string
	)

	// --- scenarios and objectives -------------------------------------

	knownScenarios := make(map[string]bool, len(p.Scenarios))
	for i, s := range p.Scenarios {
		if knownScenarios[s.Name] {
			errs = append(errs, fmt.Sprintf("scenarios[%d]: duplicate scenario name %q", i, s.Name))
		}
		knownScenarios[s.Name] = true
	}

	objectiveFor := make(map[string]int, len(p.Objectives))
	for i, o := range p.Objectives {
		if !knownScenarios[o.Scenario] {
			errs = append(errs, fmt.Sprintf("objectives[%d]: scenario %q is not defined in scenarios", i, o.Scenario))
			continue
		}
		if first, dup := objectiveFor[o.Scenario]; dup {
			errs = append(errs, fmt.Sprintf("objectives[%d]: scenario %q already has an objective at objectives[%d]; one objective per scenario", i, o.Scenario, first))
		}
		objectiveFor[o.Scenario] = i
		if !o.RPO.IsDerive() && o.RPO.Raw == "" && !o.RTO.IsDerive() && o.RTO.Raw == "" {
			errs = append(errs, fmt.Sprintf("objectives[%d]: scenario %q has no target; set rpo and/or rto", i, o.Scenario))
		}
	}

	// rpo: 0s + a percentile statistic: a percentile cannot prove zero data
	// loss, so the combination warns (docs/conventions.md §1).
	if stat := p.Evidence.ReplicationLag.Statistic; stat != "" && stat != "max" {
		for i, o := range p.Objectives {
			if o.RPO.IsDerive() || o.RPO.Raw == "" || o.RPO.Target() != 0 {
				continue
			}
			warnings = append(warnings, fmt.Sprintf(
				"objectives[%d] (%s): rpo: 0s with statistic %s — a percentile cannot prove zero data loss; use statistic: max for a zero-RPO claim",
				i, o.Scenario, stat))
		}
	}

	// --- lose selectors refer to known domains -------------------------

	var (
		knownZones      = map[string]bool{}
		knownNodes      = map[string]bool{}
		knownComponents = map[string]bool{}
	)
	if d := p.Cluster.Declared; d != nil {
		for _, n := range d.Nodes {
			knownZones[n.Zone] = true
			knownNodes[n.Name] = true
		}
		if len(d.Consensus) > 0 {
			knownComponents["etcd"] = true
		}
		for _, r := range d.Routers {
			if r.Kind != "" {
				knownComponents[r.Kind] = true
			}
		}
	}
	for _, e := range p.Cluster.ExtraComponents {
		if e.Kind != "" {
			knownComponents[e.Kind] = true
		}
	}
	if fd := p.Cluster.FailureDomains; fd != nil {
		switch fd.Zone.From {
		case "static":
			if len(fd.Zone.Map) == 0 {
				errs = append(errs, "failure_domains.zone: from: static requires a non-empty map")
			}
			for node, zone := range fd.Zone.Map {
				knownZones[zone] = true
				knownNodes[node] = true
			}
		case "node_label":
			if fd.Zone.Label == "" {
				errs = append(errs, "failure_domains.zone: from: node_label requires a label")
			}
		}
	}

	for i, s := range p.Scenarios {
		for j, sel := range s.Lose.Selectors {
			path := fmt.Sprintf("scenarios[%d].lose", i)
			if j > 0 {
				path = fmt.Sprintf("%s[%d]", path, j)
			}
			switch sel.Kind() {
			case "zone":
				if sel.Zone != "any" && !knownZones[sel.Zone] {
					errs = append(errs, unknownDomain(path+".zone", sel.Zone, "zone", knownZones))
				}
			case "node":
				switch sel.Node {
				case "primary", "replica", "any":
				default:
					if !knownNodes[sel.Node] {
						errs = append(errs, unknownDomain(path+".node", sel.Node, "node", knownNodes))
					}
				}
			case "component":
				if !knownComponents[sel.Component] {
					errs = append(errs, unknownDomain(path+".component", sel.Component, "component kind", knownComponents))
				}
			}
		}
	}

	// --- declared topology is internally consistent ---------------------

	if d := p.Cluster.Declared; d != nil {
		primaries := 0
		seenNodes := make(map[string]int, len(d.Nodes))
		for i, n := range d.Nodes {
			if first, dup := seenNodes[n.Name]; dup {
				errs = append(errs, fmt.Sprintf("cluster.declared.nodes[%d]: node %q already declared at cluster.declared.nodes[%d]", i, n.Name, first))
			}
			seenNodes[n.Name] = i
			if n.Role == "primary" {
				primaries++
			}
		}
		if primaries != 1 {
			errs = append(errs, fmt.Sprintf("cluster.declared.nodes: exactly one node must be primary, found %d", primaries))
		}
		if r := d.Replication; r != nil && r.SyncStandbyNames != nil {
			for i, m := range r.SyncStandbyNames.Members {
				if !knownNodes[m] {
					errs = append(errs, fmt.Sprintf("cluster.declared.replication.synchronous_standby_names.members[%d]: %q is not a declared node", i, m))
				}
			}
		}
		if fd := p.Cluster.FailureDomains; fd != nil && fd.Zone.From == "static" {
			for _, n := range d.Nodes {
				if zone, ok := fd.Zone.Map[n.Name]; ok && zone != n.Zone {
					warnings = append(warnings, fmt.Sprintf(
						"cluster.declared.nodes: %s is declared in zone %q but failure_domains.zone.map says %q",
						n.Name, n.Zone, zone))
				}
			}
		}
	}

	// --- credentials and the drill write path ---------------------------

	credentialFields := []struct {
		path  string
		value string
	}{}
	if disc := p.Cluster.Discover; disc != nil {
		if pg := disc.Postgres; pg != nil {
			credentialFields = append(credentialFields, struct {
				path  string
				value string
			}{"cluster.discover.postgres.dsn", pg.DSN})
		}
		if pat := disc.Patroni; pat != nil {
			for i, e := range pat.Endpoints {
				credentialFields = append(credentialFields, struct {
					path  string
					value string
				}{fmt.Sprintf("cluster.discover.patroni.endpoints[%d]", i), e})
			}
		}
		if et := disc.Etcd; et != nil {
			for i, e := range et.Endpoints {
				credentialFields = append(credentialFields, struct {
					path  string
					value string
				}{fmt.Sprintf("cluster.discover.etcd.endpoints[%d]", i), e})
			}
		}
	}
	if wp := p.Drills.Load.WritePath; wp != "" {
		credentialFields = append(credentialFields, struct {
			path  string
			value string
		}{"drills.load.write_path", wp})
	}
	for _, f := range credentialFields {
		if inlineCredential(f.value) {
			errs = append(errs, fmt.Sprintf("%s: inline credential; use a ${ENV_VAR} reference, PGPASSFILE, or a mounted secret file", f.path))
		}
	}
	if disc := p.Cluster.Discover; disc != nil {
		if pg := disc.Postgres; pg != nil && pg.DSN != "" {
			if wp := p.Drills.Load.WritePath; wp != "" && wp == pg.DSN {
				errs = append(errs, "drills.load.write_path is the monitoring DSN (cluster.discover.postgres.dsn); the drill must use the application's write route")
			}
		}
	}

	if len(errs) > 0 {
		return warnings, fmt.Errorf("policy is invalid:\n  %s", strings.Join(errs, "\n  "))
	}
	return warnings, nil
}

// unknownDomain builds an error message for a selector value that names
// nothing the policy declares.
func unknownDomain(path, value, kind string, known map[string]bool) string {
	base := fmt.Sprintf("%s: %q is not a declared %s", path, value, kind)
	if len(known) == 0 {
		return base + " (the policy declares none — add cluster.declared or failure_domains)"
	}
	var names []string
	for k := range known {
		names = append(names, k)
	}
	sort.Strings(names)
	return base + " (known: " + strings.Join(names, ", ") + ")"
}

// inlineCredential reports whether s looks like it carries a credential in
// the clear. ${ENV} references are accepted: the tool expands them from the
// process environment and never stores them. Everything else in a DSN or
// endpoint must come from a pgpass file or a mounted secret.
func inlineCredential(s string) bool {
	if s == "" || strings.Contains(s, "${") {
		return false
	}
	// URI form: scheme://user:pass@host
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+len("://"):]
		if at := strings.IndexByte(rest, '@'); at >= 0 {
			if strings.Contains(rest[:at], ":") {
				return true
			}
		}
	}
	// Keyword form: password=<value>
	for _, field := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == ';' || r == '&'
	}) {
		lower := strings.ToLower(field)
		if strings.HasPrefix(lower, "password=") && len(lower) > len("password=") {
			return true
		}
	}
	return false
}
