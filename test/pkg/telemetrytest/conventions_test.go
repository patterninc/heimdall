package telemetrytest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// knownGaps are methods that don't record latency or an outcome yet, in code someone else is
// actively developing. Each entry is package path (under internal/pkg) and variable.
var knownGaps = map[string]string{
	// pre-existing in the StarRocks plugin, which upstream is still developing: errors only
	`object/command/starrocks.telemetryCommandContextCreateJobContext`: `upstream WIP`,
	`object/command/starrocks.telemetryCollectResults`:                 `upstream WIP`,
}

// Every telemetry method records its latency and a success, not only its errors: a method that
// counts only errors shows a 100% error rate on any dashboard, and one without latency has no
// histogram. A method may record through a bound copy (`r := m.With(...)`).
func TestTelemetryMethodsRecordLatencyAndOutcome(t *testing.T) {

	root := filepath.Join(`..`, `..`, `..`, `internal`, `pkg`)

	methods := map[string]bool{} // "pkg.var" -> seen
	calls := map[string]map[string]bool{}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if strings.Contains(path, `grammar`) {
			return filepath.SkipDir
		}
		pkg, _ := filepath.Rel(root, path)
		files, err := parseDir(path)
		if err != nil {
			return err
		}
		for _, f := range files {
			for _, v := range methodVars(f) {
				methods[pkg+`.`+v] = true
			}
		}
		for _, f := range files {
			for v, kinds := range recorded(f) {
				key := pkg + `.` + v
				if calls[key] == nil {
					calls[key] = map[string]bool{}
				}
				for k := range kinds {
					calls[key][k] = true
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(methods) < 20 {
		t.Fatalf("found %d telemetry methods under %s, want the whole tree", len(methods), root)
	}

	var missing []string
	for m := range methods {
		var lacks []string
		for _, k := range []string{`Latency`, `Success`} {
			if !calls[m][k] {
				lacks = append(lacks, k)
			}
		}
		if len(lacks) == 0 {
			if _, ok := knownGaps[m]; ok {
				t.Errorf("%s records latency and success now: remove it from knownGaps", m)
			}
			continue
		}
		if _, ok := knownGaps[m]; ok {
			continue
		}
		missing = append(missing, m+` (no `+strings.Join(lacks, `, no `)+`)`)
	}
	slices.Sort(missing)
	for _, m := range missing {
		t.Errorf("%s", m)
	}

}

// parseDir parses the package's non-test Go files.
func parseDir(dir string) ([]*ast.File, error) {

	paths, err := filepath.Glob(filepath.Join(dir, `*.go`))
	if err != nil {
		return nil, err
	}

	var files []*ast.File
	fset := token.NewFileSet()
	for _, p := range paths {
		if strings.HasSuffix(p, `_test.go`) {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}

	return files, nil

}

// methodVars returns the variables f declares as telemetryPackage.Method(...).
func methodVars(f *ast.File) []string {

	var vars []string
	ast.Inspect(f, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, v := range spec.Values {
			if isCall(v, `telemetryPackage`, `Method`) {
				vars = append(vars, spec.Names[i].Name)
			}
		}
		return true
	})

	return vars

}

// recorded returns, per method variable, which recorders f calls on it: m.Latency(...),
// m.With(...).Success(...), or r.Error(...) after r := m.With(...).
func recorded(f *ast.File) map[string]map[string]bool {

	out := map[string]map[string]bool{}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		bound := map[string]string{} // local name -> method variable
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == len(as.Rhs) {
				for i, rhs := range as.Rhs {
					if v := withReceiver(rhs); v != `` {
						if id, ok := as.Lhs[i].(*ast.Ident); ok {
							bound[id.Name] = v
						}
					}
				}
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != `Latency` && sel.Sel.Name != `Success` && sel.Sel.Name != `Error`) {
				return true
			}
			v := withReceiver(sel.X)
			if id, ok := sel.X.(*ast.Ident); ok {
				v = id.Name
				if b, ok := bound[id.Name]; ok {
					v = b
				}
			}
			if v != `` {
				if out[v] == nil {
					out[v] = map[string]bool{}
				}
				out[v][sel.Sel.Name] = true
			}
			return true
		})
	}

	return out

}

// withReceiver returns m for an expression m.With(...), or "".
func withReceiver(e ast.Expr) string {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return ``
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != `With` {
		return ``
	}
	if id, ok := sel.X.(*ast.Ident); ok {
		return id.Name
	}
	return ``
}

// isCall reports whether e is the call x.name(...).
func isCall(e ast.Expr, x, name string) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == x
}
