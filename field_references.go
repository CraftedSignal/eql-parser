package eql

// arrayVariableName recognizes only the reference dialect's exact binding
// signatures. Unknown functions and malformed declarations retain the existing
// syntactic field interpretation; they never install an invented local scope.
func arrayVariableName(c *Call, budget *parseBudget) (string, bool) {
	budget.check(1)
	if c == nil || c.Insensitive || c.Name != "arraySearch" && c.Name != "arrayCount" || len(c.Args) != 3 {
		return "", false
	}
	f, ok := c.Args[1].(*Field)
	if !ok || f == nil || f.Optional || len(f.Path) != 1 || f.Path[0].IsIndex || f.Path[0].Name == "" {
		return "", false
	}
	budget.check(len(f.Path[0].Name))
	return f.Path[0].Name, true
}

// visitFreeEventFields preserves source order and innermost wrapping function.
// Array collection expressions use the outer scope; only their predicate body
// sees the declaration. Match AST base segments, never flattened dotted names.
// primary retains the legacy exclusion of membership RHS and lineage children.
func visitFreeEventFields(e Expr, budget *parseBudget, primary bool, visit func(*Field, string) bool) {
	type frame struct {
		expr              Expr
		function, binding string
		action            int
	}
	stack := []frame{{expr: e}}
	active := make(map[Expr]bool)
	bound := make(map[string]int)
	nodes := 0
	push := func(f frame) {
		budget.check(1)
		if len(stack) >= 2*MaxParseNodes {
			budget.fail("field traversal frames")
		}
		stack = append(stack, f)
	}
	for len(stack) > 0 {
		budget.check(1)
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch f.action {
		case 1:
			delete(active, f.expr)
			continue
		case 2:
			bound[f.binding]++
			continue
		case 3:
			bound[f.binding]--
			continue
		}
		if f.expr == nil {
			continue
		}
		nodes++
		if nodes > MaxParseNodes {
			budget.fail("field traversal nodes")
		}
		if active[f.expr] {
			budget.fail("cyclic field expression")
		}
		active[f.expr] = true
		push(frame{expr: f.expr, action: 1})
		child := func(e Expr) { push(frame{expr: e, function: f.function}) }
		switch v := f.expr.(type) {
		case *Field:
			if v == nil {
				budget.fail("nil field expression")
			}
			if len(v.Path) > 0 && !v.Path[0].IsIndex {
				budget.check(len(v.Path[0].Name))
				if bound[v.Path[0].Name] > 0 {
					continue
				}
			}
			if !visit(v, f.function) {
				return
			}
		case *Paren:
			if v == nil {
				budget.fail("nil field expression")
			}
			child(v.X)
		case *Unary:
			if v == nil {
				budget.fail("nil field expression")
			}
			child(v.X)
		case *Not:
			if v == nil {
				budget.fail("nil field expression")
			}
			child(v.X)
		case *Binary:
			if v == nil {
				budget.fail("nil field expression")
			}
			child(v.R)
			child(v.L)
		case *Call:
			if v == nil {
				budget.fail("nil field expression")
			}
			budget.check(len(v.Name))
			function := canonicalFunction(v.Name)
			if name, ok := arrayVariableName(v, budget); ok {
				push(frame{binding: name, action: 3})
				push(frame{expr: v.Args[2], function: function})
				push(frame{binding: name, action: 2})
				push(frame{expr: v.Args[0], function: function})
			} else {
				for i := len(v.Args) - 1; i >= 0; i-- {
					push(frame{expr: v.Args[i], function: function})
				}
			}
		case *InExpr:
			if v == nil {
				budget.fail("nil field expression")
			}
			if !primary {
				for i := len(v.List) - 1; i >= 0; i-- {
					child(v.List[i])
				}
			}
			child(v.X)
		case *PatternExpr:
			if v == nil {
				budget.fail("nil field expression")
			}
			if !primary {
				for i := len(v.Patterns) - 1; i >= 0; i-- {
					child(v.Patterns[i])
				}
			}
			child(v.X)
		case *Lineage:
			if v == nil {
				budget.fail("nil field expression")
			}
			if !primary && v.Sub != nil {
				child(v.Sub.Where)
			}
		}
	}
}
