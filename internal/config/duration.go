package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// durationUnits maps YAML duration suffixes to their nanosecond values.
// Beyond Go's time units (ns, us, ms, s, m, h) plumb accepts day and week
// suffixes, because policy windows like "14d" and "90d" read better that way.
var durationUnits = []struct {
	suffix string
	nanos  int64
}{
	{"ns", 1},
	{"us", 1_000},
	{"µs", 1_000},
	{"ms", 1_000_000},
	{"s", 1_000_000_000},
	{"m", 60 * 1_000_000_000},
	{"h", 3600 * 1_000_000_000},
	{"d", 86400 * 1_000_000_000},
	{"w", 7 * 86400 * 1_000_000_000},
}

// ParseDuration parses a duration string such as "250ms", "2m", "14d",
// "90d", or the concatenated "1h30m". A bare "0" is accepted and means zero.
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	if s == "0" {
		return 0, nil
	}
	neg := false
	if s[0] == '-' {
		neg = true
		s = s[1:]
	} else if s[0] == '+' {
		s = s[1:]
	}
	var total float64 // accumulated nanoseconds (fractional durations like 250ms)
	for s != "" {
		i := 0
		for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
			i++
		}
		if i == 0 {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		num, err := strconv.ParseFloat(s[:i], 64)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		rest := s[i:]
		if rest == "" {
			return 0, fmt.Errorf("duration %q needs a unit (ns, us, ms, s, m, h, d, w)", s)
		}
		var unit string
		for _, u := range durationUnits {
			if strings.HasPrefix(rest, u.suffix) {
				unit = u.suffix
				total += num * float64(u.nanos)
				break
			}
		}
		if unit == "" {
			return 0, fmt.Errorf("invalid duration %q: unknown unit %q", s, rest)
		}
		s = strings.TrimPrefix(rest, unit)
	}
	if total > float64(time.Duration(1<<62)) {
		return 0, fmt.Errorf("duration %q overflows", s)
	}
	d := time.Duration(total)
	if neg {
		d = -d
	}
	return d, nil
}

// Duration is a YAML duration field ("30s", "2m", "14d").
type Duration struct {
	d   time.Duration
	raw string
}

// DurationOf returns the parsed duration.
func (d Duration) DurationOf() time.Duration { return d.d }

// IsSet reports whether a value was provided (zero is a valid value).
func (d Duration) IsSet() bool { return d.raw != "" }

// String renders the original form, falling back to Go's form.
func (d Duration) String() string {
	if d.raw != "" {
		return d.raw
	}
	return d.d.String()
}

// UnmarshalYAML decodes a YAML scalar into a Duration.
func (d *Duration) UnmarshalYAML(b []byte) error {
	s, ok := scalarString(b)
	if !ok {
		return fmt.Errorf("duration must be a string like \"30s\", not %q", b)
	}
	parsed, err := ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %v", s, err)
	}
	d.d = parsed
	d.raw = s
	return nil
}

// Value is a policy objective field that accepts either a duration ("5s") or
// the keyword "derive" (report the tightest value instead of checking a
// target).
type Value struct {
	Derive   bool
	Duration time.Duration
	Raw      string
}

// IsDerive reports whether the field is in derive mode.
func (v Value) IsDerive() bool { return v.Derive }

// Target returns the target duration (meaningful only when !IsDerive).
func (v Value) Target() time.Duration { return v.Duration }

// String renders the objective: "derive" or the duration.
func (v Value) String() string {
	if v.Derive {
		return "derive"
	}
	if v.Raw != "" {
		return v.Raw
	}
	return v.Duration.String()
}

// UnmarshalYAML decodes a YAML scalar into a Value.
func (v *Value) UnmarshalYAML(b []byte) error {
	s, ok := scalarString(b)
	if !ok {
		return fmt.Errorf("objective must be a duration like \"5s\" or the keyword \"derive\", not %q", b)
	}
	if s == "derive" {
		v.Derive = true
		v.Raw = "derive"
		return nil
	}
	d, err := ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid objective %q: %v", s, err)
	}
	v.Derive = false
	v.Duration = d
	v.Raw = s
	return nil
}

// scalarString extracts a scalar string from raw YAML bytes.
func scalarString(b []byte) (string, bool) {
	s := strings.TrimSpace(string(b))
	if len(s) < 2 {
		return "", false
	}
	if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1], true
	}
	return s, true
}
