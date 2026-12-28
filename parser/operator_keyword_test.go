package parser_test

import (
	"errors"
	"strings"
	"testing"

	pg_query "github.com/sqlc-dev/oliphant"
	"github.com/sqlc-dev/oliphant/parser"
)

// TestOperatorAsIdentifier covers OPERATOR as an unreserved_keyword
// (sqlc-dev/sqlc#4804). Each statement must parse to the tree of the same
// statement spelled with an ordinary identifier of the same length, so
// locations are compared too.
func TestOperatorAsIdentifier(t *testing.T) {
	const ident = "operatox"
	for _, tmpl := range []string{
		"SELECT $ FROM t",
		"SELECT a, $ AS b, $ c FROM t",
		"SELECT $.a, $.*, $[1] FROM t $",
		"SELECT f($), ($), ARRAY[$], ROW($, 1), CASE $ WHEN $ THEN $ END",
		"SELECT f($ := 1, $ => 2)",
		"SELECT position($ IN a)",
		"SELECT $ 'x'",
		"SELECT * FROM t WHERE $ = 1 AND NOT $ OR a = $",
		"SELECT * FROM t WHERE $ OPERATOR(pg_catalog.=) $",
		"SELECT OPERATOR(pg_catalog.-) $ FROM t",
		"SELECT * FROM t GROUP BY $ HAVING $ > 1 ORDER BY $ DESC LIMIT $",
		"SELECT a BETWEEN $ AND $ FROM t",
		"INSERT INTO t ($) VALUES ($) RETURNING $",
		"UPDATE t SET $ = $ + 1 WHERE $ IS NULL RETURNING a, $",
		"DELETE FROM t WHERE $::text = $1 RETURNING $",
		"CREATE TABLE t ($ text, a int DEFAULT $, b int DEFAULT 1 + $, CHECK ($ > 1))",
		"CREATE TABLE t (a int, EXCLUDE ($ WITH $.=))",
		"CREATE TABLE t (a int) WITH (x = $)",
		"ALTER OPERATOR + (int, int) SET (restrict = $)",

		// target_el: a_expr BareColLabel
		"SELECT a $, b $ FROM t",
		"SELECT $ $",
		"SELECT a + b $, a || b $, - a $, f(a) $, a IS NULL $ FROM t",
		"SELECT (SELECT a $) $",
		"SELECT a OPERATOR(pg_catalog.+) b $ FROM t",
	} {
		// $1 stays a parameter; every other $ is the identifier.
		fill := func(word string) string {
			s := strings.ReplaceAll(tmpl, "$1", "\x00")
			return strings.ReplaceAll(strings.ReplaceAll(s, "$", word), "\x00", "$1")
		}
		want, err := pg_query.ParseToJSON(fill(ident))
		if err != nil {
			t.Fatalf("%s: %v", fill(ident), err)
		}
		input := fill("operator")
		got, err := pg_query.ParseToJSON(input)
		if err != nil {
			t.Errorf("%s: %v", input, err)
			continue
		}
		if want = strings.ReplaceAll(want, ident, "operator"); got != want {
			t.Errorf("%s\ngot:  %s\nwant: %s", input, got, want)
		}
	}
}

// TestOperatorSyntaxErrors pins where OPERATOR is still only the start of
// OPERATOR '(' any_operator ')'. Bison shifts the keyword first, so the error
// is at the token after it. The positions are libpg_query's.
func TestOperatorSyntaxErrors(t *testing.T) {
	for _, tt := range []struct {
		input string
		pos   int
	}{
		{"SELECT operator(1)", 17},
		{"SELECT operator()", 17},
		{"SELECT a operator (1) FROM t", 20},
		{"SELECT (a operator) FROM t", 19},
		{"SELECT * FROM t WHERE a operator b", 34},
		// OPERATOR binds tighter than these, so it cannot end the a_expr.
		{"SELECT a = b operator FROM t", 23},
		{"SELECT NOT a operator FROM t", 23},
	} {
		_, err := pg_query.Parse(tt.input)
		var perr *parser.Error
		if !errors.As(err, &perr) {
			t.Errorf("%s: got error %v, want a syntax error", tt.input, err)
			continue
		}
		if perr.Cursorpos != tt.pos {
			t.Errorf("%s: error at %d, want %d", tt.input, perr.Cursorpos, tt.pos)
		}
	}
}
