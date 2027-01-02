package parser_test

import (
	"strings"
	"testing"

	pg_query "github.com/sqlc-dev/oliphant"
)

// TestDoublePrecisionFuncArg covers DOUBLE PRECISION as the type of an unnamed
// func_arg, where DOUBLE alone could be the param_name
// (sqlc-dev/oliphant#16).
func TestDoublePrecisionFuncArg(t *testing.T) {
	for _, tmpl := range []string{
		"REVOKE ALL ON FUNCTION f(text, $) FROM PUBLIC",
		"GRANT EXECUTE ON FUNCTION f($, $[]) TO a",
		"DROP FUNCTION f($ ARRAY), f(IN $), f(SETOF $)",
		"DROP FUNCTION f(a $), f(double $), f(double IN $)",
		"DROP AGGREGATE f($ ORDER BY $)",
		"ALTER FUNCTION f($) OWNER TO a",
		"COMMENT ON FUNCTION f($) IS 'x'",
		"CREATE FUNCTION f($ DEFAULT 1, OUT $) LANGUAGE sql AS 'x'",
		"CREATE AGGREGATE f($) (sfunc = g, stype = $)",
	} {
		// Same length, so that locations are compared too.
		input := strings.ReplaceAll(tmpl, "$", "double  precision")
		want, err := pg_query.ParseToJSON(strings.ReplaceAll(tmpl, "$", "pg_catalog.float8"))
		if err != nil {
			t.Fatalf("%s: %v", tmpl, err)
		}
		got, err := pg_query.ParseToJSON(input)
		if err != nil {
			t.Errorf("%s: %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("%s\ngot:  %s\nwant: %s", input, got, want)
		}
	}
}
