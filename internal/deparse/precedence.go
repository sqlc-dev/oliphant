// Ported from postgres_deparse.c (libpg_query 18.1.0): the operator
// precedence helpers added by "Deparser: Rework when parentheses are added
// based on operator precendence" (libpg_query #371).
package deparse

import "github.com/sqlc-dev/oliphant/ast"

// exprPrec is DeparseExprPrec: precedence of "a_expr" rules, lowest to
// highest (mirrors %left/%right/%nonassoc in gram.y).
type exprPrec int

const (
	precOr         exprPrec = iota /* OR */
	precAnd                        /* AND */
	precNot                        /* NOT (right-associative) */
	precIs                         /* IS, ISNULL, NOTNULL (non-associative) */
	precComparison                 /* < > = <= >= <> (non-associative) */
	precBetween                    /* BETWEEN IN LIKE ILIKE SIMILAR NOT_LA (non-associative) */
	precOp                         /* Op OPERATOR, i.e. all other operators */
	precAdd                        /* + - */
	precMul                        /* * / % */
	precExp                        /* ^ */
	precAt                         /* AT TIME ZONE, AT LOCAL */
	precCollate                    /* COLLATE */
	precUminus                     /* unary + - (right-associative) */
	precAtom                       /* c_expr, typecasts, and anything else that can't be split apart */
)

// getOperatorPrecedence: precedence of the binary operator tokens handled by
// "qual_Op" and its special cases in gram.y.
func getOperatorPrecedence(op []*ast.Node) exprPrec {
	// OPERATOR(schema.op) always has the precedence of Op
	if len(op) != 1 {
		return precOp
	}

	switch strVal(op[0]) {
	case "+", "-":
		return precAdd
	case "*", "/", "%":
		return precMul
	case "^":
		return precExp
	case "<", ">", "=", "<=", ">=", "<>", "!=":
		return precComparison
	}
	return precOp
}

// getSubqueryOperatorPrecedence: precedence of the operator token in
// "a_expr subquery_Op sub_type ..." (i.e. "x = ANY (...)").
func getSubqueryOperatorPrecedence(op []*ast.Node) exprPrec {
	if len(op) == 1 {
		switch strVal(op[0]) {
		// These get output as [NOT] LIKE / [NOT] ILIKE by deparseSubqueryOp
		case "~~", "!~~", "~~*", "!~~*":
			return precBetween
		}
	}
	return getOperatorPrecedence(op)
}

func isSqlSyntaxFuncCall(func_call *ast.FuncCall, name string) bool {
	return func_call.Funcformat == ast.CoercionForm_COERCE_SQL_SYNTAX &&
		len(func_call.Funcname) == 2 &&
		strVal(func_call.Funcname[0]) == "pg_catalog" &&
		strVal(func_call.Funcname[1]) == name
}

func minPrec(a, b exprPrec) exprPrec {
	if a < b {
		return a
	}
	return b
}

// getExprPrecedence: precedence of the gram.y rule that a node gets deparsed
// as (see exprPrec).
func getExprPrecedence(node *ast.Node) exprPrec {
	if node == nil || node.Node == nil {
		return precAtom
	}

	switch n := node.Node.(type) {
	case *ast.Node_AExpr:
		a_expr := n.AExpr
		switch a_expr.Kind {
		case ast.A_Expr_Kind_AEXPR_OP:
			// Prefix operators: unary + and - have UMINUS precedence, all others that of Op
			if a_expr.Lexpr == nil {
				if getOperatorPrecedence(a_expr.Name) == precAdd {
					return precUminus
				}
				return precOp
			}
			return getOperatorPrecedence(a_expr.Name)
		case ast.A_Expr_Kind_AEXPR_OP_ANY, ast.A_Expr_Kind_AEXPR_OP_ALL:
			// The rule has Op precedence, but as a right operand the operator token may bind looser
			return minPrec(getSubqueryOperatorPrecedence(a_expr.Name), precOp)
		case ast.A_Expr_Kind_AEXPR_DISTINCT, ast.A_Expr_Kind_AEXPR_NOT_DISTINCT:
			return precIs
		case ast.A_Expr_Kind_AEXPR_NULLIF:
			return precAtom
		default: /* IN, LIKE, ILIKE, SIMILAR TO, BETWEEN */
			return precBetween
		}
	case *ast.Node_BoolExpr:
		switch n.BoolExpr.Boolop {
		case ast.BoolExprType_AND_EXPR:
			return precAnd
		case ast.BoolExprType_NOT_EXPR:
			return precNot
		default:
			return precOr
		}
	case *ast.Node_NullTest, *ast.Node_BooleanTest, *ast.Node_JsonIsPredicate:
		return precIs
	case *ast.Node_CollateClause:
		return precCollate
	case *ast.Node_XmlExpr:
		if n.XmlExpr.Op == ast.XmlExprOp_IS_DOCUMENT {
			return precIs
		}
		return precAtom
	case *ast.Node_SubLink:
		sub_link := n.SubLink
		if sub_link.SubLinkType == ast.SubLinkType_ANY_SUBLINK && len(sub_link.OperName) == 0 {
			return precBetween // IN (...)
		}
		if sub_link.SubLinkType == ast.SubLinkType_ANY_SUBLINK || sub_link.SubLinkType == ast.SubLinkType_ALL_SUBLINK {
			return minPrec(getSubqueryOperatorPrecedence(sub_link.OperName), precOp)
		}
		return precAtom
	case *ast.Node_FuncCall:
		func_call := n.FuncCall
		if isSqlSyntaxFuncCall(func_call, "timezone") &&
			len(func_call.Args) > 0 &&
			len(func_call.Args) <= 2 {
			return precAt
		}
		if isSqlSyntaxFuncCall(func_call, "is_normalized") {
			return precIs
		}
		return precAtom
	default:
		return precAtom
	}
}

