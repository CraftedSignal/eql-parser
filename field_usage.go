package eql

// Preflight every container and string inspected by ClassifyFieldUsage before
// producing any positive roles. This also bounds manually assembled metadata;
// unrelated operand/expression graphs are deliberately not traversed.
func fieldUsageWithinBudget(r *ParseResult, field string) bool {
	items, text := 4096, 128<<10
	chargeItems := func(n int) bool {
		if n > items {
			return false
		}
		items -= n
		return true
	}
	chargeString := func(s string) bool {
		if len(s) > text {
			return false
		}
		text -= len(s)
		return true
	}
	stringsFit := func(values []string) bool {
		if !chargeItems(len(values)) {
			return false
		}
		for _, value := range values {
			if !chargeString(value) {
				return false
			}
		}
		return true
	}
	if !chargeString(field) || !chargeItems(len(r.Conditions)) || !stringsFit(r.JoinKeys) || !chargeItems(len(r.Pipes)) || !chargeItems(len(r.pipeFields)) {
		return false
	}
	for _, c := range r.Conditions {
		if !chargeString(c.Field) || !stringsFit(c.CoFields) {
			return false
		}
		if c.ValueIsField && !chargeString(c.Value) {
			return false
		}
	}
	for _, p := range r.Pipes {
		if !chargeString(p.Name) || !stringsFit(p.Args) {
			return false
		}
	}
	for _, p := range r.pipeFields {
		if !chargeString(p.name) || !stringsFit(p.args) || !stringsFit(p.fields) {
			return false
		}
	}
	return true
}
