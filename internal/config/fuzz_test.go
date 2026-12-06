package config

import (
	"testing"
)

// FuzzParse verifies the parser's one hard guarantee: it never panics.
// Malformed YAML, random bytes, and truncated policies must produce an
// error (or, for inputs that happen to parse, a policy) — never a crash.
// The schema layer, which most of the work happens in, is the panic-prone
// surface, so the seed corpus leans on it.
func FuzzParse(f *testing.F) {
	const valid = `apiVersion: plumb/v1alpha1
kind: ResiliencePolicy

metadata:
  name: fuzz

cluster:
  failover_manager: patroni
  primary_placement: any
  declared:
    nodes:
      - name: pg-a1
        zone: zone-a
        role: primary
      - name: pg-b1
        zone: zone-b
        role: standby

scenarios:
  - name: zone-loss
    lose:
      zone: any

objectives:
  - scenario: zone-loss
    rpo: 0s
    rto: 60s
`
	f.Add(valid)
	f.Add(valid[:len(valid)/2])         // truncated mid-document
	f.Add("apiVersion: plumb/v1alpha1") // valid head, missing the rest
	f.Add("kind: ResiliencePolicy\napiVersion: not/a-version\n")
	f.Add(":::definitely not yaml:::\x00\x01\x02")
	f.Add("")
	f.Add("scenarios: [ [ [ [")
	f.Fuzz(func(t *testing.T, in string) {
		// Outcome is irrelevant; panicking is not.
		_, _, _ = Parse([]byte(in))
	})
}