// operandSide is DeparseOperandSide: which side of the operator an operand
// is on (prefix operators only have a right operand, postfix ones a left one).
type operandSide int

const (
	operandLeft operandSide = iota
	operandRight
)

// isSubqueryComparisonForm recognizes subquery comparison forms ("x = ANY
// (...)", "x < ALL (SELECT ...)", "x IN (...)"). As the left operand of an
// operator at the same precedence these never need parens (see
// needsParensForPrecedence); at any other precedence the normal rules apply,
// since dropping parens there can reassociate the expression or fail to
// parse: "d = x = ANY(c)" is rejected outright, and "d || x = ANY(c)"
// reparses with the comparison swallowing the concatenation.
func isSubqueryComparisonForm(node *ast.Node) bool {
	if a_expr := node.GetAExpr(); a_expr != nil {
		switch a_expr.Kind {
		case ast.A_Expr_Kind_AEXPR_OP_ANY, ast.A_Expr_Kind_AEXPR_OP_ALL, ast.A_Expr_Kind_AEXPR_IN:
			return true
		}
		return false
	}
	if sub_link := node.GetSubLink(); sub_link != nil {
		return sub_link.SubLinkType == ast.SubLinkType_ANY_SUBLINK || sub_link.SubLinkType == ast.SubLinkType_ALL_SUBLINK
	}
	return false
}

// needsParensForPrecedence checks whether a node needs parens as the left or
// right operand of an "a_expr" rule with the given precedence. At the same
// precedence, left-associative rules only need them on the right,
// non-associative rules on both sides.
func needsParensForPrecedence(node *ast.Node, parent_prec exprPrec, side operandSide) bool {
	prec := getExprPrecedence(node)

	if side == operandLeft && isSubqueryComparisonForm(node) && prec == parent_prec {
		return false
	}

	if prec != parent_prec {
		return prec < parent_prec
	}

	switch parent_prec {
	case precIs, precComparison, precBetween:
		return true
	case precNot, precUminus:
		// Right-associative prefix operators, e.g. "NOT NOT a"
		return false
	default:
		return side == operandRight
	}
}

// deparseExprOperand deparses an operand of an "a_expr" (or "b_expr") rule
// with the given precedence, adding parens if needed.
func deparseExprOperand(st *state, node *ast.Node, parent_prec exprPrec, side operandSide, ctx nodeContext) {
	need_parens := needsParensForPrecedence(node, parent_prec, side) ||
		(ctx == contextBExpr && needsParensAsBExpr(node))

	if need_parens {
		st.appendChar('(')
	}
	if need_parens {
		deparseExpr(st, node, contextAExpr)
	} else {
		deparseExpr(st, node, ctx)
	}
	if need_parens {
		st.appendChar(')')
	}
}

// needsParensAsBExpr reports whether a node needs parens in a "b_expr"
// position.
func needsParensAsBExpr(node *ast.Node) bool {
	if node == nil || node.Node == nil {
		return false
	}

	// These have their own "b_expr" rules (their operands get deparsed in a "b_expr" context as well)
	if a_expr := node.GetAExpr(); a_expr != nil {
		switch a_expr.Kind {
		case ast.A_Expr_Kind_AEXPR_OP,
			ast.A_Expr_Kind_AEXPR_DISTINCT,
			ast.A_Expr_Kind_AEXPR_NOT_DISTINCT,
			ast.A_Expr_Kind_AEXPR_NULLIF: /* function call syntax */
			return false
		default:
			return true
		}
	}
	if x := node.GetXmlExpr(); x != nil && x.Op == ast.XmlExprOp_IS_DOCUMENT {
		return false
	}

	// "row OVERLAPS row" can't be ambiguous (so it has no precedence), but is only handled by "a_expr"
	if fc := node.GetFuncCall(); fc != nil && isSqlSyntaxFuncCall(fc, "overlaps") && len(fc.Args) == 4 {
		return true
	}

	// Everything else that isn't a "c_expr" (e.g. NOT, IS NULL, COLLATE, AT TIME ZONE) is only handled by "a_expr"
	return getExprPrecedence(node) != precAtom
}

// needsParensAsCExpr checks whether a node needs parens in a "c_expr"
// context, i.e. anything that isn't deparsed as a "c_expr" (e.g. "a + b",
// "NOT a", "x = ANY (...)", "x AT TIME ZONE y" or "x IS DOCUMENT").
func needsParensAsCExpr(node *ast.Node) bool {
	return getExprPrecedence(node) != precAtom || needsParensAsBExpr(node)
}
