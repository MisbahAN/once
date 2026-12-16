package ledger

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// stateWriters are the only functions allowed to write an action's state:
// the fenced transition, and inserting a new action as intended.
var stateWriters = map[string]bool{
	"internal/ledger/memory.go:Transition":   true,
	"internal/ledger/memory.go:EnsureAction": true,
	"internal/ledger/mongo.go:Transition":    true,
	"internal/ledger/mongo.go:EnsureAction":  true,
}

// TestOnlyTransitionWritesState scans every non-test Go file in the module for
// writes to action state outside stateWriters: assignments to a .State field,
// State keys in struct literals, and "state" keys in Mongo update documents.
func TestOnlyTransitionWritesState(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) && path != root {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		files++
		rel, _ := filepath.Rel(root, path)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			where := filepath.ToSlash(rel) + ":" + fn.Name.Name
			if stateWriters[where] {
				continue
			}
			for _, pos := range stateWrites(fn.Body) {
				t.Errorf("%s: %s writes action state; only ledger Transition may", fset.Position(pos), where)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 5 {
		t.Fatalf("scanned only %d files; is the module root right?", files)
	}
}

func stateWrites(body *ast.BlockStmt) []token.Pos {
	var found []token.Pos
	setVars := map[string]*ast.CompositeLit{} // name -> literal assigned to it, to follow `set := bson.M{...}`
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for i, lhs := range n.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "State" {
					found = append(found, sel.Pos())
				}
				if id, ok := lhs.(*ast.Ident); ok && i < len(n.Rhs) {
					if lit, ok := n.Rhs[i].(*ast.CompositeLit); ok {
						setVars[id.Name] = lit
					}
				}
			}
		case *ast.CompositeLit:
			for _, elt := range n.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "State" {
					found = append(found, kv.Pos())
				}
				if isOperator(kv.Key) {
					val := kv.Value
					if id, ok := val.(*ast.Ident); ok && setVars[id.Name] != nil {
						val = setVars[id.Name]
					}
					if lit, ok := val.(*ast.CompositeLit); ok && hasKey(lit, "state") {
						found = append(found, kv.Pos())
					}
				}
			}
		}
		return true
	})
	return found
}

func isOperator(e ast.Expr) bool {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	s, _ := strconv.Unquote(lit.Value)
	return s == "$set" || s == "$setOnInsert" || s == "$rename" || s == "$unset"
}

func hasKey(lit *ast.CompositeLit, key string) bool {
	for _, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			if b, ok := kv.Key.(*ast.BasicLit); ok && b.Value == strconv.Quote(key) {
				return true
			}
		}
	}
	return false
}

func TestStateWriteScannerCatchesWrites(t *testing.T) {
	src := `package x
func f() {
	a.State = "verified"
	_ = Action{State: "sent"}
	_ = bson.M{"$set": bson.M{"state": "verified"}}
	set := bson.M{"state": "failed"}
	_ = bson.M{"$set": set}
	_ = bson.M{"state": "sent"} // a filter, not a write
}`
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := stateWrites(f.Decls[0].(*ast.FuncDecl).Body); len(got) != 4 {
		t.Fatalf("found %d writes, want 4", len(got))
	}
}
