package parser_test

import (
	"errors"
	"strings"
	"testing"

	pg_query "github.com/sqlc-dev/oliphant"
	"github.com/sqlc-dev/oliphant/parser"
)

// TestOperatorAsIdentifier covers OPERATOR as an unreserved_keyword
// (sqlc-dev/sqlc#4804).
func TestOperatorAsIdentifier(t *testing.T) {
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
		checkName(t, "operator", tmpl)
	}
}

// TestKeywordAsIdentifier covers other keywords that can be names in places
// where they can also be syntax, one statement or so for each place.
// cmd/difftest -keywords checks them exhaustively.
func TestKeywordAsIdentifier(t *testing.T) {
	for word, tmpls := range map[string][]string{
		// target_el: a_expr BareColLabel
		"and":     {"SELECT a $ FROM t"},
		"at":      {"SELECT a $, b FROM t"},
		"between": {"SELECT a $ FROM t", "SELECT f(a) OVER (ORDER BY a ROWS $ % 2 PRECEDING)"},
		"collate": {"SELECT a $ FROM t"},
		"ilike":   {"SELECT a $ FROM t"},
		"in":      {"SELECT a $ FROM t"},
		"is":      {"SELECT a = b $ FROM t"},
		"like":    {"SELECT a + b $ FROM t"},
		"or":      {"SELECT a $ FROM t"},
		"similar": {"SELECT a $ FROM t"},

		"values": {
			"SELECT ($), f($) FROM $",
			"SELECT a IN ($, 1), a = ANY ($) FROM t",
			"INSERT INTO t ($, a) VALUES (1, 2)",
			"UPDATE t SET (a, b) = ($, 1)",
		},
		"by":     {"SELECT * FROM XMLTABLE('/r' PASSING $ COLUMNS a text)"},
		"nested": {"SELECT * FROM JSON_TABLE(a, '$.a' COLUMNS ($ int))"},
		"if": {
			"CREATE TABLE $ (a int)",
			"DROP TABLE $",
			"ALTER TABLE $ ADD COLUMN $ int",
		},
		"exclude": {
			"CREATE TABLE t ($ int)",
			"CREATE TABLE t OF u ($ WITH OPTIONS NOT NULL)",
			"ALTER TABLE t ADD $ int",
		},
		"temp":      {"SELECT a INTO $ FROM t"},
		"recursive": {"WITH $ AS (SELECT 1) SELECT * FROM $"},
		"savepoint": {"RELEASE $", "ROLLBACK TO $"},
		"mapping":   {"ALTER USER $ SET a = 1", "DROP USER $"},
		"alter":     {"GRANT $ TO a"},
		"schema":    {"GRANT SELECT ON $ TO a", "ALTER FUNCTION f(int) SET $ = 1"},
		"class":     {"DROP OPERATOR $.+ (int, int)"},
		"domain":    {"COMMENT ON CONSTRAINT a ON $ IS 'x'"},
		"tables":    {"CREATE PUBLICATION p FOR TABLE t, $"},
		"owner":     {"ALTER DATABASE d $ 1"},
		"add":       {"ALTER SERVER s OPTIONS ($ 'x')"},
		"tablespace": {
			"ALTER DATABASE d SET $ = 1",
			"ALTER TABLE t ADD UNIQUE USING INDEX $",
		},
	} {
		for _, tmpl := range tmpls {
			// $.a is a jsonpath string here, not the name.
			checkName(t, word, strings.ReplaceAll(tmpl, "'$.", "'\x01."))
		}
	}
}

// checkName fills the template's $ with a keyword and requires the tree of the
// same statement with an ordinary identifier. $1 stays a parameter.
func checkName(t *testing.T, word, tmpl string) {
	t.Helper()
	fill := func(name string) string {
		s := strings.ReplaceAll(tmpl, "$1", "\x00")
		s = strings.ReplaceAll(s, "$", name)
		return strings.NewReplacer("\x00", "$1", "\x01", "$").Replace(s)
	}
	// Same length, so that locations are compared too.
	ident := word[:len(word)-1] + "_"
	want, err := pg_query.ParseToJSON(fill(ident))
	if err != nil {
		t.Fatalf("%s: %v", fill(ident), err)
	}
	input := fill(word)
	got, err := pg_query.ParseToJSON(input)
	if err != nil {
		t.Errorf("%s: %v", input, err)
		return
	}
	if want = strings.ReplaceAll(want, `"`+ident+`"`, `"`+word+`"`); got != want {
		t.Errorf("%s\ngot:  %s\nwant: %s", input, got, want)
	}
}

// TestKeywordSyntaxErrors pins where a keyword is still only syntax. Bison
// often shifts it first, so that the error is at the token after it. The
// positions are libpg_query's.
func TestKeywordSyntaxErrors(t *testing.T) {
	for _, tt := range []struct {
		input string
		pos   int
	}{
		// OPERATOR '(' any_operator ')'
		{"SELECT operator(1)", 17},
		{"SELECT operator()", 17},
		{"SELECT a operator (1) FROM t", 20},
		{"SELECT (a operator) FROM t", 19},
		{"SELECT * FROM t WHERE a operator b", 34},
		// OPERATOR binds tighter than these, so it cannot end the a_expr.
		{"SELECT a = b operator FROM t", 23},
		{"SELECT NOT a operator FROM t", 23},

		{"SELECT a LIKE b like FROM t", 17},
		{"SELECT f(a) OVER (ORDER BY a RANGE BETWEEN like PRECEDING)", 44},
		{"SELECT unique FROM t", 15},
		{"SELECT * FROM left", 19},
		{"SELECT JSON_OBJECT(default VALUE 1)", 28},
		{"CREATE STATISTICS s ON left, a FROM t", 28},
		{"CREATE VIEW v AS SELECT a with, b FROM t", 31},
		{"INSERT INTO t SELECT on + 1", 25},
		{"GRANT all TO a", 11},
		{"DROP OPERATOR + (none, none)", 24},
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
