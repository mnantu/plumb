package report

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// RenderText renders the compact, scannable form (PLAN.md §14 example):
//
//	orders-db · check · 2026-12-05T10:12Z · policy v1alpha1
//
//	zone-loss[eu-west-1a]  RPO ≤5s   FAIL     measured  max lag 18s ...
//	primary-crash          RPO 0s    FAIL     proven    synchronous_commit=local ...   [REP-002]
//
//	1 pass · 2 fail · 1 unknown
//
// Columns are padded to the widest cell in each column. The case column is
// the scenario name alone when the scenario has a single case and
// name[label] when it has several. Notes render indented under the case's
// objective lines and never take part in column widths.
func RenderText(env Envelope) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("%s · check · %s · policy %s\n\n",
		env.Cluster, headerTime(env.GeneratedAt), headerVersion(env.PolicyVersion)))

	notesByKey := map[string][]Note{}
	for _, n := range env.Notes {
		notesByKey[n.Scenario+"\x00"+n.Case] = append(notesByKey[n.Scenario+"\x00"+n.Case], n)
	}
	lastOf := map[string]bool{}
	for i := range env.Results {
		r := env.Results[i]
		key := r.Scenario + "\x00" + r.Case
		if i == len(env.Results)-1 || env.Results[i+1].Scenario != r.Scenario || env.Results[i+1].Case != r.Case {
			lastOf[key] = true
		}
	}

	type row struct {
		caseCol, objective, verdict, strength string
		detail                                string
		refs                                  []string
		note                                  bool
	}
	rows := make([]row, 0, len(env.Results)+len(env.Notes))
	emitted := map[string]bool{}
	for i := range env.Results {
		r := env.Results[i]
		key := r.Scenario + "\x00" + r.Case
		rows = append(rows, row{
			caseCol:   caseColumn(env, r),
			objective: objectiveCell(r),
			verdict:   strings.ToUpper(r.Verdict),
			strength:  r.Evidence.Strength,
			detail:    r.Evidence.Detail,
			refs:      r.Evidence.Refs,
		})
		if lastOf[key] {
			for _, n := range notesByKey[key] {
				refs := ""
				if len(n.Refs) > 0 {
					refs = fmt.Sprintf("   [%s]", strings.Join(n.Refs, " "))
				}
				rows = append(rows, row{note: true, detail: "note: " + n.Text + refs})
			}
			emitted[key] = true
		}
	}
	// Defensive: notes whose case has no results still surface.
	for key, ns := range notesByKey {
		if emitted[key] {
			continue
		}
		for _, n := range ns {
			refs := ""
			if len(n.Refs) > 0 {
				refs = fmt.Sprintf("   [%s]", strings.Join(n.Refs, " "))
			}
			rows = append(rows, row{note: true, detail: "note: " + n.Text + refs})
		}
	}

	widths := [4]int{}
	for _, w := range rows {
		if w.note {
			continue
		}
		if runecount(w.caseCol) > widths[0] {
			widths[0] = runecount(w.caseCol)
		}
		if runecount(w.objective) > widths[1] {
			widths[1] = runecount(w.objective)
		}
		if runecount(w.verdict) > widths[2] {
			widths[2] = runecount(w.verdict)
		}
		if runecount(w.strength) > widths[3] {
			widths[3] = runecount(w.strength)
		}
	}
	gap := [4]int{2, 3, 2, 1} // minimum spaces after each padded column
	for i := range widths {
		widths[i] += gap[i]
	}

	for _, w := range rows {
		if w.note {
			b.WriteString("  " + w.detail + "\n")
			continue
		}
		b.WriteString(pad(w.caseCol, widths[0]))
		b.WriteString(pad(w.objective, widths[1]))
		b.WriteString(pad(w.verdict, widths[2]))
		b.WriteString(pad(w.strength, widths[3]))
		b.WriteString(w.detail)
		if len(w.refs) > 0 {
			b.WriteString(fmt.Sprintf("   [%s]", strings.Join(w.refs, " ")))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(summary(env.Results))
	b.WriteString("\n")
	return b.String()
}

// caseColumn renders the case cell: the scenario name when it has a single
// case, name[label] when it has several.
func caseColumn(env Envelope, r Result) string {
	labels := map[string]bool{}
	for _, res := range env.Results {
		if res.Scenario == r.Scenario {
			labels[res.Case] = true
		}
	}
	if len(labels) <= 1 {
		return r.Scenario
	}
	return fmt.Sprintf("%s[%s]", r.Scenario, r.Case)
}

// objectiveCell renders "RPO", "RPO 0s", or "RPO ≤5s" (objective upper-case,
// as in the spec example).
func objectiveCell(r Result) string {
	obj := strings.ToUpper(r.Objective)
	if r.Target == "" {
		return obj
	}
	if r.Target == "0s" {
		return obj + " 0s"
	}
	return obj + " ≤" + r.Target
}

// summary counts verdicts over results only (notes never count).
func summary(results []Result) string {
	pass, fail, unknown := 0, 0, 0
	for _, r := range results {
		switch r.Verdict {
		case "pass":
			pass++
		case "fail":
			fail++
		default:
			unknown++
		}
	}
	return fmt.Sprintf("%d pass · %d fail · %d unknown", pass, fail, unknown)
}

// pad right-pads s to width rune-columns (width already includes the
// separator gap).
func pad(s string, width int) string {
	if runecount(s) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-runecount(s))
}

func runecount(s string) int { return utf8.RuneCountInString(s) }

// headerTime renders the RFC3339 timestamp at minute precision, as in the
// spec example ("2026-12-05T10:12Z").
func headerTime(generatedAt string) string {
	if t, err := time.Parse(time.RFC3339, generatedAt); err == nil {
		return t.UTC().Format("2006-01-02T15:04Z")
	}
	return generatedAt
}

// headerVersion shows the version part of the policy apiVersion
// ("plumb/v1alpha1" → "v1alpha1").
func headerVersion(apiVersion string) string {
	if i := strings.IndexByte(apiVersion, '/'); i >= 0 {
		return apiVersion[i+1:]
	}
	return apiVersion
}

// RenderMarkdown renders a minimal table over the same envelope.
func RenderMarkdown(env Envelope) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# %s · check\n\n", env.Cluster))
	b.WriteString(fmt.Sprintf("_Generated at %s · policy %s_\n\n",
		env.GeneratedAt, headerVersion(env.PolicyVersion)))
	b.WriteString("| Case | Objective | Verdict | Evidence | Detail |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, r := range env.Results {
		b.WriteString(fmt.Sprintf("| %s | %s | **%s** | %s | %s |\n",
			markdownEscape(caseColumn(env, r)),
			markdownEscape(objectiveCell(r)),
			strings.ToUpper(r.Verdict),
			r.Evidence.Strength,
			markdownEscape(r.Evidence.Detail)))
	}
	for _, n := range env.Notes {
		b.WriteString(fmt.Sprintf("\n> %s\n", n.Text))
	}
	b.WriteString("\n**" + summary(env.Results) + "**\n")
	return b.String()
}

func markdownEscape(s string) string {
	return strings.ReplaceAll(s, "|", "\\|")
}
