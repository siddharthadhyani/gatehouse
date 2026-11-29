package metrics

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
)

// WritePrometheus renders every family in the Prometheus text exposition
// format, version 0.0.4.
//
// Output is sorted by family name and then by label set. Two scrapes of an
// unchanged registry therefore produce byte-identical bodies, which makes
// config a diff instead of a diff of random map order.
func (r *Registry) WritePrometheus(w io.Writer) error {
	r.mu.RLock()
	families := make([]*family, 0, len(r.families))
	for _, f := range r.families {
		families = append(families, f)
	}
	r.mu.RUnlock()

	sort.Slice(families, func(i, j int) bool { return families[i].name < families[j].name })

	var b strings.Builder
	for _, f := range families {
		if err := writeFamily(&b, f); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeFamily(b *strings.Builder, f *family) error {
	f.mu.RLock()
	seriesByKey := make(map[string]*series, len(f.series))
	keys := make([]string, 0, len(f.series))
	for k, s := range f.series {
		seriesByKey[k] = s
		keys = append(keys, k)
	}
	f.mu.RUnlock()

	// A family with no observations yet is omitted entirely: emitting a TYPE
	// line with no samples is valid but makes empty-state graphs noisier than
	// they need to be.
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)

	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n", f.name, escapeHelp(f.help), f.name, f.kind)

	for _, k := range keys {
		s := seriesByKey[k]
		switch f.kind {
		case kindCounter, kindGauge:
			fmt.Fprintf(b, "%s%s %s\n", f.name, renderLabels(f.labelNames, s.labelValues, "", ""),
				strconv.FormatFloat(math.Float64frombits(s.value.Load()), 'g', -1, 64))
		case kindHistogram:
			var cumulative uint64
			for i, bound := range f.buckets {
				cumulative += s.buckets[i].Load()
				fmt.Fprintf(b, "%s_bucket%s %d\n", f.name,
					renderLabels(f.labelNames, s.labelValues, "le", strconv.FormatFloat(bound, 'g', -1, 64)),
					cumulative)
			}
			// +Inf bucket is mandatory: it must equal _count.
			cumulative += s.buckets[len(f.buckets)].Load()
			fmt.Fprintf(b, "%s_bucket%s %d\n", f.name,
				renderLabels(f.labelNames, s.labelValues, "le", "+Inf"), cumulative)
			fmt.Fprintf(b, "%s_sum%s %s\n", f.name, renderLabels(f.labelNames, s.labelValues, "", ""),
				strconv.FormatFloat(math.Float64frombits(s.sum.Load()), 'g', -1, 64))
			fmt.Fprintf(b, "%s_count%s %d\n", f.name, renderLabels(f.labelNames, s.labelValues, "", ""),
				s.count.Load())
		}
	}
	return nil
}

// renderLabels builds `{a="b",le="0.005"}` or "" when there is nothing to
// render. extraKey/extraVal append one more pair, used for histogram buckets.
func renderLabels(names, values []string, extraKey, extraVal string) string {
	if len(names) == 0 && extraKey == "" {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(names[i])
		b.WriteString(`="`)
		b.WriteString(escapeLabelValue(values[i]))
		b.WriteByte('"')
	}
	if extraKey != "" {
		if len(names) > 0 {
			b.WriteByte(',')
		}
		b.WriteString(extraKey)
		b.WriteString(`="`)
		b.WriteString(escapeLabelValue(extraVal))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// escapeLabelValue implements the exposition format escaping rules: a literal
// backslash, double quote or newline would otherwise break the scrape.
func escapeLabelValue(v string) string {
	if !strings.ContainsAny(v, "\\\"\n") {
		return v
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return r.Replace(v)
}

func escapeHelp(v string) string {
	r := strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	return r.Replace(v)
}
