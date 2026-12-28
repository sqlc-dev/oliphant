package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/sqlc-dev/oliphant/ast"
	"github.com/sqlc-dev/oliphant/internal/lexer"
	"github.com/sqlc-dev/oliphant/internal/testfile"
)

// nameSite is one place in a corpus statement where an identifier stands.
type nameSite struct {
	sql        string
	start, end int32
}

func (s nameSite) fill(word string) string {
	return s.sql[:s.start] + word + s.sql[s.end:]
}

// keywordSweep replaces identifiers in the corpus's statements with every
// keyword and compares each outcome with the oracle. The upstream suites
// rarely use a keyword as a name, so this finds the unreserved keywords that
// the parser takes for syntax. The statements are derived on every run, so
// none of them need to be checked in. It returns the number of mismatches and
// prints the first limit sites that have any.
func keywordSweep(files []string, oracleBin string, limit int) (int, error) {
	sites, err := nameSites(files)
	if err != nil {
		return 0, err
	}
	words := slices.Sorted(maps.Keys(lexer.Keywords))
	fmt.Fprintf(os.Stderr, "difftest: %d sites, %d statements\n", len(sites), len(sites)*len(words))

	if oracleBin == "" {
		if oracleBin, err = buildOracle(); err != nil {
			return 0, err
		}
	}

	// Sites are swept in parallel, each worker with an oracle of its own, and
	// reported in order.
	type result struct {
		mismatches int
		report     string
		err        error
	}
	results := make([]result, len(sites))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			oracle, err := startOracle(oracleBin)
			if err == nil {
				defer oracle.close()
			}
			for {
				i := int(next.Add(1)) - 1
				if i >= len(sites) {
					return
				}
				r := &results[i]
				if err != nil {
					r.err = err
					return
				}
				r.mismatches, r.report, r.err = sweepSite(oracle, sites[i], words)
				if r.err != nil {
					return
				}
			}
		}()
	}
	wg.Wait()

	mismatches, shown := 0, 0
	for _, r := range results {
		if r.err != nil {
			return mismatches, r.err
		}
		mismatches += r.mismatches
		if r.mismatches > 0 && shown < limit {
			fmt.Print(r.report)
			shown++
		}
	}
	return mismatches, nil
}

// sweepSite fills one site with every word. Keywords usually fail in groups,
// so the report has one statement for each kind of failure.
func sweepSite(oracle *oracleProc, site nameSite, words []string) (mismatches int, report string, err error) {
	sqls := make([]string, len(words))
	for i, word := range words {
		sqls[i] = site.fill(word)
	}
	wants, err := oracle.parse(sqls)
	if err != nil {
		return 0, "", err
	}
	type kind struct{ gotError, wantError bool }
	type failure struct {
		words          []string
		sql, got, want string
	}
	var failures []*failure
	byKind := map[kind]*failure{}
	for i, sql := range sqls {
		got, want := evaluate(sql), wants[i]
		if got == want {
			continue
		}
		mismatches++
		k := kind{testfile.IsError(got), testfile.IsError(want)}
		f := byKind[k]
		if f == nil {
			f = &failure{sql: sql, got: got, want: want}
			byKind[k] = f
			failures = append(failures, f)
		}
		f.words = append(f.words, words[i])
	}
	var b strings.Builder
	for _, f := range failures {
		fmt.Fprintf(&b, "=== %s\ninput:\n%s\ngot:\n%s\nwant:\n%s\n\n",
			strings.Join(f.words, " "), f.sql, f.got, f.want)
	}
	return mismatches, b.String(), nil
}

// nameSites collects one site for each distinct context an identifier has in
// the corpus: the statement's first token, the two tokens before it and the
// token after it. The shortest statement stands for its context.
func nameSites(files []string) ([]nameSite, error) {
	type context struct{ first, prev2, prev, next ast.Token }
	byContext := map[context]nameSite{}
	for _, path := range files {
		cases, err := testfile.Read(path)
		if err != nil {
			return nil, err
		}
		for _, c := range cases {
			toks := scan(c.Input)
			at := func(i int) ast.Token {
				if i < 0 || i >= len(toks) {
					return 0
				}
				return toks[i].Kind
			}
			for i, tok := range toks {
				if tok.Kind != ast.Token_IDENT {
					continue
				}
				key := context{at(0), at(i - 2), at(i - 1), at(i + 1)}
				old, ok := byContext[key]
				if !ok || len(c.Input) < len(old.sql) {
					byContext[key] = nameSite{c.Input, tok.Start, tok.End}
				}
			}
		}
	}
	return slices.SortedFunc(maps.Values(byContext), func(a, b nameSite) int {
		if c := strings.Compare(a.sql, b.sql); c != 0 {
			return c
		}
		return int(a.start - b.start)
	}), nil
}

// scan returns the tokens before the first scanner error.
func scan(sql string) []lexer.Token {
	var toks []lexer.Token
	s := lexer.New(sql)
	for {
		tok, err := s.Next()
		if err != nil || tok.Kind == 0 {
			return toks
		}
		toks = append(toks, tok)
	}
}

// oracleProc is a running instance of the pinned cgo oracle (oracle/ module).
type oracleProc struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	enc *json.Encoder
	dec *json.Decoder
}

// buildOracle builds the oracle module and returns the binary's path.
func buildOracle() (string, error) {
	bin := filepath.Join(os.TempDir(), "oliphant-oracle")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = "oracle"
	build.Env = append(os.Environ(), "CGO_ENABLED=1")
	build.Stdout = os.Stderr
	build.Stderr = os.Stderr
	fmt.Fprintln(os.Stderr, "difftest: building oracle (cgo, several minutes on a cold cache)...")
	if err := build.Run(); err != nil {
		return "", fmt.Errorf("build oracle: %w", err)
	}
	return bin, nil
}

func startOracle(bin string) (*oracleProc, error) {
	cmd := exec.Command(bin)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &oracleProc{cmd, in, json.NewEncoder(in), json.NewDecoder(bufio.NewReader(out))}, nil
}

func (o *oracleProc) close() {
	o.in.Close()
	o.cmd.Wait()
}

// parse returns the parse golden for each statement, in evaluate's format.
func (o *oracleProc) parse(sqls []string) ([]string, error) {
	// Write from another goroutine: with both pipes full, writing every
	// request before reading a response would deadlock.
	sent := make(chan error, 1)
	go func() {
		for _, sql := range sqls {
			if err := o.enc.Encode(map[string]string{"op": "parse_json", "sql": sql}); err != nil {
				sent <- err
				return
			}
		}
		sent <- nil
	}()
	out := make([]string, len(sqls))
	for i := range out {
		var res struct {
			Text  string                     `json:"text"`
			Error *testfile.ErrorExpectation `json:"error"`
		}
		if err := o.dec.Decode(&res); err != nil {
			return nil, fmt.Errorf("oracle response for %q: %w", sqls[i], err)
		}
		out[i] = res.Text
		if res.Error != nil {
			out[i] = testfile.RenderError(*res.Error)
		}
	}
	return out, <-sent
}
