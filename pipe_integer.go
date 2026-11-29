package eql

import (
	"math"
	"math/big"
	"strconv"
)

// Pipe integer folding mirrors Elastic QL's parseIntegral and Arithmetics.
// Width is retained after every operation: signed overflow does not promote an
// int to a long. Unsigned arithmetic uses a checked unsigned 64-bit range.
// Decimal/floating values cannot become integer-typed by later arithmetic.
// Reference: elastic/elasticsearch 4c2ca9ea6e3ed7d649327d94297960dd3d60b594,
// QL util/StringUtils.java and predicate/operator/arithmetic/Arithmetics.java.
type pipeInteger struct {
	value big.Int
	kind  pipeIntegerKind
}
type pipeIntegerKind uint8

const (
	pipeInt32 pipeIntegerKind = iota
	pipeInt64
	pipeUint64
)

// foldPipeInteger visits the existing AST without rewriting it. Iterative
// postorder also handles long left-associative chains without Go recursion.
// Every accepted operand is at most 64 bits; multiplication's temporary result
// is at most 128 bits, so math/big never grows with the authored digit count.
func foldPipeInteger(expression Expr, budget *parseBudget) (pipeInteger, bool) {
	type frame struct {
		expression Expr
		ready      bool
	}
	stack := []frame{{expression: expression}}
	var values []pipeInteger
	fail := func() (pipeInteger, bool) { return pipeInteger{}, false }
	for len(stack) > 0 {
		budget.check(1)
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !current.ready {
			switch e := current.expression.(type) {
			case *Literal:
				n, ok := pipeIntegerLiteral(e, budget)
				if !ok {
					return fail()
				}
				values = append(values, n)
			case *Paren:
				stack = append(stack, frame{expression: e.X})
			case *Unary:
				if e.Op != "+" && e.Op != "-" {
					return fail()
				}
				stack = append(stack, frame{expression: e, ready: true}, frame{expression: e.X})
			case *Binary:
				switch e.Op {
				case "+", "-", "*", "/", "%":
				default:
					return fail()
				}
				stack = append(stack, frame{expression: e, ready: true}, frame{expression: e.R}, frame{expression: e.L})
			default:
				return fail()
			}
			continue
		}
		switch e := current.expression.(type) {
		case *Unary:
			if len(values) < 1 {
				return fail()
			}
			n := values[len(values)-1]
			if e.Op == "-" {
				var result big.Int
				result.Neg(&n.value)
				n.value = result
				if !pipeIntegerInRange(n) {
					return fail()
				}
			}
			values[len(values)-1] = n
		case *Binary:
			if len(values) < 2 {
				return fail()
			}
			left, right := values[len(values)-2], values[len(values)-1]
			values = values[:len(values)-2]
			n, ok := pipeIntegerArithmetic(e.Op, left, right)
			if !ok {
				return fail()
			}
			values = append(values, n)
		default:
			return fail()
		}
	}
	if len(values) != 1 {
		return fail()
	}
	return values[0], true
}

func pipeIntegerLiteral(literal *Literal, budget *parseBudget) (pipeInteger, bool) {
	if literal == nil || literal.Kind != LitNumber {
		return pipeInteger{}, false
	}
	budget.check(len(literal.Text) + 1)
	// Elastic's Numbers.MAX_NUMERIC_STRING_LENGTH is 1000. parseIntegral's
	// larger/out-of-range fallback is DOUBLE, which cannot be a pipe integer.
	if len(literal.Text) > 1000 {
		return pipeInteger{}, false
	}
	value, err := strconv.ParseUint(literal.Text, 10, 64)
	if err != nil {
		return pipeInteger{}, false
	}
	n := pipeInteger{kind: pipeInt32}
	n.value.SetUint64(value)
	if value > math.MaxInt64 {
		n.kind = pipeUint64
	} else if value > math.MaxInt32 {
		n.kind = pipeInt64
	}
	return n, true
}

func pipeIntegerInRange(n pipeInteger) bool {
	switch n.kind {
	case pipeUint64:
		return n.value.Sign() >= 0 && n.value.BitLen() <= 64
	case pipeInt64:
		return n.value.IsInt64()
	default:
		return n.value.IsInt64() && n.value.Int64() >= math.MinInt32 && n.value.Int64() <= math.MaxInt32
	}
}

func pipeIntegerArithmetic(operator string, left, right pipeInteger) (pipeInteger, bool) {
	result := pipeInteger{kind: max(left.kind, right.kind)}
	switch operator {
	case "+":
		result.value.Add(&left.value, &right.value)
	case "-":
		result.value.Sub(&left.value, &right.value)
	case "*":
		result.value.Mul(&left.value, &right.value)
	case "/", "%":
		if right.value.Sign() == 0 {
			return pipeInteger{}, false
		}
		if operator == "%" {
			result.value.Rem(&left.value, &right.value)
		} else {
			result.value.Quo(&left.value, &right.value)
			// Java's signed MIN / -1 wraps to MIN; unlike +/-/* it does not
			// use a checked arithmetic operation. Remainder is zero in that case.
			if result.kind != pipeUint64 && !pipeIntegerInRange(result) {
				if result.kind == pipeInt32 {
					result.value.SetInt64(math.MinInt32)
				} else {
					result.value.SetInt64(math.MinInt64)
				}
			}
		}
	default:
		return pipeInteger{}, false
	}
	return result, pipeIntegerInRange(result)
}

func validPipeInteger(expression Expr, budget *parseBudget) bool {
	n, ok := foldPipeInteger(expression, budget)
	return ok && n.value.Sign() >= 0 && n.value.IsInt64() && n.value.Int64() <= math.MaxInt32
}
