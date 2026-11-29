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
	if !stringsFit(singleEventBodyFields(r)) {
		return false
	}
	termFieldsFit := func(step *SequenceStepInfo) bool {
		if step == nil || step.Subquery == nil {
			return true
		}
		// Shape validation reads only these condition context flags, not their
		// operands or strings. Charge the container before any validation scan.
		if !chargeItems(len(step.Subquery.Conditions)) {
			return false
		}
		return stringsFit(correlationEventFields(step))
	}
	if r.Sequence != nil {
		if !chargeItems(len(r.Sequence.Steps)) {
			return false
		}
		for i := range r.Sequence.Steps {
			if !termFieldsFit(&r.Sequence.Steps[i]) {
				return false
			}
		}
		if r.Sequence.Until != nil && (!chargeItems(1) || !termFieldsFit(r.Sequence.Until)) {
			return false
		}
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

// A term Subquery is extracted from its event filter alone. Its Fields inventory
// therefore excludes the surrounding BY clauses and downstream pipes, and also
// covers predicates deliberately represented without flat Conditions. Do not
// recurse into arbitrary caller graphs or treat a nested correlation/pipe query
// as this event-filter inventory.
func correlationEventFields(step *SequenceStepInfo) []string {
	if step == nil || step.Subquery == nil {
		return nil
	}
	sub := step.Subquery
	if sub.Sequence != nil || len(sub.Pipes) != 0 || len(sub.JoinKeys) != 0 || len(sub.Errors) != 0 {
		return nil
	}
	for _, condition := range sub.Conditions {
		if condition.PipeStage != 0 || condition.SequenceStep != 0 || condition.FromUntil || condition.FromMissing {
			return nil
		}
	}
	return sub.Fields
}

// The caller preflights all inspected inventories with fieldUsageWithinBudget.
// Visit shallow term metadata only; expression, operand and subquery graphs may
// be caller-owned, cyclic or shared and are not needed to determine these roles.
func visitCorrelationFieldScopes(r *ParseResult, field string, visit func(int, bool)) {
	if r.Sequence == nil {
		return
	}
	for i := range r.Sequence.Steps {
		if contains(correlationEventFields(&r.Sequence.Steps[i]), field) {
			visit(i, false)
		}
	}
	if contains(correlationEventFields(r.Sequence.Until), field) {
		visit(0, true)
	}
}

// BodyFields is captured before pipes run, unlike the global Fields inventory.
// It is additive metadata: absence on older results establishes no body roles.
// A correlation or contradictory event context cannot supply a single body.
// The caller has charged Conditions before this shallow shape validation.
func singleEventBodyFields(r *ParseResult) []string {
	if len(r.BodyFields) == 0 || r.Sequence != nil || len(r.JoinKeys) != 0 || len(r.Errors) != 0 {
		return nil
	}
	for _, c := range r.Conditions {
		if c.SequenceStep != 0 || c.FromUntil || c.FromMissing || c.PipeStage < 0 || c.PipeStage > len(r.Pipes) {
			return nil
		}
	}
	return r.BodyFields
}
