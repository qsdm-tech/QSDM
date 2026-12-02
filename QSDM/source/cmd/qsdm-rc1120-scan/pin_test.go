package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Source-level pins: the scan applies the consensus settings cmd/qsdm main()
// applies (through hl1ReplayConsensusSettings, which cmd/qsdm's own tests pin
// against main()), and its boot-path task replay skips exactly what cmd/qsdm's
// replayTaskStateFromBlocksCounted skips. A change on either side fails here.

type srcFile struct {
	fset  *token.FileSet
	funcs map[string]*ast.FuncDecl
}

func parseFuncs(t *testing.T, paths ...string) *srcFile {
	t.Helper()
	s := &srcFile{fset: token.NewFileSet(), funcs: map[string]*ast.FuncDecl{}}
	for _, p := range paths {
		f, err := parser.ParseFile(s.fset, p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil {
				s.funcs[fd.Name.Name] = fd
			}
		}
	}
	return s
}

func (s *srcFile) fn(t *testing.T, name string) *ast.FuncDecl {
	t.Helper()
	fd, ok := s.funcs[name]
	if !ok {
		t.Fatalf("func %s not found", name)
	}
	return fd
}

func (s *srcFile) print(n ast.Node) string {
	var buf bytes.Buffer
	_ = printer.Fprint(&buf, s.fset, n)
	return buf.String()
}

func callName(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		if x, ok := f.X.(*ast.Ident); ok {
			return x.Name + "." + f.Sel.Name
		}
	}
	return ""
}

// calls returns the printed calls in node whose name matches re, in source order.
func (s *srcFile) calls(node ast.Node, re *regexp.Regexp) []string {
	var out []string
	ast.Inspect(node, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && re.MatchString(callName(c)) {
			out = append(out, s.print(c))
		}
		return true
	})
	return out
}

func qsdmSource(name string) string { return filepath.Join("..", "qsdm", name) }

func TestApplyConsensusMatchesQSDM(t *testing.T) {
	q := parseFuncs(t, qsdmSource("hl1_replay.go"), qsdmSource("pulse_wiring.go"), qsdmSource("network_rewards_wiring.go"))
	s := parseFuncs(t, "consensus.go")
	re := regexp.MustCompile(`^(chain|mining|enrollment)\.Set|^applyPulseParams$|^networkRewardsConfig$|^envcompat\.Truthy$`)
	want := q.calls(q.fn(t, "hl1ReplayConsensusSettings"), re)
	got := s.calls(s.fn(t, "applyConsensus"), re)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the scan applies\n  %s\ncmd/qsdm applies\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if len(want) < 15 {
		t.Fatalf("only %d settings found in hl1ReplayConsensusSettings", len(want))
	}
	// The helpers are cmd/qsdm's, body for body.
	for _, name := range []string{"applyPulseParams", "networkRewardsConfig", "chainNetworkRewards"} {
		if a, b := s.print(s.fn(t, name).Body), q.print(q.fn(t, name).Body); a != b {
			t.Errorf("%s differs from cmd/qsdm's:\n%s\n---\n%s", name, a, b)
		}
	}
}

func TestTaskReplayMatchesQSDM(t *testing.T) {
	q := parseFuncs(t, qsdmSource("main.go"))
	s := parseFuncs(t, "tasks.go")
	errs := func(src *srcFile, fd *ast.FuncDecl) []string {
		var out []string
		ast.Inspect(fd, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && callName(c) == "errors.Is" && len(c.Args) == 2 {
				out = append(out, src.print(c.Args[1]))
			}
			return true
		})
		sort.Strings(out)
		return out
	}
	want := errs(q, q.fn(t, "replayTaskStateFromBlocksCounted"))
	got := errs(s, s.fn(t, "skipClass"))
	if strings.Join(got, ",") != strings.Join(want, ",") || len(want) != 3 {
		t.Fatalf("the scan skips %v, cmd/qsdm skips %v", got, want)
	}
	// Both replay each action with ApplyHistoricalTx at its block's height.
	for _, fn := range []string{"replayTaskStateFromBlocksCounted", "replayRecoveryCapsuleStateFromBlocks"} {
		if body := q.print(q.fn(t, fn)); !strings.Contains(body, ".ApplyHistoricalTx(tx, blk.Height)") {
			t.Fatalf("cmd/qsdm %s no longer replays with ApplyHistoricalTx(tx, blk.Height)", fn)
		}
	}
	add := s.print(s.funcs["skipClass"]) + parseMethods(t, "tasks.go", "add")
	for _, call := range []string{"t.store.ApplyHistoricalTx(tx, h)", "t.rec.ApplyHistoricalTx(tx, h)"} {
		if !strings.Contains(add, call) {
			t.Fatalf("the scan's replay does not call %s", call)
		}
	}
}

// parseMethods returns the printed methods named name in file.
func parseMethods(t *testing.T, file, name string) string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv != nil && fd.Name.Name == name {
			_ = printer.Fprint(&buf, fset, fd)
		}
	}
	return buf.String()
}
